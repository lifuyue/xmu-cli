package auth

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

var (
	ErrExpired   = errors.New("会话已过期，请运行 xmucli auth login")
	ErrChallenge = errors.New("厦大统一认证要求人工验证，请先在 ids.xmu.edu.cn 完成验证后重试")
	ErrRejected  = errors.New("统一认证未通过，已停止自动重试。请检查凭据或在统一认证页面完成验证")
	ErrIdentity  = errors.New("学校返回的身份与当前档案不一致，操作已停止")
	ErrDenied    = errors.New("当前账号没有该应用或资源的访问权限")
	ErrShape     = errors.New("学校接口返回格式与预期不符")
	ErrNetwork   = errors.New("无法连接学校服务，请检查网络或校园访问条件")
	ErrRate      = errors.New("学校服务限制了访问频率，请稍后再试")
)

const (
	LNTBase = "https://lnt.xmu.edu.cn"
	JWBase  = "https://jw.xmu.edu.cn"
	idsBase = "https://ids.xmu.edu.cn"
)

func allowed(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	switch u.Host {
	case "ids.xmu.edu.cn", "lnt.xmu.edu.cn", "c-identity.xmu.edu.cn", "jw.xmu.edu.cn":
		return true
	}
	return false
}
func form(doc []byte) (url.Values, string, error) {
	values := url.Values{}
	var salt string
	z := html.NewTokenizer(bytes.NewReader(doc))
	in := false
	for {
		switch z.Next() {
		case html.ErrorToken:
			return nil, "", ErrShape
		case html.StartTagToken, html.SelfClosingTagToken:
			t := z.Token()
			if t.Data != "form" && t.Data != "input" {
				continue
			}
			attr := map[string]string{}
			for _, a := range t.Attr {
				attr[a.Key] = a.Val
			}
			if t.Data == "form" {
				in = attr["id"] == "pwdFromId"
				continue
			}
			if !in {
				continue
			}
			if attr["id"] == "pwdEncryptSalt" {
				salt = strings.TrimSpace(attr["value"])
			}
			switch attr["name"] {
			case "_eventId", "cllt", "dllt", "lt", "execution":
				values.Set(attr["name"], attr["value"])
			}
		case html.EndTagToken:
			if z.Token().Data == "form" && in {
				if len(salt) != 16 || values.Get("execution") == "" {
					return nil, "", ErrShape
				}
				values.Set("_eventId", "submit")
				values.Set("cllt", "userNameLogin")
				values.Set("dllt", "generalLogin")
				values.Set("captcha", "")
				return values, salt, nil
			}
		}
	}
}

// IDS's browser protocol uses a 64-character random prefix and AES-CBC.
// This is only for transport inside HTTPS. Local storage uses AES-GCM.
func encodeIDS(secret []byte, salt string) (string, error) {
	block, e := aes.NewCipher([]byte(salt))
	if e != nil {
		return "", ErrShape
	}
	data := make([]byte, 64+len(secret), 64+len(secret)+aes.BlockSize)
	if _, err := rand.Read(data[:64]); err != nil {
		return "", err
	}
	const alphabet = "ABCDEFGHJKMNPQRSTWXYZabcdefhijkmnprstwxyz2345678"
	for i := range data[:64] {
		data[i] = alphabet[int(data[i])%len(alphabet)]
	}
	copy(data[64:], secret)
	pad := aes.BlockSize - len(data)%aes.BlockSize
	data = append(data, bytes.Repeat([]byte{byte(pad)}, pad)...)
	defer clear(data)
	iv := make([]byte, aes.BlockSize)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	// Match encrypt.js: use only the browser's printable alphabet, including
	// in the IV. A full-byte IV can corrupt the UTF-8 prefix on the IDS side.
	for i := range iv {
		iv[i] = alphabet[int(iv[i])%len(alphabet)]
	}
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(data, data)
	return base64.StdEncoding.EncodeToString(data), nil
}

