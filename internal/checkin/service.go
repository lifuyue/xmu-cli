package checkin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/gofrs/flock"

	"github.com/lifuyue/xmu-cli/internal/relay"
	"github.com/lifuyue/xmu-cli/internal/school"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

type Window struct{ Start, End time.Time }

func Windows(rows Rows, pad time.Duration) []Window {
	in := []Window{}
	for _, r := range rows {
		a, b := school.ParseTime(r["start"]), school.ParseTime(r["end"])
		if a.IsZero() || !b.After(a) || b.Sub(a) > 24*time.Hour {
			continue
		}
		in = append(in, Window{a.Add(-pad), b.Add(pad)})
	}
	sort.Slice(in, func(i, j int) bool { return in[i].Start.Before(in[j].Start) })
	out := []Window{}
	for _, w := range in {
		if len(out) == 0 || w.Start.After(out[len(out)-1].End) {
			out = append(out, w)
			continue
		}
		if w.End.After(out[len(out)-1].End) {
			out[len(out)-1].End = w.End
		}
	}
	return out
}
func current(w []Window, t time.Time) (bool, time.Time) {
	for _, r := range w {
		if t.Before(r.Start) {
			return false, r.Start
		}
		if t.Before(r.End) {
			return true, r.End
		}
	}
	return false, time.Time{}
}
func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(school.China).Format(time.RFC3339)
}

type Settings struct {
	Broker                      *relay.Broker
	Interval, Pad, TTL, Refresh time.Duration
	Once                        bool
}

func (c Settings) Validate() error {
	if c.Interval < 10*time.Second || c.Interval > 5*time.Minute {
		return errors.New("检查间隔应在 10s 到 5m 之间")
	}
	if c.Pad < 0 || c.Pad > time.Hour {
		return errors.New("课前后缓冲应在 0 到 1h 之间")
	}
	if c.Refresh < 30*time.Minute || c.Refresh > 24*time.Hour {
		return errors.New("课表刷新间隔应在 30m 到 24h 之间")
	}
	if c.TTL < 30*time.Second || c.TTL > 5*time.Minute {
		return errors.New("链接有效期应在 30s 到 5m 之间")
	}
	return nil
}

type State struct {
	Refreshed  time.Time `json:"refreshed"`
	Heartbeat  time.Time `json:"heartbeat"`
	Running    bool      `json:"running"`
	Accounts   Rows      `json:"accounts"`
	Links      Rows      `json:"links"`
	Last       Rows      `json:"last"`
	RelayError string    `json:"relay_error,omitempty"`
	Generation string    `json:"generation"`
}

func (s State) Online(now time.Time) bool {
	return s.Running && now.Sub(s.Heartbeat) >= 0 && now.Sub(s.Heartbeat) < 2*time.Minute
}
func ReadState(ctx context.Context) (State, error) {
	var s State
	d, e := vault.Open(ctx, "")
	if e != nil {
		return s, e
	}
	defer d.Close()
	b, e := d.ReadService()
	if e != nil {
		return s, e
	}
	defer clear(b)
	if json.Unmarshal(b, &s) != nil {
		return s, errors.New("服务状态格式异常")
	}
	return s, nil
}
func RequestRefresh(ctx context.Context) error {
	d, e := vault.Open(ctx, "")
	if e != nil {
		return e
	}
	defer d.Close()
	return vault.Atomic(filepath.Join(d.Dir, ".refresh"), []byte("refresh"))
}

type track struct {
	member                              Member
	schedule                            []Window
	calendarAt, pollAt, last, calLoaded time.Time
	checks, failures                    int
	calendarError, queryError           string
}
type item struct {
	ready    Row
	stop     context.CancelFunc
	plan     Plan
	withdraw func() bool
}

func (j *item) retire() bool {
	if j.withdraw != nil && !j.withdraw() {
		return false
	}
	j.stop()
	return true
}

type completed struct {
	key   string
	job   *item
	batch Batch
}
type backend interface {
	Schedule(context.Context, Member) (Rows, error)
	Observe(context.Context, []Member, string, int) []Observation
}
type engine struct {
	config   Settings
	manager  backend
	people   map[string]*track
	live     map[string]*item
	seen     map[string]time.Time
	snapshot State
	open     func(context.Context, Plan) (*item, error)
}

