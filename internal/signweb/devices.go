// Package signweb exposes a small, sign-only HTTPS application through a
// loopback listener. Operations that enrol profiles and pair new devices
// remain local to the administrator's CLI.
package signweb

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/lifuyue/xmu-cli/internal/school"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

const (
	inviteTTL  = 10 * time.Minute
	sessionTTL = 90 * 24 * time.Hour
	maxDevices = 16
)

var (
	errUnauthorized = errors.New("设备会话不存在、已撤销或已过期")
	errPair         = errors.New("配对链接无效、已使用或已过期")
	deviceID        = regexp.MustCompile(`^[a-f0-9]{12}$`)
)

type deviceRecord struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Hash    [32]byte  `json:"hash"`
	Until   time.Time `json:"until"`
	Created time.Time `json:"created"`
	Seen    time.Time `json:"seen"`
	Paired  bool      `json:"paired"`
}
type registry struct {
	Records []deviceRecord `json:"records"`
	changed bool
}
type Row = school.Row
type Rows = school.Rows

var raw64 = base64.RawURLEncoding

func token() string {
	var seed [32]byte
	_, _ = rand.Read(seed[:])
	defer clear(seed[:])
	return raw64.EncodeToString(seed[:])
}
func validCode(code string) bool {
	if len(code) != 43 {
		return false
	}
	v, e := raw64.Strict().DecodeString(code)
	defer clear(v)
	return e == nil && len(v) == 32
}
func digest(raw string, paired bool) [32]byte {
	if paired {
		return sha256.Sum256([]byte("device:" + raw))
	}
	return sha256.Sum256([]byte("invite:" + raw))
}
func (reg *registry) index(raw string, paired bool) int {
	got := digest(raw, paired)
	for i, v := range reg.Records {
		if v.Paired == paired && subtle.ConstantTimeCompare(v.Hash[:], got[:]) == 1 {
			return i
		}
	}
	return -1
}

// Serialize token redemption and revocation with the vault's cross-process lock.
// Only hashes are persisted, under a purpose distinct from profile credentials.
func withRegistry(ctx context.Context, fn func(*registry, string, time.Time) error) error {
	d, e := vault.Open(ctx, "")
	if e != nil {
		return e
	}
	defer d.Close()
	if d.Config.Relay == nil {
		return errors.New("尚未配置签到服务地址")
	}
	b, e := d.ReadDevices()
	defer clear(b)
	var reg registry
	if e == nil {
		if json.Unmarshal(b, &reg) != nil || len(reg.Records) > maxDevices {
			return vault.ErrLocked
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	now := time.Now().UTC()
	n := len(reg.Records)
	reg.Records = slices.DeleteFunc(reg.Records, func(v deviceRecord) bool { return !v.Until.After(now) })
	reg.changed = len(reg.Records) != n
	if e = fn(&reg, d.Config.Relay.URL, now); e != nil {
		return e
	}
	if !reg.changed {
		return nil
	}
	data, e := json.Marshal(reg)
	if e != nil {
		return e
	}
	defer clear(data)
	return d.WriteDevices(data)
}

func Invite(ctx context.Context, name string) (Rows, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "我的手机"
	}
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > 32 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, errors.New("设备名须为 1 到 32 个可见字符")
	}
	var rows Rows
	e := withRegistry(ctx, func(r *registry, endpoint string, now time.Time) error {
		if len(r.Records) >= maxDevices {
			return errors.New("设备和待配对邀请已达 16 个，请先撤销旧设备")
		}
		var id [6]byte
		_, _ = rand.Read(id[:])
		raw := token()
		entry := deviceRecord{ID: hex.EncodeToString(id[:]), Name: name, Created: now, Until: now.Add(inviteTTL), Hash: digest(raw, false)}
		r.Records = append(r.Records, entry)
		r.changed = true
		rows = Rows{{"name": name, "device_id": entry.ID, "url": endpoint + "/#pair." + raw, "expires": entry.Until.In(school.China).Format(time.RFC3339), "type": "pair", "course": "配对 " + name}}
		return nil
	})
	return rows, e
}
func Devices(ctx context.Context) (Rows, error) {
	rows := Rows{}
	e := withRegistry(ctx, func(r *registry, _ string, _ time.Time) error {
		for _, entry := range r.Records {
			v := Row{"device_id": entry.ID, "name": entry.Name, "status": "invited", "expires": entry.Until.In(school.China).Format(time.RFC3339)}
			if entry.Paired {
				v["status"] = "paired"
				v["last_seen"] = entry.Seen.In(school.China).Format(time.RFC3339)
			}
			rows = append(rows, v)
		}
		return nil
	})
	return rows, e
}
func Revoke(ctx context.Context, id string) (Rows, error) {
	if !deviceID.MatchString(id) {
		return nil, errors.New("请指定 sign devices 列出的设备 ID")
	}
	removed := false
	e := withRegistry(ctx, func(r *registry, _ string, _ time.Time) error {
		n := len(r.Records)
		r.Records = slices.DeleteFunc(r.Records, func(d deviceRecord) bool { return d.ID == id })
		removed = len(r.Records) != n
		r.changed = r.changed || removed
		return nil
	})
	return Rows{{"device_id": id, "removed": removed}}, e
}
func redeem(ctx context.Context, code, old string) (string, time.Time, error) {
	if !validCode(code) {
		return "", time.Time{}, errPair
	}
	var raw string
	var expires time.Time
	e := withRegistry(ctx, func(r *registry, _ string, now time.Time) error {
		i := r.index(code, false)
		if i < 0 {
			return errPair
		}
		v := &r.Records[i]
		raw = token()
		expires = now.Add(sessionTTL)
		v.Paired, v.Hash, v.Seen, v.Until = true, digest(raw, true), now, expires
		// A fresh pairing in this browser supersedes its old session.
		if prior := r.index(old, true); prior >= 0 {
			r.Records = slices.Delete(r.Records, prior, prior+1)
		}
		r.changed = true
		return nil
	})
	return raw, expires, e
}
func check(ctx context.Context, raw string, logout bool) (deviceRecord, error) {
	var d deviceRecord
	if !validCode(raw) {
		return d, errUnauthorized
	}
	e := withRegistry(ctx, func(r *registry, _ string, now time.Time) error {
		i := r.index(raw, true)
		if i < 0 {
			return errUnauthorized
		}
		if logout {
			r.Records = slices.Delete(r.Records, i, i+1)
			r.changed = true
			return nil
		}
		if now.Sub(r.Records[i].Seen) > 5*time.Minute {
			r.Records[i].Seen = now
			r.changed = true
		}
		d = r.Records[i]
		return nil
	})
	return d, e
}
