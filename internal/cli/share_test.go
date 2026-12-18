package cli

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lifuyue/xmu-cli/internal/vault"
)

// Run the actual CLI command across both adapters. The simulated phone uses
// only the first stdout event. All HTTP traffic is confined to this transport.
func TestShareRevalidatesBeforeSingleWrite(t *testing.T) {
	for _, scenario := range []string{"success", "closed", "different-course", "changed-profile"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("XMUCLI_HOME", filepath.Join(t.TempDir(), "vault"))
			ctx := t.Context()
			login := func() {
				d, e := vault.Open(ctx, "first")
				if e != nil {
					t.Fatal(e)
				}
				defer d.Close()
				if e = d.Login("student", nil, nil, "file"); e != nil {
					t.Fatal(e)
				}
				if d.Config.Relay == nil {
					if e = d.SetRelay("https://phone.invalid", bytes.Repeat([]byte{'t'}, 32), "file"); e != nil {
						t.Fatal(e)
					}
				}
			}
			login()
			orig := http.DefaultTransport
			defer func() { http.DefaultTransport = orig }()
			var out, stderr bytes.Buffer
			lists, writes, receipts := 0, 0, 0
			var aead cipher.AEAD
			http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "phone.invalid" {
					if r.Header.Get("Cookie") != "" {
						t.Fatal("school session sent to relay")
					}
					parts := strings.Split(r.URL.Path, "/")
					aad := func(kind string) []byte { return []byte("xmucli:v1:" + parts[2] + ":" + kind) }
					switch parts[3] {
					case "start":
						exp := time.Now().Add(time.Minute).UnixMilli()
						return response(200, fmt.Sprintf(`{"state":"open","expires":%d,"ticket":"%d.%s"}`, exp, exp+60000, strings.Repeat("x", 43))), nil
					case "inbox":
						var init Row
						if json.Unmarshal(out.Bytes(), &init) != nil {
							t.Fatal("no ready event")
						}
						ready := firstResult(t, init)
						if ready["event"] != "ready" || ready["type"] != "number" {
							t.Fatal("wrong event")
						}
						u, e := url.Parse(ready["url"].(string))
						if e != nil {
							t.Fatal("malformed link")
						}
						raw, _ := base64.RawURLEncoding.DecodeString(strings.Split(u.Fragment, ".")[0])
						block, e := aes.NewCipher(raw)
						if e != nil {
							t.Fatal("missing content key")
						}
						aead, e = cipher.NewGCMWithRandomNonce(block)
						if e != nil {
							t.Fatal(e)
						}
						box := aead.Seal(nil, nil, []byte(`{"code":"0012"}`), aad("input"))
						if scenario == "changed-profile" {
							login()
						}
						return response(200, fmt.Sprintf(`{"state":"sent","box":"%s"}`, base64.RawURLEncoding.EncodeToString(box))), nil
					case "finish":
						receipts++
						var body struct{ Box string }
						if json.NewDecoder(r.Body).Decode(&body) != nil {
							t.Fatal("missing receipt")
						}
						box, _ := base64.RawURLEncoding.DecodeString(body.Box)
						msg, e := aead.Open(nil, nil, box, aad("receipt"))
						var receipt Row
						if e != nil || json.Unmarshal(msg, &receipt) != nil || receipt["ok"] != (scenario == "success") {
							t.Fatal("misleading phone receipt", e)
						}
						return response(200, `{"state":"done"}`), nil
					}
				}
				if r.URL.Host != "lnt.xmu.edu.cn" || r.Header.Get("Authorization") != "" {
					t.Fatal("unintended request or misrouted credential")
				}
				switch r.URL.Path {
				case "/api/profile":
					return response(200, `{"user_no":"student","id":7}`), nil
				case "/api/radar/rollcalls":
					lists++
					if lists > 1 && scenario == "closed" {
						return response(200, `{"rollcalls":[]}`), nil
					}
					cid, status := 12, "absent"
					if lists > 1 && scenario == "different-course" {
						cid = 15
					}
					if writes == 1 {
						status = "on_call_fine"
					}
					return response(200, fmt.Sprintf(`{"rollcalls":[{"course_id":%d,"course_title":"示例课","is_number":true,"rollcall_id":9,"rollcall_status":"in_progress","status":"%s"}]}`, cid, status)), nil
				case "/api/rollcall/9/answer_number_rollcall":
					writes++
					var v Row
					if r.Method != "PUT" || scenario != "success" || lists != 2 || writes != 1 || json.NewDecoder(r.Body).Decode(&v) != nil || v["numberCode"] != "0012" {
						t.Fatal("unexpected mutation")
					}
					return response(204, ""), nil
				}
				t.Fatal("unexpected request")
				return nil, nil
			})
			code := Main(ctx, []string{"sign", "share", "示例课", "--json"}, strings.NewReader(""), &out, &stderr)
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			if len(lines) != 2 || receipts != 1 || stderr.Len() != 0 {
				t.Fatal("invalid event sequence", len(lines), receipts, code)
			}
			var final Row
			if json.Unmarshal([]byte(lines[1]), &final) != nil {
				t.Fatal("malformed result")
			}
			if scenario == "success" {
				if writes != 1 || code != 0 || lists != 3 || firstResult(t, final)["verified"] != true {
					t.Fatal("missing verified readback")
				}
			} else if writes != 0 || code == 0 || final["ok"] != false {
				t.Fatal("submitted after target changed")
			}
		})
	}
}
