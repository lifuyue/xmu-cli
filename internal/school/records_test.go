package school

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/lifuyue/xmu-cli/internal/auth"
)

func TestTermHandling(t *testing.T) {
	for _, x := range []struct{ date, term string }{{"2026-09-07", "20261"}, {"2026-12-18", "20261"}, {"2027-01-09", "20261"}, {"2027-02-15", "20262"}, {"2027-06-14", "20263"}} {
		if CurrentTerm(ParseTime(x.date)) != x.term {
			t.Fatal(x)
		}
		short, e := termID(FullTerm(x.term), time.Time{})
		if e != nil || short != x.term {
			t.Fatal(x, e)
		}
	}
	for _, bad := range []string{"2026", "2026-2028-1", "123", "20264", "../../"} {
		if _, e := termID(bad, time.Time{}); e == nil {
			t.Fatal("bad semester", bad)
		}
	}
	if Monday(ParseTime("2026-12-20")).Format("2006-01-02") != "2026-12-14" {
		t.Fatal("Sunday mapped to wrong week")
	}
}
func TestScheduleExpandsMaskedWeeksAndMergesRooms(t *testing.T) {
	course := func(code, room string) Row {
		return Row{"XH": "student", "KCDM": code, "KCMC": "测试课", "JASMC": room, "ZCBH": "1010", "XQ": 1, "KSJCDM": 1, "JSJCDM": 2, "KSSJ": 800, "JSSJ": 940}
	}
	list := Rows{course("C1", "A"), course("C1", "B"), course("C2", "A"), course("C1", "A")}
	r, e := expand(list, "20261", ParseTime("2026-09-07"), "student", map[int][2]int{1: {490, 525}})
	if e != nil || len(r) != 4 || r[0]["room"] != "A、B" || r[0]["time"] != "08:10–09:40" || r[2]["week"] != 3 || r[2]["date"] != "2026-09-21" {
		t.Fatal(r, e)
	}
	list[0]["XH"] = "someone-else"
	if _, e = expand(list, "20261", time.Time{}, "student", nil); !errors.Is(e, auth.ErrIdentity) {
		t.Fatal("foreign identity")
	}
	list[0]["XH"] = "student"
	list[0]["ZCBH"] = "100x"
	if _, e = expand(list, "20261", time.Time{}, "student", nil); e == nil {
		t.Fatal("bad week mask accepted")
	}
}
func TestExamAndCalendar(t *testing.T) {
	const term = "2026-2027-1"
	name := strings.Repeat("考核,课程;试验", 12) + "\r\nEND:VEVENT"
	a, e := examRow(Row{"KCM": name, "KCH": "X1", "KSRWID": "123", "XNXQDM": term, "KSRQ": "2027-01-01 00:00:00", "KSSJMS": "2027-01-01 8:30—10:30 (星期五)", "ZWH": "007"}, term, false, ParseTime("2026-12-31T16:00:00Z"))
	if e != nil || a["days"] != 0 || a["time"] != "08:30–10:30" || a["seat"] != "007" {
		t.Fatal(e, a)
	}
	b, e := examRow(Row{"KCM": "另一个考试", "KCH": "Y"}, term, true, time.Now())
	if e != nil || b["scheduled"] != false {
		t.Fatal(e, b)
	}
	calendar, count, e := Calendar(Rows{a, a, b}, "exam", time.Unix(100, 0))
	if e != nil || count != 1 {
		t.Fatal(e, count)
	}
	raw := string(calendar)
	if !strings.Contains(raw, "DTSTART:20270101T003000Z") || strings.Count(raw, "\r\nEND:VEVENT\r\n") != 1 {
		t.Fatal("invalid times or calendar injection")
	}
	for _, line := range strings.Split(raw, "\r\n") {
		if !utf8.ValidString(line) || len(line) > 75 {
			t.Fatal("invalid folded line")
		}
	}
	if _, _, e := Calendar(Rows{b}, "exam", time.Now()); e == nil {
		t.Fatal("exported unarranged exam")
	}
}
func TestScoreEstimates(t *testing.T) {
	records := Rows{
		gradeRecord(Row{"XF": 2, "XSZCJMC": "90", "JDF": 4}),
		gradeRecord(Row{"XF": 1, "XSZCJMC": "0", "JDF": 0}),
		gradeRecord(Row{"XF": 1, "XSZCJMC": "B", "JDF": 3}),
		gradeRecord(Row{"XF": 3, "XSZCJMC": "P", "JDF": 0}),
		gradeRecord(Row{"XF": 3, "XSZCJMC": "DF", "JDF": 0}),
		gradeRecord(Row{"XF": 2, "XSZCJMC": "65", "JDF": 2, "SFYX": "0"}),
		gradeRecord(Row{"XF": 1, "XSZCJMC": "70", "JDF": "N/A"}),
	}
	r := Summary(records)
	if r["counted"] != 3 || r["gpa"] != 2.75 || r["average"] != float64(60) || r["numeric_credits"] != float64(3) {
		t.Fatal(r)
	}
	goal, e := Goal(records, 70, 3)
	if e != nil || goal["required_average"] != float64(80) || !truth(goal["possible"]) {
		t.Fatal(e, goal)
	}
	if Summary(nil)["average"] != nil || Summary(nil)["gpa"] != nil {
		t.Fatal("no grade silently became zero")
	}
}
func TestReconciliation(t *testing.T) {
	ghost := errors.New("no history")
	for _, x := range []struct {
		item     Row
		history  Rows
		err      error
		state    string
		verified bool
	}{
		{Row{}, Rows{}, nil, "pending", true},
		{Row{}, Rows{{"draft": true}}, nil, "draft", true},
		{Row{}, Rows{{"draft": true}, {"draft": false, "id": 17, "score": 0}}, nil, "submitted", true},
		{Row{"count": 1}, nil, nil, "unknown", false},
		{Row{"group": true}, nil, nil, "unknown", false},
		{Row{}, nil, ghost, "unknown", false},
		{Row{"status": "submitted"}, nil, ghost, "submitted", false},
	} {
		reconcile(x.item, x.history, x.err)
		if x.item["status"] != x.state || x.item["verified"] != x.verified {
			t.Fatal(x.item)
		}
		if x.verified && x.state == "submitted" && x.item["score"] != 0 {
			t.Fatal("zero score omitted")
		}
	}
}
func TestTodoCrossChecksAndTimeZone(t *testing.T) {
	h := withServer(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/todos":
			return reply(`{"todo_list":[{"id":1,"type":"homework","course_id":10,"end_time":"2026-10-10T15:59:00Z"},{"id":2,"type":"homework","course_id":10,"end_time":"2026-10-10T16:00:00Z"},{"id":3,"type":"homework","course_id":10,"end_time":"2026-10-10T14:00:00Z"}]}`)
		case "/api/my-courses":
			return reply(`{"courses":[{"id":10,"name":"模拟课程","semester":{"id":9}}]}`)
		case "/api/courses/10/homework-activities":
			return reply(`{"total":3,"homework_activities":[{"id":1,"submitted":false},{"id":2,"submitted":true},{"id":4,"submitted":false,"end_time":"2026-10-01T15:59:00Z"}]}`)
		case "/api/activities/1/students/7/submission_list":
			return reply(`{"list":[{"id":85,"activity_id":1,"is_draft":false}]}`)
		case "/api/activities/3/students/7/submission_list", "/api/activities/4/students/7/submission_list":
			return reply(`{"list":[]}`)
		case "/api/my-semesters":
			return reply(`{"semesters":[{"id":9,"is_active":true}]}`)
		default:
			t.Fatal("unexpected endpoint", r.URL.Path)
			return nil, nil
		}
	})
	h.Now = ParseTime("2026-10-10 12:30")
	r, e := h.Todos(TodoFilter{Today: true})
	if e != nil || len(r) != 2 || r[0]["status"] != "unknown" || r[1]["status"] != "submitted" {
		t.Fatal(r, e)
	}
	r, e = h.Todos(TodoFilter{Overdue: true})
	if e != nil || len(r) != 1 || r[0]["status"] != "pending" || r[0]["id"] != 4 {
		t.Fatal(r, e)
	}
}
func TestCourseResolutionAndIncompleteData(t *testing.T) {
	h := withServer(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/my-semesters":
			return reply(`{"semesters":[{"id":8,"is_active":false},{"id":9,"is_active":true}]}`)
		case "/api/my-courses":
			return reply(`{"courses":[{"id":1,"name":"同名课","semester":{"id":8}},{"id":2,"name":"同名课","semester":{"id":9}},{"id":3,"name":"同名课实验","semester":{"id":9}}]}`)
		case "/api/repeat":
			return reply(`{"total":2,"records":[{"id":1}]}`)
		case "/api/bad":
			return reply(`{"message":"changed"}`)
		}
		return nil, fmt.Errorf("unexpected route")
	})
	r, e := h.Course("同名课")
	if e != nil || r["id"] != 2 {
		t.Fatal(r, e)
	}
	r, e = h.Course("1")
	if e != nil || r["id"] != 1 {
		t.Fatal(r, e)
	}
	if _, e = h.Course("同名"); e == nil {
		t.Fatal("ambiguous short title accepted")
	}
	for _, path := range []string{"/api/repeat", "/api/bad"} {
		if _, e = h.pages(path, "records", 1); e == nil {
			t.Fatal("silent partial page", path)
		}
	}
}
func TestJWReadingRequiresOwnRecordAndCompletePages(t *testing.T) {
	for _, bad := range []bool{false, true} {
		h := withServer(t, func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/appShow":
				return &http.Response{StatusCode: 302, Header: http.Header{"Location": {auth.JWBase + auth.Timetable.Base + "*default/index.do"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
			case auth.Timetable.Base + "*default/index.do":
				return reply("ok")
			case auth.Timetable.Base + "wdkcb/initXsxx.do":
				return reply(`{"success":true,"data":{"XH":"student"}}`)
			case auth.Timetable.Base + "modules/demo/list.do":
				if e := r.ParseForm(); e != nil {
					t.Fatal(e)
				}
				user := "student"
				if bad {
					user = "other"
				}
				return reply(fmt.Sprintf(`{"code":"0","datas":{"list":{"totalSize":2,"rows":[{"WID":"%s","XH":"%s"}]}}}`, r.Form.Get("pageNumber"), user))
			}
			t.Fatal("unexpected page")
			return nil, nil
		})
		r, e := h.emap(auth.Timetable, "demo", "list", nil, true)
		if bad && !errors.Is(e, auth.ErrIdentity) {
			t.Fatal(e)
		}
		if !bad && (e != nil || len(r) != 2) {
			t.Fatal(r, e)
		}
	}
}
