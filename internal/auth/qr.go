package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html"
)

var ErrConflict = errors.New("统一认证要求结束其他设备的会话，已停止。确定要结束时请运行 xmucli auth login --replace-session")

func execution(page []byte, id string) string {
	z := html.NewTokenizer(bytes.NewReader(page))
	match := false
	for {
		switch z.Next() {
		case html.ErrorToken:
			return ""
		case html.StartTagToken, html.SelfClosingTagToken:
			t := z.Token()
			a := map[string]string{}
			for _, p := range t.Attr {
				a[p.Key] = p.Val
			}
			if t.Data == "form" {
				match = a["id"] == id
			}
			if match && t.Data == "input" && a["name"] == "execution" {
				return a["value"]
			}
		case html.EndTagToken:
			if z.Token().Data == "form" {
				match = false
			}
		}
	}
}
func (c *Client) loginResult(ctx context.Context, u *url.URL, post response) (*url.URL, error) {
	if post.status == 200 && bytes.Contains(post.data, []byte("kick-out-content")) {
		if !c.ReplaceSession {
			return nil, ErrConflict
		}
		token := execution(post.data, "continue")
		if token == "" {
			return nil, ErrShape
		}
		var err error
		data := url.Values{"execution": {token}, "_eventId": {"continue"}}
		post, err = c.hop(ctx, "POST", u.String(), []byte(data.Encode()), formType, u.String(), false)
		if err != nil {
			return nil, err
		}
	}
	if !post.redirect() {
		err := rejection(post.data)
		c.authErr = err
		return nil, err
	}
	c.renewals++
	return u.Parse(post.location)
}

var qrToken = regexp.MustCompile("^[a-zA-Z0-9_-]{8,192}$")

// QR obtains only a session. Device confirmation is handled by the university.
func (c *Client) QR(ctx context.Context, show func([]byte) error) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	entry := idsBase + "/authserver/login?service=" + url.QueryEscape(JWBase+"/login?service="+JWBase+"/new/index.html")
	page, e := c.hop(ctx, "GET", entry, nil, "", "", false)
	if e != nil {
		return e
	}
	ex := execution(page.data, "qrLoginForm")
	if ex == "" {
		return ErrShape
	}
	base := idsBase + "/authserver/qrCode/"
	fetch := func(path string) ([]byte, error) {
		r, e := c.hop(ctx, "GET", base+path, nil, "", entry, false)
		if e != nil {
			return nil, e
		}
		if r.status != 200 {
			return nil, ErrShape
		}
		return r.data, nil
	}
	token, e := fetch(fmt.Sprintf("getToken?ts=%d", time.Now().UnixMilli()))
	if e != nil {
		return e
	}
	id := strings.TrimSpace(string(token))
	if !qrToken.MatchString(id) {
		return ErrShape
	}
	img, e := fetch("getCode?uuid=" + id)
	if e != nil {
		return e
	}
	if err := show(img); err != nil {
		return err
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		status, e := fetch(fmt.Sprintf("getStatus.htl?ts=%d&uuid=%s", time.Now().UnixMilli(), id))
		if e != nil {
			return e
		}
		switch strings.TrimSpace(string(status)) {
		case "0", "2":
			continue
		case "3":
			return errors.New("登录二维码已失效，请重新运行 xmucli auth login --qr")
		case "1":
			v := url.Values{"uuid": {id}, "lt": {""}, "cllt": {"qrLogin"}, "dllt": {"generalLogin"}, "execution": {ex}, "_eventId": {"submit"}, "rmShown": {"1"}}
			post, e := c.hop(ctx, "POST", entry+"&display=qrLogin", []byte(v.Encode()), formType, entry, false)
			if e != nil {
				return e
			}
			next, e := c.loginResult(ctx, page.url, post)
			if e != nil {
				return e
			}
			_, e = c.open(ctx, next.String(), false)
			return e
		default:
			return ErrShape
		}
	}
}
