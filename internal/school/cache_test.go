package school

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lifuyue/xmu-cli/internal/auth"
)

func TestPrivateCache(t *testing.T) {
	now := time.Date(2026, 10, 1, 7, 15, 0, 0, China)
	cache := NewCache(nil, false, now)
	for _, name := range []string{"courses", "semesters", "schedule/old", "schedule/current", "todo", "exam", "sign", "grade"} {
		cache.store(name, Rows{{"id": 12, "name": "test"}}, now)
	}
	if len(cache.entries) != 3 || !cache.Changed || cache.read("schedule/old") != nil {
		t.Fatal("cache scope")
	}
	b, err := cache.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	hit := NewCache(b, false, now.Add(time.Minute))
	if Int(hit.read("courses")[0]["id"]) != 12 || !hit.Hits["courses"].Equal(now) || hit.Changed {
		t.Fatal("cache miss")
	}
	if c := NewCache(b, true, now); c.read("courses") != nil || len(c.Hits) > 0 {
		t.Fatal("bypass failed")
	}
	mid := NewCache(b, false, now.Add(2*time.Minute))
	if mid.read("schedule/current") != nil || mid.read("courses") == nil || !mid.Changed {
		t.Fatal("wrong TTL")
	}
	for _, offset := range []time.Duration{-1, 5 * time.Minute} {
		if c := NewCache(b, false, now.Add(offset)); len(c.entries) > 0 || !c.Changed {
			t.Fatal("stale entries")
		}
	}
	if c := NewCache([]byte("{"), false, now); len(c.entries) > 0 {
		t.Fatal("damaged cache")
	}
}

func TestIndependentReadsLimitAndOrder(t *testing.T) {
	h := withServer(t, func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected request %s", r.Method)
		return reply("{}")
	})
	ids := []int{101, 32, 12, 14, 98, 6, 77}
	var pending, peak atomic.Int32
	start := make(chan struct{})
	rows, e := h.independentReads(ids, func(child *Hub, id int) (Rows, error) {
		if child == h || child.C == h.C || child.C.UserID != 7 || child.Device != "" {
			t.Error("reader not isolated")
		}
		n := pending.Add(1)
		defer pending.Add(-1)
		for old := peak.Load(); n > old; old = peak.Load() {
			if peak.CompareAndSwap(old, n) {
				break
			}
		}
		if n == 3 && (id == ids[0] || id == ids[1] || id == ids[2]) {
			close(start)
		}
		select {
		case <-start:
		case <-time.After(time.Second):
			t.Error("readers did not run concurrently")
		}
		if _, e := child.C.LNT(child.Ctx, "PUT", "/api/mutate", nil, true); !errors.Is(e, auth.ErrDenied) {
			t.Error("reader allowed write")
		}
		return Rows{{"id": id}}, nil
	})
	if e != nil || len(rows) != len(ids) || peak.Load() != 3 {
		t.Fatal("bad fan-out", e, peak.Load())
	}
	for i, r := range rows {
		if Int(r.rows[0]["id"]) != ids[i] {
			t.Fatal("changed order")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h.Ctx = ctx
	if _, e := h.independentReads(ids, nil); !errors.Is(e, context.Canceled) {
		t.Fatal("ignored cancel")
	}
}

func TestIndependentReadsRenewOnce(t *testing.T) {
	initial := http.DefaultTransport
	defer func() { http.DefaultTransport = initial }()
	var checks atomic.Int32
	http.DefaultTransport = mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/profile" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		checks.Add(1)
		return reply(`{"user_no":"student","id":7}`)
	})
	h := New(t.Context(), auth.New("student", nil, nil))
	var attempts [5]atomic.Int32
	_, e := h.independentReads([]int{0, 1, 2, 3, 4}, func(child *Hub, id int) (Rows, error) {
		if attempts[id].Add(1) == 1 && id%2 == 0 {
			return nil, auth.ErrExpired
		}
		return Rows{{"id": id}}, nil
	})
	if !errors.Is(e, auth.ErrExpired) || checks.Load() != 2 {
		t.Fatal("unbounded renewal", e, checks.Load())
	}
	for i, n := range []int32{2, 1, 2, 1, 1} {
		if attempts[i].Load() != n {
			t.Fatal("unexpected retry", i)
		}
	}
	var called atomic.Int32
	_, e = h.independentReads([]int{1, 2, 3, 4, 5}, func(child *Hub, id int) (Rows, error) {
		called.Add(1)
		if id == 1 {
			return nil, auth.ErrRate
		}
		return nil, nil
	})
	if !errors.Is(e, auth.ErrRate) || called.Load() > 3 {
		t.Fatal("continued after rate limit")
	}
}
