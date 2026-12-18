package auth

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func resp(status int, s string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(s))}
}
func redirect(to string) *http.Response { r := resp(302, ""); r.Header.Set("Location", to); return r }
func ok(s string) *http.Response        { return resp(200, s) }

const profileResponse = `{"user_no":"student","name":"test","id":101}`
const idsForm = `<form id="pwdFromId"><input id="pwdEncryptSalt" value="0123456789abcdef"><input name="execution" value="server-token"></form>`

func TestLoginAndReuse(t *testing.T) {
	var calls, posts int
	pw := func() ([]byte, error) { calls++; return []byte("sample-password"), nil }
	c := New("student", pw, nil)
	tr := transport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host + req.URL.Path {
		case "lnt.xmu.edu.cn/api/profile":
			if v, e := req.Cookie("session"); e == nil && v.Value == "signed" {
				return ok(profileResponse), nil
			}
			return redirect("https://c-identity.xmu.edu.cn/entry"), nil
		case "c-identity.xmu.edu.cn/entry":
			return redirect(idsBase + "/authserver/login?service=" + url.QueryEscape("https://c-identity.xmu.edu.cn/return")), nil
		case "ids.xmu.edu.cn/authserver/login":
			if req.Method == "GET" {
				return ok(idsForm), nil
			}
			posts++
			if req.URL.Query().Get("service") != "https://c-identity.xmu.edu.cn/return" {
				t.Fatal("lost service")
			}
			if e := req.ParseForm(); e != nil {
				t.Fatal(e)
			}
			if req.Form.Get("execution") != "server-token" || req.Form.Get("username") != "student" || req.Form.Get("cllt") != "userNameLogin" {
				t.Fatal("bad IDS form")
			}
			if v := req.Form.Get("password"); len(v) < 80 || strings.Contains(v, "sample-password") {
				t.Fatal("sent clear password")
			}
			return redirect("https://c-identity.xmu.edu.cn/return?ticket=unused"), nil
		case "ids.xmu.edu.cn/authserver/checkNeedCaptcha.htl":
			return ok(`{"isNeed":false}`), nil
		case "c-identity.xmu.edu.cn/return":
			return redirect(LNTBase + "/done"), nil
		case "lnt.xmu.edu.cn/done":
			r := redirect("/api/profile")
			r.Header.Add("Set-Cookie", "session=signed; Secure; HttpOnly; Path=/")
			return r, nil
		case "lnt.xmu.edu.cn/api/todos":
			return ok(`{"todo_list":[]}`), nil
		}
		t.Fatal("unexpected login route", req.URL.Host, req.URL.Path)
		return nil, nil
	})
	c.http.Transport = tr
	if _, e := c.LNT(t.Context(), "GET", "/api/todos", nil, false); e != nil {
		t.Fatal(e)
	}
	if posts != 1 || calls != 1 || c.Renewals() != 1 {
		t.Fatal("unexpected authentication count")
	}
	b, e := c.Snapshot()
	if e != nil {
		t.Fatal(e)
	}
	if bytes.Contains(b, []byte("ticket=")) || bytes.Contains(b, []byte("sample-password")) {
		t.Fatal("unexpected secret in jar")
	}
	fresh := New("student", pw, b)
	fresh.http.Transport = tr
	if e = fresh.LNTIdentity(t.Context(), true); e != nil {
		t.Fatal(e)
	}
	if posts != 1 || calls != 1 {
		t.Fatal("reused session touched credential")
	}
}
func TestLoginBlockers(t *testing.T) {
	for _, test := range []struct {
		name, precheck, post string
		want                 error
		reads                int
	}{
		{"captcha", `{"isNeed":true}`, "", ErrChallenge, 0},
		{"malformed", `{}`, "", ErrShape, 0},
		{"wrong", `{"isNeed":false}`, `<span id="showErrorTip">密码错误</span>`, ErrRejected, 1},
		{"other-device", `{"isNeed":false}`, `<div class="kick-out-content"></div>`, ErrConflict, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			used := 0
			c := New("student", func() ([]byte, error) { used++; return []byte("pw"), nil }, nil)
			c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
				if r.Method == "GET" {
					return ok(test.precheck), nil
				}
				return ok(test.post), nil
			})
			u, _ := url.Parse(idsBase + "/authserver/login?service=https%3A%2F%2Fjw.xmu.edu.cn%2Flogin")
			if _, e := c.submit(t.Context(), u, []byte(idsForm)); !errors.Is(e, test.want) {
				t.Fatal(e)
			}
			if test.want == ErrRejected || test.want == ErrChallenge {
				_, _ = c.submit(t.Context(), u, []byte(idsForm))
			}
			if used != test.reads {
				t.Fatal("unexpected password use", used)
			}
		})
	}
}
func TestNoCredentialToUnknownSite(t *testing.T) {
	c := New("student", func() ([]byte, error) { t.Fatal("password accessed"); return nil, nil }, nil)
	for _, base := range []string{"https://evil.invalid/authserver/login?service=" + url.QueryEscape(JWBase), "https://ids.xmu.edu.cn/authserver/login?service=https://evil.invalid/"} {
		u, _ := url.Parse(base)
		if _, e := c.submit(t.Context(), u, []byte(idsForm)); e == nil {
			t.Fatal("accepted untrusted form")
		}
	}
	n := 0
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		n++
		return redirect("https://evil.invalid/?ticket=private"), nil
	})
	e := c.LNTIdentity(t.Context(), true)
	if e == nil || n != 1 || strings.Contains(e.Error(), "private") {
		t.Fatal("external redirect followed or leaked")
	}
}
func TestReadRenewsOnceButWriteIsNeverReplayed(t *testing.T) {
	for _, operation := range []string{"read", "write", "always-expires", "denied", "network-error"} {
		t.Run(operation, func(t *testing.T) {
			calls, profiles := 0, 0
			c := New("student", nil, nil)
			c.UserID = 101
			c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api/profile" {
					profiles++
					return ok(profileResponse), nil
				}
				calls++
				if operation == "denied" {
					return resp(403, "private-response"), nil
				}
				if operation == "network-error" {
					return nil, fmt.Errorf("sensitive raw URL")
				}
				if calls == 1 || operation == "always-expires" {
					return resp(401, ""), nil
				}
				return ok("{}"), nil
			})
			write := operation == "write" || operation == "network-error"
			_, e := c.LNT(t.Context(), "POST", "/api/test", map[string]any{}, write)
			if e != nil && (strings.Contains(e.Error(), "sensitive") || strings.Contains(e.Error(), "private")) {
				t.Fatal("unsafe error")
			}
			switch operation {
			case "read":
				if e != nil || profiles != 1 || calls != 2 {
					t.Fatal(e, profiles, calls)
				}
			case "always-expires":
				if !errors.Is(e, ErrExpired) || profiles != 1 || calls != 2 {
					t.Fatal(e, profiles, calls)
				}
			default:
				if e == nil || profiles != 0 || calls != 1 {
					t.Fatal(e, profiles, calls)
				}
			}
		})
	}
}
func TestJWBootstrapRoleAndIdentity(t *testing.T) {
	for _, user := range []string{"student", "wrong-user"} {
		c := New("student", nil, nil)
		role := false
		app := App{ID: "42", Base: "/jwapp/sys/cjcx/", Role: true}
		c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "jw.xmu.edu.cn" {
				t.Fatal("unexpected host")
			}
			switch r.URL.Path {
			case "/appShow":
				base := Timetable.Base
				if r.URL.Query().Get("appId") == app.ID {
					base = app.Base
				}
				return redirect(JWBase + base + "*default/index.do"), nil
			case Timetable.Base + "*default/index.do", app.Base + "*default/index.do":
				return ok("<html></html>"), nil
			case Timetable.Base + "wdkcb/initXsxx.do":
				return ok(`{"success":true,"data":[{"XH":"` + user + `"}]}`), nil
			case "/jwapp/sys/jwpubapp/pub/setJwCommonAppRole.do":
				role = true
				return ok(`{"success":true}`), nil
			case app.Base + "query.do":
				if !role {
					t.Fatal("query before role")
				}
				return ok(`{"code":"0"}`), nil
			}
			t.Fatal("unexpected route")
			return nil, nil
		})
		_, e := c.JW(t.Context(), app, "query.do", url.Values{})
		if user == "student" && e != nil {
			t.Fatal(e)
		}
		if user != "student" && (!errors.Is(e, ErrIdentity) || role) {
			t.Fatal("wrong identity not blocked")
		}
	}
}
func TestCookieOriginPathAndExpiry(t *testing.T) {
	u, _ := url.Parse(JWBase + "/jwapp/one/index.do?ticket=unrecorded")
	j := newJar(nil)
	j.SetCookies(u, []*http.Cookie{
		{Name: "user", Value: "one", Secure: true, Path: "/jwapp/"},
		{Name: "sess", Value: "two", Path: "/"},
		{Name: "old", Value: "expired", Expires: time.Now().Add(-time.Hour)},
	})
	b, _ := j.snapshot()
	if bytes.Contains(b, []byte("unrecorded")) || bytes.Contains(b, []byte("expired")) {
		t.Fatal("leaked session metadata")
	}
	restored := newJar(b)
	for addr, n := range map[string]int{JWBase + "/jwapp/test": 2, JWBase + "/gsapp/": 1, LNTBase + "/": 0, "http://jw.xmu.edu.cn/jwapp/": 1} {
		v, _ := url.Parse(addr)
		if len(restored.Cookies(v)) != n {
			t.Fatal("cookie scope", addr)
		}
	}
	restored.SetCookies(u, []*http.Cookie{{Name: "user", Path: "/jwapp/", MaxAge: -1}})
	if b, _ := restored.snapshot(); bytes.Contains(b, []byte(`"Name":"user"`)) {
		t.Fatal("stale cookie resurrected")
	}
}

