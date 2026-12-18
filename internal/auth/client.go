package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Secret func() ([]byte, error)
type Client struct {
	ReplaceSession bool
	reader         bool
	Username       string
	UserID         int64
	Name           string
	secret         Secret
	http           *http.Client
	jar            *jar
	authErr        error
	renewals       int
	jwOK           bool
	jwApp          App
	// Trace gets only site, method, route and status, never query, body or headers.
	Trace func(host, method, path string, code int)
}
type App struct {
	ID, Base string
	Role     bool
}

var Timetable = App{"4979568947762216", "/gsapp/sys/wdkbapp/", false}

const formType = "application/x-www-form-urlencoded"
const jsonType = "application/json"
const userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/132.0.0.0 Safari/537.36 xmucli/0.2"

func New(username string, secret Secret, snapshot []byte) *Client {
	j := newJar(snapshot)
	return &Client{Username: username, secret: secret, jar: j, http: &http.Client{Timeout: 22 * time.Second, Jar: j, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Reader is an authenticated LNT GET-only view with no access to the secret.
func (c *Client) Reader() *Client {
	return &Client{Username: c.Username, UserID: c.UserID, http: c.http, jar: c.jar, reader: true}
}
func (c *Client) Snapshot() ([]byte, error) { return c.jar.snapshot() }
func (c *Client) Renewals() int             { return c.renewals }

type response struct {
	url      *url.URL
	status   int
	location string
	data     []byte
}

func (r response) redirect() bool { return r.status >= 300 && r.status < 400 && r.location != "" }
func Identify(r *http.Request)    { r.Header.Set("User-Agent", userAgent) }

func (c *Client) hop(ctx context.Context, method, raw string, body []byte, ct, referer string, ajax bool) (response, error) {
	req, e := http.NewRequestWithContext(ctx, method, raw, bytes.NewReader(body))
	if e != nil || !allowed(req.URL) {
		return response{}, errors.New("请求地址不受信任")
	}
	if c.reader && (method != "GET" || req.URL.Host != "lnt.xmu.edu.cn" || (!strings.HasPrefix(req.URL.Path, "/api/") && !strings.HasPrefix(req.URL.Path, "/ntf/users/"))) {
		return response{}, ErrDenied
	}
	req.Header.Set("User-Agent", userAgent)
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if method != "GET" {
		req.Header.Set("Origin", "https://"+req.URL.Host)
	}
	if ajax {
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.Header.Set("Accept", "application/json, text/javascript, */*; q=0.01")
	}
	r, e := c.http.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return response{}, ctx.Err()
		}
		return response{}, fmt.Errorf("%s %w", req.URL.Host, ErrNetwork)
	}
	defer r.Body.Close()
	if c.Trace != nil {
		c.Trace(req.URL.Host, method, req.URL.Path, r.StatusCode)
	}
	if r.StatusCode == 429 {
		return response{}, ErrRate
	}
	const max = 24 << 20
	b, e := io.ReadAll(io.LimitReader(r.Body, max+1))
	if e != nil {
		return response{}, ErrNetwork
	}
	if len(b) > max {
		return response{}, errors.New("学校接口响应过大")
	}
	return response{req.URL, r.StatusCode, r.Header.Get("Location"), b}, nil
}
func (r response) json() ([]byte, error) {
	if r.redirect() || r.status == 401 {
		return nil, ErrExpired
	}
	if r.status == 403 {
		return nil, ErrDenied
	}
	if r.status < 200 || r.status >= 300 {
		return nil, fmt.Errorf("学校接口错误 (HTTP %d)", r.status)
	}
	if !json.Valid(r.data) {
		if bytes.Contains(r.data, []byte("authserver/login")) || bytes.Contains(r.data, []byte("pwdEncryptSalt")) || bytes.Contains(r.data, []byte("未登录")) {
			return nil, ErrExpired
		}
		return nil, ErrShape
	}
	return r.data, nil
}
func (c *Client) LNTIdentity(ctx context.Context, login bool) error {
	var r response
	var e error
	if login {
		r, e = c.open(ctx, LNTBase+"/api/profile", true)
	} else {
		r, e = c.hop(ctx, "GET", LNTBase+"/api/profile", nil, "", "", false)
	}
	if e != nil {
		return e
	}
	if r.url.Host != "lnt.xmu.edu.cn" {
		return ErrShape
	}
	b, e := r.json()
	if e != nil {
		return e
	}
	var profile struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"`
		Number string `json:"user_no"`
	}
	if json.Unmarshal(b, &profile) != nil || profile.ID <= 0 || profile.Number == "" {
		return ErrShape
	}
	if c.Username == "" {
		c.Username = profile.Number
	}
	if profile.Number != c.Username {
		return ErrIdentity
	}
	c.UserID = profile.ID
	c.Name = profile.Name
	return nil
}
func (c *Client) LNT(ctx context.Context, method, path string, payload any, write bool) ([]byte, error) {
	var body []byte
	var err error
	if payload != nil {
		body, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
	}
	return c.LNTRaw(ctx, method, path, body, jsonType, write)
}
func (c *Client) LNTRaw(ctx context.Context, method, path string, body []byte, ctype string, write bool) ([]byte, error) {
	if c.reader && (method != "GET" || write || c.UserID == 0) {
		return nil, ErrDenied
	}
	if c.UserID == 0 {
		if err := c.LNTIdentity(ctx, true); err != nil {
			return nil, err
		}
	}
	if !strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/ntf/users/") {
		return nil, ErrShape
	}
	for i := 0; i < 2; i++ {
		r, e := c.hop(ctx, method, LNTBase+path, body, ctype, LNTBase+"/", true)
		if e != nil {
			return nil, e
		}
		if write {
			if r.status >= 200 && r.status < 300 && len(bytes.TrimSpace(r.data)) == 0 {
				return []byte("{}"), nil
			}
			if r.status >= 500 {
				return nil, ErrNetwork
			}
			var status struct {
				Message string `json:"message"`
				Success *bool  `json:"success"`
			}
			if json.Unmarshal(r.data, &status) == nil {
				switch strings.ToLower(status.Message) {
				case "wrong_number_code", "number_code_error", "invalid_number_code":
					return nil, errors.New("签到码不正确")
				case "qr_code_expired", "invalid_qr_code", "qr_code_invalid":
					return nil, errors.New("二维码已过期或无效，请重新扫描")
				case "rollcall_closed", "rollcall_ended", "not_in_progress":
					return nil, errors.New("签到已结束")
				case "already_answered", "already_signed":
					return nil, errors.New("该场已签到")
				}
				if status.Success != nil && !*status.Success {
					return nil, errors.New("学校未接受本次提交")
				}
			}
		}
		b, e := r.json()
		// Writes never replay, even on timeout or login redirect.
		if !errors.Is(e, ErrExpired) || write || c.reader || i != 0 {
			return b, e
		}
		c.UserID = 0
		if e = c.LNTIdentity(ctx, true); e != nil {
			return nil, e
		}
	}
	return nil, ErrExpired
}
func (c *Client) jwCall(ctx context.Context, base, path string, data url.Values) ([]byte, error) {
	method := "GET"
	ct := ""
	var body []byte
	if data != nil {
		method = "POST"
		ct = formType
		body = []byte(data.Encode())
	}
	r, e := c.hop(ctx, method, JWBase+path, body, ct, JWBase+base+"*default/index.do", true)
	if e != nil {
		return nil, e
	}
	b, e := r.json()
	if e != nil {
		return nil, e
	}
	var meta struct {
		Code    any    `json:"code"`
		Message string `json:"msg"`
	}
	_ = json.Unmarshal(b, &meta)
	if fmt.Sprint(meta.Code) == "401" || strings.Contains(meta.Message, "未登录") || strings.Contains(meta.Message, "登录超时") {
		return nil, ErrExpired
	}
	return b, nil
}
func (c *Client) openApp(ctx context.Context, a App, login bool) error {
	res, err := c.open(ctx, JWBase+"/appShow?appId="+a.ID, login)
	if res.status == 404 || errors.Is(err, ErrExpired) {
		if !login {
			return ErrExpired
		}
		_, err = c.open(ctx, idsBase+"/authserver/login?type=userNameLogin&service="+url.QueryEscape(JWBase+"/login?service="+JWBase+"/new/index.html"), true)
		if err == nil {
			res, err = c.open(ctx, JWBase+"/appShow?appId="+a.ID, true)
		}
	}
	if err != nil {
		return err
	}
	if res.url.Host != "jw.xmu.edu.cn" || !strings.HasPrefix(res.url.Path, a.Base) {
		return fmt.Errorf("教务应用 %s 入口变更 %w", a.ID, ErrShape)
	}
	if a.Role {
		b, e := c.jwCall(ctx, a.Base, "/jwapp/sys/jwpubapp/pub/setJwCommonAppRole.do", url.Values{})
		if e != nil {
			return e
		}
		var m struct {
			Success any `json:"success"`
		}
		if json.Unmarshal(b, &m) != nil || (m.Success != true && fmt.Sprint(m.Success) != "1") {
			return errors.New("教务应用未能初始化学生身份")
		}
	}
	c.jwApp = a
	return nil
}
func (c *Client) JWIdentity(ctx context.Context, login bool) error {
	if err := c.openApp(ctx, Timetable, login); err != nil {
		return err
	}
	b, e := c.jwCall(ctx, Timetable.Base, Timetable.Base+"wdkcb/initXsxx.do", nil)
	if e != nil {
		return e
	}
	var result struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	if json.Unmarshal(b, &result) != nil || !result.Success {
		return ErrShape
	}
	var person struct {
		XH string `json:"XH"`
	}
	if len(result.Data) > 0 && result.Data[0] == '[' {
		var list []json.RawMessage
		if json.Unmarshal(result.Data, &list) != nil || len(list) != 1 {
			return ErrShape
		}
		result.Data = list[0]
	}
	if json.Unmarshal(result.Data, &person) != nil || person.XH == "" {
		return ErrShape
	}
	if person.XH != c.Username {
		return ErrIdentity
	}
	c.jwOK = true
	return nil
}
func (c *Client) JW(ctx context.Context, a App, path string, params url.Values) ([]byte, error) {
	if _, err := strconv.ParseUint(a.ID, 10, 64); err != nil {
		return nil, ErrShape
	}
	for i := 0; i < 2; i++ {
		if !c.jwOK {
			if e := c.JWIdentity(ctx, true); e != nil {
				return nil, e
			}
		}
		if c.jwApp != a {
			if e := c.openApp(ctx, a, true); e != nil {
				return nil, e
			}
		}
		b, e := c.jwCall(ctx, a.Base, a.Base+path, params)
		if !errors.Is(e, ErrExpired) || i != 0 {
			return b, e
		}
		c.jwOK = false
	}
	return nil, ErrExpired
}

// JWDirectory is the same read-only application catalogue as the portal's search.
func (c *Client) JWDirectory(ctx context.Context) ([]byte, error) {
	if !c.jwOK {
		if err := c.JWIdentity(ctx, true); err != nil {
			return nil, err
		}
	}
	r, e := c.hop(ctx, "GET", JWBase+"/jsonp/serviceCenterData.json?containLabels=true&searchKey=", nil, "", JWBase+"/new/index.html", true)
	if e != nil {
		return nil, e
	}
	return r.json()
}
