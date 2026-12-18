package school

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/lifuyue/xmu-cli/internal/auth"
)

var (
	examsApp       = auth.App{ID: "4768687067472349", Base: "/jwapp/sys/studentWdksapApp/", Role: true}
	gradesApp      = auth.App{ID: "4768574631264620", Base: "/jwapp/sys/cjcx/", Role: true}
	rankApp        = auth.App{ID: "4767629148181062", Base: "/jwapp/sys/jdfpm/", Role: true}
	progressApp    = auth.App{ID: "4980269146247992", Base: "/jwapp/sys/xywccx/", Role: true}
	planApp        = auth.App{ID: "4766859113956613", Base: "/jwapp/sys/xsfacx/", Role: true}
	certificateApp = auth.App{ID: "6925823576580372", Base: "/jwapp/sys/zmsqxmu/", Role: true}
)

func (h *Hub) Apps() (Rows, error) {
	b, e := h.C.JWDirectory(h.Ctx)
	if e != nil {
		return nil, e
	}
	m, e := parse(b)
	if e != nil {
		return nil, e
	}
	if m["hasLogin"] == false {
		return nil, auth.ErrExpired
	}
	r, e := require(m, "searchResult")
	if e != nil {
		return nil, e
	}
	mapping := map[string]string{auth.Timetable.ID: "schedule", examsApp.ID: "exam", gradesApp.ID: "grade", rankApp.ID: "grade rank", progressApp.ID: "academic credits", planApp.ID: "academic plan", certificateApp.ID: "academic certificates"}
	out := Rows{}
	for _, v := range r {
		id := field(v, "appId")
		if _, e := strconv.ParseUint(id, 10, 64); e != nil {
			return nil, auth.ErrShape
		}
		labels := []string{}
		for _, k := range rows(v["categoryList"]) {
			labels = append(labels, field(k, "categoryName"))
		}
		out = append(out, Row{"id": id, "name": v["appName"], "category": strings.Join(labels, " / "), "available": truth(v["hasPermission"]) && !truth(v["maintaining"]), "command": mapping[id], "url": auth.JWBase + "/appShow?appId=" + id})
	}
	return out, nil
}

// emap reads the student's JW table and verifies pagination and identity.
// The university wraps some non-paginated tables in the same envelope.
func (h *Hub) emap(app auth.App, module, operation string, params url.Values, paged bool) (Rows, error) {
	if params == nil {
		params = url.Values{}
	}
	path := "modules/" + module + "/" + operation + ".do"
	out := Rows{}
	seen := map[string]bool{}
	for page := 1; page <= 100; page++ {
		if paged {
			params.Set("pageNumber", strconv.Itoa(page))
			params.Set("pageSize", "100")
		}
		m, e := h.jw(app, path, params)
		if e != nil {
			return nil, e
		}
		node := obj(obj(m["datas"])[operation])
		ext := obj(node["extParams"])
		if ext["code"] != nil && Str(ext["code"]) != "1" {
			return nil, fmt.Errorf("教务应用未开放本次查询 %s", operation)
		}
		records, e := require(node, "rows")
		if e != nil {
			return nil, fmt.Errorf("%s %w", operation, e)
		}
		for _, r := range records {
			if xh := field(r, "XH"); xh != "" && xh != h.C.Username {
				return nil, auth.ErrIdentity
			}
			if k := field(r, "WID", "KSRWID"); k != "" && paged {
				if seen[k] {
					return nil, errors.New("教务分页中出现了重复记录")
				}
				seen[k] = true
			}
		}
		out = append(out, records...)
		if node["totalSize"] == nil {
			if paged && len(records) == 100 {
				return nil, auth.ErrShape
			}
			return out, nil
		}
		total, err := strconv.Atoi(Str(node["totalSize"]))
		if err != nil || total < 0 {
			return nil, auth.ErrShape
		}
		if total == len(out) {
			return out, nil
		}
		if !paged || len(records) == 0 || len(out) > total {
			return nil, fmt.Errorf("教务数据返回不完整 %s (%d/%d)", operation, len(out), total)
		}
	}
	return nil, errors.New("教务分页超过安全上限")
}

// First teaching Mondays from the academic calendar, not registration Sundays.
// Source: https://jwc.xmu.edu.cn/js/school.js (2026-12-18). A new calendar
// can also be supplied at runtime with --week1 without a binary update.
var mondays = map[string]string{
	"20221": "2022-09-12", "20222": "2023-02-13", "20223": "2023-07-03",
	"20231": "2023-09-11", "20232": "2024-02-26", "20233": "2024-06-24",
	"20241": "2024-09-02", "20242": "2025-02-17", "20243": "2025-06-23",
	"20251": "2025-09-01", "20252": "2026-03-02", "20253": "2026-06-29",
	"20261": "2026-09-07", "20262": "2027-02-15", "20263": "2027-06-14",
}
var shortTerm = regexp.MustCompile(`^20[0-9]{2}[1239]$`)
var longTerm = regexp.MustCompile(`^(20[0-9]{2})-(20[0-9]{2})-([1239])$`)

func FullTerm(short string) string {
	if !shortTerm.MatchString(short) {
		return ""
	}
	year := Int(short[:4])
	return fmt.Sprintf("%d-%d-%s", year, year+1, short[4:])
}
func CurrentTerm(t time.Time) string {
	t = t.In(China)
	// Use exact teaching boundaries where published, including short terms.
	if Date(t) >= "2022-09-12" && Date(t) < "2027-09-01" {
		choice := ""
		for key, date := range mondays {
			if date <= Date(t) && key > choice {
				choice = key
			}
		}
		return choice
	}
	y, m, _ := t.Date()
	if m >= 9 {
		return fmt.Sprintf("%d1", y)
	}
	if m == 1 {
		return fmt.Sprintf("%d1", y-1)
	}
	if m >= 7 {
		return fmt.Sprintf("%d3", y-1)
	}
	return fmt.Sprintf("%d2", y-1)
}
func termID(raw string, now time.Time) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "current" {
		return CurrentTerm(now), nil
	}
	if shortTerm.MatchString(raw) {
		return raw, nil
	}
	if m := longTerm.FindStringSubmatch(raw); len(m) > 0 && Int(m[2]) == Int(m[1])+1 {
		return m[1] + m[3], nil
	}
	return "", errors.New("教务学期格式示例为 20261 或 2026-2027-1")
}
func (h *Hub) JWTerms() (Rows, error) {
	r, e := h.emap(auth.Timetable, "xskcb", "kfdxnxqcx", nil, false)
	if e != nil {
		return nil, e
	}
	out := Rows{}
	current := CurrentTerm(h.Now)
	for _, v := range r {
		id := field(v, "XNXQDM")
		if !shortTerm.MatchString(id) {
			continue
		}
		x := Row{"semester": id, "name": v["XNXQDM_DISPLAY"], "first_monday": mondays[id], "current": current == id}
		if current == id {
			resp, e := h.jw(auth.Timetable, "wdkcb/getZcxx.do", url.Values{"XNXQDM": {id}})
			if e != nil {
				return nil, e
			}
			x["week"] = resp["currentZc"]
			x["weeks"] = len(rows(resp["zcList"]))
		}
		out = append(out, x)
	}
	return out, nil
}
func Monday(t time.Time) time.Time {
	d := t.In(China)
	return time.Date(d.Year(), d.Month(), d.Day()-(int(d.Weekday())+6)%7, 0, 0, 0, 0, China)
}
