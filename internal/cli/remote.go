package cli

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/spf13/cobra"

	"github.com/lifuyue/xmu-cli/internal/remote"
	"github.com/lifuyue/xmu-cli/internal/signweb"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

func (a *App) remoteCommands(sign *cobra.Command) {
	g := &cobra.Command{Use: "server", Short: "用 SSH 管理专用签到服务器和参与档案"}
	sign.AddCommand(g)
	a.bind(g, serviceColumns, "remote", "read", a.remoteRead)
	connect := func(c *cobra.Command, v []string) (Rows, error) {
		port, _ := c.Flags().GetInt("port")
		path := flag(c, "identity")
		if path != "" {
			var e error
			path, e = filepath.Abs(path)
			if e != nil {
				return nil, e
			}
		}
		srv := remote.Server{Host: v[0], Port: port, Identity: path}
		if e := srv.Validate(); e != nil {
			return nil, invalid(e.Error())
		}
		reply, e := srv.Call(c.Context(), "version", nil)
		if e != nil {
			return nil, e
		}
		if len(reply.Data) != 1 || reply.Data[0]["version"] != Version {
			return nil, errors.New("本地和远端版本不一致，请先更新服务端")
		}
		if address := strings.TrimRight(flag(c, "url"), "/"); address != "" {
			u, err := url.Parse(address)
			if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" || address != "https://"+u.Host {
				return nil, invalid("--url 需要 HTTPS 根地址")
			}
			d, err := vault.Open(c.Context(), "")
			if err != nil {
				return nil, err
			}
			if d.Config.Relay != nil && d.Config.Relay.URL != address {
				d.Close()
				return nil, invalid("此电脑已配对另一地址，请通过 config relay 显式更换")
			}
			if d.Config.Relay == nil {
				var secret [32]byte
				_, _ = rand.Read(secret[:])
				err = d.SetRelay(address, []byte(hex.EncodeToString(secret[:])), flag(c, "store"))
				clear(secret[:])
			}
			d.Close()
			if err != nil {
				return nil, err
			}
		}
		if e = srv.Save(c.Context()); e != nil {
			return nil, e
		}
		return Rows{{"host": srv.Host, "configured": true, "version": Version}}, nil
	}
	for _, pair := range []*cobra.Command{
		a.add(sign, "connect <用户@主机>", "通过 SSH 绑定专用签到服务，连接设置保存在本机", "host version configured", "remote", "local", connect),
		a.add(g, "setup <用户@主机>", "绑定服务器，与 sign connect 相同", "host version configured", "remote", "local", connect),
	} {
		pair.Flags().Int("port", 22, "SSH 端口")
		pair.Flags().String("identity", "", "PEM / 含单个 PEM 的 ZIP 路径，默认使用本机 ssh")
		pair.Flags().String("url", "", "首次部署的 HTTPS 签到域名，自动建立独立连接密钥")
		storeFlag(pair)
		example(pair, "sign connect root@example.org --url https://sign.example.org")
	}
	add := a.add(sign, "add <档案名>", "登录并通过 SSH 将这一个账号的凭据同步到已连接的签到服务器", "profile account lnt jw auto_login synced", "remote", "write", func(c *cobra.Command, v []string) (Rows, error) {
		if !vault.ValidName.MatchString(v[0]) || (a.profile != "" && a.profile != v[0]) {
			return nil, invalid("请只指定一个有效档案名")
		}
		a.profile = v[0]
		return a.login(c, nil)
	})
	add.Flags().Bool("password-stdin", false, "从管道读取学号和密码")
	add.Flags().StringP("user", "u", "", "学号，默认交互输入")
	storeFlag(add)
	example(add, "sign add member2")
	home := a.add(sign, "home", "显示私人签到首页和二维码，首次使用先运行 sign pair", "url", "local", "read", a.signHome)
	home.Flags().Bool("no-qr", false, "仅显示地址")
	// Never issue an anonymous subscription to a future, unspecified class.
	// A former 'remote next' caller sees current links, or the paired-device
	// home page when there is no open class.
	next := a.add(g, "next", "打开当前场次或已配对设备的首页", linkColumns, "remote", "read", a.remoteRead)
	next.Flags().Bool("no-qr", false, "仅显示地址")
	next.Hidden = true
	revoke := a.add(g, "revoke", "旧版等待入口已停用", "removed", "local", "read", func(_ *cobra.Command, _ []string) (Rows, error) {
		return Rows{{"removed": false, "status": "retired"}}, nil
	})
	revoke.Hidden = true
	sync := a.add(g, "sync", "将本机登录凭据和中继配对经 SSH 同步至已绑定 VPS，-p 限定档案", "profile synced included status", "local", "write", func(c *cobra.Command, v []string) (Rows, error) {
		srv, e := remote.Load(c.Context())
		if e != nil {
			return nil, e
		}
		if !yes(c, "yes") {
			return nil, invalid("将向已绑定的 VPS 同步登录凭据、中继令牌和位置配置，请传 --yes 确认")
		}
		r, e := srv.Sync(c.Context(), a.profile)
		return r.Data, e
	})
	sync.Flags().Bool("yes", false, "授权将选定档案的凭据和中继配置发送至已绑定 VPS")
	for _, spec := range []struct{ action, desc, cols, effect string }{
		{"status", "查看 VPS 心跳和课表窗口", serviceColumns, "read"},
		{"links", "从 VPS 取有效的一次性链接与二维码", linkColumns, "read"},
		{"results", "远端场次结果", "at id course type confirmed failed status", "read"},
		{"group", "查看 VPS 参与范围", "profile account active included duplicate auto_login", "read"},
		{"refresh", "立即补查远端场次并为未完成的场次生成新链接", "requested", "local"},
		{"receipts", "在 VPS 上核对逐人回执", "at profile course_id id type status verified", "read"},
		{"remove <档案>", "移除远端档案和续登凭据，本机档案保留", "profile removed", "local"},
	} {
		c := a.add(g, spec.action, spec.desc, spec.cols, "remote", spec.effect, a.remoteRead)
		if c.Name() == "links" {
			c.Flags().Bool("no-qr", false, "仅显示链接")
		}
	}
	for _, v := range []struct{ use, desc, cols, effect string }{
		{"links", "读取当前场次的一次性手机链接", linkColumns, "read"},
		{"pair [设备名]", "为本人手机签发一次性配对邀请，10 分钟内有效", "device_id name expires url", "local"},
		{"devices", "查看已配对设备和未用邀请", "device_id name status last_seen expires", "read"},
		{"unpair <设备ID>", "撤销设备会话或未使用的配对邀请", "device_id removed", "local"},
		{"refresh", "让服务器立即检查当前场次，包括临时课程", "requested", "local"},
		{"results", "最近的共享签到结果", "at id course type confirmed failed status", "read"},
	} {
		c := a.add(sign, v.use, v.desc, v.cols, "remote", v.effect, a.remoteRead)
		if c.Name() == "pair" || c.Name() == "links" {
			c.Flags().Bool("no-qr", false, "仅显示链接")
		}
		if c.Name() == "pair" {
			example(c, "sign pair 我的手机")
		}
	}
	// There is no HTTP route that can mint a device invitation. The server's
	// local administrator accesses these verbs through a fixed SSH allowlist.
	for _, verb := range []string{"pair", "devices", "unpair"} {
		action := &cobra.Command{Use: "service-" + verb, Hidden: true, Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
			if os.Getenv("CREDENTIALS_DIRECTORY") == "" {
				return invalid("仅允许在服务管理环境中操作")
			}
			var data Rows
			var err error
			if verb == "devices" {
				data, err = signweb.Devices(c.Context())
			} else {
				b, e := io.ReadAll(io.LimitReader(a.stdin, 161))
				if e != nil || len(b) > 160 || !utf8.Valid(b) {
					return invalid("设备参数无效")
				}
				if verb == "pair" {
					data, err = signweb.Invite(c.Context(), string(b))
				} else {
					data, err = signweb.Revoke(c.Context(), string(b))
				}
			}
			if err != nil {
				return err
			}
			return a.emit(name(c), data, "", nil)
		}}
		a.root.AddCommand(action)
	}
	// Fixed stdin-only entry point used by the systemd helper, never an export command.
	imp := &cobra.Command{Use: "service-import", Hidden: true, Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		if os.Getenv("CREDENTIALS_DIRECTORY") == "" {
			return invalid("仅允许在服务管理环境中配对")
		}
		data, e := remote.Import(c.Context(), a.stdin)
		if e != nil {
			return e
		}
		return a.emit(name(c), data, "profile synced included status", nil)
	}}
	remove := &cobra.Command{Use: "service-remove", Hidden: true, Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		if os.Getenv("CREDENTIALS_DIRECTORY") == "" {
			return invalid("仅允许在服务管理环境中移除档案")
		}
		b, e := io.ReadAll(io.LimitReader(a.stdin, 64))
		if e != nil {
			return e
		}
		profile := strings.TrimSpace(string(b))
		if !vault.ValidName.MatchString(profile) {
			return invalid("无效档案名")
		}
		d, e := vault.Open(c.Context(), profile)
		if e != nil {
			return e
		}
		defer d.Close()
		had := d.Profile() != nil
		if e = d.Logout(); e != nil {
			return e
		}
		return a.emit(name(c), Rows{{"profile": profile, "removed": had}}, "profile removed", nil)
	}}
	a.root.AddCommand(imp, remove)
}
func (a *App) remoteRead(c *cobra.Command, args []string) (Rows, error) {
	if (c.Name() == "links" || c.Name() == "next" || c.Name() == "pair") && (a.out.Path != "" || a.out.Fields != "" || len(a.out.Filter) > 0 || a.out.Format == "csv" || a.out.Format == "tsv") {
		return nil, invalid("请勿导出有效链接")
	}
	srv, e := remote.Load(c.Context())
	if e != nil {
		return nil, e
	}
	var in []byte
	if c.Name() == "remove" {
		if !vault.ValidName.MatchString(arg(args)) {
			return nil, invalid("无效档案名")
		}
		in = []byte(arg(args))
	}
	action := c.Name()
	if action == "next" {
		action = "links"
	}
	if action == "server" {
		action = "status"
	}
	if action == "unpair" || action == "pair" {
		in = []byte(arg(args))
	}
	r, e := srv.Call(c.Context(), action, in)
	if e != nil {
		return nil, e
	}
	if c.Name() == "next" && len(r.Data) == 0 {
		return a.signHome(c, nil)
	}
	if c.Name() == "links" || c.Name() == "next" || c.Name() == "pair" {
		return a.presentLinks(c, r.Data)
	}
	if r.Data == nil {
		return Rows{}, nil
	}
	return r.Data, nil
}

func (a *App) signHome(c *cobra.Command, _ []string) (Rows, error) {
	d, err := vault.Open(c.Context(), "")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	if d.Config.Relay == nil {
		return nil, errors.New("未配置签到服务，请先运行 xmucli sign connect")
	}
	addr := d.Config.Relay.URL + "/"
	if a.out.structured() {
		return Rows{{"url": addr, "type": "home"}}, nil
	}
	fmt.Fprintln(a.stdout, "私人签到首页 · 首次配对请运行 xmucli sign pair")
	fmt.Fprintln(a.stdout, addr)
	if f, ok := a.stdout.(*os.File); ok && term.IsTerminal(int(f.Fd())) && !yes(c, "no-qr") {
		return nil, terminalQR(a.stdout, addr)
	}
	return nil, nil
}
