package school

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/lifuyue/xmu-cli/internal/auth"
)

type mockTransport func(*http.Request) (*http.Response, error)

func (f mockTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func reply(s string) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(s))}, nil
}
func withServer(t *testing.T, handler mockTransport) *Hub {
	t.Helper()
	initial := http.DefaultTransport
	http.DefaultTransport = mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/profile" {
			return reply(`{"user_no":"student","id":7}`)
		}
		return handler(r)
	})
	t.Cleanup(func() { http.DefaultTransport = initial })
	h := New(t.Context(), auth.New("student", nil, nil))
	h.Device = "same-device"
	return h
}
func active(mode string) Row {
	return signRow(Row{"rollcall_id": 12, "course_id": 42, "course_title": "测试课程", "rollcall_status": "in_progress", "status": "absent", "source": mode})
}
func TestPickSign(t *testing.T) {
	target := active("number")
	another := active("number")
	another["course_id"] = 31
	another["id"] = 13
	another["course"] = "另一门"
	for _, tc := range []struct {
		course string
		id     int
		mode   string
		ok     bool
	}{
		{"", 0, "number", false}, {"", 12, "", true}, {"42", 0, "number", true}, {"测试", 0, "number", true}, {"4", 0, "", false}, {"", 13, "radar", false}, {"另一门", 12, "", false},
	} {
		r, e := PickSign(Rows{target, another}, tc.course, tc.id, tc.mode)
		if tc.ok != (e == nil) || e == nil && Int(r["id"]) != 12 {
			t.Errorf("test %+v got %v", tc, e)
		}
	}
	for k, v := range map[string]any{"active": false, "signed": true, "status": "unexpected", "type": "unknown", "course_id": 0} {
		r := active("number")
		r[k] = v
		if _, e := PickSign(Rows{r}, "", 0, ""); e == nil {
			t.Fatal("unsafe selection", k)
		}
	}
}
func TestSignModes(t *testing.T) {
	lat, lon := 23.4, 118.0
	invalid := math.NaN()
	for _, tc := range []struct {
		mode   string
		in     SignInput
		suffix string
	}{
		{"number", SignInput{Code: "0012"}, "answer_number_rollcall"},
		{"qr", SignInput{QR: `{"rollcallId":12,"courseId":42,"data":"tok"}`}, "answer_qr_rollcall"},
		{"radar", SignInput{Lat: &lat, Lon: &lon, Accuracy: 20}, "answer?api_version=1.76"},
		{"number", SignInput{Code: "1.23"}, ""}, {"number", SignInput{Code: "0012", QR: "tok"}, ""},
		{"qr", SignInput{QR: "https://invalid.example/"}, ""},
		{"radar", SignInput{Lat: &invalid, Lon: &lon, Accuracy: 10}, ""},
		{"radar", SignInput{Lat: &lat, Lon: &lon}, ""},
		{"radar", SignInput{Lat: &lon, Lon: &lat, Accuracy: 1}, ""},
	} {
		path, body, e := SignPayload(active(tc.mode), tc.in, "same-device")
		if tc.suffix == "" {
			if e == nil {
				t.Fatal("malformed payload accepted")
			}
			continue
		}
		if e != nil || path != "/api/rollcall/12/"+tc.suffix || body["deviceId"] != "same-device" {
			t.Fatal(path, e)
		}
		if tc.mode == "number" && body["numberCode"] != "0012" {
			t.Fatal("lost leading zero")
		}
		if tc.mode == "qr" && body["data"] != "tok" {
			t.Fatal("bad data")
		}
		if tc.mode == "radar" && (body["longitude"] != lon || body["latitude"] != lat) {
			t.Fatal("coordinate order")
		}
	}
}
func TestQRFormats(t *testing.T) {
	packed := "0~\x1016!4~\x10c!3~tok"
	for _, v := range []string{"tok", "https://app.example/qr?data=tok&course_id=42&rollcall_id=12", "https://app.example/qr?p=" + url.QueryEscape(packed), url.PathEscape(`{"data":"tok","courseId":"42"}`)} {
		if got, e := QRData(v, 42, 12); e != nil || got != "tok" {
			t.Errorf("parse %q %q %v", v, got, e)
		}
	}
	for _, v := range []string{"", "data:unsafe", "spaces here", "https://phish.invalid/?u=d", "https://class.test/?data=x&courseId=4", "https://class.test/?p=" + url.QueryEscape(packed+"!3~alt"), "https://app.test/?data=x&data=y", `{"data":"x","rollcall_id":13}`, `{"data":"x","data":"y"}`, strings.Repeat("x", 4097)} {
		if _, e := QRData(v, 42, 12); e == nil {
			t.Errorf("accepted invalid qr %q", v[:min(len(v), 40)])
		}
	}
}
func FuzzQRCode(f *testing.F) {
	for _, s := range []string{"0", "%ZZ", "https://x/?p=4~x!3~v", `{"data":"tok","courseId":42}`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { _, _ = QRData(s, 42, 12) })
}
func TestAttendanceReadback(t *testing.T) {
	for _, caseName := range []string{"ok", "history", "unverified", "wrong-code", "timeout", "dry"} {
		t.Run(caseName, func(t *testing.T) {
			puts := 0
			h := withServer(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/api/rollcall/12/answer_number_rollcall":
					puts++
					var v Row
					if r.Method != "PUT" || json.NewDecoder(r.Body).Decode(&v) != nil || v["numberCode"] != "0012" {
						t.Fatal("bad request")
					}
					if caseName == "wrong-code" {
						return reply(`{"message":"wrong_number_code"}`)
					}
					if caseName == "timeout" {
						return nil, errors.New("timeout")
					}
					return reply(`{"success":true}`)
				case "/api/radar/rollcalls":
					if caseName == "ok" {
						return reply(`{"rollcalls":[{"rollcall_id":12,"course_id":42,"status":"on_call_fine"}]}`)
					}
					return reply(`{"rollcalls":[{"rollcall_id":14,"course_id":42,"status":"on_call_fine"}]}`)
				case "/api/course/42/student/7/rollcalls":
					if caseName == "history" {
						return reply(`{"rollcalls":[{"rollcall_id":12,"status":"on_call_fine"}]}`)
					}
					return reply(`{"rollcalls":[]}`)
				}
				t.Fatal("unexpected route", r.URL.Path)
				return nil, nil
			})
			result, e := h.Answer(active("number"), SignInput{Code: "0012"}, caseName == "dry")
			if caseName != "dry" && puts != 1 {
				t.Fatal("write count", puts)
			}
			switch caseName {
			case "dry":
				if e != nil || puts != 0 || result["verified"] != false {
					t.Fatal(e)
				}
			case "ok", "history":
				if e != nil || result["verified"] != true {
					t.Fatal(e)
				}
			case "wrong-code":
				if e == nil || !strings.Contains(e.Error(), "签到码不正确") {
					t.Fatal(e)
				}
			default:
				if !errors.Is(e, ErrUnverified) {
					t.Fatal("accepted unverifiable response", e)
				}
			}
		})
	}
}

