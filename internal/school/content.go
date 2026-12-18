package school

import (
	"fmt"
	"sort"

	"github.com/lifuyue/xmu-cli/internal/auth"
)

func (h *Hub) Materials(course string) (Rows, error) {
	return h.ForCourses(course, func(h *Hub, cid int) (Rows, error) {
		list, e := h.pages(fmt.Sprintf("/api/course/%d/coursewares", cid), "activities", 100)
		if e != nil {
			return nil, e
		}
		out := Rows{}
		seen := map[int]bool{}
		for _, r := range list {
			if r["published"] == false {
				continue
			}
			for _, file := range Uploads(r) {
				if seen[Int(file["id"])] {
					continue
				}
				seen[Int(file["id"])] = true
				file["activity_id"] = r["id"]
				file["module_id"] = r["module_id"]
				file["title"] = field(r, "title")
				file["url"] = activityURL(cid, Int(r["id"]))
				file["updated"] = timestamp(first(r, "updated_at", "created_at"))
				out = append(out, file)
			}
		}
		return out, nil
	})
}
func bulletin(m Row) Row {
	return Row{"id": m["id"], "title": field(m, "title"), "time": timestamp(m["created_at"]), "author": field(obj(m["created_by"]), "name"), "body": Text(field(m, "content")), "attachments": Uploads(m)}
}
func (h *Hub) Notices(course string) (Rows, error) {
	out, e := h.ForCourses(course, func(h *Hub, id int) (Rows, error) {
		m, e := h.lnt(fmt.Sprintf("/api/courses/%d/bulletins", id), nil)
		if e != nil {
			return nil, e
		}
		list, e := require(m, "bulletins")
		if e != nil {
			return nil, e
		}
		r := Rows{}
		for _, b := range list {
			if !truth(b["deleted"]) {
				r = append(r, bulletin(b))
			}
		}
		return r, nil
	})
	sort.SliceStable(out, func(i, j int) bool { return Str(out[i]["time"]) > Str(out[j]["time"]) })
	return out, e
}
func (h *Hub) Notice(cid, id int) (Row, error) {
	d, e := h.lnt(fmt.Sprintf("/api/courses/%d/bulletins/%d", cid, id), nil)
	if e != nil {
		return nil, e
	}
	if Int(d["id"]) != id {
		return nil, auth.ErrShape
	}
	r := bulletin(d)
	r["course_id"] = cid
	return r, nil
}
func (h *Hub) Inbox(limit int, unread bool) (Rows, error) {
	if h.C.UserID == 0 {
		if e := h.C.LNTIdentity(h.Ctx, true); e != nil {
			return nil, e
		}
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	d, e := h.lnt(fmt.Sprintf("/ntf/users/%d/notifications?limit=%d&additionalFields=unread_count", h.C.UserID, limit), nil)
	if e != nil {
		return nil, e
	}
	entries, e := require(d, "notifications")
	if e != nil {
		return nil, e
	}
	out := Rows{}
	for _, n := range entries {
		if unread && !truth(n["unread"]) {
			continue
		}
		p := obj(n["payload"])
		out = append(out, Row{"id": n["id"], "unread": truth(n["unread"]), "time": timestamp(n["timestamp"]), "type": field(n, "type"), "course": field(p, "course_name"), "course_id": p["course_id"], "activity_id": first(p, "activity_id", "homework_id", "exam_id", "bulletin_id"), "title": field(p, "activity_title", "title", "homework_title", "exam_title", "bulletin_title", "name"), "unread_total": d["unread_count"]})
	}
	return out, nil
}
func quiz(m Row) Row {
	return Row{"id": Int(m["id"]), "title": m["title"], "start": timestamp(m["start_time"]), "due": timestamp(m["end_time"]), "submitted": m["submit_times"], "score": first(m, "final_score", "score"), "questions": m["subjects_count"], "closed": m["is_closed"], "reviewable": m["announce_answer_status"] == "immediate_announce" || truth(m["is_announce_answer_time_passed"]), "type": "quiz"}
}
func (h *Hub) Quizzes(course string) (Rows, error) {
	out, e := h.ForCourses(course, func(h *Hub, cid int) (Rows, error) {
		list, e := h.pages(fmt.Sprintf("/api/courses/%d/exam-list", cid), "exams", 50)
		if e != nil {
			return nil, e
		}
		result := Rows{}
		for _, m := range list {
			result = append(result, quiz(m))
		}
		return result, nil
	})
	Asc(out, "due")
	return out, e
}
func (h *Hub) Quiz(id int) (Row, error) {
	m, e := h.lnt(fmt.Sprintf("/api/exams/%d", id), nil)
	if e != nil {
		return nil, e
	}
	if Int(m["id"]) != id {
		return nil, auth.ErrShape
	}
	return quiz(m), nil
}
func (h *Hub) QuizHistory(id int) (Rows, error) {
	m, e := h.lnt(fmt.Sprintf("/api/exams/%d/submissions", id), nil)
	if e != nil {
		return nil, e
	}
	list, e := require(m, "submissions")
	if e != nil {
		return nil, e
	}
	out := Rows{}
	for _, x := range list {
		if x["user_id"] != nil && int64(Int(x["user_id"])) != h.C.UserID {
			continue
		}
		if Int(x["id"]) <= 0 {
			return nil, auth.ErrShape
		}
		out = append(out, Row{"id": x["id"], "submitted_at": timestamp(x["submitted_at"]), "score": x["score"], "method": x["submit_method_text"]})
	}
	return out, nil
}
func (h *Hub) QuizReview(id, sid int) (Rows, error) {
	info, e := h.Quiz(id)
	if e != nil {
		return nil, e
	}
	if !truth(info["reviewable"]) {
		return nil, fmt.Errorf("教师尚未公布该测验的复盘内容")
	}
	own, e := h.QuizHistory(id)
	if e != nil {
		return nil, e
	}
	ok := false
	for _, r := range own {
		if Int(r["id"]) == sid {
			ok = true
			break
		}
	}
	if !ok {
		return nil, auth.ErrDenied
	}
	m, e := h.lnt(fmt.Sprintf("/api/exams/%d/submissions/%d", id, sid), nil)
	if e != nil {
		return nil, e
	}
	if m["user_id"] != nil && int64(Int(m["user_id"])) != h.C.UserID {
		return nil, auth.ErrDenied
	}
	if m["submission_id"] != nil && Int(m["submission_id"]) != sid {
		return nil, auth.ErrShape
	}
	questions, e := require(obj(m["subjects_data"]), "subjects")
	if e != nil {
		return nil, e
	}
	ans := map[string]Row{}
	for _, a := range rows(obj(m["submission_data"])["subjects"]) {
		ans[field(a, "subject_id")] = a
	}
	result := Rows{}
	for _, q := range questions {
		key := field(q, "id", "subject_id")
		opts := Rows{}
		for _, choice := range rows(q["options"]) {
			opts = append(opts, Row{"id": choice["id"], "label": choice["text"], "text": Text(field(choice, "content"))})
		}
		mine := ans[key]
		result = append(result, Row{"order": q["sort"], "question": Text(field(q, "description")), "points": q["point"], "score": obj(m["submission_score_data"])[key], "options": opts, "my_answer": Text(field(mine, "answer")), "my_option_ids": mine["answer_option_ids"], "correct": obj(m["correct_data"])[key], "explanation": Text(field(q, "answer_explanation", "wrong_explanation"))})
	}
	return result, nil
}
func (h *Hub) Progress(cid int) (Rows, error) {
	d, e := h.lnt(fmt.Sprintf("/api/course/%d/activity-reads-for-user", cid), nil)
	if e != nil {
		return nil, e
	}
	items, e := require(d, "activity_reads")
	if e != nil {
		return nil, e
	}
	out := Rows{}
	for _, v := range items {
		if v["created_for_id"] != nil && Int(v["created_for_id"]) != int(h.C.UserID) {
			continue
		}
		out = append(out, Row{"id": v["activity_id"], "type": v["activity_type"], "progress": v["completeness"], "actions": obj(v["data"])["actions"], "last_visited": timestamp(v["last_visited_at"])})
	}
	return out, nil
}
