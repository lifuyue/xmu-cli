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

var weekMask = regexp.MustCompile(`^[01]{1,60}$`)

func minute(v any) int {
	s := strings.Replace(Str(v), ":", "", 1)
	if len(s) < 3 || len(s) > 4 {
		return -1
	}
	n, e := strconv.Atoi(s)
	if e != nil || n >= 2400 || n < 0 || n%100 >= 60 {
		return -1
	}
	return n/100*60 + n%100
}
func (h *Hub) anchor(semester, firstDay string) (time.Time, error) {
	date := firstDay
	if date == "" {
		date = mondays[semester]
	}
	if date != "" {
		t, e := time.ParseInLocation("2006-01-02", date, China)
		if e != nil || t.Weekday() != time.Monday {
			return time.Time{}, errors.New("--week1 应为第一教学周的周一，格式为 YYYY-MM-DD")
		}
		return t, nil
	}
	if semester == CurrentTerm(h.Now) {
		m, e := h.jw(auth.Timetable, "wdkcb/getZcxx.do", url.Values{"XNXQDM": {semester}})
		if e != nil {
			return time.Time{}, e
		}
		week := Int(m["currentZc"])
		if week >= 2 && week <= 30 {
			h.Warn("该学期尚无内置校历，已按教务当前周次反推第一周")
			return Monday(h.Now).AddDate(0, 0, -(week-1)*7), nil
		}
	}
	return time.Time{}, errors.New("无法确定该学期第一周，请提供 --week1 YYYY-MM-DD")
}
func (h *Hub) Schedule(semester, firstDay string) (Rows, error) {
	term, e := termID(semester, h.Now)
	if e != nil {
		return nil, e
	}
	key := "schedule/" + term + "/" + firstDay
	if h.schedule[key] == nil {
		h.schedule[key] = h.Cache.read(key)
	}
	if h.schedule[key] != nil {
		return h.schedule[key], nil
	}
	first, e := h.anchor(term, firstDay)
	if e != nil {
		return nil, e
	}
	args := url.Values{"XNXQDM": {term}, "XH": {h.C.Username}}
	data, e := h.jw(auth.Timetable, "wdkcb/queryXspkjg.do", args)
	if e != nil {
		return nil, e
	}
	entries, e := require(data, "pkjgList")
	if e != nil {
		return nil, e
	}
	intervals, e := h.jw(auth.Timetable, "wdkcb/queryXsskjc.do", args)
	if e != nil {
		return nil, e
	}
	clock := map[int][2]int{}
	for _, period := range rows(intervals["data"]) {
		clock[Int(period["DM"])] = [2]int{minute(period["KSSJ"]), minute(period["JSSJ"])}
	}
	out, e := expand(entries, term, first, h.C.Username, clock)
	if e != nil {
		return nil, e
	}
	h.schedule[key] = out
	h.Cache.store(key, out, h.Now)
	return out, nil
}
func expand(list Rows, term string, first time.Time, username string, clock map[int][2]int) (Rows, error) {
	out := Rows{}
	seen := map[string]Row{}
	for _, v := range list {
		if xh := field(v, "XH"); xh != "" && xh != username {
			return nil, auth.ErrIdentity
		}
		day, begin, end := Int(v["XQ"]), Int(v["KSJCDM"]), Int(v["JSJCDM"])
		mask := field(v, "ZCBH")
		course := field(v, "KCMC")
		room := field(v, "JASMC")
		code := field(v, "KCDM")
		if !weekMask.MatchString(mask) || day < 1 || day > 7 || course == "" || begin < 1 || end < begin {
			return nil, fmt.Errorf("课表日期或节次 %w", auth.ErrShape)
		}
		a, b := minute(v["KSSJ"]), minute(v["JSSJ"])
		if t, ok := clock[begin]; ok && t[0] >= 0 {
			a = t[0]
		}
		if t, ok := clock[end]; ok && t[1] >= 0 {
			b = t[1]
		}
		if a < 0 || b <= a {
			return nil, fmt.Errorf("课表时间 %w", auth.ErrShape)
		}
		for w, flag := range mask {
			if flag != '1' {
				continue
			}
			when := first.AddDate(0, 0, w*7+day-1)
			start := when.Add(time.Duration(a) * time.Minute)
			finish := when.Add(time.Duration(b) * time.Minute)
			id := strings.Join([]string{term, code, field(v, "BJDM"), Date(when), strconv.Itoa(begin), strconv.Itoa(end)}, "-")
			if prev := seen[id]; prev != nil {
				for _, kv := range []struct{ key, value string }{{"room", room}, {"teacher", field(v, "JSXM")}, {"note", field(v, "KBBZ")}} {
					if kv.value == "" {
						continue
					}
					old := field(prev, kv.key)
					if old == "" {
						prev[kv.key] = kv.value
					} else if !strings.Contains("、"+old+"、", "、"+kv.value+"、") {
						prev[kv.key] = old + "、" + kv.value
					}
				}
				continue
			}
			out = append(out, Row{"id": id, "course": course, "code": code, "semester": term, "room": room, "teacher": field(v, "JSXM"), "date": Date(when), "weekday": day, "week": w + 1, "period": fmt.Sprintf("%d-%d", begin, end), "from": begin, "to": end, "time": start.Format("15:04") + "–" + finish.Format("15:04"), "start": start.Format(time.RFC3339), "end": finish.Format(time.RFC3339), "note": field(v, "KBBZ")})
			seen[id] = out[len(out)-1]
		}
	}
	Asc(out, "start")
	return out, nil
}
func (h *Hub) Adjustments(semester string) (Rows, error) {
	term, e := termID(semester, h.Now)
	if e != nil {
		return nil, e
	}
	d, e := h.jw(auth.Timetable, "wdkcb/queryXspkjg.do", url.Values{"XNXQDM": {term}, "XH": {h.C.Username}})
	if e != nil {
		return nil, e
	}
	entries, e := require(d, "ttbList")
	if e != nil {
		return nil, e
	}
	out := Rows{}
	for _, v := range entries {
		if xh := field(v, "XH"); xh != "" && xh != h.C.Username {
			return nil, auth.ErrIdentity
		}
		out = append(out, Row{"course": v["KCMC"], "code": v["KCDM"], "previous_weeks": v["YZCMC"], "previous_day": v["YSKXQ"], "previous_room": v["YJASMC"], "weeks": v["XZCMC"], "day": v["XSKXQ"], "room": v["XJASMC"], "previous_period": field(v, "YKSJC") + "-" + field(v, "YJSJC"), "period": field(v, "XKSJC") + "-" + field(v, "XJSJC")})
	}
	return out, nil
}
func OnDay(r Rows, d time.Time) Rows {
	return Select(r, func(x Row) bool { return Str(x["date"]) == Date(d) })
}
func Between(r Rows, start, end time.Time) Rows {
	return Select(r, func(x Row) bool { return Str(x["date"]) >= Date(start) && Str(x["date"]) < Date(end) })
}
func (h *Hub) FreeSlots(semester, firstDay string, day time.Time) (Rows, error) {
	term, e := termID(semester, h.Now)
	if e != nil {
		return nil, e
	}
	classes, e := h.Schedule(term, firstDay)
	if e != nil {
		return nil, e
	}
	monday, e := h.anchor(term, firstDay)
	if e != nil {
		return nil, e
	}
	wk := int(Monday(day).Sub(monday)/(7*24*time.Hour)) + 1
	info, e := h.jw(auth.Timetable, "wdkcb/getZcxx.do", url.Values{"XNXQDM": {term}})
	if e != nil {
		return nil, e
	}
	if wk < 1 || wk > len(rows(info["zcList"])) {
		return nil, errors.New("该日期不在指定学期教学周内")
	}
	periods, e := h.jw(auth.Timetable, "wdkcb/queryXsskjc.do", url.Values{"XNXQDM": {term}, "XH": {h.C.Username}})
	if e != nil {
		return nil, e
	}
	busy := map[int]bool{}
	for _, r := range OnDay(classes, day) {
		for p := Int(r["from"]); p <= Int(r["to"]); p++ {
			busy[p] = true
		}
	}
	out := Rows{}
	for _, p := range rows(periods["data"]) {
		id := Int(p["DM"])
		if busy[id] {
			continue
		}
		a, b := minute(p["KSSJ"]), minute(p["JSSJ"])
		if a < 0 || b <= a {
			return nil, auth.ErrShape
		}
		out = append(out, Row{"period": id, "date": Date(day), "time": fmt.Sprintf("%02d:%02d–%02d:%02d", a/60, a%60, b/60, b%60)})
	}
	return out, nil
}

