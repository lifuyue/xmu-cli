package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/lifuyue/xmu-cli/internal/auth"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

func (a *App) catalog(prefix string) []*cobra.Command {
	var list []*cobra.Command
	for c := range a.specs {
		if prefix != "" && name(c) != prefix && !strings.HasPrefix(name(c), prefix+".") {
			continue
		}
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool { return name(list[i]) < name(list[j]) })
	return list
}
func (a *App) describe(c *cobra.Command, full bool) Row {
	s := a.specs[c]
	row := Row{"command": name(c), "description": c.Short, "source": s.source, "effect": s.effect, "auth": s.source == "jw" || s.source == "lnt" || s.source == "both"}
	if full {
		flags := Rows{}
		add := func(f *pflag.Flag) {
			if f.Hidden || f.Name == "help" {
				return
			}
			flags = append(flags, Row{"name": "--" + f.Name, "type": f.Value.Type(), "default": f.DefValue, "description": f.Usage})
		}
		c.LocalFlags().VisitAll(add)
		c.InheritedFlags().VisitAll(add)
		row["usage"] = c.UseLine()
		row["fields"] = strings.Fields(s.columns)
		row["flags"] = flags
		row["example"] = strings.TrimSpace(c.Example)
		row["output"] = "data[]"
		row["aliases"] = c.Aliases
	}
	return row
}
func (a *App) discovery() {
	a.add(a.root, "version", "显示当前版本", "version", "local", "read", func(*cobra.Command, []string) (Rows, error) { return Rows{{"version": Version}}, nil })
	a.add(a.root, "services", "列出服务和快捷入口", "service description commands", "local", "read", func(_ *cobra.Command, _ []string) (Rows, error) {
		r := Rows{}
		for _, c := range a.root.Commands() {
			if c.Hidden {
				continue
			}
			n := len(a.catalog(c.Name()))
			if n > 0 {
				r = append(r, Row{"service": c.Name(), "description": c.Short, "commands": n})
			}
		}
		return r, nil
	})
	a.add(a.root, "commands [服务]", "列出可用命令和副作用", "command description source effect auth", "local", "read", func(_ *cobra.Command, args []string) (Rows, error) {
		rows := Rows{}
		for _, c := range a.catalog(arg(args)) {
			rows = append(rows, a.describe(c, false))
		}
		if len(rows) == 0 {
			return nil, invalid("未找到服务，请运行 xmucli services")
		}
		return rows, nil
	})
	sch := a.add(a.root, "schema <命令> [操作]", "查看命令参数、字段和写入行为", "command description usage source auth effect fields flags example", "local", "read", func(_ *cobra.Command, args []string) (Rows, error) {
		target := strings.ReplaceAll(strings.Join(args, "."), " ", ".")
		for c := range a.specs {
			if name(c) == target {
				return Rows{a.describe(c, true)}, nil
			}
		}
		return nil, invalid("未找到命令，请运行 xmucli commands 查看规范名称")
	})
	example(sch, "schema hw.get --json")
	a.add(a.root, "examples [服务]", "列出命令示例", "command example", "local", "read", func(_ *cobra.Command, args []string) (Rows, error) {
		rows := Rows{}
		for _, c := range a.catalog(arg(args)) {
			s := strings.TrimSpace(c.Example)
			if s == "" {
				s = strings.TrimSuffix(c.UseLine(), " [flags]")
			}
			rows = append(rows, Row{"command": name(c), "example": s})
		}
		return rows, nil
	})
	doc := a.add(a.root, "doctor", "检查网络、校方登录入口和本机档案", "service ok status ms", "local", "read", a.doctor)
	doc.Flags().Bool("offline", false, "仅检查本机配置，不发网络请求")
}
func (a *App) doctor(c *cobra.Command, _ []string) (Rows, error) {
	d, e := vault.Open(c.Context(), a.profile)
	if e != nil {
		return nil, e
	}
	r := Rows{{"service": "config", "ok": true, "status": d.Dir}}
	p := d.Profile()
	state := "运行 xmucli auth 登录"
	if p != nil {
		state = mask(p.Username) + " · " + p.Key.Store
	}
	r = append(r, Row{"service": "profile", "ok": p != nil, "status": state})
	targets := [][2]string{{"ids", "https://ids.xmu.edu.cn/authserver/login"}, {"lnt", auth.LNTBase + "/api/profile"}, {"jw", auth.JWBase + "/new/index.html"}}
	if d.Config.Relay != nil {
		targets = append(targets, [2]string{"relay", d.Config.Relay.URL + "/healthz"})
	}
	d.Close()
	if yes(c, "offline") {
		return r, nil
	}
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	ch := make(chan Row, len(targets))
	for _, target := range targets {
		go func(ctx context.Context) {
			req, err := http.NewRequestWithContext(ctx, "GET", target[1], nil)
			v := Row{"service": target[0], "ok": false, "status": "无法连接"}
			start := time.Now()
			if err == nil {
				auth.Identify(req)
				res, err := client.Do(req)
				if err == nil {
					body, _ := io.ReadAll(io.LimitReader(res.Body, 8192))
					_ = res.Body.Close()
					v["status"] = fmt.Sprintf("HTTP %d", res.StatusCode)
					v["ok"] = res.StatusCode == 200 || target[0] == "lnt" && res.StatusCode == 302 && strings.Contains(res.Header.Get("Location"), "c-identity.xmu.edu.cn")
					if target[0] == "relay" {
						v["ok"] = res.StatusCode == 200 && strings.Contains(string(body), "xmucli")
					}
				}
			}
			v["ms"] = time.Since(start).Milliseconds()
			ch <- v
		}(c.Context())
	}
	checks := Rows{}
	for range targets {
		checks = append(checks, <-ch)
	}
	sort.Slice(checks, func(i, j int) bool { return fmt.Sprint(checks[i]["service"]) < fmt.Sprint(checks[j]["service"]) })
	return append(r, checks...), nil
}
