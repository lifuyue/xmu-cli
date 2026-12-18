package school

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"

	"github.com/lifuyue/xmu-cli/internal/auth"
)

func (h *Hub) Semesters() (Rows, error) {
	if h.terms == nil {
		h.terms = h.Cache.read("semesters")
	}
	if h.terms != nil {
		return h.terms, nil
	}
	m, e := h.lnt("/api/my-semesters", nil)
	if e != nil {
		return nil, e
	}
	list, e := require(m, "semesters")
	if e != nil {
		return nil, e
	}
	h.terms = Rows{}
	for _, v := range list {
		h.terms = append(h.terms, Row{"id": Int(v["id"]), "name": field(v, "name"), "active": truth(v["is_active"])})
	}
	h.Cache.store("semesters", h.terms, h.Now)
	return h.terms, nil
}

var termName = regexp.MustCompile(`(20\d{2})\s*[-–]\s*20\d{2}.*?([123])`)

func TermCode(name string) string {
	m := termName.FindStringSubmatch(name)
	if len(m) > 0 {
		return m[1] + m[2]
	}
	return ""
}
func (h *Hub) semesterID(q string) (int, error) {
	if q == "all" {
		return 0, nil
	}
	list, e := h.Semesters()
	if e != nil {
		return 0, e
	}
	var ids []int
	for _, t := range list {
		current := q == "" || q == "current"
		if current && truth(t["active"]) || !current && (Str(t["id"]) == q || Str(t["name"]) == q || TermCode(Str(t["name"])) == q || TermCode(q) != "" && TermCode(Str(t["name"])) == TermCode(q)) {
			ids = append(ids, Int(t["id"]))
		}
	}
	if len(ids) != 1 || ids[0] <= 0 {
		return 0, errors.New("无法确定学期，请运行 xmucli course semesters 并传入 --semester ID 或 all")
	}
	return ids[0], nil
}
func (h *Hub) Courses(term string) (Rows, error) {
	id, e := h.semesterID(term)
	if e != nil {
		return nil, e
	}
	if h.courses == nil {
		h.courses = h.Cache.read("courses")
		for _, r := range h.courses {
			r["id"] = Int(r["id"])
			r["semester"] = Int(r["semester"])
		}
	}
	if h.courses == nil {
		m, e := h.lnt("/api/my-courses", Row{})
		if e != nil {
			return nil, e
		}
		all, e := require(m, "courses")
		if e != nil {
			return nil, e
		}
		h.courses = Rows{}
		for _, v := range all {
			t := obj(v["semester"])
			teachers := []string{}
			for _, u := range rows(v["instructors"]) {
				teachers = append(teachers, field(u, "name"))
			}
			cid := Int(v["id"])
			if cid <= 0 {
				return nil, auth.ErrShape
			}
			h.courses = append(h.courses, Row{"id": cid, "name": field(v, "name"), "code": field(v, "course_code"), "teacher": strings.Join(teachers, "、"), "credits": v["credit"], "semester": Int(t["id"]), "term": field(t, "name"), "published": obj(v["course_attributes"])["published"], "progress": v["study_completeness"], "url": fmt.Sprintf("%s/course/%d/learning-activity", auth.LNTBase, cid)})
		}
		h.Cache.store("courses", h.courses, h.Now)
	}
	return Select(h.courses, func(c Row) bool { return id == 0 || Int(c["semester"]) == id }), nil
}
func (h *Hub) Course(q string) (Row, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, errors.New("请传入课程名、课程 ID 或 --course")
	}
	list, e := h.Courses("all")
	if e != nil {
		return nil, e
	}
	for _, c := range list {
		if Str(c["id"]) == q {
			return maps.Clone(c), nil
		}
	}
	active, e := h.Courses("")
	if e != nil {
		active = nil
	}
	for _, group := range []Rows{active, list} {
		for _, exact := range []bool{true, false} {
			found := Select(group, func(c Row) bool {
				if exact {
					return strings.EqualFold(q, field(c, "name")) || strings.EqualFold(q, field(c, "code"))
				}
				return Matches(c, q, "name", "code")
			})
			if len(found) == 1 {
				return maps.Clone(found[0]), nil
			}
			if len(found) > 1 {
				opts := []string{}
				for _, c := range found[:min(5, len(found))] {
					opts = append(opts, Str(c["id"])+" "+Str(c["name"]))
				}
				return nil, fmt.Errorf("匹配到多门课，请改用课程 ID（%s）", strings.Join(opts, "，"))
			}
		}
	}
	return nil, errors.New("没有找到这门课，请运行 xmucli course list --semester all")
}
func (h *Hub) Chapters(cid int) (Rows, error) {
	m, e := h.lnt(fmt.Sprintf("/api/courses/%d/modules", cid), nil)
	if e != nil {
		return nil, e
	}
	modules, e := require(m, "modules")
	if e != nil {
		return nil, e
	}
	out := Rows{}
	for _, r := range modules {
		if truth(r["is_hidden"]) {
			continue
		}
		entries := Rows{}
		for _, v := range rows(r["syllabuses"]) {
			entries = append(entries, Row{"id": v["id"], "summary": Text(field(v, "summary"))})
		}
		out = append(out, Row{"id": r["id"], "name": r["name"], "hours": r["class_hours"], "syllabuses": entries})
	}
	return out, nil
}
func (h *Hub) ForCourses(q string, fn func(*Hub, int) (Rows, error)) (Rows, error) {
	list := Rows{}
	if q != "" {
		course, e := h.Course(q)
		if e != nil {
			return nil, e
		}
		list = append(list, course)
	} else {
		r, e := h.Courses("")
		if e != nil {
			return nil, e
		}
		list = r
	}
	out := Rows{}
	count := 0
	var last error
	ids := make([]int, len(list))
	for i, course := range list {
		ids[i] = Int(course["id"])
	}
	records, e := h.independentReads(ids, fn)
	if e != nil {
		return nil, e
	}
	for idx, course := range list {
		if err := h.Ctx.Err(); err != nil {
			return nil, err
		}
		id := Int(course["id"])
		r, e := records[idx].rows, records[idx].err
		if e != nil {
			if len(list) == 1 || errors.Is(e, auth.ErrRate) || errors.Is(e, auth.ErrExpired) || errors.Is(e, auth.ErrIdentity) || errors.Is(e, auth.ErrRejected) {
				return nil, e
			}
			h.Warn(fmt.Sprintf("课程 %d 查询不完整，%v", id, e))
			last = e
			continue
		}
		count++
		for _, v := range r {
			v["course_id"] = id
			v["course"] = course["name"]
			out = append(out, v)
		}
	}
	if count == 0 && last != nil {
		return nil, last
	}
	return out, nil
}
