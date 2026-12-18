package school

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lifuyue/xmu-cli/internal/auth"
)

func Uploads(r Row) Rows {
	list := Rows{}
	for _, v := range rows(r["uploads"]) {
		if truth(v["deleted"]) {
			continue
		}
		name := field(v, "name", "file_name")
		if name == "" || Int(v["id"]) <= 0 {
			continue
		}
		allowed := true
		for _, key := range []string{"allow_download", "origin_allow_download"} {
			if val, ok := v[key]; ok && val != nil && !truth(val) {
				allowed = false
			}
		}
		list = append(list, Row{"id": Int(v["id"]), "name": name, "size": v["size"], "downloadable": allowed, "type": field(v, "type")})
	}
	return list
}
func homeworkRow(m Row) Row {
	data := obj(m["data"])
	id := Int(m["id"])
	cid := Int(m["course_id"])
	state := "unknown"
	switch {
	case strings.Contains(strings.ToLower(field(m, "submitted_status")), "draft"):
		state = "draft"
	case m["submitted"] == true || Int(m["user_submit_count"]) > 0:
		state = "submitted"
	case m["submitted"] == false || m["user_submit_count"] != nil && Str(m["user_submit_count"]) == "0":
		state = "pending"
	}
	r := Row{"id": id, "course_id": cid, "title": field(m, "title"), "type": "homework", "status": state, "due": timestamp(first(m, "end_time", "deadline")), "start": timestamp(m["start_time"]), "open": truth(m["is_in_progress"]) && !truth(m["is_closed"]), "group": truth(m["submit_by_group"]) || field(data, "homework_type") == "group", "description": Text(field(data, "description")), "form": field(data, "homework_type"), "attachments": Uploads(m), "score_rule": data["score_rule"], "count": m["user_submit_count"], "weight": m["score_percentage"], "source": "course"}
	if truth(m["score_published"]) || truth(m["is_announce_score_time_passed"]) {
		r["score"] = m["score"]
	}
	if cid > 0 {
		r["url"] = activityURL(cid, id)
	}
	return r
}
func activityURL(cid, id int) string {
	return fmt.Sprintf("%s/course/%d/learning-activity#/%d", auth.LNTBase, cid, id)
}
func (h *Hub) homeworkList(id int) (Rows, error) {
	ls, e := h.pages(fmt.Sprintf("/api/courses/%d/homework-activities", id), "homework_activities", 100)
	if e != nil {
		return nil, e
	}
	out := Rows{}
	for _, m := range ls {
		if m["published"] == false {
			continue
		}
		if Int(m["id"]) <= 0 {
			return nil, auth.ErrShape
		}
		x := homeworkRow(m)
		if Int(m["course_id"]) != 0 && Int(m["course_id"]) != id {
			return nil, auth.ErrShape
		}
		x["course_id"] = id
		x["url"] = activityURL(id, Int(x["id"]))
		out = append(out, x)
	}
	return out, nil
}
func (h *Hub) Homeworks(course string) (Rows, error) {
	r, e := h.ForCourses(course, (*Hub).homeworkList)
	Asc(r, "due")
	return r, e
}
func (h *Hub) History(id int) (Rows, error) {
	if h.C.UserID == 0 {
		if e := h.C.LNTIdentity(h.Ctx, true); e != nil {
			return nil, e
		}
	}
	d, e := h.lnt(fmt.Sprintf("/api/activities/%d/students/%d/submission_list", id, h.C.UserID), nil)
	if e != nil {
		return nil, e
	}
	entries, e := require(d, "list")
	if e != nil {
		return nil, e
	}
	out := Rows{}
	for _, r := range entries {
		if r["activity_id"] != nil && Int(r["activity_id"]) != id {
			return nil, auth.ErrShape
		}
		draft, known := r["is_draft"].(bool)
		if !known || Int(r["id"]) <= 0 {
			return nil, auth.ErrShape
		}
		m := Row{"id": Int(r["id"]), "activity_id": id, "draft": draft, "submitted_at": timestamp(first(r, "submitted_at", "created_at")), "comment": Text(field(r, "comment")), "uploads": Uploads(r), "latest": truth(r["is_latest_version"])}
		if truth(r["is_announce_score_time_passed"]) || truth(r["marked_submitted"]) && r["is_announce_score_time_passed"] == nil {
			m["score"] = first(r, "final_score", "score")
			m["feedback"] = Text(field(r, "instructor_comment"))
			correct := obj(r["submission_correct"])
			if m["feedback"] == "" {
				m["feedback"] = Text(field(correct, "comment"))
			}
			m["feedback_files"] = Uploads(correct)
		}
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool { return Str(out[i]["submitted_at"]) > Str(out[j]["submitted_at"]) })
	return out, nil
}

