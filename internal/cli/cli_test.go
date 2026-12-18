package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	qr "github.com/skip2/go-qrcode"

	"github.com/lifuyue/xmu-cli/internal/auth"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

func execute(t *testing.T, input string, args ...string) (string, string, int) {
	t.Helper()
	var out, err bytes.Buffer
	code := Main(t.Context(), args, strings.NewReader(input), &out, &err)
	return out.String(), err.String(), code
}
func result(t *testing.T, input string, args ...string) Row {
	t.Helper()
	out, stderr, code := execute(t, input, append(args, "--json")...)
	var response Row
	if json.Unmarshal([]byte(out), &response) != nil || code != 0 || response["ok"] != true || stderr != "" {
		t.Fatalf("command %s code %d stdout=%s stderr=%s", args[0], code, out, stderr)
	}
	return response
}
func firstResult(t *testing.T, r Row) Row {
	t.Helper()
	rows, ok := r["data"].([]any)
	if !ok || len(rows) == 0 {
		t.Fatal("expected nonempty response", r)
	}
	return rows[0].(Row)
}
func TestDiscoverableCommands(t *testing.T) {
	t.Setenv("XMUCLI_HOME", filepath.Join(t.TempDir(), "unused"))
	cmds := result(t, "", "commands")["data"].([]any)
	if len(cmds) < 70 {
		t.Fatal("missing commands")
	}
	seen := map[string]bool{}
	for _, v := range cmds {
		command := v.(Row)["command"].(string)
		if seen[command] {
			t.Fatal("duplicate command", command)
		}
		seen[command] = true
		r := firstResult(t, result(t, "", "schema", command))
		if r["command"] != command || r["usage"] == "" || r["effect"] == "" || len(r["flags"].([]any)) < 5 {
			t.Fatal("incomplete metadata", command)
		}
		tokens := strings.Split(command, ".")
		stdout, stderr, code := execute(t, "", append(tokens, "--help")...)
		if code != 0 || stderr != "" || !strings.Contains(stdout, "xmucli "+strings.Join(tokens, " ")) {
			t.Fatalf("broken help %v (%d) %s", tokens, code, stderr)
		}
	}
	for _, k := range []string{"auth.login", "course.get", "sign.share", "sign.radar", "sign.qr", "hw.submit", "todo", "grade.rank", "academic.credits", "watch", "exam.export", "schedule.next"} {
		if !seen[k] {
			t.Fatal("missing", k)
		}
	}
	if _, e := os.Stat(os.Getenv("XMUCLI_HOME")); !os.IsNotExist(e) {
		t.Fatal("offline discovery touched credentials")
	}
}
func TestOutputAndErrors(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XMUCLI_HOME", filepath.Join(dir, "test"))
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"missing"}, 2}, {[]string{"grade", "--bad-flag"}, 2}, {[]string{"auth", "--password=hidden-test"}, 2}, {[]string{"todo", "--filter", "bad"}, 2},
		{[]string{"todo", "--limit", "-1"}, 2}, {[]string{"exam", "--format", "incorrect"}, 2}, {[]string{"todo", "--today", "--within", "7d"}, 2}, {[]string{"sign", "share", "--ttl", "900s"}, 2}, {[]string{"sign", "--id", "0"}, 2}, {[]string{"todo", "--within", "0d"}, 2}, {[]string{"sign", "--fields", ", "}, 2}, {[]string{"sign", "abcd"}, 2}, {[]string{"sign", "share", "course", "--course", "other"}, 2}, {[]string{"sign", "qr", "--stdin", "--image", "fake"}, 2}, {[]string{"sign", "radar", "--lat", "12"}, 2}, {[]string{"sign", "radar", "--lat", "NaN", "--lon", "1"}, 2}, {[]string{"sign", "demo", "weird"}, 2}, {[]string{"todo"}, 3}, {[]string{"sign", "list"}, 3},
	} {
		out, stderr, code := execute(t, "", append(tc.args, "--json")...)
		if code != tc.code || !json.Valid([]byte(out)) || stderr != "" || strings.Contains(out, "hidden-test") || !strings.Contains(out, `"ok":false`) {
			t.Fatal(tc.args, code, out, stderr)
		}
	}
	out := result(t, "", "commands", "sign", "--filter", "effect=read", "--sort", "-command", "--fields", "command", "--limit", "1")
	row := firstResult(t, out)
	if len(row) != 1 || !strings.HasPrefix(row["command"].(string), "sign.") {
		t.Fatal(row)
	}
	exported := filepath.Join(dir, "data.csv")
	raw, _, code := execute(t, "", "commands", "--format", "csv", "--output", exported)
	if raw != "" || code != 0 {
		t.Fatal("export", raw, code)
	}
	b, e := os.ReadFile(exported)
	if e != nil || !bytes.HasPrefix(b, []byte("command,")) {
		t.Fatal(e)
	}
	_, _, code = execute(t, "", "version", "-o", exported)
	if code == 0 {
		t.Fatal("overwrote output")
	}
	b2, _ := os.ReadFile(exported)
	if !bytes.Equal(b, b2) {
		t.Fatal("changed file")
	}
}
func TestCredentialInput(t *testing.T) {
	for _, s := range []string{"id\n  pass  \n", "id\r\n  pass  \r\n", "id\n  pass  "} {
		user, pw, e := creds(strings.NewReader(s), "")
		if e != nil || user != "id" || string(pw) != "  pass  " {
			t.Fatal("input not preserved")
		}
	}
	for _, s := range []string{"id\n\n", "id\none\ntwo", "\x00", "\n", strings.Repeat("a", 4097)} {
		if _, _, e := creds(strings.NewReader(s), ""); e == nil {
			t.Fatal("accepted malformed input")
		}
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}
func TestCLIRealTreeWithMockedSSOAndExpiredSession(t *testing.T) {
	t.Setenv("XMUCLI_HOME", filepath.Join(t.TempDir(), "account"))
	initial := http.DefaultTransport
	defer func() { http.DefaultTransport = initial }()
	posts := 0
	session := "signed"
	writes := 0
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		redir := func(to string) *http.Response { x := response(302, ""); x.Header.Add("Location", to); return x }
		switch r.URL.Path {
		case "/api/profile":
			if cookie, e := r.Cookie("session"); e == nil && cookie.Value == session {
				return response(200, `{"id":7,"user_no":"123456781234","name":"test"}`), nil
			}
			return redir("https://ids.xmu.edu.cn/authserver/login?service=https%3A%2F%2Fc-identity.xmu.edu.cn%2Freturn"), nil
		case "/authserver/login":
			if r.Method == "GET" {
				return response(200, `<form id="pwdFromId"><input name="execution" value="t"><input id="pwdEncryptSalt" value="1234567890abcdef"></form>`), nil
			}
			posts++
			if e := r.ParseForm(); e != nil || r.Form.Get("password") == "" || r.Form.Get("password") == "never-reveal" {
				t.Fatal("login form")
			}
			return redir(auth.LNTBase + "/done"), nil
		case "/authserver/checkNeedCaptcha.htl":
			return response(200, `{"isNeed":false}`), nil
		case "/done":
			res := redir(auth.LNTBase + "/api/profile")
			res.Header.Add("Set-Cookie", "session="+session+"; Secure; Path=/")
			return res, nil
		case "/appShow":
			return redir(auth.JWBase + auth.Timetable.Base + "*default/index.do"), nil
		case auth.Timetable.Base + "*default/index.do":
			return response(200, "ok"), nil
		case auth.Timetable.Base + "wdkcb/initXsxx.do":
			return response(200, `{"success":true,"data":{"XH":"123456781234"}}`), nil
		case "/api/radar/rollcalls":
			return response(200, `{"rollcalls":[{"rollcall_id":5,"course_id":12,"status":"absent","is_number":true,"rollcall_status":"in_progress","course_title":"sample"}]}`), nil
		case "/api/rollcall/5/answer_number_rollcall":
			writes++
			return response(400, "rejected"), nil
		default:
			return nil, fmt.Errorf("unexpected path")
		}
	})
	status := firstResult(t, result(t, "123456781234\nnever-reveal\n", "auth", "login", "--store", "file", "--password-stdin"))
	if posts != 1 || status["lnt"] != true || status["jw"] != true || status["auto_login"] != true {
		t.Fatal(status)
	}
	result(t, "", "whoami")
	if posts != 1 {
		t.Fatal("cold login repeated")
	}
	session = "renewed"
	check := firstResult(t, result(t, "", "auth", "status"))
	if check["lnt"] != false || check["lnt_state"] != "renewable" || cell("lnt", check) != "待自动续登" || posts != 1 {
		t.Fatal("status tried password")
	}
	result(t, "", "whoami")
	if posts != 2 {
		t.Fatal("expired session did not reauthenticate")
	}
	s := firstResult(t, result(t, "", "sign"))
	if s["type"] != "number" {
		t.Fatal(s)
	}
	for _, args := range [][]string{{"sign", "0012", "--dry-run"}, {"rollcall", "checkin", "0012", "--id", "5", "--dry-run"}} {
		r := firstResult(t, result(t, "", args...))
		if r["dry_run"] != true || r["verified"] != false {
			t.Fatal(r)
		}
	}
	if writes != 0 {
		t.Fatal("unexpected write")
	}
	result(t, "", "config", "location", "24.1234", "118.1234")
	for _, args := range [][]string{{"config", "show"}, {"auth", "status", "--local"}, {"whoami"}} {
		out, err, _ := execute(t, "", append(args, "--json")...)
		for _, secret := range []string{"never-reveal", "123456781234", "24.1234", "renewed", "_sealed"} {
			if strings.Contains(out+err, secret) {
				t.Fatal("secret in output", args)
			}
		}
	}
	result(t, "", "auth", "logout")
	_, _, exit := execute(t, "", "whoami", "--json")
	if exit != 3 {
		t.Fatal("logout ineffective")
	}
}
func TestSnapshotNoticesAndSchema(t *testing.T) {
	old, e := indexRows("todo", Rows{{"id": 7, "title": "x", "due": "old"}})
	if e != nil {
		t.Fatal(e)
	}
	next, _ := indexRows("todo", Rows{{"id": 7, "title": "x", "due": "new"}, {"id": 8, "title": "y"}})
	if compare("todo", nil, old, false)[0]["event"] != "baseline" || len(compare("todo", old, old, false)) != 0 {
		t.Fatal("baseline")
	}
	changed := compare("todo", old, next, false)
	if len(changed) != 2 || changed[0]["event"] != "changed" || changed[1]["event"] != "added" {
		t.Fatal(changed)
	}
	if compare("todo", next, nil, false)[0]["event"] != "removed" {
		t.Fatal("removed")
	}
	if _, e = indexRows("todo", Rows{{"id": 7}, {"id": 7}}); e == nil {
		t.Fatal("duplicate id")
	}
	for err, want := range map[error]int{vault.ErrLocked: 3, auth.ErrRejected: 3, auth.ErrDenied: 4, auth.ErrRate: 5, auth.ErrNetwork: 5, ErrUncertain: 6, context.Canceled: 130, errors.New("generic"): 1} {
		_, got := classify(err)
		if got != want {
			t.Fatal(err, got)
		}
	}
}
func TestLocalQRAndSafeText(t *testing.T) {
	b, e := qr.Encode("demo-roundtrip", qr.Medium, 320)
	if e != nil {
		t.Fatal(e)
	}
	if decoded, e := decodeQR(b); e != nil || decoded != "demo-roundtrip" {
		t.Fatal(e)
	}
	if _, e = decodeQR([]byte("bad image")); e == nil {
		t.Fatal("bad image decoded")
	}
	if strings.Contains(safe("\x1b[31mhello\n"), "\x1b") {
		t.Fatal("control characters not stripped")
	}
}

func TestHumanViewAndEventSchema(t *testing.T) {
	expected := map[string]string{"lnt": "是", "status": "待核实", "due": "2026-10-12 18:00", "kind": "上课"}
	sample := Row{"lnt": true, "status": "unknown", "due": "2026-10-12T10:00:00Z", "kind": "class"}
	for key, want := range expected {
		if display(key, sample[key]) != want {
			t.Error("display", key)
		}
	}
	stdout, _, code := execute(t, "", "schema", "sign.share")
	if code != 0 || !strings.Contains(stdout, "默认字段") || strings.Contains(stdout, `{"name":`) || strings.Contains(stdout, "--fields") {
		t.Fatal("human schema", stdout)
	}
	stream := firstResult(t, result(t, "", "schema", "sign", "share"))
	if stream["stream"] != true || stream["replay_safe"] != false || stream["success_when"] != "event=result && verified=true" {
		t.Fatal("missing stream contract")
	}
	hw := firstResult(t, result(t, "", "schema", "hw.submit"))
	if hw["confirm_flag"] != "--yes" || hw["default_dry_run"] != true || len(hw["positionals"].([]any)) != 1 {
		t.Fatal("missing write contract")
	}
}
