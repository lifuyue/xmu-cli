package relay

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Broker is scoped to one Sign Server. A local CLI can still create a v1
// end-to-end encrypted room. The scheduler uses the same state machine in
// process and never sends its host credential or polls its own public URL.
type Broker struct {
	mu      sync.Mutex
	host    [32]byte
	signing [32]byte
	rooms   map[string]*message
	now     func() time.Time
}
type message struct {
	managed           bool
	expires, deadline int64
	state, box        string
	signal            chan struct{}
}
type wire struct {
	TTL int    `json:"ttl,omitempty"`
	Box string `json:"box,omitempty"`
}

var (
	roomID = regexp.MustCompile(`^[a-zA-Z0-9_-]{22}$`)
	opaque = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
)

func validBox(v string) bool { return len(v) >= 40 && len(v) <= 12000 && opaque.MatchString(v) }
func NewBroker(host string) (*Broker, error) {
	if len(host) < 32 || len(host) > 256 {
		return nil, ErrToken
	}
	b := &Broker{host: sha256.Sum256([]byte(host)), rooms: make(map[string]*message), now: time.Now}
	if _, e := rand.Read(b.signing[:]); e != nil {
		return nil, e
	}
	return b, nil
}
func (b *Broker) ticket(id string, expires int64) string {
	until := expires + 60000
	mac := hmac.New(sha256.New, b.signing[:])
	fmt.Fprintf(mac, "guest:%s:%d", id, until)
	return fmt.Sprintf("%d.%s", until, b64.EncodeToString(mac.Sum(nil)))
}
func (b *Broker) expire(now int64) {
	for k, r := range b.rooms {
		if r.deadline <= now {
			delete(b.rooms, k)
		}
	}
}
func (b *Broker) Cleanup(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			b.mu.Lock()
			clear(b.rooms)
			b.mu.Unlock()
			return
		case <-t.C:
			b.mu.Lock()
			b.expire(b.now().UnixMilli())
			b.mu.Unlock()
		}
	}
}
func (b *Broker) Active(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	m := b.rooms[id]
	return m != nil && m.managed && m.state == "open" && b.now().UnixMilli() < m.expires
}

// WithdrawOpen closes a scheduler room only before the first input wins.
// The same mutex protects send, so a change to the roster can never erase an
// accepted input or its pending receipt. The caller also cancels its waiter.
func (s *Session) WithdrawOpen() bool {
	b := s.local
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	m := b.rooms[s.id]
	if m == nil || !m.managed || m.state != "open" {
		return false
	}
	delete(b.rooms, s.id)
	return true
}

type caller uint8

const (
	public caller = iota
	scheduler
	device
)

// All transitions, including the deadline check and first delivery, are atomic.
// A guest never gets host permissions. A v1 host cannot operate scheduler rooms.
func (b *Broker) move(origin caller, id, action, auth string, input wire) (reply, int) {
	if !roomID.MatchString(id) {
		return reply{}, 404
	}
	guest := action == "view" || action == "send"
	if origin == device && !guest || origin == scheduler && guest {
		return reply{}, 403
	}
	if origin == public && !guest {
		digest := sha256.Sum256([]byte(auth))
		if subtle.ConstantTimeCompare(digest[:], b.host[:]) != 1 {
			return reply{}, 403
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now().UnixMilli()
	b.expire(now)
	m := b.rooms[id]
	if origin == public && guest {
		if !ticketFormat.MatchString(auth) {
			return reply{}, 403
		}
		if m != nil && !hmac.Equal([]byte(auth), []byte(b.ticket(id, m.expires))) {
			return reply{}, 403
		}
	}
	if action == "start" {
		if m != nil {
			return reply{}, 409
		}
		if len(b.rooms) >= 256 {
			return reply{}, 429
		}
		if input.TTL < 30 || input.TTL > 300 || !validBox(input.Box) {
			return reply{}, 400
		}
		until := now + int64(input.TTL)*1000
		b.rooms[id] = &message{managed: origin == scheduler, expires: until, deadline: until, state: "open", box: input.Box, signal: make(chan struct{}, 1)}
		return reply{Expires: until, State: "open", Ticket: b.ticket(id, until)}, 200
	}
	if m == nil {
		return reply{}, 410
	}
	if !guest && m.managed != (origin == scheduler) || origin == device && !m.managed {
		return reply{}, 403
	}
	result := reply{State: m.state, Expires: m.expires}
	switch action {
	case "view":
		if m.state == "open" || m.state == "done" {
			result.Box = m.box
		}
	case "inbox":
		if m.state == "sent" {
			result.Box = m.box
		}
	case "send":
		if m.state != "open" {
			return reply{}, 409
		}
		if !validBox(input.Box) {
			return reply{}, 400
		}
		m.box, m.state, m.deadline = input.Box, "sent", now+60000
		select {
		case m.signal <- struct{}{}:
		default:
		}
		result.State = "sent"
	case "finish":
		if m.state != "sent" {
			return reply{}, 409
		}
		if !validBox(input.Box) {
			return reply{}, 400
		}
		m.box, m.state, m.deadline = input.Box, "done", min(m.expires+60000, now+45000)
		result.State = "done"
	case "cancel":
		delete(b.rooms, id)
		result.State = "closed"
	default:
		return reply{}, 404
	}
	return result, 200
}
func (b *Broker) wait(ctx context.Context, id string) error {
	b.mu.Lock()
	m := b.rooms[id]
	b.mu.Unlock()
	if m == nil {
		return ErrClosed
	}
	select {
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return ErrClosed
		}
		return ctx.Err()
	case <-m.signal:
		return nil
	}
}
func (b *Broker) local(id, action string, body []byte) (reply, error) {
	var v wire
	if json.Unmarshal(body, &v) != nil {
		return reply{}, ErrMessage
	}
	data, status := b.move(scheduler, id, action, "", v)
	switch status {
	case 200:
		return data, nil
	case 409, 410:
		return reply{}, ErrClosed
	}
	return reply{}, ErrMessage
}

func (b *Broker) ServeRoom(w http.ResponseWriter, r *http.Request, paired bool) {
	origin := public
	prefix := "/v1/"
	if paired {
		origin = device
		prefix = "/api/room/"
	}
	path, valid := strings.CutPrefix(r.URL.Path, prefix)
	id, action, ok := strings.Cut(path, "/")
	if !valid || !ok || !roomID.MatchString(id) || r.Method != "POST" || r.URL.RawQuery != "" {
		w.WriteHeader(404)
		return
	}
	var body wire
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 12500))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF {
		w.WriteHeader(400)
		return
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !paired && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		w.WriteHeader(403)
		return
	}
	data, status := b.move(origin, id, action, token, body)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if status == 200 {
		_ = json.NewEncoder(w).Encode(data)
	} else {
		_, _ = io.WriteString(w, `{"error":"unavailable"}`)
	}
}

// PageKey returns only the content key to an authenticated device. It does
// not convey the bearer ticket needed to use the anonymous public endpoint.
func PageKey(endpoint, link string) (id, key string, err error) {
	fragment, ok := strings.CutPrefix(link, endpoint+"/#")
	part, ticket, split := strings.Cut(fragment, ".")
	material, e := b64.DecodeString(part)
	defer clear(material)
	if !ok || !split || e != nil || len(material) != 32 || !ticketFormat.MatchString(ticket) {
		return "", "", ErrMessage
	}
	digest := sha256.Sum256(material)
	return b64.EncodeToString(digest[:16]), part, nil
}