func newEngine(cfg Settings, m backend) *engine {
	return &engine{config: cfg, manager: m, people: map[string]*track{}, live: map[string]*item{}, seen: map[string]time.Time{}, snapshot: State{Generation: fmt.Sprint(time.Now().UnixNano())}}
}
func (s *engine) finish(ev completed, now time.Time) {
	if s.live[ev.key] != ev.job {
		return
	}
	ev.job.stop()
	delete(s.live, ev.key)
	if errors.Is(ev.batch.Err, relay.ErrClosed) || errors.Is(ev.batch.Err, context.Canceled) {
		// An unused guest link is not an attendance result. Rediscover a
		// still-open class at the next scheduled observation with a new key.
		delete(s.seen, ev.key)
		return
	}
	result := ev.job.plan.Summary()
	details := Rows{}
	for i, row := range ev.batch.Rows {
		if i >= len(ev.job.plan.People) {
			break
		}
		p := ev.job.plan.People[i]
		details = append(details, Row{"profile": p.Name, "binding": p.Key, "status": row["status"], "verified": row["verified"] == true})
	}
	result["details"] = details
	result["at"] = stamp(now)
	result["confirmed"] = ev.batch.Confirmed
	result["failed"] = ev.batch.Failed
	result["status"] = Reason(ev.batch.Err)
	if ev.batch.Err == nil {
		result["status"] = "verified"
	} else if len(ev.batch.Rows) == 0 {
		result["status"] = "closed"
	}
	s.snapshot.Last = append(Rows{result}, s.snapshot.Last...)
	if len(s.snapshot.Last) > 20 {
		s.snapshot.Last = s.snapshot.Last[:20]
	}
}
func (s *engine) tick(ctx context.Context, people []Member, now time.Time, force bool) {
	cfg := s.config
	byName := map[string]*track{}
	var calendars []*track
	for _, p := range people {
		st := s.people[p.Name]
		if st == nil || st.member != p {
			st = &track{member: p}
		}
		byName[p.Name] = st
		if !now.Before(st.calendarAt) {
			calendars = append(calendars, st)
		}
	}
	s.people = byName
	for k, job := range s.live {
		for _, member := range job.plan.People {
			st := s.people[member.Name]
			if st == nil || st.member != member {
				if !job.retire() {
					break
				}
				delete(s.live, k)
				delete(s.seen, k)
				break
			}
		}
	}
	bounded(len(calendars), func(i int) {
		st := calendars[i]
		wctx, cancel := context.WithTimeout(ctx, 32*time.Second)
		defer cancel()
		rows, e := s.manager.Schedule(wctx, st.member)
		windows := Windows(rows, cfg.Pad)
		if e == nil && len(rows) > 0 && len(windows) == 0 {
			e = errors.New("无有效日期")
		}
		st.calendarError = Reason(e)
		if e != nil {
			st.calendarAt = now.Add(15 * time.Minute)
			if now.Sub(st.calLoaded) > 24*time.Hour {
				st.schedule = nil
			}
			return
		}
		st.schedule = windows
		st.calLoaded = now
		st.calendarAt = now.Add(cfg.Refresh)
	})
	due := []Member{}
	idle := []Member{}
	for _, p := range people {
		st := s.people[p.Name]
		on, _ := current(st.schedule, now)
		backoff := st.queryError != "" && now.Before(st.pollAt)
		if force && !backoff || st.last.IsZero() || on && !now.Before(st.pollAt) {
			due = append(due, p)
		} else if st.queryError == "" {
			idle = append(idle, p)
		}
	}
	for k, t := range s.seen {
		if now.Sub(t) > 24*time.Hour || force && s.live[k] == nil {
			delete(s.seen, k)
		}
	}
	if len(due) > 0 {
		observe := func(ps []Member) []Observation {
			c, cancel := context.WithTimeout(ctx, 25*time.Second)
			defer cancel()
			rows := s.manager.Observe(c, ps, "", 0)
			for _, v := range rows {
				st := s.people[v.Member.Name]
				st.last = now
				st.checks++
				st.queryError = Reason(v.Err)
				delay := cfg.Interval
				if v.Err != nil {
					st.failures++
					delay = min(10*time.Minute, delay<<min(st.failures, 6))
					if st.queryError == "auth_required" {
						delay = 30 * time.Minute
					}
					if st.queryError == "rate_limited" {
						delay = max(delay, 2*time.Minute)
					}
				} else {
					st.failures = 0
				}
				st.pollAt = now.Add(delay)
			}
			return rows
		}
		observed := observe(due)
		plans := Plans(observed, "")
		// Initial discovery or a newly eligible participant can change the
		// roster. Include other profiles once, even without a matching timetable.
		checkOthers := false
		for _, p := range plans {
			existing := s.live[p.Key()]
			if existing == nil {
				_, seen := s.seen[p.Key()]
				if !seen {
					checkOthers = true
					break
				}
				continue
			}
			if slices.ContainsFunc(p.People, func(person Member) bool {
				return !slices.Contains(existing.plan.People, person)
			}) {
				checkOthers = true
				break
			}
		}
		if checkOthers && len(idle) > 0 && !cfg.Once {
			observed = append(observed, observe(idle)...)
			plans = Plans(observed, "")
		}
		available := map[string]bool{}
		checked := map[string]bool{}
		for _, v := range observed {
			if v.Err != nil {
				continue
			}
			checked[v.Member.Name] = true
			for _, r := range v.Rows {
				if r["active"] == true && r["signed"] != true {
					available[From(r).Key()] = true
				}
			}
		}
		for key, job := range s.live {
			checkedAll := true
			for _, p := range job.plan.People {
				if !checked[p.Name] {
					checkedAll = false
				}
			}
			if checkedAll && !available[key] && job.retire() {
				delete(s.live, key)
				delete(s.seen, key)
			}
		}
		if !cfg.Once && s.open != nil {
			// Rebuild a room on a complete observation if an authorised
			// participant has joined or left. Never expand a published link.
			for _, p := range plans {
				job := s.live[p.Key()]
				if job == nil {
					continue
				}
				complete := true
				for _, old := range job.plan.People {
					if !checked[old.Name] {
						complete = false
					}
				}
				if complete && !slices.Equal(job.plan.People, p.People) && job.retire() {
					delete(s.live, p.Key())
					delete(s.seen, p.Key())
				}
			}
			for _, p := range plans {
				k := p.Key()
				if s.live[k] != nil || !s.seen[k].IsZero() || ctx.Err() != nil {
					continue
				}
				job, e := s.open(ctx, p)
				if e != nil {
					s.snapshot.RelayError = "relay_unavailable"
					continue
				}
				s.live[k] = job
				s.seen[k] = now
				s.snapshot.RelayError = ""
			}
		}
	}
	if force {
		s.snapshot.Refreshed = time.Now().UTC()
	}
	s.snapshot.Accounts = Rows{}
	for _, p := range people {
		st := s.people[p.Name]
		on, next := current(st.schedule, now)
		state := "idle"
		if on {
			state = "watching"
		}
		if st.calendarError != "" {
			state = "calendar_error"
		}
		if st.queryError != "" {
			state = st.queryError
		}
		s.snapshot.Accounts = append(s.snapshot.Accounts, Row{"profile": p.Name, "status": state, "window": on, "boundary": stamp(next), "last_check": stamp(st.last), "checks": st.checks, "calendar": stamp(st.calLoaded), "calendar_error": st.calendarError, "windows": len(st.schedule), "interval": cfg.Interval.String()})
	}
}

