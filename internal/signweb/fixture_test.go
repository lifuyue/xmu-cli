package signweb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lifuyue/xmu-cli/internal/auth"
	"github.com/lifuyue/xmu-cli/internal/checkin"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

// This test transport is the only upstream available to the staging server.
// No dialer or external HTTP fallback. Every student, cookie and class is fake.
type fixtureSchool struct {
	mu       sync.Mutex
	devices  map[string]string
	observed map[string]int
	writes   map[string]int
	invalid  int
}

func reply(code int, s string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(s))}
}
func (f *fixtureSchool) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, e := r.Cookie("fixture")
	if e != nil || f.devices[c.Value] == "" {
		f.invalid++
		return nil, errors.New("unknown fixture session")
	}
	who := c.Value
	path := r.URL.Path
	if r.URL.Host == "jw.xmu.edu.cn" {
		switch path {
		case "/appShow":
			v := reply(302, "")
			v.Header.Set("Location", auth.JWBase+auth.Timetable.Base+"*default/index.do")
			return v, nil
		case auth.Timetable.Base + "*default/index.do":
			return reply(200, "ok"), nil
		case auth.Timetable.Base + "wdkcb/initXsxx.do":
			return reply(200, fmt.Sprintf(`{"success":true,"data":{"XH":"%s"}}`, who)), nil
		case auth.Timetable.Base + "wdkcb/getZcxx.do":
			return reply(200, `{"currentZc":3}`), nil
		case auth.Timetable.Base + "wdkcb/queryXspkjg.do":
			return reply(200, `{"pkjgList":[]}`), nil
		case auth.Timetable.Base + "wdkcb/queryXsskjc.do":
			return reply(200, `{"data":[]}`), nil
		}
	}
	if r.URL.Host == "lnt.xmu.edu.cn" {
		switch path {
		case "/api/profile":
			userID := 70
			if who == "fixture-b" {
				userID = 71
			}
			return reply(200, fmt.Sprintf(`{"user_no":"%s","id":%d}`, who, userID)), nil
		case "/api/radar/rollcalls":
			if r.Method != http.MethodGet || r.URL.RequestURI() != "/api/radar/rollcalls?api_version=1.1.0" {
				f.invalid++
				return reply(400, ""), nil
			}
			f.observed[who]++
			rows := Rows{}
			if f.observed[who] > 1 {
				for i, mode := range []string{"number", "qr", "radar", "number", "number", "qr"} {
					id := 71 + i
					v := Row{"rollcall_id": id, "course_id": 20 + i, "rollcall_time": time.Date(2026, 11, 12, 2, i*2, 0, 0, time.UTC).Format(time.RFC3339), "course_title": []string{"数据结构与算法", "计算机网络", "大学物理实验", "软件工程实践", "高等数学", "线性代数"}[i], "status": "absent", "is_radar": mode == "radar", "is_number": mode == "number", "is_expired": false, "rollcall_status": "in_progress"}
					if f.writes[who+"/"+strconv.Itoa(id)] > 0 && !(id == 74 && who == "fixture-b") {
						v["status"] = "on_call_fine"
					}
					rows = append(rows, v)
				}
			}
			b, _ := json.Marshal(Row{"rollcalls": rows})
			return reply(200, string(b)), nil
		}
		if strings.HasPrefix(path, "/api/rollcall/") && r.Method == "PUT" {
			var v Row
			if r.URL.RequestURI() != path || r.Header.Get("Content-Type") != "application/json" ||
				json.NewDecoder(r.Body).Decode(&v) != nil || v["deviceId"] != f.devices[who] {
				f.invalid++
				return reply(400, ""), nil
			}
			id := strings.Split(path, "/")[3]
			correct := false
			switch path {
			case "/api/rollcall/71/answer_number_rollcall", "/api/rollcall/74/answer_number_rollcall", "/api/rollcall/75/answer_number_rollcall":
				correct = v["numberCode"] == "0018"
			case "/api/rollcall/72/answer_qr_rollcall", "/api/rollcall/76/answer_qr_rollcall":
				correct = v["data"] == "fixture-ticket"
			case "/api/rollcall/73/answer":
				correct = v["latitude"] == 12.375 && v["longitude"] == -34.125 && v["accuracy"] == 18.375
			}
			if !correct {
				f.invalid++
				return reply(400, ""), nil
			}
			f.writes[who+"/"+id]++
			if id == "74" && who == "fixture-b" {
				return reply(400, `{"message":"wrong_number_code"}`), nil
			}
			return reply(204, ""), nil
		}
	}
	f.invalid++
	return nil, errors.New("traffic outside fixture refused")
}

