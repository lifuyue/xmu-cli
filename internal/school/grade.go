package school

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strings"

	"github.com/lifuyue/xmu-cli/internal/auth"
)

func gradeSetting(name, value string) Row {
	return Row{"name": name, "linkOpt": "AND", "builder": "m_value_equal", "value": value}
}
func (h *Hub) Grades(semester string) (Rows, error) {
	term := ""
	if semester != "" && semester != "all" {
		short, e := termID(semester, h.Now)
		if e != nil {
			return nil, e
		}
		term = FullTerm(short)
	}
	filter := Rows{gradeSetting("SFYX", "1"), gradeSetting("SHOWMAXCJ", "0")}
	if term != "" {
		filter = append(filter, gradeSetting("XNXQDM", term))
	}
	b, _ := json.Marshal(filter)
	list, e := h.emap(gradesApp, "cjcx", "xscjcx", url.Values{"querySetting": {string(b)}, "*order": {"-XNXQDM,-KCH,-KXH"}}, true)
	if errors.Is(e, auth.ErrDenied) {
		list, e = h.emap(auth.App{ID: "5094115980385668", Base: "/gsapp/sys/wdcjapp/"}, "wdcj", "xscjcx_by", nil, true)
	}
	if e != nil {
		return nil, e
	}
	result := Rows{}
	for _, v := range list {
		row := gradeRecord(v)
		if term != "" && row["semester"] != term {
			continue
		}
		if row["course"] == "" {
			return nil, auth.ErrShape
		}
		result = append(result, row)
	}
	sort.SliceStable(result, func(i, j int) bool { return Str(result[i]["semester"]) > Str(result[j]["semester"]) })
	return result, nil
}
func gradeRecord(v Row) Row {
	term := field(v, "XNXQDM")
	if shortTerm.MatchString(term) {
		term = FullTerm(term)
	}
	title := field(v, "XSKCM", "KCM", "KCMC")
	displayed := field(v, "XSZCJMC", "CJXSZ", "DJCJMC", "ZCJ", "CJ")
	points, hasPoints := number(first(v, "JDF", "XFJD", "JDZ"))
	credit, _ := number(v["XF"])
	typeName := field(v, "DJCJLXDM_DISPLAY", "CJFZDM_DISPLAY")
	reason := ""
	switch strings.ToUpper(displayed) {
	case "", "未公布", "未评教", "W", "DF", "EX", "退课", "缓考", "免修", "P", "NP", "合格", "不合格", "通过", "不通过":
		reason = "无计入成绩或非绩点制"
	}
	switch {
	case field(v, "SFYX") != "" && !truth(v["SFYX"]):
		reason = "非有效成绩"
	case credit <= 0:
		reason = "无有效学分"
	case field(v, "DJCJLXDM") == "200" || strings.Contains(typeName, "两级"):
		reason = "两级制"
	case strings.EqualFold(field(v, "JDF"), "N/A") || strings.EqualFold(field(v, "XFJD"), "N/A"):
		reason = "教务标记不计绩点"
	}
	code := field(v, "KCH", "KCDM")
	id := field(v, "WID")
	if id == "" {
		id = term + "-" + code + "-" + field(v, "BJDM")
	}
	row := Row{"id": id, "course": title, "code": code, "semester": term, "category": field(v, "KCLBDM_DISPLAY"), "nature": field(v, "KCXZDM_DISPLAY"), "credits": credit, "score": displayed, "points": nil, "numeric": nil, "grading": typeName, "included": false}
	if reason == "" {
		if score, ok := number(displayed); ok && score >= 0 && score <= 100 {
			row["numeric"] = score
		}
		if hasPoints && points >= 0 {
			row["points"] = points
			row["included"] = true
		} else {
			reason = "无有效教务绩点"
		}
	}
	row["exclusion"] = reason
	return row
}
func round(v float64) float64 { return math.Round(v*10000) / 10000 }
func Summary(r Rows) Row {
	var gradeSum, pointSum, gradeCredits, pointCredits float64
	eligible := 0
	for _, x := range r {
		credits, ok := number(x["credits"])
		if !ok || credits <= 0 {
			continue
		}
		if score, ok := number(x["numeric"]); ok {
			gradeSum += score * credits
			gradeCredits += credits
		}
		if point, ok := number(x["points"]); ok && truth(x["included"]) {
			pointSum += point * credits
			pointCredits += credits
			eligible++
		}
	}
	v := Row{"count": len(r), "counted": eligible, "gpa": nil, "gpa_credits": round(pointCredits), "average": nil, "numeric_credits": round(gradeCredits), "estimate": true}
	if gradeCredits > 0 {
		v["average"] = round(gradeSum / gradeCredits)
	}
	if pointCredits > 0 {
		v["gpa"] = round(pointSum / pointCredits)
	}
	return v
}
func Goal(r Rows, goal, credits float64) (Row, error) {
	if math.IsNaN(goal) || math.IsNaN(credits) || math.IsInf(credits, 0) || goal < 0 || goal > 100 || credits <= 0 || credits > 10000 {
		return nil, errors.New("请提供 0 到 100 的目标均分和正数剩余学分")
	}
	v := Summary(r)
	weighted := 0.0
	for _, x := range r {
		if n, ok := number(x["numeric"]); ok {
			w, _ := number(x["credits"])
			weighted += n * w
		}
	}
	used, _ := number(v["numeric_credits"])
	if used <= 0 {
		return nil, errors.New("没有可用于估算的百分制成绩")
	}
	needed := ((used+credits)*goal - weighted) / credits
	v["target"] = goal
	v["remaining_credits"] = credits
	v["required_average"] = round(max(needed, 0))
	v["possible"] = needed <= 100
	return v, nil
}
func (h *Hub) Rank() (Rows, error) {
	m, e := h.jw(rankApp, "api/jdjs/getJdjssq.do", url.Values{})
	if e != nil {
		return nil, e
	}
	records, e := require(obj(m["datas"]), "getJdjssq")
	if e != nil {
		return nil, e
	}
	result := Rows{}
	for _, v := range records {
		details := obj(v["ZX"])
		if xh := field(details, "XH"); xh != "" && xh != h.C.Username {
			return nil, auth.ErrIdentity
		}
		r := Row{"scope": details["CJFWMC"], "gpa": details["GPA"], "average": details["JQPJF"], "date": details["JSSJ"], "valid": truth(v["SFYX"]) && !truth(v["SFSX"]), "requested": v["SQSJ"], "rank": nil, "participants": nil}
		if truth(details["SFXSPM"]) && field(details, "ZYGPAPM") != "*" {
			r["rank"] = details["ZYGPAPM"]
			r["participants"] = details["CYJSZYRS"]
		}
		result = append(result, r)
	}
	return result, nil
}
func (h *Hub) Plans() (Rows, error) {
	list, e := h.emap(planApp, "pyfacxepg", "grpyfacx", url.Values{"XH": {h.C.Username}}, false)
	if e != nil {
		return nil, e
	}
	out := Rows{}
	for _, x := range list {
		out = append(out, Row{"id": x["PYFADM"], "name": x["PYFAMC"], "major": x["ZYDM_DISPLAY"], "year": x["XZNJ_DISPLAY"], "required": x["ZSYQXF"], "completed": x["YWCXF"]})
	}
	return out, nil
}
func credits(item Row) Row {
	a, knownA := number(item["YQXF"])
	b, knownB := number(item["WCXF"])
	out := Row{"required": item["YQXF"], "completed": item["WCXF"], "selected": item["XKXF"], "gap": nil}
	if knownA && knownB {
		out["gap"] = round(max(0, a-b))
	}
	return out
}
func (h *Hub) ProgressData(kind string) (Rows, error) {
	plans, e := h.emap(progressApp, "xywccx", "cxxsscfa", url.Values{"XH": {h.C.Username}, "SCLBDM": {"04"}}, false)
	if e != nil {
		return nil, e
	}
	out := Rows{}
	term := ""
	if kind == "groups" || kind == "remaining" {
		ts, e := h.emap(progressApp, "xywccx", "cxxkxnxq", nil, false)
		if e != nil {
			return nil, e
		}
		if len(ts) != 1 || field(ts[0], "DM") == "" {
			return nil, auth.ErrShape
		}
		term = field(ts[0], "DM")
	}
	for _, p := range plans {
		id := field(p, "PYFADM")
		if id == "" {
			return nil, auth.ErrShape
		}
		if kind == "credits" {
			x := credits(p)
			x["plan"] = p["PYFAMC"]
			x["calculated_at"] = p["CZSJ"]
			x["id"] = id
			out = append(out, x)
			continue
		}
		params := url.Values{"XH": {h.C.Username}, "PYFADM": {id}, "SCLBDM": {"04"}, "BYNJDM": {"-"}, "PCDM": {"-"}}
		if kind == "courses" {
			params.Set("*order", "+SFTG")
			records, e := h.emap(progressApp, "xywccx", "cxscfakzkchxkqkx", params, true)
			if e != nil {
				return nil, e
			}
			for _, r := range records {
				out = append(out, Row{"plan_id": id, "group": r["KZH"], "course": r["KCM"], "code": r["KCH"], "credits": r["XF"], "status": r["SFTG_DISPLAY"], "semester": r["XNXQDM"], "nature": r["KCXZDM_DISPLAY"]})
			}
			continue
		}
		params.Set("XNXQDM", term)
		groups, e := h.emap(progressApp, "xywccx", "cxscfakz", params, true)
		if e != nil {
			return nil, e
		}
		for _, g := range groups {
			if field(g, "PYFADM") != "" && field(g, "PYFADM") != id {
				return nil, fmt.Errorf("培养方案不一致")
			}
			if kind == "remaining" && truth(g["SFTG"]) {
				continue
			}
			x := credits(g)
			x["plan_id"] = id
			x["id"] = g["KZH"]
			x["parent"] = g["FKZH"]
			x["name"] = g["KZM"]
			x["met"] = truth(g["SFTG"])
			x["required_count"] = g["YQMS"]
			x["completed_count"] = g["WCMS"]
			out = append(out, x)
		}
	}
	return out, nil
}
func (h *Hub) Certificates(available bool) (Rows, error) {
	operation, order := "xszmsqcx", "-SQSJ"
	if available {
		operation, order = "dsqzmcx", "+WID"
	}
	setting, _ := json.Marshal(Rows{{"name": "*order", "value": order, "linkOpt": "AND", "builder": "equal"}})
	raw, e := h.emap(certificateApp, "xszmsq", operation, url.Values{"*order": {order}, "querySetting": {string(setting)}}, true)
	if e != nil {
		return nil, e
	}
	out := Rows{}
	for _, x := range raw {
		out = append(out, Row{"name": x["ZMWJMC"], "valid_days": x["WJYXTS"], "requested": x["SQSJ"], "expires": x["WJYXJZSJ"], "status": x["WJYXZT_DISPLAY"]})
	}
	return out, nil
}
