package relay

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBrokerSingleUseAndScope(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	token := strings.Repeat("z", 42)
	b, e := NewBroker(token)
	if e != nil {
		t.Fatal(e)
	}
	const root = "https://sign.example.org"
	room, e := StartWithBroker(ctx, root, token, Target{Mode: "number", Course: "一", Count: 2}, time.Minute, b)
	if e != nil {
		t.Fatal(e)
	}
	defer room.Clear()
	id, key, e := PageKey(root, room.Link)
	if e != nil || id != room.id || key != b64.EncodeToString(room.key) || !b.Active(id) {
		t.Fatal("page key")
	}
	if _, _, e = PageKey("https://other.example.org", room.Link); e == nil {
		t.Fatal("cross site")
	}
	ticket := strings.TrimPrefix(room.Link, root+"/#"+key+".")
	for _, q := range []struct {
		role       caller
		verb, auth string
		status     int
	}{
		{public, "view", "", 403}, {public, "view", ticket, 200}, {device, "view", "", 200},
		{device, "finish", "", 403}, {public, "cancel", token, 403}, {public, "inbox", token, 403},
		{public, "finish", ticket, 403}, {public, "start", ticket, 403},
		{scheduler, "send", "", 403}, {public, "send", ticket, 400},
	} {
		_, got := b.move(q.role, id, q.verb, q.auth, wire{})
		if got != q.status {
			t.Fatalf("verb %s %d", q.verb, got)
		}
	}
	body, e := room.seal("input", Input{Code: "0018"})
	if e != nil {
		t.Fatal(e)
	}
	var sent, second atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Go(func() {
			role := public
			if i%2 == 1 {
				role = device
			}
			_, code := b.move(role, id, "send", ticket, wire{Box: body})
			if code == 200 {
				sent.Add(1)
			} else if code == 409 {
				second.Add(1)
			}
		})
	}
	wg.Wait()
	if sent.Load() != 1 || second.Load() != 29 || b.Active(id) {
		t.Fatal("non-atomic input")
	}
	data, e := room.Await(ctx)
	if e != nil || data.Code != "0018" {
		t.Fatalf("inbox %v", e)
	}
	if e = room.Complete(ctx, Receipt{OK: true}); e != nil {
		t.Fatal(e)
	}
	r, status := b.move(public, id, "view", ticket, wire{})
	var receipt Receipt
	if status != 200 || r.State != "done" || room.open("receipt", r.Box, &receipt) != nil || !receipt.OK {
		t.Fatal("receipt")
	}
	if _, code := b.move(public, id, "send", ticket, wire{Box: body}); code != 409 {
		t.Fatal("replay")
	}
}
func TestBrokerExpiryAndHostIsolation(t *testing.T) {
	token := strings.Repeat("s", 44)
	b, e := NewBroker(token)
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	b.now = func() time.Time { return now }
	var seed [16]byte
	_, _ = rand.Read(seed[:])
	id := b64.EncodeToString(seed[:])
	v := wire{TTL: 30, Box: strings.Repeat("a", 62)}
	r, status := b.move(public, id, "start", token, v)
	if status != 200 || b.Active(id) {
		t.Fatal("external room scope")
	}
	if _, code := b.move(device, id, "view", "", wire{}); code != 403 {
		t.Fatal("unrelated local room")
	}
	if _, code := b.move(scheduler, id, "inbox", "", wire{}); code != 403 {
		t.Fatal("host boundary")
	}
	now = now.Add(time.Second * 30)
	if _, code := b.move(public, id, "send", r.Ticket, v); code != 410 {
		t.Fatal("expired input")
	}
	if e := b.wait(t.Context(), id); !errors.Is(e, ErrClosed) {
		t.Fatal("expired listener")
	}
}

func TestOnlyUnclaimedRosterCanBeWithdrawn(t *testing.T) {
	b, err := NewBroker(strings.Repeat("b", 36))
	if err != nil {
		t.Fatal(err)
	}
	for range 30 {
		s, e := StartWithBroker(t.Context(), "https://sign.example.org", "", Target{Mode: "number"}, time.Minute, b)
		if e != nil {
			t.Fatal(e)
		}
		box, e := s.seal("input", Input{Code: "0018"})
		if e != nil {
			t.Fatal(e)
		}
		done := make(chan int, 1)
		go func() { _, status := b.move(device, s.id, "send", "", wire{Box: box}); done <- status }()
		withdrawn := s.WithdrawOpen()
		status := <-done
		if withdrawn && status != 410 || !withdrawn && status != 200 {
			t.Fatalf("withdraw=%t send=%d", withdrawn, status)
		}
		if !withdrawn {
			if s.WithdrawOpen() {
				t.Fatal("discarded accepted input")
			}
			if got, e := s.Await(t.Context()); e != nil || got.Code != "0018" {
				t.Fatal("lost delivery")
			}
		}
		s.Clear()
	}
}
