// Package checkin coordinates authorized profiles without sharing their sessions.
package checkin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/gofrs/flock"

	"github.com/lifuyue/xmu-cli/internal/auth"
	"github.com/lifuyue/xmu-cli/internal/school"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

type Row = school.Row
type Rows = school.Rows

var ErrChanged = errors.New("账号或参与范围已变更，本次操作已停止")
var ErrPartial = errors.New("部分档案未确认，请核对逐人回执，勿重复提交")
var ErrNoMembers = errors.New("没有参与共享的档案，可用 --self 只处理本人")
var ErrMissing = errors.New("当前没有可参与的匹配签到，请用 xmucli sign list 核对")
var ErrAmbiguous = errors.New("有多场签到符合条件，请用 xmucli sign list 查看并指定 --id")

// Member is a frozen reference. A login or a change of identity invalidates it.
type Member struct {
	Name     string
	Key      string `json:"-"`
	identity [32]byte
	self     bool
}

func (m Member) matches(d *vault.DB) bool {
	p := d.Profile()
	return p != nil && p.Key.ID == m.Key && sha256.Sum256([]byte(p.Username)) == m.identity && (!p.Solo || m.self)
}
func Members(ctx context.Context, profile string, self bool) ([]Member, error) {
	d, e := vault.Open(ctx, profile)
	if e != nil {
		return nil, e
	}
	defer d.Close()
	keys := []string{}
	if self {
		keys = append(keys, d.Name)
	} else {
		for name := range d.Config.Profiles {
			keys = append(keys, name)
		}
		sort.Strings(keys)
	}
	seen := map[string]bool{}
	members := []Member{}
	for _, k := range keys {
		p := d.Config.Profiles[k]
		if p == nil || !self && p.Solo || seen[p.Username] {
			continue
		}
		seen[p.Username] = true
		members = append(members, Member{k, p.Key.ID, sha256.Sum256([]byte(p.Username)), self})
	}
	if len(members) == 0 {
		if len(d.Config.Profiles) == 0 || self {
			return nil, vault.ErrLogin
		}
		return nil, ErrNoMembers
	}
	return members, nil
}

type Manager struct {
	mu    sync.Mutex
	slots map[string]*slot
}
type slot struct {
	mu      sync.Mutex
	client  *auth.Client
	version [32]byte
}

func (m *Manager) slotFor(p Member) *slot {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.slots == nil {
		m.slots = make(map[string]*slot)
	}
	s := m.slots[p.Name]
	if s == nil {
		s = &slot{}
		m.slots[p.Name] = s
	}
	return s
}
func (p Member) open(ctx context.Context) (*vault.DB, error) {
	d, e := vault.Open(ctx, p.Name)
	if e != nil {
		return nil, e
	}
	if !p.matches(d) {
		d.Close()
		return nil, ErrChanged
	}
	return d, nil
}
func fatal(e error) bool {
	return errors.Is(e, auth.ErrRejected) || errors.Is(e, auth.ErrChallenge) || errors.Is(e, auth.ErrIdentity)
}

// run holds one account lock, never the configuration lock, during network I/O.
// Different members may run concurrently. An external login invalidates the cached jar.
func (m *Manager) run(ctx context.Context, p Member, fn func(*school.Hub) error) error {
	s := m.slotFor(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	root, e := vault.Home()
	if e != nil {
		return e
	}
	l := flock.New(filepath.Join(root, fmt.Sprintf(".sign-%x.lock", p.identity[:12])), flock.SetPermissions(0600))
	wait, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if ok, err := l.TryLockContext(wait, 80*time.Millisecond); err != nil || !ok {
		return errors.New("此账号正在处理签到，请稍后核对")
	}
	defer l.Unlock()
	d, e := p.open(ctx)
	if e != nil {
		return e
	}
	prof := *d.Profile()
	raw, e := d.ReadPrivate("session")
	d.Close()
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	defer clear(raw)
	ver := version(p, prof.Blocked, raw)
	if s.client == nil || s.version != ver {
		var get auth.Secret
		if !prof.Blocked && prof.Password != "" {
			get = func() ([]byte, error) {
				db, err := p.open(context.Background())
				if err != nil {
					return nil, err
				}
				defer db.Close()
				if db.Profile().Blocked {
					return nil, auth.ErrExpired
				}
				return db.Password()
			}
		}
		s.client = auth.New(prof.Username, get, raw)
		s.version = ver
	}
	h := school.New(ctx, s.client)
	h.Profile = p.Name
	h.Device = prof.Device
	if prof.Location != nil {
		h.Location = &[2]float64{prof.Location.Lat, prof.Location.Lon}
	}
	err := fn(h)
	updated, se := s.client.Snapshot()
	defer clear(updated)
	if err != nil {
		s.client = nil
	}
	// Session persistence cannot turn a verified receipt into a failed submission.
	if se == nil && (!bytes.Equal(raw, updated) || fatal(err)) {
		db, de := p.open(context.Background())
		if de == nil {
			defer db.Close()
			if fatal(err) {
				db.Profile().Blocked = true
				_ = db.Save()
			}
			saved, readErr := db.ReadPrivate("session")
			defer clear(saved)
			if !fatal(err) && (readErr == nil || os.IsNotExist(readErr)) && bytes.Equal(raw, saved) && db.WritePrivate("session", updated) == nil {
				s.version = version(p, prof.Blocked, updated)
			} else {
				s.client = nil
			}
		} else {
			s.client = nil
		}
	}
	return err
}

func version(m Member, blocked bool, raw []byte) [32]byte {
	h := sha256.New()
	h.Write([]byte(m.Key))
	h.Write(raw)
	if blocked {
		h.Write([]byte("paused"))
	}
	return [32]byte(h.Sum(nil))
}

func bounded(n int, f func(i int)) {
	if n == 0 {
		return
	}
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(4, n) {
		wg.Go(func() {
			for i := range jobs {
				f(i)
			}
		})
	}
	for i := range n {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
}

type Observation struct {
	Member Member
	Rows   Rows
	Err    error
}

func (m *Manager) Observe(ctx context.Context, people []Member, course string, id int) []Observation {
	obs := make([]Observation, len(people))
	bounded(len(people), func(i int) {
		v := &obs[i]
		v.Member = people[i]
		v.Err = m.run(ctx, v.Member, func(h *school.Hub) error {
			var e error
			v.Rows, e = h.SignCandidates(course, id)
			if e == nil {
				reconcileHistory(ctx, v.Member, v.Rows)
			}
			return e
		})
	})
	return obs
}
func (m *Manager) Schedule(ctx context.Context, p Member) (Rows, error) {
	var rows Rows
	err := m.run(ctx, p, func(h *school.Hub) error { var e error; rows, e = h.Schedule("", ""); return e })
	return rows, err
}
func Reason(e error) string {
	switch {
	case e == nil:
		return ""
	case errors.Is(e, ErrChanged):
		return "profile_changed"
	case fatal(e) || errors.Is(e, auth.ErrExpired) || errors.Is(e, auth.ErrConflict) || errors.Is(e, vault.ErrLocked):
		return "auth_required"
	case errors.Is(e, auth.ErrRate):
		return "rate_limited"
	case errors.Is(e, auth.ErrNetwork) || errors.Is(e, context.DeadlineExceeded):
		return "network"
	case errors.Is(e, auth.ErrDenied):
		return "denied"
	case errors.Is(e, school.ErrUnverified):
		return "unverified"
	case errors.Is(e, context.Canceled):
		return "cancelled"
	}
	return "unavailable"
}
