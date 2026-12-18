// Package cli defines the command tree. Discovery, help, and execution use
// the same command definitions so new flags are visible to agents immediately.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lifuyue/xmu-cli/internal/auth"
	"github.com/lifuyue/xmu-cli/internal/checkin"
	"github.com/lifuyue/xmu-cli/internal/school"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

var Version = "0.2.3"

type App struct {
	partial        Rows
	noCache        bool
	cacheHits      map[string]time.Time
	root           *cobra.Command
	stdin          io.Reader
	stdout, stderr io.Writer
	profile        string
	out            Output
	specs          map[*cobra.Command]spec
}
type spec struct{ columns, source, effect string }
type handler func(*cobra.Command, []string) (Rows, error)
type query func(*school.Hub, *cobra.Command, []string) (Rows, error)
type invalid string

func (e invalid) Error() string { return string(e) }

var ErrUncertain = school.ErrUnverified

func classify(err error) (string, int) {
	var usage invalid
	switch {
	case errors.As(err, &usage):
		return "INVALID_ARGUMENT", 2
	case errors.Is(err, auth.ErrChallenge):
		return "AUTH_CHALLENGE", 3
	case errors.Is(err, auth.ErrConflict):
		return "SESSION_CONFLICT", 3
	case errors.Is(err, auth.ErrRejected):
		return "AUTH_REJECTED", 3
	case errors.Is(err, auth.ErrIdentity):
		return "IDENTITY_MISMATCH", 3
	case errors.Is(err, vault.ErrLocked):
		return "VAULT_LOCKED", 3
	case errors.Is(err, auth.ErrExpired), errors.Is(err, vault.ErrLogin):
		return "AUTH_REQUIRED", 3
	case errors.Is(err, auth.ErrDenied):
		return "FORBIDDEN", 4
	case errors.Is(err, auth.ErrRate):
		return "RATE_LIMIT", 5
	case errors.Is(err, auth.ErrShape):
		return "UPSTREAM_CHANGED", 5
	case errors.Is(err, auth.ErrNetwork):
		return "NETWORK", 5
	case errors.Is(err, checkin.ErrPartial):
		return "PARTIAL_CHECKIN", 6
	case errors.Is(err, ErrUncertain):
		return "UNVERIFIED", 6
	case errors.Is(err, context.Canceled):
		return "CANCELLED", 130
	case errors.Is(err, context.DeadlineExceeded):
		return "TIMEOUT", 5
	}
	return "FAILED", 1
}
func Main(ctx context.Context, args []string, in io.Reader, out, stderr io.Writer) int {
	a := New(in, out, stderr)
	if len(args) == 0 {
		args = []string{"--help"}
	}
	// v0.2.0 spellings remain accepted for existing scripts, but all
	// discoverable server operations live below sign.
	switch args[0] {
	case "remote":
		args = append([]string{"sign", "server"}, args[1:]...)
	case "serve":
		args = append([]string{"sign"}, args...)
	}
	a.root.SetArgs(args)
	cmd, err := a.root.ExecuteContextC(ctx)
	if err == nil {
		return 0
	}
	if cmd == a.root && strings.HasPrefix(err.Error(), "unknown command") {
		err = invalid("未知命令，请运行 xmucli commands")
	}
	if strings.HasPrefix(err.Error(), "if any flags in the group [") {
		_, tail, _ := strings.Cut(err.Error(), "[")
		names, _, _ := strings.Cut(tail, "]")
		err = invalid("以下参数不能同时使用 --" + strings.ReplaceAll(names, " ", "、--"))
	}
	id, code := classify(err)
	if a.out.structured() || slices.Contains(args, "--json") {
		problem := Row{"ok": false, "command": name(cmd), "error": Row{"code": id, "message": safe(err.Error()), "exit": code}}
		if len(a.partial) > 0 {
			problem["data"] = a.partial
			problem["meta"] = Row{"count": len(a.partial), "partial": true}
		}
		_ = json.NewEncoder(out).Encode(problem)
	} else {
		fmt.Fprintln(stderr, "xmucli ·", safe(err.Error()))
	}
	return code
}
func name(c *cobra.Command) string {
	if c == nil {
		return ""
	}
	return strings.ReplaceAll(strings.TrimPrefix(c.CommandPath(), "xmucli "), " ", ".")
}
func New(in io.Reader, out, stderr io.Writer) *App {
	a := &App{stdin: in, stdout: out, stderr: stderr, specs: map[*cobra.Command]spec{}}
	r := &cobra.Command{Use: "xmucli", Short: "厦门大学 · 课程中心与教务服务", Long: "xmucli  ·  厦门大学课程与教务助手\n\n首次运行 xmucli auth，之后可直接查询。sign 默认处理同场参与档案，--self 只处理本人。所有数据命令支持 --json。\n\n  xmucli today                    今日安排\n  xmucli todo --within 7d         近期截止事项\n  xmucli sign 0123                同场账号提交数字码\n  xmucli sign pair                首次配对手机（可选服务器）\n  xmucli schema sign.share        查看命令参数与副作用", Version: Version, SilenceUsage: true, SilenceErrors: true, CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: false}}
	a.root = r
	r.SetHelpCommandGroupID("system")
	r.SetCompletionCommandGroupID("system")
	r.SetIn(in)
	r.SetOut(out)
	r.SetErr(stderr)
	r.SetFlagErrorFunc(func(c *cobra.Command, e error) error {
		if strings.Contains(e.Error(), "password") || strings.Contains(e.Error(), "token") {
			return invalid("凭据不能通过参数传值，请使用隐藏输入或 --password-stdin / --token-stdin")
		}
		return invalid(e.Error())
	})
	r.PersistentPreRunE = func(c *cobra.Command, _ []string) error {
		if a.specs[c].effect == "write" || c.Name() == "watch" || c.Name() == "changes" || c.Name() == "diff" || c.Name() == "export" {
			a.noCache = true
		}
		if a.out.JSON && c.Flags().Changed("format") && a.out.Format != "json" {
			return invalid("请在 --json 和 --format 中选择一种输出方式")
		}
		if c.Flags().Changed("within") {
			if _, e := within(flag(c, "within")); e != nil {
				return e
			}
		}
		if c.Flags().Changed("ttl") {
			ttl, _ := c.Flags().GetDuration("ttl")
			if ttl < 30*time.Second || ttl > 5*time.Minute {
				return invalid("--ttl 有效期为 30s 至 5m")
			}
		}
		if c.Flags().Changed("id") {
			id, _ := c.Flags().GetInt("id")
			if id <= 0 {
				return invalid("--id 必须为正整数")
			}
		}
		if e := a.out.validate(); e != nil {
			return e
		}
		if a.out.Path != "" && a.out.Path != "-" {
			if _, e := os.Lstat(a.out.Path); e == nil {
				return invalid("输出文件已存在，请选择新文件名")
			} else if !os.IsNotExist(e) {
				return e
			}
		}
		return nil
	}
	f := r.PersistentFlags()
	f.BoolVar(&a.noCache, "no-cache", false, "强制刷新课程目录与课表")
	f.BoolVar(&a.out.JSON, "json", false, "结构化 JSON，成功与失败均可解析")
	f.StringVar(&a.out.Format, "format", "table", "table、json、jsonl、csv 或 tsv")
	f.StringVar(&a.out.Fields, "fields", "", "输出字段，以逗号分隔")
	f.StringArrayVar(&a.out.Filter, "filter", nil, "字段=值 或 字段~关键词，可重复")
	f.StringVar(&a.out.Sort, "sort", "", "排序字段，降序用 --sort=-due")
	f.IntVar(&a.out.Limit, "limit", 0, "只显示前 N 条，默认不截断")
	f.BoolVar(&a.out.All, "all", false, "返回查询范围内全部记录，忽略 --limit")
	f.StringVarP(&a.out.Path, "output", "o", "", "写入新文件（默认标准输出）")
	f.StringVarP(&a.profile, "profile", "p", "", "本机账号档案名")
	r.AddGroup(&cobra.Group{ID: "daily", Title: "日常"}, &cobra.Group{ID: "study", Title: "课程"}, &cobra.Group{ID: "academic", Title: "教务"}, &cobra.Group{ID: "system", Title: "工具"})
	a.authCommands()
	a.discovery()
	a.studyCommands()
	a.academicCommands()
	a.signCommands()
	a.dailyCommands()
	for _, c := range r.Commands() {
		if c.GroupID == "" {
			c.GroupID = "system"
		}
	}
	localHelp(r)
	return a
}
func (a *App) group(use, short, group string) *cobra.Command {
	cmd := &cobra.Command{Use: use, Short: short, GroupID: group}
	a.root.AddCommand(cmd)
	return cmd
}
func (a *App) add(p *cobra.Command, use, short, cols, source, effect string, f handler) *cobra.Command {
	cmd := &cobra.Command{Use: use, Short: short}
	p.AddCommand(cmd)
	a.bind(cmd, cols, source, effect, f)
	return cmd
}
func (a *App) bind(cmd *cobra.Command, cols, source, effect string, f handler) {
	a.specs[cmd] = spec{cols, source, effect}
	cmd.Args = arguments(cmd.Use)
	cmd.RunE = func(c *cobra.Command, args []string) error {
		r, e := f(c, args)
		if e != nil {
			return e
		}
		if r == nil {
			return nil
		}
		return a.emit(name(c), r, cols, nil)
	}
}
func arguments(use string) cobra.PositionalArgs {
	minN, maxN := 0, 0
	for _, s := range strings.Fields(use)[1:] {
		if strings.HasPrefix(s, "<") {
			minN++
		}
		maxN++
	}
	return func(c *cobra.Command, v []string) error {
		if len(v) < minN || len(v) > maxN {
			return invalid("用法 " + c.UseLine())
		}
		return nil
	}
}
func (a *App) business(p *cobra.Command, use, short, cols, source, effect string, f query) *cobra.Command {
	cmd := &cobra.Command{Use: use, Short: short}
	p.AddCommand(cmd)
	a.businessBind(cmd, cols, source, effect, f)
	return cmd
}
func (a *App) businessBind(c *cobra.Command, cols, source, effect string, f query) {
	a.bind(c, cols, source, effect, func(c *cobra.Command, args []string) (Rows, error) {
		rows, warnings, err := a.withHub(c.Context(), func(h *school.Hub, db *vault.DB) (Rows, error) { return f(h, c, args) })
		if err != nil {
			return nil, err
		}
		if rows == nil {
			return nil, nil
		}
		return nil, a.emit(name(c), rows, cols, warnings)
	})
}
func (a *App) withHub(ctx context.Context, f func(*school.Hub, *vault.DB) (Rows, error)) (Rows, []string, error) {
	d, e := vault.Open(ctx, a.profile)
	if e != nil {
		return nil, nil, e
	}
	defer d.Close()
	client, e := clientFor(d)
	if e != nil {
		return nil, nil, e
	}
	h := school.New(ctx, client)
	raw, _ := d.ReadPrivate("cache")
	h.Cache = school.NewCache(raw, a.noCache, h.Now)
	h.Profile = d.Name
	h.Device = d.Profile().Device
	if l := d.Profile().Location; l != nil {
		h.Location = &[2]float64{l.Lat, l.Lon}
	}
	r, e := f(h, d)
	a.cacheHits = h.Cache.Hits
	if h.Cache.Changed && e == nil {
		if b, err := h.Cache.Bytes(); err == nil {
			_ = d.WritePrivate("cache", b)
		}
	}
	if pauseRenewal(e) {
		d.Profile().Blocked = true
		_ = d.Save()
	}
	if client.UserID != 0 || e == nil || client.Renewals() > 0 {
		if b, err := client.Snapshot(); err != nil || d.WritePrivate("session", b) != nil {
			h.Warn("本次会话未能保存，下次查询可能需重新认证")
		}
	}
	return r, h.Warnings, e
}
func clientFor(d *vault.DB) (*auth.Client, error) {
	p := d.Profile()
	if p == nil {
		return nil, vault.ErrLogin
	}
	b, e := d.ReadPrivate("session")
	if os.IsNotExist(e) || errors.Is(e, vault.ErrLocked) && p.Password != "" {
		b = nil
	} else if e != nil {
		return nil, e
	}
	var secret auth.Secret = d.Password
	if p.Blocked || p.Password == "" {
		secret = nil
	}
	return auth.New(p.Username, secret, b), nil
}
func flag(c *cobra.Command, key string) string { s, _ := c.Flags().GetString(key); return s }
func yes(c *cobra.Command, key string) bool    { s, _ := c.Flags().GetBool(key); return s }
func arg(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return ""
}
func positive(s string) (int, error) {
	n, e := school.NormalizeID(s)
	if e != nil {
		return 0, invalid(e.Error())
	}
	return n, nil
}
func courseFlag(c *cobra.Command) {
	c.Flags().StringP("course", "c", "", "课程 ID、代码或可唯一识别的名称")
}
func termFlag(c *cobra.Command) {
	c.Flags().String("semester", "", "指定学期，默认当前学期")
}
func example(c *cobra.Command, s string) { c.Example = "  xmucli " + s }