func (s *engine) persist(ctx context.Context, active bool, relayKey string) error {
	now := time.Now()
	snap := &s.snapshot
	snap.Running = active
	snap.Heartbeat = now.UTC()
	snap.Links = Rows{}
	for _, job := range s.live {
		if active && school.ParseTime(job.ready["expires"]).After(now) {
			snap.Links = append(snap.Links, job.ready)
		}
	}
	sort.Slice(snap.Links, func(i, j int) bool { return school.Int(snap.Links[i]["id"]) < school.Int(snap.Links[j]["id"]) })
	b, e := json.Marshal(snap)
	if e != nil {
		return e
	}
	defer clear(b)
	d, e := vault.Open(ctx, "")
	if e != nil {
		return e
	}
	defer d.Close()
	if d.Config.Relay == nil || d.Config.Relay.Key.ID != relayKey {
		return errors.New("中继配置变更，请重启服务")
	}
	return d.WriteService(b)
}

func Run(ctx context.Context, cfg Settings) (Rows, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	m := &Manager{}
	s := newEngine(cfg, m)
	if cfg.Once {
		people, e := Members(ctx, "", false)
		if e != nil {
			return nil, e
		}
		s.tick(ctx, people, time.Now(), true)
		return s.snapshot.Accounts, nil
	}
	d, e := vault.Open(ctx, "")
	if e != nil {
		return nil, e
	}
	endpoint, token, e := d.Relay()
	dir := d.Dir
	d.Close()
	if e != nil {
		return nil, e
	}
	key := d.Config.Relay.Key.ID
	lock := flock.New(filepath.Join(dir, ".serve.lock"), flock.SetPermissions(0600))
	if ok, e := lock.TryLock(); e != nil || !ok {
		return nil, errors.New("此配置已有服务在运行")
	}
	defer lock.Unlock()
	// Restore aggregate receipts only. Old room keys and URLs must never be
	// republished by a new process, as the old listener no longer exists.
	if old, err := ReadState(ctx); err == nil {
		for _, r := range old.Last {
			if time.Since(school.ParseTime(r["at"])) < 30*24*time.Hour {
				s.snapshot.Last = append(s.snapshot.Last, r)
			}
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	events := make(chan completed)
	var wg sync.WaitGroup
	s.open = func(parent context.Context, p Plan) (*item, error) {
		room, e := start(parent, endpoint, token, p, cfg.TTL, cfg.Broker)
		if e != nil {
			return nil, e
		}
		wait, closeRoom := context.WithCancel(parent)
		job := &item{ready: room.Ready(), stop: closeRoom, plan: p}
		if cfg.Broker != nil {
			job.withdraw = room.Session.WithdrawOpen
		}
		wg.Go(func() {
			b := room.Wait(wait, m)
			select {
			case events <- completed{p.Key(), job, b}:
			case <-ctx.Done():
			}
		})
		return job, nil
	}
	defer func() { cancel(); wg.Wait(); _ = s.persist(context.Background(), false, key) }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var saved, check time.Time
	var lastChecks int
	var priorWindow bool
	for {
		now := time.Now().Truncate(time.Second)
		changed := false
		force := os.Remove(filepath.Join(dir, ".refresh")) == nil
		if force || !now.Before(check) {
			people, e := Members(ctx, "", false)
			if e != nil && !errors.Is(e, vault.ErrLogin) && ctx.Err() == nil {
				// An explicit opt-out of every account is a normal idle state.
				if !errors.Is(e, ErrNoMembers) {
					return nil, e
				}
			}
			s.tick(ctx, people, now, force)
			check = now.Add(5 * time.Second)
			for _, st := range s.people {
				active, edge := current(st.schedule, now)
				if active && st.pollAt.Before(check) {
					check = st.pollAt
				}
				if !edge.IsZero() && edge.Before(check) {
					check = edge
				}
			}
			checks := 0
			watching := false
			for _, st := range s.people {
				checks += st.checks
				on, _ := current(st.schedule, now)
				watching = watching || on
			}
			changed = len(s.live) != len(s.snapshot.Links) || force || checks != lastChecks || watching != priorWindow
			priorWindow = watching
			lastChecks = checks
		}
		if ctx.Err() != nil {
			return nil, nil
		}
		if changed || time.Since(saved) >= 45*time.Second {
			if e = s.persist(ctx, true, key); e != nil {
				return nil, e
			}
			saved = time.Now()

		}
		select {
		case <-ctx.Done():
			return nil, nil
		case <-tick.C:
		case ev := <-events:
			s.finish(ev, time.Now())
			saved = time.Time{}
		}
	}
}
