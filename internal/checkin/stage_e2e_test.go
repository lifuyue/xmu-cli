//go:build stage

package checkin

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/lifuyue/xmu-cli/internal/school"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

type stageTransport struct {
	fake   *fakeSchool
	real   http.RoundTripper
	origin string
}

func (v stageTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	switch {
	case r.URL.Host == "lnt.xmu.edu.cn":
		return v.fake.RoundTrip(r)
	case r.URL.Host == "jw.xmu.edu.cn":
		return respond(503, ""), nil
	case r.URL.Scheme == "https" && r.URL.Host == v.origin && strings.HasPrefix(r.URL.Path, "/v1/"):
		return v.real.RoundTrip(r)
	}
	return nil, errors.New("non-relay traffic blocked")
}

// Only the relay is live. Both school identities, their sessions, and every
// university response including the final receipts are synthetic.
func TestProductionRelayWithTwoLocalFixtures(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 70*time.Second)
	defer cancel()
	d, e := vault.Open(ctx, "")
	if e != nil {
		t.Fatal(e)
	}
	origin, token, e := d.Relay()
	d.Close()
	if e != nil {
		t.Fatal(e)
	}
	u, err := url.Parse(origin)
	if err != nil || strings.HasSuffix(u.Hostname(), ".xmu.edu.cn") {
		t.Fatal("bad relay")
	}
	real := http.DefaultTransport
	fake, _, members := setup(t, "number", "abc", "xyz")
	fake.hide["abc"] = true
	fake.hide["xyz"] = true
	http.DefaultTransport = stageTransport{fake, real, u.Host}
	d, e = vault.Open(ctx, "")
	if e != nil {
		t.Fatal(e)
	}
	if e = d.SetRelay(origin, []byte(token), "file"); e != nil {
		t.Fatal(e)
	}
	d.Close()
	done := make(chan error, 1)
	go func() {
		_, err := Run(ctx, Settings{TTL: time.Minute, Pad: 5 * time.Minute, Interval: 15 * time.Second, Refresh: time.Hour})
		done <- err
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	deadline := time.Now().Add(8 * time.Second)
	for {
		s, err := ReadState(ctx)
		if err == nil && s.Running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("service start timeout", err)
		}
		time.Sleep(60 * time.Millisecond)
	}
	wait, err := Next(ctx)
	if err != nil || len(wait) != 1 || wait[0]["event"] != "waiting" {
		t.Fatal("waiting ticket", err)
	}
	defer Revoke(ctx)
	browser := exec.CommandContext(ctx, "node", "../../relay/test/phone.mjs", "group")
	browser.Env = append(os.Environ(), "XMUCLI_TEST_ORIGIN="+origin)
	browser.Stdin = strings.NewReader(school.Str(wait[0]["url"]))
	browser.Stderr = os.Stderr
	if err = browser.Start(); err != nil {
		t.Fatal(err)
	}
	defer browser.Process.Kill()
	time.Sleep(2300 * time.Millisecond)
	fake.mu.Lock()
	fake.hide = map[string]bool{}
	fake.mu.Unlock()
	if err = RequestRefresh(ctx); err != nil {
		t.Fatal(err)
	}
	if err = browser.Wait(); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	if fake.writes["abc"] != 1 || fake.writes["xyz"] != 1 || len(fake.writes) != 2 {
		t.Error("expected one write per fixture")
	}
	fake.mu.Unlock()
	out, e := Receipts(ctx, members)
	if e != nil || len(out) != 2 || out[0]["verified"] != true || out[1]["verified"] != true {
		t.Error("incomplete verification", e)
	}
}
