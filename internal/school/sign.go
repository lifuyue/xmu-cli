package school

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/lifuyue/xmu-cli/internal/auth"
)

var ErrUnverified = errors.New("结果未核实，请先查看学校记录，勿重复提交")
var Digits = regexp.MustCompile(`^[0-9]{1,12}$`)

func signType(r Row) string {
	switch {
	case truth(r["is_radar"]):
		return "radar"
	case truth(r["is_number"]):
		return "number"
	case truth(r["is_qrcode"]) || truth(r["is_qr"]) || truth(r["is_qr_code"]):
		return "qr"
	}
	for _, key := range []string{"type", "source", "rollcall_type"} {
		t := strings.TrimSuffix(strings.ReplaceAll(strings.ToLower(Str(r[key])), "-", "_"), "_rollcall")
		switch t {
		case "qr", "qr_code", "qrcode":
			return "qr"
		case "radar", "number":
			return t
		}
	}
	return "unknown"
}
func signRow(r Row) Row {
	status := field(r, "status", "student_status", "student_rollcall_status")
	phase := field(r, "rollcall_status")
	signed := status == "on_call_fine" || status == "on_call" || status == "late" || field(r, "student_status") == "on_call"
	active := !truth(r["is_expired"]) && (phase == "in_progress" || phase == "open" || phase == "started")
	return Row{"id": Int(first(r, "rollcall_id", "id")), "course_id": Int(first(r, "course_id", "courseId", "cid")), "course": field(r, "course_title", "course_name"), "type": signType(r), "title": field(r, "title"), "time": timestamp(r["rollcall_time"]), "status": status, "active": active, "signed": signed, "scored": truth(r["scored"])}
}

// Some live student lists encode QR as two explicit false flags. Keep
// partial records, manual roll calls and unknown types out of this fallback.
// Historical rows need not contain both flags and must not be inferred.
func liveSignRow(r Row) Row {
	v := signRow(r)
	if v["type"] != "unknown" || v["active"] != true || r["is_radar"] != false || r["is_number"] != false {
		return v
	}
	for _, k := range []string{"type", "source", "rollcall_type", "is_qr", "is_qrcode", "is_qr_code"} {
		if r[k] != nil && Str(r[k]) != "" {
			return v
		}
	}
	if !truth(r["is_manual"]) && !truth(r["manual"]) && !truth(r["is_group"]) {
		v["type"] = "qr"
	}
	return v
}