// Drafts do not supersede a formal submission. An incomplete or conflicting
// response must never be promoted to "pending" by the mere presence of a todo.
func reconcile(item Row, log Rows, err error) {
	hadSubmit := item["status"] == "submitted" || Int(item["count"]) > 0
	if err != nil {
		if !hadSubmit {
			item["status"] = "unknown"
		}
		item["verified"] = false
		return
	}
	count := 0
	for _, x := range log {
		if x["draft"] == false {
			if count == 0 {
				item["last_submission"] = x["id"]
				item["submitted_at"] = x["submitted_at"]
				if x["score"] != nil {
					item["score"] = x["score"]
				}
				if x["feedback"] != nil {
					item["feedback"] = x["feedback"]
				}
			}
			count++
		}
	}
	item["verified"] = true
	if count > 0 {
		item["status"] = "submitted"
		item["count"] = count
		return
	}
	if hadSubmit || truth(item["group"]) {
		item["status"] = "unknown"
		item["verified"] = false
		return
	}
	item["status"] = "pending"
	if len(log) > 0 {
		item["status"] = "draft"
	}
}
func (h *Hub) Homework(id int) (Row, error) {
	d, e := h.lnt(fmt.Sprintf("/api/activities/%d?sub_course_id=0", id), nil)
	if e != nil {
		return nil, e
	}
	if Int(d["id"]) != id || Int(d["course_id"]) <= 0 || d["type"] != "homework" {
		return nil, errors.New("该 ID 不是可访问的作业")
	}
	r := homeworkRow(d)
	history, e := h.History(id)
	reconcile(r, history, e)
	if e != nil {
		h.Warn("无法核对提交历史，" + e.Error())
	}
	r["source"] = "activity+history"
	if list, err := h.Courses("all"); err == nil {
		for _, c := range list {
			if c["id"] == r["course_id"] {
				r["course"] = c["name"]
				break
			}
		}
	}
	return r, nil
}

type TodoFilter struct {
	Course, Kind                  string
	Today, Overdue, Pending, Full bool
	Within                        time.Duration
}

