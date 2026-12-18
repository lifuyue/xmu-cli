// Package school translates the two sites' responses to stable, task-oriented records.
package school

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"golang.org/x/net/html"

	"github.com/lifuyue/xmu-cli/internal/auth"
)

type Row = map[string]any
type Rows = []Row
type Hub struct {
	Cache          *Cache
	Profile        string
	Device         string
	Location       *[2]float64
	C              *auth.Client
	Ctx            context.Context
	Now            time.Time
	Warnings       []string
	courses, terms Rows
	schedule       map[string]Rows
	query          map[string]Row
}

var China, _ = time.LoadLocation("Asia/Shanghai")

func New(ctx context.Context, c *auth.Client) *Hub {
	return &Hub{C: c, Ctx: ctx, Now: time.Now().In(China), query: map[string]Row{}, schedule: map[string]Rows{}}
}
func (h *Hub) Warn(s string) {
	for _, v := range h.Warnings {
		if v == s {
			return
		}
	}
	h.Warnings = append(h.Warnings, s)
}
func Str(v any) string {
	if v == nil {
		return ""
	}
	if n, ok := v.(float64); ok {
		return strconv.FormatFloat(n, 'f', -1, 64)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}
func Int(v any) int { i, _ := strconv.Atoi(Str(v)); return i }
func number(v any) (float64, bool) {
	f, e := strconv.ParseFloat(Str(v), 64)
	return f, e == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
}
func truth(v any) bool {
	switch strings.ToLower(Str(v)) {
	case "true", "1", "yes", "是", "y":
		return true
	}
	return false
}
func first(m Row, keys ...string) any {
	for _, k := range keys {
		if m[k] != nil && Str(m[k]) != "" {
			return m[k]
		}
	}
	return nil
}
func field(m Row, keys ...string) string { return Str(first(m, keys...)) }
func obj(v any) Row                      { r, _ := v.(Row); return r }
func rows(v any) Rows {
	if list, ok := v.(Rows); ok {
		return list
	}
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	r := make(Rows, 0, len(list))
	for _, el := range list {
		if m := obj(el); m != nil {
			r = append(r, m)
		} else {
			return nil
		}
	}
	return r
}
func require(m Row, key string) (Rows, error) {
	r := rows(m[key])
	if r == nil {
		return nil, fmt.Errorf("%s %w", key, auth.ErrShape)
	}
	return r, nil
}
func parse(b []byte) (Row, error) {
	var m Row
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&m) != nil || m == nil {
		return nil, auth.ErrShape
	}
	return m, nil
}
func (h *Hub) lnt(path string, payload any) (Row, error) {
	method := "GET"
	if payload != nil {
		method = "POST"
	}
	key := path
	if payload != nil {
		b, _ := json.Marshal(payload)
		key += string(b)
	}
	fresh := strings.Contains(path, "rollcalls") || strings.Contains(path, "submission_list")
	if cached := h.query[key]; !fresh && cached != nil {
		return cached, nil
	}
	b, e := h.C.LNT(h.Ctx, method, path, payload, false)
	if e != nil {
		return nil, e
	}
	r, e := parse(b)
	if e == nil && !fresh {
		h.query[key] = r
	}
	return r, e
}
func (h *Hub) jw(a auth.App, path string, data url.Values) (Row, error) {
	b, e := h.C.JW(h.Ctx, a, path, data)
	if e != nil {
		return nil, e
	}
	r, e := parse(b)
	if e != nil {
		return nil, e
	}
	if r["success"] == false || (r["code"] != nil && Str(r["code"]) != "0" && Str(r["code"]) != "1" && Str(r["code"]) != "200") {
		return nil, errors.New("教务应用返回查询失败，请检查该功能是否已开放")
	}
	return r, nil
}
func Text(s string) string {
	z := html.NewTokenizer(strings.NewReader(s))
	var b strings.Builder
	skip := false
	for {
		switch z.Next() {
		case html.ErrorToken:
			return strings.Join(strings.Fields(b.String()), " ")
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "script", "style":
				skip = !skip
			case "br", "div", "p", "li", "tr", "td", "h1", "h2", "h3":
				b.WriteByte(' ')
			}
		case html.TextToken:
			if !skip {
				b.Write(z.Text())
			}
		}
	}
}
func ParseTime(v any) time.Time {
	s := Str(v)
	if s == "" {
		return time.Time{}
	}
	if n, e := strconv.ParseInt(s, 10, 64); e == nil && n > 0 {
		if len(s) == 13 {
			return time.UnixMilli(n).In(China)
		}
		if len(s) == 10 {
			return time.Unix(n, 0).In(China)
		}
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05-0700", "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02", "2006/01/02 15:04", "20060102"} {
		if t, e := time.ParseInLocation(layout, s, China); e == nil {
			return t.In(China)
		}
	}
	return time.Time{}
}
func Date(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(China).Format("2006-01-02")
}
func timestamp(v any) string {
	t := ParseTime(v)
	if t.IsZero() {
		return Str(v)
	}
	return t.Format(time.RFC3339)
}
func Asc(r Rows, k string) {
	sort.SliceStable(r, func(i, j int) bool { a, b := Str(r[i][k]), Str(r[j][k]); return a != "" && (b == "" || a < b) })
}
func Matches(r Row, q string, keys ...string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	for _, k := range keys {
		if strings.Contains(strings.ToLower(Str(r[k])), q) {
			return true
		}
	}
	return false
}
func Select(r Rows, f func(Row) bool) Rows {
	out := Rows{}
	for _, v := range r {
		if f(v) {
			out = append(out, v)
		}
	}
	return out
}
func NormalizeID(s string) (int, error) {
	id, e := strconv.Atoi(s)
	if e != nil || id <= 0 {
		return 0, errors.New("需要正整数 ID")
	}
	return id, nil
}

// pages follows explicit pagination metadata and refuses silently repeated pages.
func (h *Hub) pages(path, fieldName string, size int) (Rows, error) {
	results := Rows{}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	for p := 1; p <= 100; p++ {
		m, e := h.lnt(fmt.Sprintf("%s%spage=%d&page_size=%d", path, sep, p, size), nil)
		if e != nil {
			return nil, e
		}
		r, e := require(m, fieldName)
		if e != nil {
			return nil, e
		}
		if p > 1 && len(r) > 0 && len(results) > 0 && field(r[0], "id", "rollcall_id") == field(results[0], "id", "rollcall_id") {
			return nil, errors.New("课程中心重复返回首页，分页结果无法核实")
		}
		results = append(results, r...)
		if m["total"] != nil && len(results) >= Int(m["total"]) {
			return results, nil
		}
		if m["pages"] != nil && p >= Int(m["pages"]) || m["pages"] == nil && m["total"] == nil && len(r) < size {
			return results, nil
		}
		if len(r) == 0 {
			return nil, auth.ErrShape
		}
	}
	return nil, errors.New("课程中心分页超过安全上限")
}
