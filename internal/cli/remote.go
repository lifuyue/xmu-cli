package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lifuyue/xmu-cli/internal/remote"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

func (a *App) remoteCommands() {
	g := a.group("remote", "通过已验证的 SSH 通道管理签到 VPS", "system")
	pair := a.add(g, "setup <用户@主机>", "绑定已部署的服务器，只保存加密的连接设置", "host version configured", "local", "local", func(c *cobra.Command, v []string) (Rows, error) {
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
		if e = srv.Save(c.Context()); e != nil {
			return nil, e
		}
		return Rows{{"host": srv.Host, "configured": true, "version": Version}}, nil
	})
	pair.Flags().Int("port", 22, "SSH 端口")
	pair.Flags().String("identity", "", "PEM / 含单个 PEM 的 ZIP 路径，默认使用本机 ssh")
	example(pair, "remote setup root@example.org --identity ./key.pem")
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
		{"next", "取当前场次链接或预留一个两小时内有效的等待入口", linkColumns, "relay"},
		{"revoke", "撤销提前预留的等待入口", "removed", "relay"},
		{"results", "远端场次结果", "at id course type confirmed failed status", "read"},
		{"group", "查看 VPS 参与范围", "profile account active included duplicate auto_login", "read"},
		{"refresh", "立即补查远端场次并为未完成的场次生成新链接", "requested", "local"},
		{"receipts", "在 VPS 上核对逐人回执", "at profile course_id id type status verified", "read"},
		{"remove <档案>", "移除远端档案和续登凭据，本机档案保留", "profile removed", "local"},
	} {
		c := a.add(g, spec.action, spec.desc, spec.cols, "remote", spec.effect, a.remoteRead)
		if c.Name() == "links" || c.Name() == "next" {
			c.Flags().Bool("no-qr", false, "仅显示链接")
		}
	}
	for _, command := range a.root.Commands() {
		if command.Name() == "sign" {
			c := a.add(command, "links", "从已配对的 VPS 获取本场手机链接", linkColumns, "remote", "read", a.remoteRead)
			c.Flags().Bool("no-qr", false, "仅显示链接")
		}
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
	if (c.Name() == "links" || c.Name() == "next") && (a.out.Path != "" || a.out.Format == "csv" || a.out.Format == "tsv") {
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
	r, e := srv.Call(c.Context(), c.Name(), in)
	if e != nil {
		return nil, e
	}
	if c.Name() == "links" || c.Name() == "next" {
		return a.presentLinks(c, r.Data)
	}
	if r.Data == nil {
		return Rows{}, nil
	}
	return r.Data, nil
}