func TestCandidatesOnlyUseLiveSessions(t *testing.T) {
	h := withServer(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/radar/rollcalls":
			return reply(`{"rollcalls":[
            {"course_title":"测试 A","rollcall_id":12,"rollcall_status":"in_progress","status":"absent","is_number":true},
            {"course_title":"测试 B","rollcall_id":13,"course_id":2,"rollcall_status":"in_progress","status":"absent","is_radar":true}]}`)
		case "/api/rollcall/12":
			return reply(`{"id":12,"course_id":42}`)
		case "/api/my-courses":
			return reply(`{"courses":[
            {"id":42,"course_code":"CS101"},{"id":300,"course_code":"CS101"},{"id":2,"course_code":"X100"}]}`)
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			return reply("{}")
		}
	})
	for _, tc := range []struct {
		q        string
		id, want int
	}{
		{"cs101", 0, 1}, {"测试", 0, 2}, {"42", 0, 1}, {"测试 A", 13, 0}, {"X100", 12, 0}, {"X100", 13, 1}, {"300", 0, 0},
	} {
		v, e := h.SignCandidates(tc.q, tc.id)
		if e != nil || len(v) != tc.want {
			t.Fatal("candidates", tc, e, len(v))
		}
	}
}

func TestSignDetailIdentityMismatch(t *testing.T) {
	h := withServer(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/radar/rollcalls" {
			return reply(`{"rollcalls":[{"rollcall_id":12,"rollcall_status":"in_progress","status":"absent","is_number":true}]}`)
		}
		return reply(`{"id":24,"course_id":42}`)
	})
	if _, e := h.SignList(); !errors.Is(e, auth.ErrShape) {
		t.Fatal("accepted wrong detail")
	}
}

func TestLiveQRFlags(t *testing.T) {
	for _, sample := range []struct {
		fields Row
		want   string
	}{
		{Row{"is_number": false, "is_radar": false}, "qr"},
		{Row{"is_number": true, "is_radar": false}, "number"},
		{Row{"is_number": false, "is_radar": true}, "radar"},
		{Row{"is_radar": false}, "unknown"},
		{Row{"is_number": false, "is_radar": false, "source": "manual"}, "unknown"},
		{Row{"is_number": false, "is_radar": false, "type": "unknown"}, "unknown"},
		{Row{"is_number": false, "is_radar": false, "is_qr": false}, "unknown"},
		{Row{"is_number": false, "is_radar": false, "is_expired": true}, "unknown"},
		{Row{"is_number": false, "is_radar": false, "is_manual": true}, "unknown"},
	} {
		sample.fields["rollcall_status"] = "in_progress"
		if got := liveSignRow(sample.fields)["type"]; got != sample.want {
			t.Errorf("%v resolved as %v", sample.fields, got)
		}
	}
}
func TestScannerJumpLinks(t *testing.T) {
	p := "0~\x1016!4~\x10c!3~ticket"
	for _, raw := range []string{
		p,
		"/j?p=" + url.QueryEscape(p),
		"/scanner-jumper?_p=" + url.QueryEscape(`{"rollcallId":12,"courseId":42,"data":"ticket"}`),
		"rollcallId~12!courseId~42!data~ticket",
	} {
		if got, err := QRData(raw, 42, 12); err != nil || got != "ticket" {
			t.Fatalf("unexpected parsed value or error %q %v", got, err)
		}
	}
	for _, raw := range []string{
		"0~42!4~13!3~wrong",
		"/j?p=" + url.QueryEscape(p) + "&rollcallId=111",
		p + "!rollcallId~12",
		"/scanner-jumper?_p=" + url.QueryEscape(`{"rollcallId":9,"data":"bad"}`),
		"/j?p=" + url.QueryEscape(p) + "&_p=%7B%7D",
		"/j?_p=" + url.QueryEscape(`{"rollcallId":12,"data":"bad"}`) + "&data=second",
		"/j?p=3~tok!4~%10foo.bar",
	} {
		if _, e := QRData(raw, 42, 12); e == nil {
			t.Error("ambiguous code accepted")
		}
	}
}