func (h *Hub) SignList() (Rows, error) {
	m, e := h.lnt("/api/radar/rollcalls?api_version=1.1.0", nil)
	if e != nil {
		return nil, e
	}
	list, e := require(m, "rollcalls")
	if e != nil {
		return nil, e
	}
	out := Rows{}
	for _, r := range list {
		v := liveSignRow(r)
		if Int(v["id"]) <= 0 {
			return nil, auth.ErrShape
		}
		if Int(v["course_id"]) <= 0 && truth(v["active"]) {
			// Only enrich a session returned by the signed-in student's current list.
			detail, err := h.lnt(fmt.Sprintf("/api/rollcall/%d", Int(v["id"])), nil)
			if err != nil {
				return nil, err
			}
			if n := Int(first(detail, "rollcall_id", "id")); n != 0 && n != Int(v["id"]) {
				return nil, auth.ErrShape
			}
			v["course_id"] = Int(detail["course_id"])
			if field(v, "course") == "" {
				v["course"] = field(detail, "course_title", "course_name")
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// SignCandidates resolves codes only against the courses present in this
// student's live list. A partial numeric ID never selects a different ID.
func (h *Hub) SignCandidates(course string, id int) (Rows, error) {
	list, e := h.SignList()
	if e != nil {
		return nil, e
	}
	course = strings.TrimSpace(course)
	candidates := Select(list, func(r Row) bool { return id == 0 || Int(r["id"]) == id })
	if len(candidates) == 0 || course == "" {
		return candidates, nil
	}
	direct := Select(candidates, func(r Row) bool { return Str(r["course_id"]) == course })
	if len(direct) > 0 {
		return direct, nil
	}
	named := Select(candidates, func(r Row) bool { return Matches(r, course, "course") })
	if len(named) > 0 {
		return named, nil
	}
	catalog, e := h.Courses("all")
	if e != nil {
		return nil, e
	}
	codes := map[int]bool{}
	for _, c := range catalog {
		if strings.EqualFold(field(c, "code"), course) {
			codes[Int(c["id"])] = true
		}
	}
	return Select(candidates, func(r Row) bool { return codes[Int(r["course_id"])] }), nil
}

func (h *Hub) SignHistory(course int) (Rows, error) {
	if h.C.UserID == 0 {
		if e := h.C.LNTIdentity(h.Ctx, true); e != nil {
			return nil, e
		}
	}
	list, e := h.pages(fmt.Sprintf("/api/course/%d/student/%d/rollcalls", course, h.C.UserID), "rollcalls", 200)
	if e != nil {
		return nil, e
	}
	out := Rows{}
	for _, r := range list {
		v := signRow(r)
		v["course_id"] = course
		out = append(out, v)
	}
	return out, nil
}
func (h *Hub) SignScore(course int) (Row, error) {
	m, e := h.lnt(fmt.Sprintf("/api/course/%d/rollcall-score", course), nil)
	if e != nil {
		return nil, e
	}
	if m["score"] == nil && m["rollcall_count"] == nil && m["rollcall_times"] == nil {
		return nil, auth.ErrShape
	}
	return Row{"course_id": course, "score": m["score"], "weight": m["score_percentage"], "count": m["rollcall_count"], "times": m["rollcall_times"]}, nil
}
func PickSign(list Rows, course string, id int, mode string) (Row, error) {
	if id < 0 {
		return nil, errors.New("签到 ID 必须为正数")
	}
	var found Rows
	for _, r := range list {
		if id > 0 && Int(r["id"]) != id {
			continue
		}
		if course != "" {
			if n, e := NormalizeID(course); e == nil {
				if Int(r["course_id"]) != n {
					continue
				}
			} else if !Matches(r, course, "course") {
				continue
			}
		}
		if !truth(r["active"]) {
			continue
		}
		if mode != "" && mode != field(r, "type") {
			continue
		}
		found = append(found, r)
	}
	if len(found) == 0 {
		return nil, errors.New("当前没有匹配的进行中签到，请用 xmucli sign list 核对课程、方式和时间")
	}
	if len(found) > 1 {
		return nil, errors.New("有多场签到符合条件，请用 xmucli sign list 查看并指定 --id")
	}
	r := found[0]
	if Int(r["id"]) <= 0 || Int(r["course_id"]) <= 0 || field(r, "course") == "" {
		return nil, auth.ErrShape
	}
	if truth(r["signed"]) {
		return nil, errors.New("该场已签到，无需重复提交")
	}
	if field(r, "status") != "absent" && field(r, "status") != "not_answered" && field(r, "status") != "unanswered" && field(r, "status") != "not_signed" && field(r, "status") != "on_call_absence" {
		return nil, errors.New("无法确定本人签到状态，请在课程中心核实")
	}
	if field(r, "type") == "unknown" {
		return nil, errors.New("本场签到方式暂不支持")
	}
	return r, nil
}

type SignInput struct {
	Code, QR string
	Lat, Lon *float64
	Accuracy float64
}

func SignPayload(r Row, in SignInput, device string) (string, Row, error) {
	id := Int(r["id"])
	cid := Int(r["course_id"])
	if id <= 0 || cid <= 0 || device == "" {
		return "", nil, auth.ErrShape
	}
	path := fmt.Sprintf("/api/rollcall/%d/", id)
	body := Row{"deviceId": device}
	switch field(r, "type") {
	case "number":
		if !Digits.MatchString(in.Code) || in.QR != "" || in.Lat != nil || in.Lon != nil {
			return "", nil, errors.New("请输入数字签到码，保留前导零")
		}
		body["numberCode"] = in.Code
		return path + "answer_number_rollcall", body, nil
	case "qr":
		if in.Code != "" || in.Lat != nil || in.Lon != nil {
			return "", nil, ErrQR
		}
		token, e := QRData(in.QR, cid, id)
		if e != nil {
			return "", nil, e
		}
		body["data"] = token
		return path + "answer_qr_rollcall", body, nil
	case "radar":
		if in.Code != "" || in.QR != "" || in.Lat == nil || in.Lon == nil || math.IsNaN(*in.Lat) || math.IsNaN(*in.Lon) || math.Abs(*in.Lat) > 90 || math.Abs(*in.Lon) > 180 || math.IsNaN(in.Accuracy) || math.IsInf(in.Accuracy, 0) || in.Accuracy <= 0 {
			return "", nil, errors.New("雷达签到需要有效的纬度、经度和精度")
		}
		body["latitude"] = *in.Lat
		body["longitude"] = *in.Lon
		body["accuracy"] = in.Accuracy
		body["altitude"] = 0
		body["heading"] = nil
		body["speed"] = nil
		body["altitudeAccuracy"] = nil
		return path + "answer?api_version=1.76", body, nil
	}
	return "", nil, errors.New("不支持的签到方式")
}

// Answer never changes the selected course, and never retries a PUT.
// Only the university's attendance record, not HTTP 200, proves success.
func (h *Hub) Answer(target Row, in SignInput, dry bool) (Row, error) {
	path, body, e := SignPayload(target, in, h.Device)
	if e != nil {
		return nil, e
	}
	result := Row{"id": target["id"], "course": target["course"], "course_id": target["course_id"], "type": target["type"], "verified": false, "dry_run": dry}
	if dry {
		return result, nil
	}
	_, postErr := h.C.LNT(h.Ctx, "PUT", path, body, true)
	if postErr != nil && !errors.Is(postErr, auth.ErrNetwork) && !errors.Is(postErr, auth.ErrShape) {
		return nil, postErr
	}
	id := Int(target["id"])
	cid := Int(target["course_id"])
	list, readErr := h.SignList()
	if readErr == nil {
		for _, r := range list {
			if Int(r["id"]) == id && Int(r["course_id"]) == cid && truth(r["signed"]) {
				result["verified"] = true
				result["status"] = r["status"]
				return result, nil
			}
		}
	}
	if history, e := h.SignHistory(cid); e == nil {
		for _, r := range history {
			if Int(r["id"]) == id && truth(r["signed"]) {
				result["verified"] = true
				result["status"] = r["status"]
				return result, nil
			}
		}
	}
	return nil, ErrUnverified
}