func (c *Client) submit(ctx context.Context, u *url.URL, page []byte) (*url.URL, error) {
	if c.secret == nil {
		return nil, ErrExpired
	}
	if c.authErr != nil {
		return nil, c.authErr
	}
	if u.Host != "ids.xmu.edu.cn" || u.Path != "/authserver/login" {
		return nil, ErrShape
	}
	service, e := url.Parse(u.Query().Get("service"))
	if e != nil || !allowed(service) || (service.Host != "jw.xmu.edu.cn" && service.Host != "c-identity.xmu.edu.cn") {
		return nil, ErrShape
	}
	v, salt, e := form(page)
	if e != nil {
		return nil, e
	}
	check := idsBase + "/authserver/checkNeedCaptcha.htl?username=" + url.QueryEscape(c.Username)
	r, e := c.hop(ctx, "GET", check, nil, "", u.String(), true)
	if e != nil {
		return nil, e
	}
	var checkResult struct {
		Need *bool `json:"isNeed"`
	}
	if r.status != 200 || json.Unmarshal(r.data, &checkResult) != nil || checkResult.Need == nil {
		return nil, fmt.Errorf("检查认证要求失败 (HTTP %d) %w", r.status, ErrShape)
	}
	if *checkResult.Need {
		c.authErr = ErrChallenge
		return nil, ErrChallenge
	}
	pw, e := c.secret()
	if e != nil {
		return nil, e
	}
	defer clear(pw)
	encrypted, e := encodeIDS(pw, salt)
	if e != nil {
		return nil, e
	}
	v.Set("rmShown", "1")
	v.Set("username", c.Username)
	v.Set("password", encrypted)
	post, e := c.hop(ctx, "POST", u.String(), []byte(v.Encode()), formType, u.String(), false)
	if e != nil {
		c.authErr = e
		return nil, e
	}
	return c.loginResult(ctx, u, post)
}

// open follows only fixed university origins. It does not replay login forms
// on redirects and never interprets an anonymous portal as a verified user.
func (c *Client) open(ctx context.Context, raw string, login bool) (response, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return response{}, ErrShape
	}
	submitted := false
	for range 20 {
		if !allowed(u) {
			return response{}, errors.New("中止了不受信任的认证跳转")
		}
		if u.Host == "jw.xmu.edu.cn" && u.Path == "/resources/html/403.html" {
			return response{}, ErrDenied
		}
		res, e := c.hop(ctx, http.MethodGet, u.String(), nil, "", "", false)
		if e != nil {
			return response{}, e
		}
		if res.redirect() {
			u, err = u.Parse(res.location)
			if err != nil {
				return response{}, ErrShape
			}
			if u.Scheme == "http" && u.Host == "jw.xmu.edu.cn" {
				u.Scheme = "https"
			}
			continue
		}
		if u.Host == "ids.xmu.edu.cn" {
			if !login {
				return response{}, ErrExpired
			}
			if submitted || u.Path != "/authserver/login" {
				return response{}, ErrChallenge
			}
			u, e = c.submit(ctx, u, res.data)
			if e != nil {
				return response{}, e
			}
			submitted = true
			continue
		}
		if res.status == 403 {
			return response{}, ErrDenied
		}
		if res.status == 401 {
			return response{}, ErrExpired
		}
		if res.status != 200 {
			return res, fmt.Errorf("连接 %s 失败 (HTTP %d)", u.Host, res.status)
		}
		return res, nil
	}
	return response{}, errors.New("学校登录重定向过多")
}

// Static captcha placeholders exist even when no captcha is required.
var challenge = regexp.MustCompile(`(?i)var\s+needCaptcha\s*=\s*["']?(true|1)\b`)

func rejection(doc []byte) error {
	root, err := html.Parse(bytes.NewReader(doc))
	if err != nil {
		return ErrRejected
	}
	var hint strings.Builder
	var walk func(*html.Node, bool)
	walk = func(n *html.Node, active bool) {
		for _, attr := range n.Attr {
			if attr.Key == "id" && (attr.Val == "showErrorTip" || attr.Val == "msg" || attr.Val == "errorMsg") {
				active = true
			}
		}
		if n.Data == "title" && n.Type == html.ElementNode {
			active = true
		}
		if active && n.Type == html.TextNode {
			hint.WriteString(n.Data)
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child, active)
		}
	}
	walk(root, false)
	msg := hint.String()
	if strings.Contains(msg, "冻结") || strings.Contains(msg, "锁定") {
		return errors.New("统一认证暂时锁定，请通过学校认证页面处理")
	}
	if strings.Contains(msg, "修改密码") || strings.Contains(msg, "密码已过期") {
		return errors.New("统一认证要求先修改密码，请通过学校认证页面处理")
	}
	if strings.Contains(msg, "验证码") || strings.Contains(msg, "二次认证") || strings.Contains(msg, "验证身份") || challenge.Match(doc) {
		return ErrChallenge
	}
	return ErrRejected
}
