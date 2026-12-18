package cli

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/makiuchi-d/gozxing"
	qrreader "github.com/makiuchi-d/gozxing/qrcode"
	qrwriter "github.com/skip2/go-qrcode"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/lifuyue/xmu-cli/internal/auth"
	"github.com/lifuyue/xmu-cli/internal/remote"
	"github.com/lifuyue/xmu-cli/internal/school"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

func mask(u string) string {
	if len(u) <= 4 {
		return "****"
	}
	return "****" + u[len(u)-4:]
}
func decodeQR(b []byte) (string, error) {
	cfg, _, e := image.DecodeConfig(bytes.NewReader(b))
	if e != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 24_000_000 {
		return "", errors.New("二维码需要 2400 万像素以内的 JPEG 或 PNG")
	}
	img, _, e := image.Decode(bytes.NewReader(b))
	if e != nil {
		return "", errors.New("二维码图片无法读取")
	}
	bits, e := gozxing.NewBinaryBitmapFromImage(img)
	if e != nil {
		return "", errors.New("二维码图片无效")
	}
	res, e := qrreader.NewQRCodeReader().Decode(bits, map[gozxing.DecodeHintType]any{gozxing.DecodeHintType_TRY_HARDER: true})
	if e != nil {
		res, e = qrreader.NewQRCodeReader().Decode(bits, map[gozxing.DecodeHintType]any{gozxing.DecodeHintType_PURE_BARCODE: true})
	}
	if e != nil {
		return "", errors.New("未识别到二维码，请重新扫描")
	}
	return res.GetText(), nil
}
func terminalQR(w io.Writer, s string) error {
	qr, e := qrwriter.New(s, qrwriter.Medium)
	if e != nil {
		return errors.New("二维码过长")
	}
	for _, line := range strings.Split(strings.TrimRight(qr.ToSmallString(true), "\n"), "\n") {
		fmt.Fprintln(w, "\x1b[30;107m"+line+"\x1b[0m")
	}
	return nil
}
func (a *App) authCommands() {
	g := a.group("auth", "登录、验证和管理本机账号", "system")
	for _, c := range []*cobra.Command{g, {Use: "login", Short: "通过厦大统一认证登录，默认保存加密凭据"}} {
		if c != g {
			g.AddCommand(c)
		}
		a.bind(c, "profile account lnt jw auto_login store", "ids", "local", a.login)
		c.Flags().StringP("user", "u", "", "学号，默认交互输入")
		c.Flags().Bool("password-stdin", false, "从管道读密码，省略 --user 时首行为学号")
		c.Flags().Bool("session-only", false, "仅保存加密会话")
		c.Flags().Bool("sync", false, "登录后通过 SSH 将这一份档案的凭据同步到已配对 VPS")
		_ = c.Flags().MarkHidden("sync")
		c.MarkFlagsMutuallyExclusive("sync", "session-only")
		c.Flags().Bool("qr", false, "企业微信扫码登录，仅保存本次会话")
		c.MarkFlagsMutuallyExclusive("sync", "qr")
		c.Flags().Bool("replace-session", false, "仅本次登录允许按学校提示结束其他设备的会话")
		storeFlag(c)
		example(c, "auth login")
	}
	status := a.add(g, "status", "查看登录状态，不提交密码", "profile account lnt jw auto_login store", "local", "read", a.status)
	status.Flags().Bool("local", false, "仅查本机配置")
	a.add(g, "refresh", "用已保存的凭据续登两站", "profile account lnt jw auto_login store", "ids", "local", a.refresh)
	a.add(g, "logout", "清除指定档案的凭据、会话和变化快照", "profile removed", "local", "local", func(c *cobra.Command, _ []string) (Rows, error) {
		d, e := vault.Open(c.Context(), a.profile)
		if e != nil {
			return nil, e
		}
		defer d.Close()
		existed := d.Profile() != nil
		if e := d.Logout(); e != nil {
			return nil, e
		}
		return Rows{{"profile": d.Name, "removed": existed}}, nil
	})
	a.add(g, "switch <档案>", "切换默认档案", "profile account", "local", "local", func(c *cobra.Command, args []string) (Rows, error) {
		d, e := vault.Open(c.Context(), args[0])
		if e != nil {
			return nil, e
		}
		defer d.Close()
		if d.Profile() == nil {
			return nil, vault.ErrLogin
		}
		d.Config.Active = d.Name
		return Rows{{"profile": d.Name, "account": mask(d.Profile().Username)}}, d.Save()
	})
	a.business(a.root, "whoami", "核实当前课程中心身份", "profile name account id", "lnt", "read", func(h *school.Hub, c *cobra.Command, _ []string) (Rows, error) {
		if e := h.C.LNTIdentity(h.Ctx, true); e != nil {
			return nil, e
		}
		return Rows{{"profile": h.Profile, "name": h.C.Name, "account": mask(h.C.Username), "id": h.C.UserID}}, nil
	})
	a.configCommands()
}
func storeFlag(c *cobra.Command) {
	c.Flags().String("store", "system", "密钥保存位置，system 为系统钥匙串，file 为本地私有文件")
}
func creds(r io.Reader, user string) (string, []byte, error) {
	b, e := io.ReadAll(io.LimitReader(r, 4097))
	defer clear(b)
	if e != nil || len(b) > 4096 {
		return "", nil, invalid("凭据输入过长或读取失败")
	}
	if user == "" {
		var first []byte
		first, b, _ = bytes.Cut(b, []byte("\n"))
		user = string(bytes.TrimSpace(first))
	}
	b = bytes.TrimSuffix(bytes.TrimSuffix(b, []byte("\n")), []byte("\r"))
	if len(b) == 0 || bytes.ContainsAny(b, "\r\n\x00") {
		return "", nil, invalid("请从标准输入提供一行密码")
	}
	return user, bytes.Clone(b), nil
}
func (a *App) login(c *cobra.Command, _ []string) (Rows, error) {
	var srv remote.Server
	if yes(c, "sync") || c.Name() == "add" {
		cfg, err := remote.Load(c.Context())
		if err != nil {
			return nil, err
		}
		srv = cfg
	}
	user := strings.TrimSpace(flag(c, "user"))
	qr := yes(c, "qr")
	if flag(c, "store") != "file" && flag(c, "store") != "system" {
		return nil, invalid("--store 可选 system 或 file")
	}
	if qr && yes(c, "password-stdin") {
		return nil, invalid("--qr 和 --password-stdin 不能同时使用")
	}
	var pw []byte
	var e error
	if !qr {
		if yes(c, "password-stdin") {
			if file, ok := a.stdin.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
				return nil, invalid("请在终端直接运行 xmucli auth，--password-stdin 仅用于管道或重定向")
			}
			user, pw, e = creds(a.stdin, user)
		} else {
			file, ok := a.stdin.(*os.File)
			if !ok || !term.IsTerminal(int(file.Fd())) {
				return nil, invalid("请在终端运行 xmucli auth，或通过 --password-stdin 提供凭据")
			}
			if user == "" {
				fmt.Fprint(a.stderr, "厦大学号  ")
				line, err := bufio.NewReader(file).ReadString('\n')
				if err != nil {
					return nil, errors.New("没有读到学号")
				}
				user = strings.TrimSpace(line)
			}
			fmt.Fprint(a.stderr, "统一认证密码（不回显）  ")
			pw, e = term.ReadPassword(int(file.Fd()))
			fmt.Fprintln(a.stderr)
		}
		defer clear(pw)
		if e != nil {
			return nil, e
		}
		if user == "" || len(pw) == 0 || len(user) > 80 || len(pw) > 1024 {
			return nil, invalid("请输入有效学号和密码")
		}
	}
	d, e := vault.Open(c.Context(), a.profile)
	if e != nil {
		return nil, e
	}
	profile := d.Name
	if old := d.Profile(); old != nil {
		if user != "" && old.Username != user {
			d.Close()
			return nil, invalid("该档案已绑定其他账号，请指定新的 --profile")
		}
		user = old.Username
	}
	d.Close()
	cl := auth.New(user, func() ([]byte, error) { return bytes.Clone(pw), nil }, nil)
	cl.ReplaceSession = yes(c, "replace-session")
	if qr {
		cl = auth.New(user, nil, nil)
		cl.ReplaceSession = yes(c, "replace-session")
		err := cl.QR(c.Context(), func(img []byte) error {
			payload, e := decodeQR(img)
			if e != nil {
				return e
			}
			fmt.Fprintln(a.stderr, "请使用企业微信扫码，在手机确认登录。")
			return terminalQR(a.stderr, payload)
		})
		if err != nil {
			return nil, err
		}
	}
	lerr := cl.LNTIdentity(c.Context(), true)
	if terminalAuth(lerr) || qr && lerr != nil {
		return nil, lerr
	}
	jerr := cl.JWIdentity(c.Context(), true)
	if lerr != nil && jerr != nil {
		return nil, errors.Join(lerr, jerr)
	}
	if errors.Is(jerr, auth.ErrIdentity) {
		return nil, jerr
	}
	b, e := cl.Snapshot()
	if e != nil {
		return nil, e
	}
	d, e = vault.Open(c.Context(), profile)
	if e != nil {
		return nil, e
	}
	if yes(c, "session-only") {
		pw = nil
	}
	if e = d.Login(cl.Username, pw, b, flag(c, "store")); e != nil {
		d.Close()
		return nil, e
	}
	status := report(d, lerr, jerr)
	d.Close()
	if yes(c, "sync") || c.Name() == "add" {
		if _, err := srv.Sync(c.Context(), profile); err != nil {
			return nil, fmt.Errorf("本机已登录，但 VPS 同步失败，可稍后使用 sign server sync -p 档案名 --yes，%w", err)
		}
		status[0]["synced"] = true
		if !a.out.structured() {
			fmt.Fprintln(a.stderr, "已通过 SSH 同步至已配对的 VPS。")
		}
	}
	return status, nil
}
func pauseRenewal(e error) bool {
	return errors.Is(e, auth.ErrRejected) || errors.Is(e, auth.ErrChallenge) || errors.Is(e, auth.ErrIdentity)
}
func terminalAuth(e error) bool {
	return pauseRenewal(e) || errors.Is(e, auth.ErrConflict) || errors.Is(e, auth.ErrRate)
}
func report(d *vault.DB, l, j error) Rows {
	p := d.Profile()
	r := Row{"profile": d.Name, "account": mask(p.Username), "auto_login": p.Password != "" && !p.Blocked, "store": p.Key.Store, "lnt": l == nil, "jw": j == nil}
	for site, err := range map[string]error{"lnt": l, "jw": j} {
		state := "ready"
		if err != nil {
			state = "unavailable"
			r[site+"_error"] = err.Error()
			if errors.Is(err, auth.ErrExpired) {
				state = "expired"
				if r["auto_login"] == true {
					state = "renewable"
					r[site+"_error"] = "会话已过期，下次在线查询时将自动尝试续登"
				}
			}
		}
		r[site+"_state"] = state
	}
	return Rows{r}
}
func (a *App) status(c *cobra.Command, _ []string) (Rows, error) {
	d, e := vault.Open(c.Context(), a.profile)
	if e != nil {
		return nil, e
	}
	defer d.Close()
	p := d.Profile()
	if p == nil {
		return Rows{{"profile": d.Name, "account": "未登录", "lnt": false, "jw": false, "auto_login": false}}, nil
	}
	if yes(c, "local") {
		r := report(d, nil, nil)
		delete(r[0], "lnt")
		delete(r[0], "jw")
		r[0]["lnt_state"] = "not_checked"
		r[0]["jw_state"] = "not_checked"
		return r, nil
	}
	cl, e := clientFor(d)
	if e != nil {
		return nil, e
	}
	return report(d, cl.LNTIdentity(c.Context(), false), cl.JWIdentity(c.Context(), false)), nil
}
func (a *App) refresh(c *cobra.Command, _ []string) (Rows, error) {
	d, e := vault.Open(c.Context(), a.profile)
	if e != nil {
		return nil, e
	}
	defer d.Close()
	if d.Profile() == nil {
		return nil, vault.ErrLogin
	}
	if d.Profile().Blocked || d.Profile().Password == "" {
		return nil, auth.ErrExpired
	}
	cl := auth.New(d.Profile().Username, d.Password, nil)
	l := cl.LNTIdentity(c.Context(), true)
	if terminalAuth(l) {
		if pauseRenewal(l) {
			d.Profile().Blocked = true
			_ = d.Save()
		}
		return nil, l
	}
	j := cl.JWIdentity(c.Context(), true)
	if j != nil && l != nil {
		return nil, errors.Join(l, j)
	}
	if errors.Is(j, auth.ErrIdentity) {
		return nil, j
	}
	b, e := cl.Snapshot()
	if e != nil {
		return nil, e
	}
	return report(d, l, j), d.WritePrivate("session", b)
}
func (a *App) configCommands() {
	g := a.group("config", "查看本地配置、设置签到位置和共享服务", "system")
	show := func(c *cobra.Command, _ []string) (Rows, error) {
		d, e := vault.Open(c.Context(), a.profile)
		if e != nil {
			return nil, e
		}
		defer d.Close()
		names := []string{}
		for k := range d.Config.Profiles {
			names = append(names, k)
		}
		sort.Strings(names)
		endpoint := ""
		if d.Config.Relay != nil {
			endpoint = d.Config.Relay.URL
		}
		result := Rows{}
		for _, k := range names {
			p := d.Config.Profiles[k]
			result = append(result, Row{"profile": k, "active": k == d.Config.Active, "account": mask(p.Username), "auto_login": p.Password != "" && !p.Blocked, "store": p.Key.Store, "location_set": p.Location != nil, "relay": endpoint})
		}
		if len(result) == 0 {
			result = append(result, Row{"profile": d.Name, "account": "未登录", "relay": endpoint})
		}
		return result, nil
	}
	const fields = "profile active account auto_login store location_set relay"
	a.bind(g, fields, "local", "read", show)
	a.add(g, "show", "显示脱敏配置", fields, "local", "read", show)
	loc := a.add(g, "location [纬度] [经度]", "设置默认签到位置，--clear 清除", "profile location_set", "local", "local", func(c *cobra.Command, args []string) (Rows, error) {
		d, e := vault.Open(c.Context(), a.profile)
		if e != nil {
			return nil, e
		}
		defer d.Close()
		p := d.Profile()
		if p == nil {
			return nil, vault.ErrLogin
		}
		if yes(c, "clear") && len(args) == 0 {
			p.Location = nil
		} else {
			if len(args) != 2 || yes(c, "clear") {
				return nil, invalid("请按纬度、经度顺序输入，或传 --clear")
			}
			lat, x := strconv.ParseFloat(args[0], 64)
			lon, y := strconv.ParseFloat(args[1], 64)
			if x != nil || y != nil || math.IsNaN(lat) || math.IsNaN(lon) || math.Abs(lat) > 90 || math.Abs(lon) > 180 {
				return nil, invalid("无效的经纬度")
			}
			p.Location = &vault.Location{Lat: lat, Lon: lon}
		}
		return Rows{{"profile": d.Name, "location_set": p.Location != nil}}, d.Save()
	})
	loc.Flags().Bool("clear", false, "移除已保存的位置")
	relay := a.add(g, "relay", "为已有签到服务导入独立中继令牌", "url configured", "local", "local", func(c *cobra.Command, _ []string) (Rows, error) {
		endpoint := strings.TrimRight(flag(c, "url"), "/")
		u, e := url.Parse(endpoint)
		if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
			return nil, invalid("请输入中继的 HTTPS 根地址")
		}
		if !yes(c, "token-stdin") {
			return nil, invalid("请使用 --token-stdin 从管道提供中继令牌")
		}
		if file, ok := a.stdin.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
			return nil, invalid("--token-stdin 仅用于管道或重定向")
		}
		b, e := io.ReadAll(io.LimitReader(a.stdin, 512))
		if e != nil {
			return nil, e
		}
		defer clear(b)
		d, e := vault.Open(c.Context(), a.profile)
		if e != nil {
			return nil, e
		}
		defer d.Close()
		return Rows{{"url": endpoint, "configured": true}}, d.SetRelay(endpoint, bytes.TrimSpace(b), flag(c, "store"))
	})
	relay.Flags().String("url", "", "中继 HTTPS 根地址")
	relay.Flags().Bool("token-stdin", false, "从标准输入读取创建权限令牌")
	storeFlag(relay)
}
