package checkin

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/lifuyue/xmu-cli/internal/auth"
	"github.com/lifuyue/xmu-cli/internal/school"
)

func baseDay() time.Time                      { return time.Date(2026, 11, 12, 8, 0, 0, 0, school.China) }
func lesson(t time.Time, d time.Duration) Row { return Row{"start": stamp(t), "end": stamp(t.Add(d))} }
func TestWindowMergeAcrossDays(t *testing.T) {
	now := baseDay()
	rows := Rows{lesson(now.Add(50*time.Minute), 40*time.Minute), lesson(now, 40*time.Minute), lesson(now.Add(10*time.Minute), 18*time.Minute), lesson(now.Add(-8*time.Hour), time.Hour), {"start": "bad"}, lesson(now, -time.Minute)}
	a := Windows(rows, 5*time.Minute)
	if len(a) != 2 || !a[1].Start.Equal(now.Add(-5*time.Minute)) || !a[1].End.Equal(now.Add(95*time.Minute)) || a[0].Start.Day() != 11 {
		t.Fatal(a)
	}
	for _, tt := range []struct {
		offset int
		on     bool
	}{{-6, false}, {-5, true}, {0, true}, {45, true}, {94, true}, {95, false}} {
		if on, _ := current(a, now.Add(time.Duration(tt.offset)*time.Minute)); on != tt.on {
			t.Fatal(tt)
		}
	}
}

type fakeBackend struct {
	mu        sync.Mutex
	calendar  map[string]Rows
	failing   map[string]error
	calls     map[string]int
	schedules int
	found     bool
}

func (f *fakeBackend) Schedule(_ context.Context, p Member) (Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.schedules++
	return f.calendar[p.Name], nil
}
func (f *fakeBackend) Observe(_ context.Context, ps []Member, _ string, _ int) []Observation {
	out := []Observation{}
	for _, p := range ps {
		f.calls[p.Name]++
		var result Rows
		if f.found {
			result = Rows{{"id": 12, "course_id": 3, "course": "同一门", "type": "number", "status": "absent", "active": true, "signed": false}}
		}
		out = append(out, Observation{Member: p, Rows: result, Err: f.failing[p.Name]})
	}
	return out
}
func model() (*engine, *fakeBackend, []Member) {
	cfg := Settings{Interval: 15 * time.Second, Pad: 5 * time.Minute, Refresh: 6 * time.Hour, TTL: time.Minute}
	f := &fakeBackend{calendar: map[string]Rows{"a": {lesson(baseDay(), time.Hour)}}, failing: map[string]error{}, calls: map[string]int{}}
	return newEngine(cfg, f), f, []Member{{Name: "a"}, {Name: "b"}}
}
func TestWindowPollingAndOneShotDiscovery(t *testing.T) {
	s, f, ps := model()
	n := 0
	s.open = func(ctx context.Context, p Plan) (*item, error) {
		n++
		if len(p.People) != 2 {
			t.Error("missed an account without a matching timetable entry")
		}
		return &item{plan: p, stop: func() {}}, nil
	}
	a := baseDay()
	run := func(delta time.Duration) { s.tick(t.Context(), ps, a.Add(delta), false) }
	run(-45 * time.Minute)
	run(-30 * time.Minute)
	if f.calls["a"] != 1 || f.calls["b"] != 1 || n != 0 {
		t.Fatal("idle polling", f.calls)
	}
	f.found = true
	run(-5 * time.Minute)
	run(-5*time.Minute + 14*time.Second)
	if n != 1 || f.calls["a"] != 2 || f.calls["b"] != 2 {
		t.Fatal("startup", n, f.calls)
	}
	run(-5*time.Minute + 15*time.Second)
	if n != 1 || f.calls["a"] != 3 || f.calls["b"] != 2 {
		t.Fatal("double discovery")
	}
	for k, it := range s.live {
		s.finish(completed{k, it, Batch{Err: errors.New("expired")}}, a)
	}
	run(0)
	if n != 1 {
		t.Fatal("reopened expired link on every poll")
	}
	s.tick(t.Context(), ps, a.Add(time.Minute), true)
	if n != 2 {
		t.Fatal("manual refresh ignored")
	}
	before := f.calls["a"]
	run(65 * time.Minute)
	run(90 * time.Minute)
	if f.calls["a"] != before || f.schedules != 2 {
		t.Fatal("outside teaching window", f.calls)
	}
	if len(s.snapshot.Last) != 1 {
		t.Fatal("missing completion")
	}
}
func TestStartupBackoffAndScopeChange(t *testing.T) {
	s, f, ps := model()
	f.found = true
	f.failing["b"] = auth.ErrRate
	f.calendar["b"] = f.calendar["a"]
	stopped := 0
	s.open = func(ctx context.Context, p Plan) (*item, error) {
		if len(p.People) != 1 || p.People[0].Name != "a" {
			t.Fatal("wrong group")
		}
		return &item{plan: p, stop: func() { stopped++ }}, nil
	}
	at := baseDay()
	s.tick(t.Context(), ps, at, false)
	if len(s.live) != 1 {
		t.Fatal("ignored open class at start")
	}
	s.tick(t.Context(), ps, at.Add(time.Minute), false)
	if f.calls["b"] != 1 || f.calls["a"] != 2 {
		t.Fatal("did not isolate throttled account")
	}
	s.tick(t.Context(), ps[1:], at.Add(70*time.Second), false)
	if stopped != 1 || len(s.live) != 0 {
		t.Fatal("membership not revoked")
	}
}
func TestServeOnceDoesNotPublish(t *testing.T) {
	s, f, people := model()
	f.found = true
	s.config.Once = true
	s.open = func(ctx context.Context, p Plan) (*item, error) { t.Fatal("published in once mode"); return nil, nil }
	s.tick(t.Context(), people, baseDay(), true)
	if f.calls["a"] != 1 || len(s.snapshot.Accounts) != 2 {
		t.Fatal("no observations")
	}
	if err := s.config.Validate(); err != nil {
		t.Fatal(err)
	}
	s.config.Interval = time.Second
	if s.config.Validate() == nil {
		t.Fatal("no interval bound")
	}
	if (State{Heartbeat: baseDay(), Running: true}).Online(baseDay().Add(3 * time.Minute)) {
		t.Fatal("stale heartbeat")
	}
}