var examTime = regexp.MustCompile(`(\d{1,2}:\d{2})\s*[-—–~至]\s*(\d{1,2}:\d{2})`)

func examRow(m Row, term string, unscheduled bool, now time.Time) (Row, error) {
	if x := field(m, "XNXQDM"); x != "" && x != term {
		return nil, auth.ErrIdentity
	}
	title, code := field(m, "KCM", "KCMC"), field(m, "KCH")
	id := field(m, "KSRWID", "KSDM")
	if unscheduled {
		id = "pending-" + code
	}
	if title == "" || id == "" {
		return nil, auth.ErrShape
	}
	value := Row{"id": id, "course": title, "code": code, "semester": term, "date": "", "time": "", "room": field(m, "JASMC"), "seat": field(m, "ZWH"), "name": field(m, "KSMC"), "mode": field(m, "KSXS_DISPLAY"), "scheduled": false, "upcoming": false, "start": "", "end": ""}
	if unscheduled {
		return value, nil
	}
	raw := field(m, "KSRQ")
	if raw == "" {
		return value, nil
	}
	if len(raw) > 10 {
		raw = raw[:10]
	}
	date := ParseTime(raw)
	if date.IsZero() {
		return nil, auth.ErrShape
	}
	value["date"] = Date(date)
	value["scheduled"] = true
	value["upcoming"] = Date(date) >= Date(now)
	value["days"] = int(date.Sub(ParseTime(Date(now))).Hours() / 24)
	if parts := examTime.FindStringSubmatch(field(m, "KSSJMS")); len(parts) == 3 {
		a, b := minute(parts[1]), minute(parts[2])
		if a < 0 || b <= a {
			return nil, auth.ErrShape
		}
		start := date.Add(time.Duration(a) * time.Minute)
		end := date.Add(time.Duration(b) * time.Minute)
		value["start"] = start.Format(time.RFC3339)
		value["end"] = end.Format(time.RFC3339)
		value["time"] = start.Format("15:04") + "–" + end.Format("15:04")
		value["upcoming"] = end.After(now)
	}
	return value, nil
}
func (h *Hub) Exams(semester string) (Rows, error) {
	short, e := termID(semester, h.Now)
	if e != nil {
		return nil, e
	}
	term := FullTerm(short)
	out := Rows{}
	pending := map[string]bool{}
	for i, op := range []string{"cxxsksap", "cxyxkwapkwdkc"} {
		list, e := h.emap(examsApp, "wdksap", op, url.Values{"XNXQDM": {term}}, true)
		if e != nil {
			if i == 1 && len(out) > 0 {
				h.Warn("无法读取待排考试，" + e.Error())
				break
			}
			return nil, e
		}
		for _, m := range list {
			v, e := examRow(m, term, i > 0, h.Now)
			if e != nil {
				return nil, e
			}
			if v["scheduled"] == false {
				key := field(v, "code", "course")
				if pending[key] {
					continue
				}
				pending[key] = true
			}
			out = append(out, v)
		}
	}
	Asc(out, "start")
	return out, nil
}
