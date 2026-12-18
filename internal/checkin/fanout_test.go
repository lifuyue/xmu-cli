package checkin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lifuyue/xmu-cli/internal/school"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

// The mock refuses to acknowledge the first PUT until every expected
// account has an independent request in flight. Serial fan-out will fail.
type dispatchBarrier struct {
	base   *fakeSchool
	mu     sync.Mutex
	calls  map[string]int
	all    chan struct{}
	want   int
	path   string
	fields Row
}

func (g *dispatchBarrier) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodPut {
		return g.base.RoundTrip(r)
	}
	raw, e := io.ReadAll(r.Body)
	if e != nil {
		return nil, e
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	cookie, e := r.Cookie("session")
	var body Row
	if e != nil || r.URL.RequestURI() != g.path || json.Unmarshal(raw, &body) != nil {
		return respond(400, ""), nil
	}
	g.mu.Lock()
	member := cookie.Value
	g.calls[member]++
	device, ok := g.base.devices[member]
	valid := ok && device != "" && body["deviceId"] == device && g.calls[member] == 1
	delete(body, "deviceId")
	valid = valid && reflect.DeepEqual(body, g.fields)
	if valid && len(g.calls) == g.want {
		close(g.all)
	}
	g.mu.Unlock()
	if !valid {
		return respond(400, ""), nil
	}
	select {
	case <-g.all:
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	return g.base.RoundTrip(r)
}

func TestConcurrentSameSessionFanout(t *testing.T) {
	lat, lon := 12.375, -34.125
	cases := []struct {
		mode, suffix string
		input        school.SignInput
		expected     Row
	}{
		{"number", "answer_number_rollcall", school.SignInput{Code: "0018"}, Row{"numberCode": "0018"}},
		{"qr", "answer_qr_rollcall", school.SignInput{QR: "/j?p=0~%10x!4~%1018!3~token"}, Row{"data": "token"}},
		{"radar", "answer?api_version=1.76", school.SignInput{Lat: &lat, Lon: &lon, Accuracy: 7.5}, Row{"latitude": lat, "longitude": lon, "accuracy": 7.5, "altitude": float64(0), "heading": nil, "altitudeAccuracy": nil, "speed": nil}},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			f, m, _ := setup(t, tc.mode, "a", "b", "leader", "wrong", "done", "different", "later", "closed", "optout")
			f.lat, f.lon = lat, lon
			addFake(t, f, "zduplicate", "b")
			d, e := vault.Open(t.Context(), "optout")
			if e != nil {
				t.Fatal(e)
			}
			d.Config.Active = "leader"
			d.Profile().Solo = true
			if e = d.Save(); e != nil {
				t.Fatal(e)
			}
			d.Close()
			people, e := Members(t.Context(), "leader", false)
			if e != nil {
				t.Fatal(e)
			}
			obs := m.Observe(t.Context(), people, "", 44)
			var selected Plan
			for _, p := range Plans(obs, tc.mode) {
				if p.CID == 33 && p.ID == 44 {
					selected = p
				}
			}
			if !slices.Equal(selected.Names(), []string{"a", "b", "leader"}) {
				t.Fatal("unexpected selection", selected.Names())
			}
			g := &dispatchBarrier{base: f, calls: map[string]int{}, all: make(chan struct{}), want: 3, path: "/api/rollcall/44/" + tc.suffix, fields: tc.expected}
			// Use a fresh manager so every account captures the guarded transport.
			http.DefaultTransport = g
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			before := map[string]int{}
			for _, name := range selected.Names() {
				before[name] = f.calls[name]
			}
			b := (&Manager{}).Dispatch(ctx, selected, tc.input, false)
			if b.Err != nil || b.Confirmed != 3 || b.Failed != 0 || len(g.calls) != 3 || len(f.writes) != 3 {
				t.Fatalf("fan-out %v, verified %d, calls %v", b.Err, b.Confirmed, g.calls)
			}
			ids := map[string]bool{}
			for _, name := range selected.Names() {
				if g.calls[name] != 1 || f.writes[name] != 1 || f.calls[name] < before[name]+2 || ids[f.devices[name]] {
					t.Fatal("missing check or duplicate request", name)
				}
				ids[f.devices[name]] = true
			}
			if f.calls["optout"] != 0 {
				t.Fatal("queried excluded account")
			}
			t.Logf("one %s input, %d concurrent PUTs, %d independent confirmed records", tc.mode, len(g.calls), b.Confirmed)
		})
	}
}

type rosterBackend struct {
	*fakeBackend
	hide string
}

func (s *rosterBackend) Observe(ctx context.Context, p []Member, sel string, id int) []Observation {
	v := s.fakeBackend.Observe(ctx, p, sel, id)
	for i := range v {
		if v[i].Member.Name == s.hide {
			v[i].Rows = nil
		}
	}
	return v
}
func TestRefreshRosterBeforeInput(t *testing.T) {
	s, f, ps := model()
	f.found = true
	f.calendar["b"] = f.calendar["a"]
	observed := &rosterBackend{f, "b"}
	s.manager = observed
	var log []string
	accepted := false
	s.open = func(_ context.Context, p Plan) (*item, error) {
		log = append(log, "publish "+strings.Join(p.Names(), "+"))
		return &item{plan: p, stop: func() { log = append(log, "withdraw") }, withdraw: func() bool { return !accepted }}, nil
	}
	start := baseDay()
	step := func(n int, force bool) { s.tick(t.Context(), ps, start.Add(time.Duration(n)*15*time.Second), force) }
	step(0, false)
	observed.hide = ""
	step(1, false)
	slices.Reverse(ps)
	step(2, false)
	accepted = true
	observed.hide = "a"
	step(3, true)
	if got := fmt.Sprint(log); got != "[publish a withdraw publish a+b]" {
		t.Fatal("expected replacement only for unclaimed room", got)
	}
	for _, j := range s.live {
		if !slices.Equal(j.plan.Names(), []string{"a", "b"}) {
			t.Fatal("changed accepted room")
		}
	}
}

func TestMoreMembersThanWorkers(t *testing.T) {
	names := []string{"first", "second", "third", "fourth", "fifth", "sixth", "leader"}
	f, m, members := setup(t, "number", names...)
	p, err := Choose(m.Observe(t.Context(), members, "", 0), "number")
	if err != nil {
		t.Fatal(err)
	}
	got := m.Dispatch(t.Context(), p, school.SignInput{Code: "0018"}, false)
	if got.Err != nil || got.Confirmed != len(names) || len(got.Rows) != len(names) {
		t.Fatal("unexpected batch", got.Confirmed, got.Err)
	}
	for _, n := range names {
		if f.writes[n] != 1 {
			t.Fatalf("member %s wrote %d times", n, f.writes[n])
		}
	}
	t.Log("7 eligible accounts, 7 distinct writes and readbacks, none omitted")
}
