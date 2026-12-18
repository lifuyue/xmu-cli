package school

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lifuyue/xmu-cli/internal/auth"
)

func fatalRead(e error) bool {
	return errors.Is(e, auth.ErrIdentity) || errors.Is(e, auth.ErrRate) || errors.Is(e, auth.ErrRejected) || errors.Is(e, auth.ErrChallenge)
}
func (h *Hub) Agenda(kind string, details bool) (Rows, error) {
	start := ParseTime(Date(h.Now))
	if kind == "tomorrow" {
		start = start.AddDate(0, 0, 1)
	}
	if kind == "week" {
		start = Monday(start)
	}
	end := start.AddDate(0, 0, 1)
	if kind == "week" {
		end = start.AddDate(0, 0, 7)
	}
	rows := Rows{}
	good := 0
	var last error
	use := func(section string, e error) bool {
		if e == nil {
			good++
			return true
		}
		h.Warn(section + " 暂不可用，" + e.Error())
		last = e
		return false
	}
	add := func(task string, r Row, raw, title string) {
		if raw == "" {
			return
		}
		t := ParseTime(raw)
		if t.IsZero() || t.Before(start) || !t.Before(end) {
			return
		}
		x := Row{"kind": task, "at": timestamp(raw), "title": title, "course": r["course"], "id": r["id"]}
		for _, k := range []string{"course_id", "room", "seat", "status", "verified", "url", "teacher", "time", "due", "start", "end", "unread", "period", "type", "week"} {
			if v, ok := r[k]; ok {
				x[k] = v
			}
		}
		var detail string
		switch task {
		case "class":
			detail = field(r, "room")
		case "exam":
			detail = field(r, "room")
			if seat := field(r, "seat"); seat != "" {
				detail += " · " + seat + " 号"
			}
		case "deadline":
			detail = field(r, "course")
		case "sign":
			detail = field(r, "type")
		case "message":
			detail = field(r, "course")
		}
		x["detail"] = detail
		rows = append(rows, x)
	}
	classes, e := h.Schedule("", "")
	if fatalRead(e) {
		return nil, e
	}
	if use("课表", e) {
		for _, r := range classes {
			add("class", r, field(r, "start"), field(r, "course"))
		}
	}
	exams, e := h.Exams("")
	if fatalRead(e) {
		return nil, e
	}
	if use("考试", e) {
		for _, r := range exams {
			if field(r, "start") == "" && field(r, "date") != "" {
				if date := field(r, "date"); date >= Date(start) && date < Date(end) {
					rows = append(rows, Row{"kind": "exam", "title": r["course"], "id": r["id"], "at": date, "detail": "时段待定"})
				}
			} else {
				add("exam", r, field(r, "start"), field(r, "course"))
			}
		}
	}
	todos, e := h.Todos(TodoFilter{Today: kind == "today"})
	if fatalRead(e) {
		return nil, e
	}
	if use("待办", e) {
		for _, r := range todos {
			if r["status"] != "submitted" {
				add("deadline", r, field(r, "due"), field(r, "title"))
			}
		}
	}
	if kind == "today" || kind == "week" {
		calls, e := h.SignList()
		if fatalRead(e) {
			return nil, e
		}
		if use("签到", e) {
			for _, r := range calls {
				if truth(r["active"]) && !truth(r["signed"]) {
					add("sign", r, h.Now.Format(time.RFC3339), field(r, "course"))
				}
			}
		}
		messages, e := h.Inbox(50, true)
		if fatalRead(e) {
			return nil, e
		}
		if use("通知", e) {
			recent := Select(messages, func(m Row) bool { when := ParseTime(m["time"]); return !when.Before(start) && when.Before(end) })
			if details {
				for _, r := range recent {
					add("message", r, field(r, "time"), field(r, "title", "type"))
				}
			} else if len(recent) > 0 {
				rows = append(rows, Row{"kind": "message", "title": fmt.Sprintf("%d 条近期未读消息", len(recent)), "detail": "xmucli inbox --unread", "count": len(recent), "at": ""})
			}
		}
	}
	if good == 0 && last != nil {
		return nil, last
	}
	Asc(rows, "at")
	return rows, nil
}
func (h *Hub) Search(q, course, scope string) (Rows, error) {
	if strings.TrimSpace(q) == "" {
		return nil, errors.New("请输入关键词")
	}
	out := Rows{}
	if scope == "all" || scope == "course" {
		r, e := h.Courses("all")
		if e != nil {
			return nil, e
		}
		for _, v := range r {
			if Matches(v, q, "name", "teacher", "code") {
				out = append(out, Row{"kind": "course", "id": v["id"], "title": v["name"], "course": v["term"], "url": v["url"]})
			}
		}
	}
	for _, s := range []struct {
		name  string
		query func(string) (Rows, error)
	}{{"homework", h.Homeworks}, {"material", h.Materials}, {"notice", h.Notices}} {
		if scope != "all" && scope != s.name {
			continue
		}
		items, e := s.query(course)
		if e != nil {
			if fatalRead(e) || scope != "all" {
				return nil, e
			}
			h.Warn(fmt.Sprintf("%s 查询失败，%v", s.name, e))
			continue
		}
		for _, r := range items {
			if Matches(r, q, "title", "description", "name", "body") {
				out = append(out, Row{"kind": s.name, "course": r["course"], "course_id": r["course_id"], "id": r["id"], "title": first(r, "name", "title"), "url": r["url"]})
			}
		}
	}
	return out, nil
}
