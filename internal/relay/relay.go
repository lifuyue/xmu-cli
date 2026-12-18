// Package relay exchanges single-use encrypted messages with a phone.
// The content key is only sent via a URL fragment, never in an HTTP request.
package relay

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var b64 = base64.RawURLEncoding
var (
	ErrClosed      = errors.New("链接已过期或关闭")
	ErrUnreachable = errors.New("无法连接签到中继")
	ErrMessage     = errors.New("共享输入校验失败，已停止提交")
	ErrToken       = errors.New("中继认证失败，请检查 config relay")
)

type Target struct {
	Count  int    `json:"count,omitempty"`
	Course string `json:"course"`
	Mode   string `json:"mode"`
	Label  string `json:"label,omitempty"`
	Demo   bool   `json:"demo"`
}
type Input struct {
	Code     string   `json:"code,omitempty"`
	QR       string   `json:"qr,omitempty"`
	Lat      *float64 `json:"lat,omitempty"`
	Lon      *float64 `json:"lon,omitempty"`
	Accuracy float64  `json:"accuracy,omitempty"`
}
type Receipt struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}
type Session struct {
	endpoint, token, id string
	key                 []byte
	http                *http.Client
	Expires             time.Time
	Link                string
}
type reply struct {
	Ticket  string `json:"ticket"`
	Expires int64  `json:"expires"`
	Box     string `json:"box"`
	State   string `json:"state"`
}

var ticketFormat = regexp.MustCompile(`^[0-9]{13}\.[a-zA-Z0-9_-]{43}$`)