func TestReaderCannotWriteOrAuthenticate(t *testing.T) {
	c := New("student", func() ([]byte, error) { t.Fatal("password read"); return nil, nil }, nil)
	c.UserID = 7
	n := 0
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		n++
		if r.URL.Path != "/api/todos" || r.Method != "GET" {
			t.Fatal("unexpected HTTP action")
		}
		return resp(401, ""), nil
	})
	read := c.Reader()
	if read.secret != nil {
		t.Fatal("secret inherited")
	}
	for _, method := range []string{"PUT", "POST", "DELETE"} {
		if _, e := read.LNT(t.Context(), method, "/api/todos", nil, false); !errors.Is(e, ErrDenied) {
			t.Fatal("read-only method guard")
		}
	}
	if _, e := read.JWDirectory(t.Context()); !errors.Is(e, ErrDenied) {
		t.Fatal("reached JW", e)
	}
	if _, e := read.LNT(t.Context(), "GET", "/api/todos", nil, false); !errors.Is(e, ErrExpired) || n != 1 {
		t.Fatal("child retried expired session", n, e)
	}
}

func TestEmptyWriteAcknowledgements(t *testing.T) {
	for _, status := range []int{200, 201, 204, 401, 403, 500} {
		c := New("student", nil, nil)
		c.UserID = 7
		count := 0
		c.http.Transport = transport(func(r *http.Request) (*http.Response, error) { count++; return resp(status, ""), nil })
		b, e := c.LNT(t.Context(), "PUT", "/api/notify", nil, true)
		if count != 1 || (status < 300) != (e == nil && string(b) == "{}") {
			t.Fatal("write acknowledgement", status, e)
		}
	}
	if _, e := (response{status: 200}).json(); !errors.Is(e, ErrShape) {
		t.Fatal("empty read treated as data")
	}
}
