package vault

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testHome(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	t.Setenv("XMUCLI_HOME", dir)
	return dir
}
func load(t *testing.T, name string) *DB {
	t.Helper()
	d, e := Open(t.Context(), name)
	if e != nil {
		t.Fatal(e)
	}
	return d
}
func TestEncryptedProfilesAndLogout(t *testing.T) {
	dir := testHome(t)
	d := load(t, "first")
	const password = "sample-secret-表单"
	if e := d.Login("id-first", []byte(password), []byte("sample-cookie"), "file"); e != nil {
		t.Fatal(e)
	}
	id := d.Profile().Key.ID
	device := d.Profile().Device
	uuid4 := regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)
	if !uuid4.MatchString(device) {
		t.Fatal("profile must have a UUIDv4 device id")
	}
	if e := d.WritePrivate("changes", []byte("private grade")); e != nil {
		t.Fatal(e)
	}
	if e := d.WritePrivate("cache", []byte("private class")); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"config.json", "first.session.sealed", "first.cache.sealed", "first.changes.sealed", id + ".key"} {
		file := filepath.Join(dir, name)
		stat, e := os.Lstat(file)
		if e != nil {
			t.Fatal(e)
		}
		if runtime.GOOS != "windows" && stat.Mode().Perm() != 0600 {
			t.Fatal("public state file")
		}
		data, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		for _, secret := range []string{password, "sample-cookie", "private grade", "private class"} {
			if bytes.Contains(data, []byte(secret)) {
				t.Fatal("secret in clear")
			}
		}
	}
	d.Close()
	d = load(t, "")
	if d.Name != "first" {
		t.Fatal("default not switched")
	}
	if b, e := d.Password(); e != nil || string(b) != password {
		t.Fatal("password round trip", e)
	}
	if b, e := d.ReadPrivate("session"); e != nil || string(b) != "sample-cookie" {
		t.Fatal("session round trip", e)
	}
	if e := d.Login("other", nil, nil, "file"); e == nil {
		t.Fatal("cross-account replacement")
	}
	if e := d.Login("id-first", []byte("new-pass"), []byte("new-session"), "file"); e != nil {
		t.Fatal(e)
	}
	if d.Profile().Device != device || d.Profile().Key.ID == id {
		t.Fatal("device changed or key not rotated")
	}
	if _, e := os.Stat(filepath.Join(dir, id+".key")); !os.IsNotExist(e) {
		t.Fatal("old key not removed")
	}
	if _, e := d.ReadPrivate("changes"); !os.IsNotExist(e) {
		t.Fatal("snapshot survived key rotation")
	}
	if _, e := d.ReadPrivate("cache"); !os.IsNotExist(e) {
		t.Fatal("cache survived key rotation")
	}
	d.Close()
	second := load(t, "second")
	if e := second.Login("id-second", nil, []byte("short-lived"), "file"); e != nil {
		t.Fatal(e)
	}
	if other := second.Profile().Device; other == device || !uuid4.MatchString(other) {
		t.Fatal("each profile must have its own UUIDv4")
	}
	if _, e := second.Password(); !errors.Is(e, ErrLogin) {
		t.Fatal("session-only profile has secret")
	}
	if e := second.Logout(); e != nil {
		t.Fatal(e)
	}
	second.Close()
	first := load(t, "first")
	defer first.Close()
	if b, e := first.Password(); e != nil || string(b) != "new-pass" {
		t.Fatal("other profile touched")
	}
	if e := first.Logout(); e != nil {
		t.Fatal(e)
	}
	entries, _ := os.ReadDir(dir)
	for _, f := range entries {
		if f.Name() != "config.json" && f.Name() != ".lock" {
			t.Fatal("leftover secret files", f.Name())
		}
	}
}
func TestTamperingAndPurpose(t *testing.T) {
	testHome(t)
	d := load(t, "p")
	defer d.Close()
	if e := d.Login("X", []byte("p"), []byte("s"), "file"); e != nil {
		t.Fatal(e)
	}
	p := d.Profile()
	old := p.Username
	p.Username = "Y"
	if _, e := d.Password(); !errors.Is(e, ErrLocked) {
		t.Fatal("mismatched identity decrypted")
	}
	p.Username = old
	if e := Atomic(d.path("session"), []byte(p.Password)); e != nil {
		t.Fatal(e)
	}
	if _, e := d.ReadPrivate("session"); !errors.Is(e, ErrLocked) {
		t.Fatal("ciphertext substitution")
	}
	token := strings.Repeat("a", 43)
	if e := d.SetRelay("https://relay.example.org", []byte(token), "file"); e != nil {
		t.Fatal(e)
	}
	if u, s, e := d.Relay(); u != "https://relay.example.org" || s != token || e != nil {
		t.Fatal("relay round trip")
	}
	d.Config.Relay.URL = "https://other.invalid"
	if _, _, e := d.Relay(); !errors.Is(e, ErrLocked) {
		t.Fatal("redirected relay credential")
	}
}
func TestPermissionChecksAndConcurrency(t *testing.T) {
	dir := testHome(t)
	for _, bad := range []string{"../x", "/tmp", "x,y", "a.b", "-flags", strings.Repeat("t", 49)} {
		if d, e := Open(t.Context(), bad); e == nil {
			d.Close()
			t.Fatal("bad profile accepted", bad)
		}
	}
	d := load(t, "default")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if d2, e := Open(ctx, "alternate"); e == nil {
		d2.Close()
		t.Fatal("simultaneous writer")
	}
	if e := d.Save(); e != nil {
		t.Fatal(e)
	}
	d.Close()
	if runtime.GOOS != "windows" {
		if e := os.Chmod(filepath.Join(dir, "config.json"), 0644); e != nil {
			t.Fatal(e)
		}
		if x, e := Open(t.Context(), ""); e == nil {
			x.Close()
			t.Fatal("accepted readable-by-other-users profile")
		}
	}
}
func TestRejectRelativeHome(t *testing.T) {
	t.Setenv("XMUCLI_HOME", "./credentials")
	if _, e := Home(); e == nil {
		t.Fatal("accepted relative config dir")
	}
}

func TestMalformedProfileFailsClosed(t *testing.T) {
	dir := testHome(t)
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{`{"version":1,"active":"../bad","profiles":{}}`, `{"version":1,"profiles":{"first":null}}`, `{"version":1,"profiles":{"first":{"username":"user","device_id":"d","key":{"id":"../file","store":"file"}}}}`} {
		file := filepath.Join(dir, "config.json")
		if e := Atomic(file, []byte(bad)); e != nil {
			t.Fatal(e)
		}
		if d, e := Open(t.Context(), ""); e == nil {
			d.Close()
			t.Fatal("invalid profile accepted")
		}
		b, e := os.ReadFile(file)
		if e != nil || string(b) != bad {
			t.Fatal("unexpected repair")
		}
	}
}
