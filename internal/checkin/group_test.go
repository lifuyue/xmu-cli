package checkin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/lifuyue/xmu-cli/internal/school"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

type fakeSchool struct {
	lat, lon              float64
	mu                    sync.Mutex
	mode                  string
	calls, writes, checks map[string]int
	devices               map[string]string
	invalid               []string
	reject, timeout       string
	hide                  map[string]bool
}

func respond(status int, data string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(data))}
}
func (f *fakeSchool) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cookie, e := r.Cookie("session")
	if r.URL.Host != "lnt.xmu.edu.cn" || e != nil {
		f.invalid = append(f.invalid, "unknown endpoint")
		return respond(401, ""), nil
	}
	who := cookie.Value
	switch r.URL.Path {
	case "/api/profile":
		f.checks[who]++
		return respond(200, fmt.Sprintf(`{"user_no":"%s","id":9}`, who)), nil
	case "/api/radar/rollcalls":
		f.calls[who]++
		if f.hide[who] {
			return respond(200, `{"rollcalls":[]}`), nil
		}
		phase, status, mode, cid, id := "in_progress", "absent", f.mode, 33, 44
		if who == "different" {
			cid = 55
		}
		if who == "later" {
			id = 45
		}
		if who == "closed" {
			phase = "closed"
		}
		if who == "wrong" {
			if mode == "number" {
				mode = "qr"
			} else {
				mode = "number"
			}
		}
		if who == "done" || f.writes[who] > 0 && who != f.reject && who != f.timeout {
			status = "on_call_fine"
		}
		return respond(200, fmt.Sprintf(`{"rollcalls":[{"rollcall_id":%d,"course_id":%d,"course_title":"模拟课堂","source":"%s","status":"%s","rollcall_status":"%s"}]}`, id, cid, mode, status, phase)), nil
	case "/api/rollcall/44/answer_number_rollcall", "/api/rollcall/44/answer_qr_rollcall", "/api/rollcall/44/answer":
		var b Row
		if json.NewDecoder(r.Body).Decode(&b) != nil || r.Method != "PUT" || b["deviceId"] != f.devices[who] {
			f.invalid = append(f.invalid, "wrong identity")
		}
		if f.mode == "number" && b["numberCode"] != "0018" || f.mode == "qr" && b["data"] != "token" || f.mode == "radar" && (b["latitude"] != f.lat || b["longitude"] != f.lon || b["accuracy"] == nil) {
			f.invalid = append(f.invalid, "wrong input")
		}
		f.writes[who]++
		if who == f.reject {
			return respond(400, `{"message":"wrong_number_code"}`), nil
		}
		if who == f.timeout {
			return nil, errors.New("unknown acknowledgement")
		}
		return respond(204, ""), nil
	case "/api/course/33/student/9/rollcalls":
		return respond(200, `{"rollcalls":[]}`), nil
	}
	f.invalid = append(f.invalid, "unexpected request")
	return respond(403, ""), nil
}
func addFake(t *testing.T, f *fakeSchool, key, user string) {
	t.Helper()
	d, e := vault.Open(t.Context(), key)
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	jar := fmt.Sprintf(`[{"origin":"https://lnt.xmu.edu.cn","cookie":{"Name":"session","Value":"%s","Path":"/","Secure":true}}]`, user)
	if e = d.Login(user, nil, []byte(jar), "file"); e != nil {
		t.Fatal(e)
	}
	if f.devices[user] == "" {
		f.devices[user] = d.Profile().Device
	}
}
func setup(t *testing.T, mode string, names ...string) (*fakeSchool, *Manager, []Member) {
	t.Helper()
	t.Setenv("XMUCLI_HOME", filepath.Join(t.TempDir(), "config"))
	f := &fakeSchool{mode: mode, calls: map[string]int{}, writes: map[string]int{}, checks: map[string]int{}, devices: map[string]string{}, hide: map[string]bool{}}
	for _, name := range names {
		addFake(t, f, name, name)
	}
	old := http.DefaultTransport
	http.DefaultTransport = f
	t.Cleanup(func() {
		http.DefaultTransport = old
		if len(f.invalid) > 0 {
			t.Error(f.invalid)
		}
	})
	members, e := Members(t.Context(), "", false)
	if e != nil {
		t.Fatal(e)
	}
	return f, &Manager{}, members
}
func TestOneInputExactMatchingForAllMethods(t *testing.T) {
	x := 0.0
	for mode, input := range map[string]school.SignInput{"number": {Code: "0018"}, "radar": {Lat: &x, Lon: &x, Accuracy: 12}, "qr": {QR: `{"courseId":33,"rollcallId":44,"data":"token"}`}} {
		t.Run(mode, func(t *testing.T) {
			f, m, _ := setup(t, mode, "amy", "bob", "done", "later", "closed", "disabled", "other")
			addFake(t, f, "zzcopy", "amy")
			d, _ := vault.Open(t.Context(), "disabled")
			d.Profile().Solo = true
			if e := d.Save(); e != nil {
				t.Fatal(e)
			}
			d.Close()
			members, e := Members(t.Context(), "not-active", false)
			if e != nil || len(members) != 6 {
				t.Fatal(e, len(members))
			}
			f.hide["other"] = true
			obs := m.Observe(t.Context(), members, "", 44)
			plan, e := Choose(obs, mode)
			if e != nil || len(plan.People) != 2 || plan.Already != 1 {
				t.Fatal("matching", e, len(plan.People), plan.Already)
			}
			if b := m.Dispatch(t.Context(), plan, input, true); b.Err != nil || len(f.writes) != 0 || b.Confirmed != 0 {
				t.Fatal("dry-run wrote", b.Err)
			}
			b := m.Dispatch(t.Context(), plan, input, false)
			if b.Err != nil || b.Confirmed != 2 || b.Failed != 0 || f.writes["amy"] != 1 || f.writes["bob"] != 1 || len(f.writes) != 2 {
				t.Fatal("batch", b.Err, f.writes)
			}
			if f.checks["amy"] != 1 || f.checks["bob"] != 1 || f.calls["disabled"] != 0 {
				t.Fatal("did not reuse per-profile sessions", f.checks)
			}
			seen, e := Receipts(t.Context(), members)
			if e != nil || len(seen) != 2 || seen[0]["verified"] != true {
				t.Fatal("receipt", e)
			}
			self, e := Members(t.Context(), "disabled", true)
			if e != nil || len(self) != 1 || self[0].Name != "disabled" {
				t.Fatal("explicit self", e)
			}
			if b = m.Dispatch(t.Context(), plan, input, false); b.Confirmed != 2 || f.writes["amy"] != 1 || f.writes["bob"] != 1 {
				t.Fatal("replayed already signed")
			}
		})
	}
}
func TestRejectChangedOrAmbiguousTargets(t *testing.T) {
	f, m, people := setup(t, "number", "amy", "bob", "different", "later", "wrong")
	obs := m.Observe(t.Context(), people, "", 0)
	if _, e := Choose(obs, "number"); !errors.Is(e, ErrAmbiguous) {
		t.Fatal("ambiguous accepted", e)
	}
	var p Plan
	for _, candidate := range Plans(obs, "") {
		if candidate.ID == 44 && candidate.CID == 33 && candidate.Mode == "number" {
			p = candidate
		}
	}
	if len(p.People) != 2 {
		t.Fatal("mixed a different target", len(p.People))
	}
	addFake(t, f, "amy", "amy")
	addFake(t, f, "new", "new")
	f.hide["bob"] = true
	b := m.Dispatch(t.Context(), p, school.SignInput{Code: "0018"}, false)
	if b.Failed != 2 || len(f.writes) != 0 || b.Err == nil {
		t.Fatal("failed to freeze target")
	}
}
func TestUnverifiedAndPartialDoNotReplay(t *testing.T) {
	f, m, people := setup(t, "number", "amy", "bob", "cara")
	f.reject = "bob"
	f.timeout = "cara"
	p, e := Choose(m.Observe(t.Context(), people, "", 0), "number")
	if e != nil {
		t.Fatal(e)
	}
	b := m.Dispatch(t.Context(), p, school.SignInput{Code: "0018"}, false)
	if !errors.Is(b.Err, school.ErrUnverified) || b.Confirmed != 1 || b.Failed != 2 {
		t.Fatal(b.Err, b.Confirmed, b.Failed)
	}
	m = &Manager{}
	b = m.Dispatch(t.Context(), p, school.SignInput{Code: "0018"}, false)
	if f.writes["cara"] != 1 || f.writes["amy"] != 1 || b.Confirmed != 1 {
		t.Fatal("replayed an uncertain result", f.writes)
	}
	if f.writes["bob"] != 2 {
		t.Fatal("did not permit a new explicit attempt after rejection")
	}
	for _, p := range people {
		raw, _ := os.ReadFile(filepath.Join(os.Getenv("XMUCLI_HOME"), p.Name+".receipts.sealed"))
		if len(raw) == 0 || json.Valid(raw) || strings.Contains(string(raw), "0018") {
			t.Fatal("receipt not encrypted")
		}
	}
}
func TestConcurrentRequestsSingleSubmission(t *testing.T) {
	f, m, people := setup(t, "number", "amy")
	p, e := Choose(m.Observe(t.Context(), people, "", 0), "number")
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			mgr := &Manager{}
			b := mgr.Dispatch(context.Background(), p, school.SignInput{Code: "0018"}, false)
			if b.Err != nil {
				t.Error(b.Err)
			}
		})
	}
	wg.Wait()
	if f.writes["amy"] != 1 {
		t.Fatal(f.writes)
	}
}
