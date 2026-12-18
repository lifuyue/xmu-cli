package checkin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"

	"github.com/lifuyue/xmu-cli/internal/relay"
	"github.com/lifuyue/xmu-cli/internal/school"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

type reservation struct {
	URL       string    `json:"url"`
	Expires   time.Time `json:"expires"`
	Forwarded bool      `json:"forwarded"`
}

func (r reservation) ready() Row {
	return Row{"event": "waiting", "type": "waiting", "course": "等待下一场", "expires": stamp(r.Expires), "url": r.URL}
}

// queue is serialized independently of the profile lock. A ticket routes to
// one actual room, and cannot carry an answer or subscribe to future rooms.
func queue(ctx context.Context, fn func(*reservation, string, string) error) error {
	dir, e := vault.Home()
	if e != nil {
		return e
	}
	lock := flock.New(filepath.Join(dir, ".next.lock"), flock.SetPermissions(0600))
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if ok, err := lock.TryLockContext(wait, 80*time.Millisecond); err != nil || !ok {
		return errors.New("等待链接正在更新")
	}
	defer lock.Unlock()
	d, e := vault.Open(ctx, "")
	if e != nil {
		return e
	}
	b, er := d.ReadNext()
	defer clear(b)
	endpoint, token, e := d.Relay()
	d.Close()
	if e != nil {
		return e
	}
	var r reservation
	if er == nil {
		if json.Unmarshal(b, &r) != nil {
			return errors.New("等待链接状态异常")
		}
	} else if !os.IsNotExist(er) && !errors.Is(er, vault.ErrLocked) {
		return er
	}
	previous := r
	if time.Now().After(r.Expires) {
		r = reservation{}
	}
	if e = fn(&r, endpoint, token); e != nil {
		return e
	}
	if r == previous {
		return nil
	}
	d, e = vault.Open(ctx, "")
	if e != nil {
		return e
	}
	defer d.Close()
	origin, credential, e := d.Relay()
	if e != nil || origin != endpoint || token != credential {
		return ErrChanged
	}
	data, e := json.Marshal(r)
	if e != nil {
		return e
	}
	defer clear(data)
	return d.WriteNext(data)
}
func Next(ctx context.Context) (Rows, error) {
	st, e := ReadState(ctx)
	if e != nil || !st.Online(time.Now()) {
		return nil, errors.New("常驻服务不可用，请先检查状态")
	}
	active := school.Select(st.Links, func(r Row) bool { return school.ParseTime(r["expires"]).After(time.Now()) })
	if len(active) > 0 {
		return active, nil
	}
	var result Row
	e = queue(ctx, func(r *reservation, endpoint, token string) error {
		if r.URL == "" || r.Forwarded {
			s, e := relay.Reserve(ctx, endpoint, token)
			if e != nil {
				return e
			}
			defer s.Clear()
			*r = reservation{URL: s.Link, Expires: s.Expires}
		}
		result = r.ready()
		return nil
	})
	if e != nil {
		return nil, e
	}
	return Rows{result}, nil
}
func Revoke(ctx context.Context) error {
	return queue(ctx, func(r *reservation, endpoint, token string) error {
		if r.URL == "" {
			return nil
		}
		s, e := relay.Resume(endpoint, token, r.URL, r.Expires)
		if e != nil {
			return e
		}
		defer s.Clear()
		if e = s.Cancel(ctx); e != nil {
			return e
		}
		*r = reservation{}
		return nil
	})
}
func routeWaiting(ctx context.Context, ready Rows) error {
	return queue(ctx, func(r *reservation, endpoint, token string) error {
		if r.URL == "" || r.Forwarded {
			return nil
		}
		s, e := relay.Resume(endpoint, token, r.URL, r.Expires)
		if e != nil {
			return e
		}
		defer s.Clear()
		var expires time.Time
		var choices []relay.Choice
		for _, v := range ready {
			t := school.ParseTime(v["expires"])
			if t.After(expires) {
				expires = t
			}
			choices = append(choices, relay.Choice{Link: school.Str(v["url"]), Course: school.Str(v["course"]), ID: school.Int(v["id"]), Mode: school.Str(v["type"]), Expires: t.UnixMilli()})
		}
		if e = s.Forward(ctx, choices); e != nil {
			if errors.Is(e, relay.ErrClosed) {
				*r = reservation{}
				return nil
			}
			return e
		}
		r.Forwarded = true
		if expires.Before(r.Expires) {
			r.Expires = expires
		}
		return nil
	})
}