func fixtures(t *testing.T, origin string) *fixtureSchool {
	t.Helper()
	t.Setenv("XMUCLI_HOME", filepath.Join(t.TempDir(), "state"))
	f := &fixtureSchool{devices: map[string]string{}, observed: map[string]int{}, writes: map[string]int{}}
	orig := http.DefaultTransport
	http.DefaultTransport = f
	t.Cleanup(func() { http.DefaultTransport = orig })
	for _, name := range []string{"fixture-a", "fixture-b"} {
		d, e := vault.Open(t.Context(), name)
		if e != nil {
			t.Fatal(e)
		}
		cookies := Rows{}
		for _, site := range []string{auth.LNTBase, auth.JWBase} {
			cookies = append(cookies, Row{"origin": site, "cookie": Row{"Name": "fixture", "Value": name, "Path": "/", "Secure": true}})
		}
		raw, _ := json.Marshal(cookies)
		if e = d.Login(name, nil, raw, "file"); e != nil {
			t.Fatal(e)
		}
		f.devices[name] = d.Profile().Device
		if d.Config.Relay == nil {
			if e = d.SetRelay(origin, []byte(token()), "file"); e != nil {
				t.Fatal(e)
			}
		}
		d.Close()
	}
	return f
}
func waitReady(t *testing.T, ctx context.Context) {
	t.Helper()
	until := time.Now().Add(10 * time.Second)
	for time.Now().Before(until) {
		state, e := checkin.ReadState(ctx)
		if e == nil && state.Online(time.Now()) && len(state.Accounts) == 2 {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("fixture service not ready")
}
func stageSettings() checkin.Settings {
	return checkin.Settings{Interval: 15 * time.Second, Pad: 5 * time.Minute, Refresh: time.Hour, TTL: 3 * time.Minute}
}

// TestPhoneStage is opt-in. It binds only a loopback test port and shares
// no state or systemd credential with the production service. Stop by
// creating the .stop file alongside the synthetic invitations.
func TestPhoneStage(t *testing.T) {
	origin := os.Getenv("XMUCLI_TEST_ORIGIN")
	path := os.Getenv("XMUCLI_TEST_INVITES")
	if origin == "" || !filepath.IsAbs(path) {
		t.Skip("isolated browser stage only")
	}
	if _, e := os.Lstat(path); !os.IsNotExist(e) {
		t.Fatal("choose a new invitation file")
	}
	f := fixtures(t, origin)
	ctx, cancel := context.WithCancel(t.Context())
	ch := make(chan error, 1)
	go func() { _, e := Run(ctx, stageSettings(), "127.0.0.1:18174"); ch <- e }()
	defer func() { cancel(); <-ch }()
	waitReady(t, ctx)
	data := fixtureInvitations(t, ctx)
	file, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = file.Write(data); e != nil {
		t.Fatal(e)
	}
	_ = file.Close()
	defer os.Remove(path)
	until := time.Now().Add(12 * time.Minute)
	for time.Now().Before(until) {
		if _, e = os.Stat(path + ".stop"); e == nil {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	f.assertComplete(t)
}
func (f *fixtureSchool) assertComplete(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.invalid != 0 || len(f.writes) != 12 {
		t.Fatalf("unexpected requests %d, distinct student-session writes %d", f.invalid, len(f.writes))
	}
	for _, n := range f.writes {
		if n != 1 {
			t.Fatal("duplicate school request")
		}
	}
	t.Log("Six rooms, two accounts, exactly twelve mock submissions. No unexpected calls.")
}

func fixtureInvitations(t *testing.T, ctx context.Context) []byte {
	t.Helper()
	var links []string
	for _, label := range []string{"手机演练", "备用设备", "回归测试"} {
		rows, e := Invite(ctx, label)
		if e != nil {
			t.Fatal(e)
		}
		links = append(links, rows[0]["url"].(string))
	}
	data, _ := json.Marshal(links)
	return data
}