func Start(ctx context.Context, endpoint, token string, t Target, ttl time.Duration) (*Session, error) {
	return start(ctx, endpoint, token, t, ttl, "start")
}
func Reserve(ctx context.Context, endpoint, token string) (*Session, error) {
	return start(ctx, endpoint, token, Target{}, 2*time.Hour, "reserve")
}
func start(ctx context.Context, endpoint, token string, t Target, ttl time.Duration, action string) (*Session, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.Path != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("无效中继地址")
	}
	if ttl < 30*time.Second || action == "start" && ttl > 5*time.Minute {
		return nil, errors.New("有效期范围为 30s 至 5m")
	}
	s := &Session{endpoint: endpoint, token: token, key: make([]byte, 32), http: &http.Client{
		Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	if _, e := rand.Read(s.key); e != nil {
		return nil, e
	}
	hash := sha256.Sum256(s.key)
	s.id = b64.EncodeToString(hash[:16])
	b, e := s.seal("target", t)
	if e != nil {
		return nil, e
	}
	r, e := s.request(ctx, action, map[string]any{"ttl": int(ttl.Seconds()), "box": b})
	if e != nil {
		return nil, e
	}
	if !ticketFormat.MatchString(r.Ticket) || r.Expires <= 0 {
		return nil, ErrMessage
	}
	s.Expires = time.UnixMilli(r.Expires)
	s.Link = endpoint + "/#" + b64.EncodeToString(s.key) + "." + r.Ticket
	return s, nil
}
func (s *Session) aead() (cipher.AEAD, error) {
	c, e := aes.NewCipher(s.key)
	if e != nil {
		return nil, e
	}
	return cipher.NewGCMWithRandomNonce(c)
}
func (s *Session) aad(kind string) []byte { return []byte("xmucli:v1:" + s.id + ":" + kind) }
func (s *Session) seal(kind string, v any) (string, error) {
	b, e := json.Marshal(v)
	if e != nil {
		return "", e
	}
	a, e := s.aead()
	if e != nil {
		return "", e
	}
	defer clear(b)
	return b64.EncodeToString(a.Seal(nil, nil, b, s.aad(kind))), nil
}
func (s *Session) open(kind, box string, v any) error {
	b, e := b64.DecodeString(box)
	if e != nil {
		return ErrMessage
	}
	a, e := s.aead()
	if e != nil {
		return e
	}
	raw, e := a.Open(nil, nil, b, s.aad(kind))
	if e != nil {
		return ErrMessage
	}
	defer clear(raw)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil || dec.Decode(new(any)) != io.EOF {
		return ErrMessage
	}
	return nil
}
func (s *Session) request(ctx context.Context, action string, data any) (reply, error) {
	var r reply
	b, e := json.Marshal(data)
	if e != nil {
		return r, e
	}
	req, e := http.NewRequestWithContext(ctx, "POST", s.endpoint+"/v1/"+s.id+"/"+action, bytes.NewReader(b))
	if e != nil {
		return r, ErrUnreachable
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	res, e := s.http.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return r, ctx.Err()
		}
		return r, ErrUnreachable
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401, 403:
		return r, ErrToken
	case 404, 409, 410:
		return r, ErrClosed
	case 200:
	default:
		if res.StatusCode >= 500 {
			return r, ErrUnreachable
		}
		return r, fmt.Errorf("中继请求失败 (HTTP %d)", res.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(res.Body, 16384)).Decode(&r) != nil {
		return r, ErrMessage
	}
	return r, nil
}
func (s *Session) Await(ctx context.Context) (Input, error) {
	var in Input
	ctx, cancel := context.WithDeadline(ctx, s.Expires.Add(4*time.Second))
	defer cancel()
	t := time.NewTicker(1100 * time.Millisecond)
	defer t.Stop()
	failures := 0
	for {
		select {
		case <-ctx.Done():
			if ctx.Err() == context.DeadlineExceeded {
				return in, ErrClosed
			}
			return in, ctx.Err()
		case <-t.C:
		}
		r, e := s.request(ctx, "inbox", nil)
		if errors.Is(e, ErrUnreachable) && failures < 3 {
			failures++
			continue
		}
		if e != nil {
			return in, e
		}
		failures = 0
		switch r.State {
		case "open":
			continue
		case "sent":
			e = s.open("input", r.Box, &in)
			return in, e
		default:
			return in, ErrClosed
		}
	}
}
func (s *Session) Complete(ctx context.Context, r Receipt) error {
	b, e := s.seal("receipt", r)
	if e != nil {
		return e
	}
	_, e = s.request(ctx, "finish", map[string]string{"box": b})
	return e
}
func (s *Session) Cancel(ctx context.Context) error {
	_, e := s.request(ctx, "cancel", nil)
	if errors.Is(e, ErrClosed) {
		return nil
	}
	return e
}
func (s *Session) Clear() { clear(s.key); s.token = ""; s.Link = "" }

// Restore only an encrypted, previously issued waiting ticket from the host vault.
func Resume(endpoint, token, link string, expires time.Time) (*Session, error) {
	raw, ok := strings.CutPrefix(link, endpoint+"/#")
	if !ok {
		return nil, ErrMessage
	}
	key, ticket, ok := strings.Cut(raw, ".")
	if !ok || !ticketFormat.MatchString(ticket) {
		return nil, ErrMessage
	}
	material, e := b64.DecodeString(key)
	if e != nil || len(material) != 32 {
		return nil, ErrMessage
	}
	hash := sha256.Sum256(material)
	return &Session{endpoint: endpoint, token: token, id: b64.EncodeToString(hash[:16]), key: material, Link: link, Expires: expires, http: &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

type Choice struct {
	Link     string `json:"-"`
	Fragment string `json:"fragment"`
	Course   string `json:"course"`
	Mode     string `json:"mode"`
	ID       int    `json:"id"`
	Expires  int64  `json:"expires"`
}

func (s *Session) Forward(ctx context.Context, links []Choice) error {
	if len(links) == 0 || len(links) > 16 {
		return ErrMessage
	}
	var expires int64
	for i, entry := range links {
		fragment, ok := strings.CutPrefix(entry.Link, s.endpoint+"/#")
		if !ok || s.Link == entry.Link {
			return ErrMessage
		}
		links[i].Fragment = fragment
		expires = max(expires, entry.Expires)
	}
	data, e := s.seal("handoff", links)
	if e != nil {
		return e
	}
	_, e = s.request(ctx, "handoff", map[string]any{"box": data, "expires": expires})
	return e
}
