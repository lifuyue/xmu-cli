package signweb

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/lifuyue/xmu-cli/internal/checkin"
	"github.com/lifuyue/xmu-cli/internal/relay"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

//go:embed public
var files embed.FS

const cookieName = "__Host-xmucli"

type bucket struct {
	at    time.Time
	count int
}
type Server struct {
	origin    string
	rooms     *relay.Broker
	mu        sync.Mutex
	limits    map[string]bucket
	refreshAt time.Time
	read      func(context.Context) (checkin.State, error)
	refresh   func(context.Context) error
}

func New(origin string, b *relay.Broker) (*Server, error) {
	u, e := url.Parse(origin)
	if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || origin != "https://"+u.Host || b == nil {
		return nil, errors.New("请配置完整的 HTTPS 签到域名")
	}
	return &Server{origin: origin, rooms: b, limits: make(map[string]bucket), read: checkin.ReadState, refresh: checkin.RequestRefresh}, nil
}

// The public entry point must terminate TLS upstream. The daemon only
// listens on a literal loopback address, never a wildcard or resolvable name.
func Run(ctx context.Context, cfg checkin.Settings, listen string) (Rows, error) {
	if cfg.Once {
		return checkin.Run(ctx, cfg)
	}
	addr, e := netip.ParseAddrPort(listen)
	if e != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		return nil, errors.New("签到服务仅允许监听回环地址，例如 127.0.0.1:18173")
	}
	d, e := vault.Open(ctx, "")
	if e != nil {
		return nil, e
	}
	endpoint, token, e := d.Relay()
	d.Close()
	if e != nil {
		return nil, e
	}
	rooms, e := relay.NewBroker(token)
	if e != nil {
		return nil, e
	}
	app, e := New(endpoint, rooms)
	if e != nil {
		return nil, e
	}
	cfg.Broker = rooms
	ln, e := net.Listen("tcp", listen)
	if e != nil {
		return nil, errors.New("无法监听本机签到端口")
	}
	// Do not log request targets, bodies, cookies or forwarded client addresses.
	server := &http.Server{Handler: app, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 18 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	go rooms.Cleanup(run)
	ended := make(chan error, 1)
	go func() {
		err := server.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		ended <- err
		cancel()
	}()
	rows, err := checkin.Run(run, cfg)
	closing, stop := context.WithTimeout(context.Background(), 8*time.Second)
	defer stop()
	if server.Shutdown(closing) != nil {
		_ = server.Close()
	}
	serveErr := <-ended
	if err != nil {
		return nil, err
	}
	return rows, serveErr
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func failure(w http.ResponseWriter, status int, s string) { write(w, status, Row{"error": s}) }
func headers(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "private, no-store, no-transform, max-age=0")
	h.Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; connect-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; frame-ancestors 'none'; form-action 'none'; object-src 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Permissions-Policy", "camera=(self), geolocation=(self), microphone=()")
	h.Set("Strict-Transport-Security", "max-age=31536000")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
}
func (s *Server) permit(r *http.Request, pair bool) bool {
	key := r.Header.Get("CF-Connecting-IP")
	if _, e := netip.ParseAddr(key); e != nil {
		key, _, _ = net.SplitHostPort(r.RemoteAddr)
	}
	maxN := 240
	if pair {
		key = "pair/" + key
		maxN = 12
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if len(s.limits) > 2048 {
		for k, v := range s.limits {
			if now.Sub(v.at) >= time.Minute {
				delete(s.limits, k)
			}
		}
		if _, ok := s.limits[key]; !ok && len(s.limits) > 2048 {
			return false
		}
	}
	v := s.limits[key]
	if now.Sub(v.at) >= time.Minute {
		v = bucket{at: now}
	}
	v.count++
	s.limits[key] = v
	return v.count <= maxN
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	headers(w)
	path := r.URL.Path
	if "https://"+r.Host != s.origin || r.URL.RawQuery != "" || r.URL.RawPath != "" {
		failure(w, 404, "unknown_route")
		return
	}
	if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" && proto != "https" {
		if r.Method == "GET" && path == "/" {
			http.Redirect(w, r, s.origin+"/", http.StatusPermanentRedirect)
			return
		}
		failure(w, 403, "https_required")
		return
	}
	if r.Method == "GET" || r.Method == "HEAD" {
		if path == "/healthz" {
			write(w, 200, Row{"service": "xmucli", "version": 2, "ready": true})
			return
		}
		if path == "/" {
			path = "/index.html"
		}
		typ := map[string]string{"/index.html": "text/html", "/app.css": "text/css", "/app.js": "text/javascript", "/jsQR.min.js": "text/javascript", "/NOTICE.txt": "text/plain"}[path]
		if typ != "" {
			data, e := files.ReadFile("public" + path)
			if e != nil {
				failure(w, 404, "not_found")
				return
			}
			w.Header().Set("Content-Type", typ+"; charset=utf-8")
			if r.Method == "GET" {
				_, _ = w.Write(data)
			}
			return
		}
		if path != "/api/home" || r.Method != "GET" {
			failure(w, 404, "unknown_route")
			return
		}
	} else if r.Method != "POST" {
		failure(w, 405, "method")
		return
	}
	if !s.permit(r, path == "/api/pair") {
		failure(w, 429, "rate_limited")
		return
	}
	origin := r.Header.Get("Origin")
	if origin != "" && origin != s.origin {
		failure(w, 403, "origin")
		return
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		failure(w, 403, "origin")
		return
	}
	if r.Method == "POST" {
		ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
		if ct != "application/json" || r.Header.Get("Content-Encoding") != "" {
			failure(w, 415, "json_only")
			return
		}
	}
	if strings.HasPrefix(path, "/v1/") {
		s.rooms.ServeRoom(w, r, false)
		return
	}
	if r.Header.Get("X-Xmucli") != "device" || r.Method == "POST" && origin != s.origin {
		failure(w, 403, "origin")
		return
	}
	ctx, stop := context.WithTimeout(r.Context(), 8*time.Second)
	defer stop()
	var raw string
	if c, e := r.Cookie(cookieName); e == nil {
		raw = c.Value
	}
	if path == "/api/refresh" || path == "/api/logout" {
		// Reject unrelated payloads before changing any device or scheduler state.
		var empty struct{}
		if !decode(w, r, &empty) {
			return
		}
	}
	if path == "/api/pair" {
		var input struct {
			Code string `json:"code"`
		}
		if !decode(w, r, &input) {
			return
		}
		secret, expires, e := redeem(ctx, input.Code, raw)
		if e != nil {
			if errors.Is(e, errPair) {
				failure(w, 410, "invalid_invite")
			} else {
				failure(w, 503, "unavailable")
			}
			return
		}
		setCookie(w, secret, expires)
		write(w, 200, Row{"ok": true})
		return
	}
	session, e := check(ctx, raw, path == "/api/logout")
	if errors.Is(e, errUnauthorized) {
		if raw != "" {
			setCookie(w, "", time.Unix(1, 0))
		}
		failure(w, 401, "unpaired")
		return
	}
	if e != nil {
		failure(w, 503, "unavailable")
		return
	}
	if strings.HasPrefix(path, "/api/room/") {
		s.rooms.ServeRoom(w, r, true)
		return
	}
	switch path {
	case "/api/logout":
		setCookie(w, "", time.Unix(1, 0))
		write(w, 200, Row{"ok": true})
	case "/api/home":
		if r.Method != "GET" {
			failure(w, 405, "method")
			return
		}
		s.home(ctx, w, session)
	case "/api/open", "/api/share":
		var input struct {
			ID string `json:"id"`
		}
		if !decode(w, r, &input) {
			return
		}
		s.selectRoom(ctx, w, input.ID, path == "/api/share")
	case "/api/refresh":
		s.refreshNow(ctx, w)
	default:
		failure(w, 404, "unknown_route")
	}
}
func setCookie(w http.ResponseWriter, raw string, expires time.Time) {
	age := int(sessionTTL.Seconds())
	if raw == "" {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: raw, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: age, Expires: expires})
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil || dec.Decode(new(any)) != io.EOF {
		failure(w, 400, "invalid_input")
		return false
	}
	return true
}
func (s *Server) refreshNow(ctx context.Context, w http.ResponseWriter) {
	now := time.Now()
	s.mu.Lock()
	if now.Sub(s.refreshAt) < 10*time.Second {
		at := s.refreshAt
		s.mu.Unlock()
		write(w, 202, Row{"requested": at.UnixMilli(), "coalesced": true})
		return
	}
	s.refreshAt = now
	s.mu.Unlock()
	if e := s.refresh(ctx); e != nil {
		s.mu.Lock()
		s.refreshAt = time.Time{}
		s.mu.Unlock()
		failure(w, 503, "unavailable")
		return
	}
	write(w, 202, Row{"requested": now.UnixMilli()})
}
func (s *Server) state(ctx context.Context, w http.ResponseWriter) (checkin.State, bool) {
	st, e := s.read(ctx)
	if e != nil || !st.Online(time.Now()) {
		if os.IsNotExist(e) {
			failure(w, 503, "starting")
		} else {
			failure(w, 503, "offline")
		}
		return st, false
	}
	return st, true
}
