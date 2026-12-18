package remote

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lifuyue/xmu-cli/internal/vault"
)

type mockHTTP func(*http.Request) (*http.Response, error)

func (f mockHTTP) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func hostSetup(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	t.Setenv("XMUCLI_HOME", filepath.Join(base, "state"))
	t.Setenv("CREDENTIALS_DIRECTORY", base)
	if e := os.WriteFile(filepath.Join(base, "xmucli.key"), bytes.Repeat([]byte{101}, 32), 0600); e != nil {
		t.Fatal(e)
	}
	return base
}
func fixture() enrollment {
	return enrollment{Relay: "https://relay.invalid", Token: bytes.Repeat([]byte{'k'}, 32), Accounts: []login{{Name: "fixture", User: "example", Password: []byte("example-only-test")}}}
}
func TestHostPairingAndRotation(t *testing.T) {
	base := hostSetup(t)
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	calls := 0
	http.DefaultTransport = mockHTTP(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Host != "lnt.xmu.edu.cn" || req.Method != "GET" || req.URL.Path != "/api/profile" {
			t.Fatal("unexpected request")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"user_no":"example","id":1}`))}, nil
	})
	b := fixture()
	apply := func() (string, error) {
		raw, _ := json.Marshal(b)
		rows, e := Import(t.Context(), bytes.NewReader(raw))
		if e != nil {
			return "", e
		}
		return rows[0]["status"].(string), nil
	}
	if r, e := apply(); e != nil || r != "paired" {
		t.Fatal(r, e)
	}
	b.Accounts[0].Solo = true
	if r, e := apply(); e != nil || r != "unchanged" || calls != 1 {
		t.Fatal(r, e, calls)
	}
	b.Accounts[0].User = "replaced"
	if _, e := apply(); e == nil || calls != 1 {
		t.Fatal("profile silently rebound")
	}
	d, e := vault.Open(t.Context(), "fixture")
	if e != nil {
		t.Fatal(e)
	}
	if !d.Profile().Solo || d.Profile().Key.Store != "service" {
		t.Fatal("scope update or store")
	}
	pw, e := d.Password()
	if e != nil || !bytes.Equal(pw, b.Accounts[0].Password) {
		t.Fatal("credential roundtrip")
	}
	if err := d.WriteService([]byte("state-marker")); err != nil {
		t.Fatal(err)
	}
	if err := d.WriteDevices([]byte("reserved-marker")); err != nil {
		t.Fatal(err)
	}
	dir := d.Dir
	d.Close()
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".key") {
			t.Fatal("plaintext service key in state directory")
		}
		data, e := os.ReadFile(filepath.Join(dir, f.Name()))
		if e != nil {
			t.Fatal(e)
		}
		for _, v := range [][]byte{pw, []byte(base64.StdEncoding.EncodeToString(pw)), b.Token, []byte("state-marker"), []byte("reserved-marker")} {
			if bytes.Contains(data, v) {
				t.Fatal("plaintext secret in", f.Name())
			}
		}
	}
	if e := os.WriteFile(filepath.Join(base, "xmucli.key"), bytes.Repeat([]byte{102}, 32), 0600); e != nil {
		t.Fatal(e)
	}
	d, e = vault.Open(t.Context(), "fixture")
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	if _, e = d.Password(); e == nil {
		t.Fatal("unsealed with a foreign host key")
	}
	if _, e = d.ReadService(); e == nil {
		t.Fatal("opened encrypted service state with the wrong key")
	}
}
func TestNoImplicitSSHOrCredentialExport(t *testing.T) {
	for _, s := range []Server{{"-oWhatever", 22, ""}, {"x; echo test", 22, ""}, {"x", 0, ""}, {"x", 22, "relative"}, {"a@b", 70000, ""}} {
		if s.Validate() == nil {
			t.Fatal("invalid SSH argument accepted")
		}
	}
	s := Server{"root@unit.example", 22, ""}
	if _, e := s.Call(context.Background(), "status; invalid", nil); e == nil {
		t.Fatal("arbitrary command accepted")
	}
	hostSetup(t)
	d, e := vault.Open(t.Context(), "")
	if e != nil {
		t.Fatal(e)
	}
	if e = d.SetRelay("https://example.invalid", bytes.Repeat([]byte{'t'}, 35), "file"); e != nil {
		t.Fatal(e)
	}
	d.Close()
	if e = s.Save(t.Context()); e != nil {
		t.Fatal(e)
	}
	if got, e := Load(t.Context()); e != nil || got != s {
		t.Fatal("settings mismatch")
	}
	if _, e = s.Sync(t.Context(), "unbound"); e == nil {
		t.Fatal("unexpected export")
	}
}
func TestZipReadsOnlyOnePEMWithoutExtraction(t *testing.T) {
	base := t.TempDir()
	_, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	b, _ := x509.MarshalPKCS8PrivateKey(key)
	secret := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b})
	for _, n := range []int{0, 1, 2} {
		path := filepath.Join(base, "identity.zip")
		f, e := os.Create(path)
		if e != nil {
			t.Fatal(e)
		}
		z := zip.NewWriter(f)
		for i := range n {
			w, _ := z.Create([]string{"nested/key.pem", "other.pem"}[i])
			w.Write(secret)
		}
		z.Close()
		f.Close()
		_, e = readKey(path)
		if (e == nil) != (n == 1) {
			t.Fatal("wrong key selection", n, e)
		}
		listing, _ := os.ReadDir(base)
		if len(listing) != 1 {
			t.Fatal("key written to disk")
		}
	}
}
func TestRejectMalformedPairing(t *testing.T) {
	for _, s := range []string{"null", "{}", `{"Relay":"https://test","Accounts":[],"Unknown":"yes"}`, strings.Repeat("x", 1<<20)} {
		if _, e := readBundle(strings.NewReader(s)); e == nil {
			t.Fatal("invalid pairing accepted")
		}
	}
	b := fixture()
	b.Accounts = append(b.Accounts, b.Accounts[0])
	raw, _ := json.Marshal(b)
	if _, e := readBundle(bytes.NewReader(raw)); e == nil {
		t.Fatal("duplicate profile accepted")
	}
}
