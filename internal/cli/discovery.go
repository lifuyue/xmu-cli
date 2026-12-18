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

// Discovery accepts the same aliases as execution and returns canonical names.
func (a *App) canonical(path string) string {
	if path == "" {
		return ""
	}
	current := a.root
	for part := range strings.SplitSeq(path, ".") {
		var next *cobra.Command
		for _, c := range current.Commands() {
			if c.Name() == part || c.HasAlias(part) {
				next = c
				break
			}
		}
		if next == nil {
			return path
		}
		current = next
	}
	return name(current)
}

func (a *App) catalog(prefix string) []*cobra.Command {
	prefix = a.canonical(prefix)
	var list []*cobra.Command
	for c := range a.specs {
		if c.Hidden {
			continue
		}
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
		key := name(c)
		share := key == "sign.share" || key == "sign.demo"
		stream := share || c.Name() == "watch"
		flags := Rows{}
		add := func(f *pflag.Flag) {
			if f.Hidden || f.Name == "help" {
				return
			}
			if stream && f.Name == "output" {
				return
			}
			if share && (f.Name == "fields" || f.Name == "filter" || f.Name == "sort" || f.Name == "limit" || f.Name == "all") {
				return
			}
			meta := Row{"name": "--" + f.Name, "type": f.Value.Type(), "default": f.DefValue, "description": f.Usage, "global": c.InheritedFlags().Lookup(f.Name) != nil}
			if f.Shorthand != "" {
				meta["short"] = "-" + f.Shorthand
			}
			if f.Name == "format" && share {
				meta["description"] = "table、json 或 jsonl"
			}
			if f.Name == "format" && c.Name() == "watch" {
				meta["description"] = "table、json、jsonl、csv 或 tsv，按批次输出"
			}
			if f.Name == "output" && c.Name() == "export" {
				meta["description"] = "新建 ICS 文件，- 表示直接输出日历文本"
			}
			flags = append(flags, meta)
		}
		c.LocalFlags().VisitAll(add)
		c.InheritedFlags().VisitAll(add)
		row["usage"] = c.UseLine()
		row["fields"] = strings.Fields(s.columns)
		row["flags"] = flags
		row["example"] = strings.TrimSpace(c.Example)
		row["output"] = "data[]"
		row["stream"] = stream
		if stream {
			row["output"] = "events"
			row["events"] = []string{"baseline", "added", "changed", "removed"}
		}
		if share {
			row["events"] = []string{"ready", "result"}
			row["requires_relay"] = true
			row["ready_fields"] = []string{"event", "url", "expires", "course", "type", "demo"}
			row["result_fields"] = []string{"event", "type", "receipt_delivered", "verified"}
			if key == "sign.share" {
				row["success_when"] = "event=result && verified=true"
				row["selection"] = "unique_active_or_specify_course_or_id"
				row["results"] = "one_row_per_profile"
			} else {
				row["success_when"] = "event=result && demo=true && delivered=true"
			}
		}
		if s.effect == "write" {
			row["replay_safe"] = false
			if c.Flags().Lookup("yes") != nil {
				row["confirm_flag"] = "--yes"
				row["default_dry_run"] = c.Flags().Lookup("dry-run") != nil
			}
			if c.Flags().Lookup("dry-run") != nil {
				row["preview_flag"] = "--dry-run"
			}
		}
		if c.Flags().Lookup("self") != nil && strings.HasPrefix(key, "sign") {
			row["scope"] = "all_participating_profiles"
			row["self_flag"] = "--self"
			row["match_keys"] = []string{"course_id", "id", "type"}
		}
		if key == "sign.share" {
			row["ready_fields"] = strings.Fields("event url expires course course_id id type pending already demo")
			row["result_fields"] = strings.Fields("profile id course course_id type event receipt_delivered verified status")
		}
		if key == "sign.serve" {
			row["long_running"] = true
			row["read_only_flag"] = "--once"
		}
		if s.source == "remote" {
			row["requires_sign_server"] = true
		}
		if key == "sign.pair" || key == "sign.links" || key == "sign.server.links" || key == "sign.serve.links" {
			row["sensitive_output"] = true
		}
		if key == "sign.pair" {
			row["single_use"] = true
			row["ttl_seconds"] = 600
		}
		if key == "auth" || key == "auth.login" {
			row["remote_credential_transfer_flag"] = "--sync"
		}
		if key == "sign.server.sync" || key == "sign.add" {
			row["transfers_credentials"] = true
		}
		if key == "sign" {
			row["without_arguments"] = "sign.list"
		}
		if key == "todo" {
			row["mutually_exclusive"] = [][]string{{"--today", "--within", "--overdue"}}
		}
		if key == "sign.radar" {
			row["together"] = [][]string{{"--lat", "--lon"}}
		}
		if key == "sign.qr" {
			row["requires_one_of"] = []string{"扫码结果", "--stdin", "--image"}
		}
		row["aliases"] = append([]string{}, c.Aliases...)
		args := Rows{}
		for _, part := range strings.Fields(c.Use)[1:] {
			args = append(args, Row{"name": strings.Trim(part, "<>[]"), "required": strings.HasPrefix(part, "<")})
		}
		row["positionals"] = args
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
	sch := a.add(a.root, "schema <命令> [操作] [子操作]", "查看命令参数、字段和写入行为", "command description usage source auth effect fields flags example", "local", "read", func(_ *cobra.Command, args []string) (Rows, error) {
		target := a.canonical(strings.ReplaceAll(strings.Join(args, "."), " ", "."))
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
