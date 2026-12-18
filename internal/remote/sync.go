package remote

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"time"

	"github.com/lifuyue/xmu-cli/internal/auth"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

// Enrollment is sent only to a previously paired, SSH-authenticated server.
// It deliberately excludes the Mac's keys, device identifier, cookies and history.
type login struct {
	Name     string
	User     string
	Password []byte
	Solo     bool
	Location *vault.Location
}
type enrollment struct {
	Relay    string
	Token    []byte
	Accounts []login
}

func (b *enrollment) wipe() {
	clear(b.Token)
	for i := range b.Accounts {
		clear(b.Accounts[i].Password)
	}
}

func (s Server) Sync(ctx context.Context, profile string) (Response, error) {
	var empty Response
	d, e := vault.Open(ctx, profile)
	if e != nil {
		return empty, e
	}
	var b enrollment
	defer b.wipe()
	endpoint, token, e := d.Relay()
	if e != nil {
		d.Close()
		return empty, e
	}
	b.Relay = endpoint
	b.Token = []byte(token)
	var names []string
	for k := range d.Config.Profiles {
		if profile == "" || k == profile {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		d.Name = name
		p := d.Profile()
		if p.Blocked || p.Password == "" {
			d.Close()
			return empty, fmt.Errorf("%s 未启用自动续登，未同步。请先 auth 或用 -p 指定档案", name)
		}
		pw, err := d.Password()
		if err != nil {
			d.Close()
			return empty, err
		}
		b.Accounts = append(b.Accounts, login{name, p.Username, pw, p.Solo, p.Location})
	}
	d.Close()
	if len(b.Accounts) == 0 {
		return empty, vault.ErrLogin
	}
	raw, e := json.Marshal(b)
	if e != nil {
		return empty, e
	}
	defer clear(raw)
	return s.Call(ctx, "sync", raw)
}

func readBundle(r io.Reader) (enrollment, error) {
	var b enrollment
	err := errors.New("配对数据格式错误")
	raw, e := io.ReadAll(io.LimitReader(r, 1<<20))
	defer clear(raw)
	if e != nil || len(raw) >= 1<<20 {
		return b, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&b) != nil || dec.Decode(new(any)) != io.EOF {
		return b, err
	}
	u, e := url.Parse(b.Relay)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || len(b.Token) < 32 || len(b.Token) > 256 || len(b.Accounts) == 0 {
		return b, err
	}
	seen := map[string]bool{}
	for _, v := range b.Accounts {
		if !vault.ValidName.MatchString(v.Name) || seen[v.Name] || len(v.Password) == 0 || len(v.Password) > 1024 || v.User == "" || len(v.User) > 80 {
			return b, err
		}
		if l := v.Location; l != nil && (l.Lat < -90 || l.Lat > 90 || l.Lon < -180 || l.Lon > 180) {
			return b, err
		}
		seen[v.Name] = true
	}
	return b, nil
}

// Import verifies a new account against the university before binding it.
// An unchanged credential does not cause a fresh login or invalidate an open link.
func Import(ctx context.Context, r io.Reader) ([]map[string]any, error) {
	b, e := readBundle(r)
	defer b.wipe()
	if e != nil {
		return nil, e
	}
	d, e := vault.Open(ctx, "")
	if e != nil {
		return nil, e
	}
	for _, v := range b.Accounts {
		if old := d.Config.Profiles[v.Name]; old != nil && old.Username != v.User {
			d.Close()
			return nil, fmt.Errorf("远端档案 %s 已绑定其他账号", v.Name)
		}
	}
	d.Close()
	out := []map[string]any{}
	for _, v := range b.Accounts {
		state, err := importOne(ctx, v)
		if err != nil {
			return nil, fmt.Errorf("%s 同步失败，先前成功的档案仍保留，%w", v.Name, err)
		}
		out = append(out, map[string]any{"profile": v.Name, "synced": true, "status": state, "included": !v.Solo})
	}
	d, e = vault.Open(ctx, "")
	if e != nil {
		return nil, e
	}
	defer d.Close()
	prev, token, err := d.Relay()
	if err != nil || prev != b.Relay || subtle.ConstantTimeCompare([]byte(token), b.Token) != 1 {
		if e = d.SetRelay(b.Relay, b.Token, "service"); e != nil {
			return nil, e
		}
	}
	return out, nil
}
func importOne(ctx context.Context, v login) (string, error) {
	d, e := vault.Open(ctx, v.Name)
	if e != nil {
		return "", e
	}
	if p := d.Profile(); p != nil && !p.Blocked && p.Username == v.User && p.Key.Store == "service" {
		pw, err := d.Password()
		same := err == nil && subtle.ConstantTimeCompare(v.Password, pw) == 1
		clear(pw)
		if same {
			p.Solo = v.Solo
			p.Location = v.Location
			e = d.Save()
			d.Close()
			return "unchanged", e
		}
	}
	d.Close()
	timeout, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	cl := auth.New(v.User, func() ([]byte, error) { return bytes.Clone(v.Password), nil }, nil)
	if e = cl.LNTIdentity(timeout, true); e != nil {
		return "", e
	}
	snap, e := cl.Snapshot()
	if e != nil {
		return "", e
	}
	defer clear(snap)
	d, e = vault.Open(ctx, v.Name)
	if e != nil {
		return "", e
	}
	defer d.Close()
	if e = d.Login(v.User, v.Password, snap, "service"); e != nil {
		return "", e
	}
	d.Profile().Solo = v.Solo
	d.Profile().Location = v.Location
	return "paired", d.Save()
}