func (h *Hub) Todos(f TodoFilter) (Rows, error) {
	d, e := h.lnt("/api/todos", nil)
	if e != nil {
		return nil, e
	}
	upstream, e := require(d, "todo_list")
	if e != nil {
		return nil, e
	}
	var courseID int
	if f.Course != "" {
		course, e := h.Course(f.Course)
		if e != nil {
			return nil, e
		}
		courseID = Int(course["id"])
	}
	items := Rows{}
	byID := map[int]Row{}
	for _, t := range upstream {
		id, cid := Int(t["id"]), Int(t["course_id"])
		if courseID != 0 && cid != courseID {
			continue
		}
		if id <= 0 {
			return nil, auth.ErrShape
		}
		r := Row{"id": id, "course_id": cid, "course": field(t, "course_name"), "title": field(t, "title"), "type": field(t, "type"), "due": timestamp(t["end_time"]), "locked": truth(t["is_locked"]), "status": "unknown", "source": "todos", "verified": false, "url": activityURL(cid, id)}
		items = append(items, r)
		if r["type"] == "homework" {
			byID[id] = r
		}
	}
	expand := f.Overdue || f.Full || f.Pending
	if f.Kind == "" || f.Kind == "homework" {
		var all Rows
		if expand {
			all, e = h.Homeworks(f.Course)
			if e != nil {
				return nil, e
			}
		} else {
			// Only look up courses represented by this filtered view. Each course
			// lookup verifies the personal aggregate without loading classmates' data.
			checked := map[int]bool{}
			var ids []int
			for _, item := range items {
				cid := Int(item["course_id"])
				if item["type"] != "homework" || cid <= 0 || checked[cid] || !f.matches(item, h.Now) {
					continue
				}
				checked[cid] = true
				ids = append(ids, cid)
			}
			matrix, err := h.independentReads(ids, (*Hub).homeworkList)
			if err != nil {
				return nil, err
			}
			for i, r := range matrix {
				if r.err != nil {
					h.Warn(fmt.Sprintf("课程 %d 作业状态不可用，%v", ids[i], r.err))
					continue
				}
				all = append(all, r.rows...)
			}
		}
		for _, hw := range all {
			id := Int(hw["id"])
			if existing := byID[id]; existing != nil {
				if existing["course_id"] != hw["course_id"] {
					return nil, auth.ErrShape
				}
				for _, k := range []string{"group", "count", "status", "open"} {
					existing[k] = hw[k]
				}
				if hw["due"] != "" {
					existing["due"] = hw["due"]
				}
				existing["source"] = "todos+course"
			} else if expand && (hw["status"] != "submitted" || f.Full) {
				r := Row{"source": "course", "verified": false}
				for _, k := range []string{"id", "course_id", "course", "title", "type", "status", "due", "group", "count", "url", "open"} {
					r[k] = hw[k]
				}
				items = append(items, r)
			}
		}
	}
	out := Rows{}
	failures := 0
	var ids []int
	for _, r := range items {
		if f.matches(r, h.Now) && r["type"] == "homework" {
			ids = append(ids, Int(r["id"]))
		}
	}
	logs, e := h.independentReads(ids, (*Hub).History)
	if e != nil {
		return nil, e
	}
	historyIndex := 0
	for _, r := range items {
		if !f.matches(r, h.Now) {
			continue
		}
		due := ParseTime(r["due"])
		r["overdue"] = !due.IsZero() && due.Before(h.Now)
		if r["type"] == "homework" {
			history, err := logs[historyIndex].rows, logs[historyIndex].err
			historyIndex++
			if e := h.Ctx.Err(); e != nil {
				return nil, e
			}
			if fatalRead(err) || errors.Is(err, auth.ErrExpired) {
				return nil, err
			}
			reconcile(r, history, err)
			if err == nil {
				if r["source"] == "todos" && r["status"] == "pending" {
					r["status"] = "unknown"
					r["verified"] = false
				}
				r["source"] = Str(r["source"]) + "+history"
			}
			if err != nil {
				failures++
			}
		}
		if (f.Pending || f.Overdue) && r["status"] == "submitted" {
			continue
		}
		out = append(out, r)
	}
	if failures > 0 {
		h.Warn(fmt.Sprintf("%d 项作业的提交记录读取失败，状态未完全核实", failures))
	}
	Asc(out, "due")
	return out, nil
}

func (f TodoFilter) matches(item Row, now time.Time) bool {
	if f.Kind != "" && item["type"] != f.Kind {
		return false
	}
	due := ParseTime(item["due"])
	switch {
	case f.Today:
		return Date(due) == Date(now)
	case f.Overdue:
		return !due.IsZero() && due.Before(now)
	case f.Within > 0:
		return !due.Before(now) && !due.After(now.Add(f.Within))
	}
	return true
}
