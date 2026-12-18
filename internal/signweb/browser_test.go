package signweb

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"flag"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/lifuyue/xmu-cli/internal/checkin"
	"github.com/lifuyue/xmu-cli/internal/relay"
)

var browserTest = flag.Bool("xmucli-browser", false, "run isolated HTTPS check-in with the local Chrome browser")

// TestLocalPhoneBrowser uses the real embedded app and scheduler, with only
// a loopback HTTPS listener and fixtureSchool in place of the school sites.
// No tunnel, real accounts, stored invitations or classroom are needed.
func TestLocalPhoneBrowser(t *testing.T) {
	if !*browserTest {
		t.Skip("opt in with npm run test:local under web/")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 145*time.Second)
	defer cancel()
	server := httptest.NewUnstartedServer(nil)
	defer server.Close()
	origin := "https://" + server.Listener.Addr().String()
	f := fixtures(t, origin)
	b, e := relay.NewBroker(token())
	if e != nil {
		t.Fatal(e)
	}
	handler, e := New(origin, b)
	if e != nil {
		t.Fatal(e)
	}
	server.Config.Handler = handler
	server.StartTLS()
	pin := sha256.Sum256(server.Certificate().RawSubjectPublicKeyInfo)
	cfg := stageSettings()
	cfg.Broker = b
	serviceCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go b.Cleanup(serviceCtx)
	go func() { _, e := checkin.Run(serviceCtx, cfg); done <- e }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("fixture service: %v", err)
		}
	}()
	waitReady(t, ctx)
	cmd := exec.CommandContext(ctx, "node", filepath.Join("..", "..", "web", "test", "phone.mjs"))
	cmd.Env = append(os.Environ(), "XMUCLI_TEST_ADDRESS=", "XMUCLI_TEST_ORIGIN="+origin, "XMUCLI_TEST_PIN="+base64.StdEncoding.EncodeToString(pin[:]))
	cmd.Stdin = bytes.NewReader(fixtureInvitations(t, ctx))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if e = cmd.Run(); e != nil {
		t.Fatalf("browser check: %v", e)
	}
	f.assertComplete(t)
}
