package signweb

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lifuyue/xmu-cli/internal/checkin"
	"github.com/lifuyue/xmu-cli/internal/relay"
)

const testOrigin = "https://sign.example.org"

func testServer(t *testing.T) *Server {
	t.Helper()
	fixtures(t, testOrigin)
	b, e := relay.NewBroker(token())
	if e != nil {
		t.Fatal(e)
	}
	s, e := New(testOrigin, b)
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func request(s *Server, path, body, device, origin string) *httptest.ResponseRecorder {
	method := "POST"
	if body == "" {
		method = "GET"
	}
	r := httptest.NewRequest(method, testOrigin+path, strings.NewReader(body))
	r.Header.Set("X-Xmucli", "device")
	r.Header.Set("Content-Type", "application/json")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if device != "" {
		r.AddCookie(&http.Cookie{Name: cookieName, Value: device})
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	return rec
}
func inviteCode(t *testing.T) (string, string) {
	t.Helper()
	v, e := Invite(t.Context(), "测试手机")
	if e != nil {
		t.Fatal(e)
	}
	return strings.TrimPrefix(v[0]["url"].(string), testOrigin+"/#pair."), v[0]["device_id"].(string)
}
func TestPairingOneUseAndRevocation(t *testing.T) {
	s := testServer(t)
	for _, path := range []string{"/api/home", "/api/refresh", "/api/open", "/api/room/abc/view", "/api/share"} {
		body := "{}"
		if path == "/api/home" {
			body = ""
		}
		if r := request(s, path, body, "", testOrigin); r.Code != 401 {
			t.Fatalf("%s unauth %d", path, r.Code)
		}
	}
	raw, id := inviteCode(t)
	body := "{\"code\":\"" + raw + "\"}"
	for _, origin := range []string{"", "https://other.example.org"} {
		if r := request(s, "/api/pair", body, "", origin); r.Code != 403 {
			t.Fatal("origin missing")
		}
	}
	if r := request(s, "/api/pair", body+"{}", "", testOrigin); r.Code != 400 {
		t.Fatal("trailing json")
	}
	var winning chan string = make(chan string, 6)
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			rec := request(s, "/api/pair", body, "", testOrigin)
			if rec.Code == 410 {
				return
			}
			if rec.Code != 200 {
				t.Errorf("pair response %d", rec.Code)
				return
			}
			cookies := rec.Result().Cookies()
			if len(cookies) != 1 {
				t.Error("no cookie")
				return
			}
			c := cookies[0]
			if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" || c.Name != cookieName || !validCode(c.Value) || c.Value == raw || strings.Contains(rec.Body.String(), c.Value) {
				t.Error("bad credential scope")
			}
			winning <- c.Value
		})
	}
	wg.Wait()
	if len(winning) != 1 {
		t.Fatal("invite reused")
	}
	session := <-winning
	if _, e := check(t.Context(), raw, false); e == nil {
		t.Fatal("invite acts as session")
	}
	if _, e := check(t.Context(), session, false); e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{"/api/grade", "/api/hw", "/api/devices", "/api/exec", "/api/sign/server/sync", "/api/schedule"} {
		if got := request(s, p, "{}", session, testOrigin); got.Code != 404 {
			t.Fatalf("unexpected handler %s", p)
		}
	}
	if _, e := Revoke(t.Context(), id); e != nil {
		t.Fatal(e)
	}
	if r := request(s, "/api/home", "", session, testOrigin); r.Code != 401 || r.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatal("revoked device")
	}
}
func TestDashboardPrivacyAndRefresh(t *testing.T) {
	s := testServer(t)
	code, _ := inviteCode(t)
	device, _, e := redeem(t.Context(), code, "")
	if e != nil {
		t.Fatal(e)
	}
	target := relay.Target{Mode: "number", Course: "测试课", Count: 2}
	guest, e := relay.StartWithBroker(t.Context(), testOrigin, "", target, time.Minute, s.rooms)
	if e != nil {
		t.Fatal(e)
	}
	defer guest.Clear()
	id, secret, e := relay.PageKey(testOrigin, guest.Link)
	if e != nil {
		t.Fatal(e)
	}
	ms, e := checkin.Members(t.Context(), "", false)
	if e != nil {
		t.Fatal(e)
	}
	s.read = func(context.Context) (checkin.State, error) {
		return checkin.State{Running: true, Heartbeat: time.Now(), Accounts: Rows{{"profile": ms[0].Name, "status": "idle"}},
			Links: Rows{{"url": guest.Link, "profile": ms[0].Name, "id": 8, "type": "number", "course": "测试课", "pending": 2, "expires": guest.Expires.Format(time.RFC3339)}},
			Last: Rows{{"at": time.Now().Format(time.RFC3339), "id": 9, "course": "上节课", "failed": 1, "confirmed": 1, "details": []any{
				Row{"profile": ms[0].Name, "binding": ms[0].Key, "verified": true},
				Row{"profile": ms[1].Name, "binding": "changed", "status": "rejected"},
			}}}}, nil
	}
	r := request(s, "/api/home", "", device, testOrigin)
	if r.Code != 200 || !strings.Contains(r.Header().Get("Cache-Control"), "no-store") || !strings.Contains(r.Header().Get("Cache-Control"), "no-transform") || !strings.Contains(r.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal("dashboard protection")
	}
	for _, v := range []string{guest.Link, secret, ms[0].Name, ms[0].Key, ms[1].Name, device, "binding", "profile", "账号 2"} {
		if strings.Contains(r.Body.String(), v) {
			t.Fatal("private data in dashboard")
		}
	}
	if !strings.Contains(r.Body.String(), "账号 1") {
		t.Fatal("redacted verification missing")
	}
	for path, field := range map[string]string{"/api/open": "key", "/api/share": "url"} {
		v := request(s, path, "{\"id\":\""+id+"\"}", device, testOrigin)
		var data Row
		if v.Code != 200 || json.Unmarshal(v.Body.Bytes(), &data) != nil || data[field] == nil {
			t.Fatal(path)
		}
		if field == "key" && strings.Contains(v.Body.String(), guest.Link) {
			t.Fatal("unrequested guest link")
		}
	}
	if request(s, "/api/share", `{"id":"invalid"}`, device, testOrigin).Code != 410 {
		t.Fatal("unknown room")
	}
	var refreshes atomic.Int32
	s.refresh = func(context.Context) error { refreshes.Add(1); return nil }
	for range 3 {
		if r := request(s, "/api/refresh", "{}", device, testOrigin); r.Code != 202 {
			t.Fatal("refresh")
		}
	}
	if refreshes.Load() != 1 {
		t.Fatal("repeated refresh")
	}
	if r := request(s, "/api/logout", "{}", device, testOrigin); r.Code != 200 {
		t.Fatal("logout")
	}
	if r := request(s, "/api/home", "", device, testOrigin); r.Code != 401 {
		t.Fatal("device survived logout")
	}
}
func TestServerScopeAndInviteExpiry(t *testing.T) {
	s := testServer(t)
	if _, e := New("http://sign.example.org", s.rooms); e == nil {
		t.Fatal("HTTP origin")
	}
	for _, addr := range []string{"0.0.0.0:80", "[::]:80", "localhost:80", "127.0.0.1:0"} {
		if _, e := Run(t.Context(), stageSettings(), addr); e == nil {
			t.Fatal("invalid bind accepted")
		}
	}
	code, _ := inviteCode(t)
	if e := withRegistry(t.Context(), func(r *registry, _ string, now time.Time) error {
		r.Records[0].Until = now.Add(-time.Second)
		r.changed = true
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	if _, _, e := redeem(t.Context(), code, ""); e == nil {
		t.Fatal("expired invite accepted")
	}
	for i := 0; i < 13; i++ {
		rec := request(s, "/api/pair", "{}", "", testOrigin)
		if i == 12 && rec.Code != 429 {
			t.Fatal("pair throttle")
		}
	}
	if v, e := Devices(t.Context()); e != nil || len(v) != 0 {
		t.Fatal("expired invite retained")
	}
}
