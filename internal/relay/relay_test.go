package relay

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRoomCiphertextIsolation(t *testing.T) {
	s := Session{id: "first", key: make([]byte, 32)}
	encoded, e := s.seal("input", Input{Code: "0012"})
	if e != nil {
		t.Fatal(e)
	}
	var v Input
	if s.open("input", encoded, &v) != nil || v.Code != "0012" {
		t.Fatal("unable to decode")
	}
	second, e := s.seal("input", v)
	if e != nil || second == encoded {
		t.Fatal("same IV")
	}
	if s.open("target", encoded, &v) == nil {
		t.Fatal("replayed in another direction")
	}
	s.id = "second"
	if s.open("input", encoded, &v) == nil {
		t.Fatal("replayed in another room")
	}
	s.id = "first"
	b, _ := b64.DecodeString(encoded)
	b[len(b)-1] ^= 1
	if s.open("input", b64.EncodeToString(b), &v) == nil {
		t.Fatal("tampering accepted")
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestCreateAndCancel(t *testing.T) {
	before := http.DefaultTransport
	defer func() { http.DefaultTransport = before }()
	canceled := false
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != "relay.invalid" || r.URL.Fragment != "" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer host" {
			t.Fatal("bad host request")
		}
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "course label") {
			t.Fatal("leaked course name")
		}
		body := reply{Ticket: "1888888888888." + strings.Repeat("A", 43), Expires: time.Now().Add(time.Minute).UnixMilli()}
		if strings.HasSuffix(r.URL.Path, "/cancel") {
			canceled = true
		}
		b, _ := json.Marshal(body)
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
	})
	for _, bad := range []string{"http://relay.invalid", "https://relay.invalid/a", "https://user@relay.invalid", "https://relay.invalid?x=1"} {
		if _, e := Start(t.Context(), bad, "host", Target{}, time.Minute); e == nil {
			t.Fatal("bad URL accepted")
		}
	}
	s, e := Start(t.Context(), "https://relay.invalid", "host", Target{Mode: "qr", Course: "course label"}, time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	digest := sha256.Sum256(s.key)
	if s.id != b64.EncodeToString(digest[:16]) || !strings.HasPrefix(s.Link, "https://relay.invalid/#"+b64.EncodeToString(s.key)+".") {
		t.Fatal("bad link")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = s.Await(ctx); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if e = s.Cancel(t.Context()); e != nil || !canceled {
		t.Fatal("not revoked", e)
	}
	s.Clear()
	if s.Link != "" || s.token != "" {
		t.Fatal("not cleared")
	}
}
