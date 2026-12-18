package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/lifuyue/xmu-cli/internal/auth"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

func signFixtureProfile(t *testing.T) string {
	t.Helper()
	t.Setenv("XMUCLI_HOME", filepath.Join(t.TempDir(), "state"))
	d, err := vault.Open(t.Context(), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := []byte(`[{"origin":"https://lnt.xmu.edu.cn","cookie":{"Name":"fixture","Value":"test-only","Path":"/","Secure":true}}]`)
	defer d.Close()
	if err = d.Login("student", nil, snapshot, "file"); err != nil {
		t.Fatal(err)
	}
	return d.Profile().Device
}

// Run the real CLI through selection, revalidation, one write and readback.
// Only the network destination changes. The loopback TLS server sees the
// actual request target, cookie, headers and serialized body from net/http.
func TestSignHTTPContract(t *testing.T) {
	radar := func(accuracy string) Row {
		return Row{
			"latitude": json.Number("12.375"), "longitude": json.Number("-34.125"),
			"accuracy": json.Number(accuracy), "altitude": json.Number("0"),
			"altitudeAccuracy": nil, "heading": nil, "speed": nil,
		}
	}
	for _, tc := range []struct {
		name, mode, target string
		args               []string
		want               Row
	}{
		{"number", "number", "/api/rollcall/12/answer_number_rollcall", []string{"0018"}, Row{"numberCode": "0018"}},
		{"qr", "qr", "/api/rollcall/12/answer_qr_rollcall", []string{"qr", `{"courseId":42,"rollcallId":12,"data":"fixture-ticket"}`}, Row{"data": "fixture-ticket"}},
		{"radar-default", "radar", "/api/rollcall/12/answer", []string{"radar", "--lat=12.375", "--lon=-34.125"}, radar("35")},
		{"radar-explicit", "radar", "/api/rollcall/12/answer", []string{"radar", "--lat=12.375", "--lon=-34.125", "--accuracy=7.5"}, radar("7.5")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.want["deviceId"] = signFixtureProfile(t)
			var lists, writes atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Host != "lnt.xmu.edu.cn" || r.Header.Get("Cookie") != "fixture=test-only" || r.Header.Get("Authorization") != "" {
					t.Error("incorrect host or session")
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.RequestURI {
				case "GET /api/profile":
					fmt.Fprint(w, `{"id":7,"user_no":"student"}`)
				case "GET /api/radar/rollcalls?api_version=1.1.0":
					lists.Add(1)
					status := "absent"
					if writes.Load() == 1 {
						status = "on_call_fine"
					}
					fmt.Fprintf(w, `{"rollcalls":[{"rollcall_id":12,"course_id":42,"course_title":"Fixture","source":"%s","rollcall_status":"in_progress","status":"%s"}]}`, tc.mode, status)
				case "PUT " + tc.target:
					if writes.Add(1) != 1 || lists.Load() != 2 {
						t.Error("unexpected write sequence")
					}
					headers := http.Header{
						"Content-Type":     {"application/json"},
						"Accept":           {"application/json, text/javascript, */*; q=0.01"},
						"Origin":           {auth.LNTBase},
						"Referer":          {auth.LNTBase + "/"},
						"X-Requested-With": {"XMLHttpRequest"},
					}
					auth.Identify(&http.Request{Header: headers})
					for key, want := range headers {
						if !reflect.DeepEqual(r.Header.Values(key), want) {
							t.Errorf("unexpected %s header", key)
						}
					}
					var body Row
					dec := json.NewDecoder(r.Body)
					dec.UseNumber()
					if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF || !reflect.DeepEqual(body, tc.want) {
						t.Error("unexpected JSON fields, types or values")
					}
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.RequestURI)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()
			orig := http.DefaultTransport
			defer func() { http.DefaultTransport = orig }()
			http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Scheme != "https" || r.URL.Host != "lnt.xmu.edu.cn" {
					return nil, errors.New("non-fixture destination")
				}
				local := r.Clone(r.Context())
				local.Host = r.URL.Host
				local.URL.Host = server.Listener.Addr().String()
				return server.Client().Transport.RoundTrip(local)
			})
			row := firstResult(t, result(t, "", append([]string{"sign"}, tc.args...)...))
			if row["verified"] != true || writes.Load() != 1 || lists.Load() != 3 {
				t.Errorf("expected one verified write, got %d writes and %d list reads", writes.Load(), lists.Load())
			}
		})
	}
}
