package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lifuyue/xmu-cli/internal/vault"
)

func TestSignServerDiscoveryAndCompatibility(t *testing.T) {
	t.Setenv("XMUCLI_HOME", filepath.Join(t.TempDir(), "app"))
	for _, spec := range []struct{ cmd, field string }{
		{"sign.pair", "sensitive_output"}, {"sign.serve", "long_running"}, {"sign.server.status", "requires_sign_server"},
		{"sign.add", "transfers_credentials"}, {"sign.server.sync", "transfers_credentials"}, {"sign.links", "sensitive_output"},
	} {
		out, _, code := execute(t, "", "schema", spec.cmd, "--json")
		var resp struct {
			Data []map[string]any `json:"data"`
		}
		if code != 0 || json.Unmarshal([]byte(out), &resp) != nil || len(resp.Data) != 1 || resp.Data[0][spec.field] != true {
			t.Fatalf("discovery %s", spec.cmd)
		}
	}
	out, _, code := execute(t, "", "commands", "--json")
	if code != 0 || strings.Contains(out, `"command":"remote.`) || strings.Contains(out, "sign.server.next") || strings.Contains(out, "sign.server.revoke") {
		t.Fatal("deprecated entry points in discovery")
	}
	for _, cmd := range [][]string{{"remote", "status"}, {"serve", "status"}, {"sign", "connect"}, {"sign", "server", "status"}} {
		_, _, code = execute(t, "", append(cmd, "--help")...)
		if code != 0 {
			t.Fatalf("missing spelling %v", cmd)
		}
	}
	d, e := vault.Open(t.Context(), "")
	if e != nil {
		t.Fatal(e)
	}
	if e = d.SetRelay("https://sign.example.org", []byte(strings.Repeat("Z", 44)), "file"); e != nil {
		t.Fatal(e)
	}
	d.Close()
	out, _, code = execute(t, "", "sign", "home", "--json")
	if code != 0 || !strings.Contains(out, "https://sign.example.org/") || strings.Contains(out, "#") || strings.Contains(out, "ZZZZ") {
		t.Fatal("home contains capability or wrong address")
	}
	for _, cmd := range [][]string{{"sign", "pair", "-o", filepath.Join(t.TempDir(), "link")}, {"sign", "links", "--format", "csv"}, {"sign", "add", "a", "-p", "b"}, {"sign", "server", "sync", "--json"}} {
		_, _, code = execute(t, "", cmd...)
		if code == 0 {
			t.Fatal("unsafe command succeeded")
		}
	}
}
