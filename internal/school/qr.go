package school

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var ErrQR = errors.New("未识别到有效的课堂签到二维码")
var ErrTarget = errors.New("二维码与选定的课程或签到场次不符")
var encodedQR = regexp.MustCompile("(?i)%(7b|22|3a|2f|25)")

// QRData understands TronClass packed QR URLs, JSON and plain tokens.
// Scanned URLs are parsed locally and are never visited.
func QRData(raw string, course, id int) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 4096 {
		return "", ErrQR
	}
	for range 3 {
		if strings.HasPrefix(s, "{") || strings.Contains(s, "?") || !encodedQR.MatchString(s) {
			break
		}
		v, e := url.PathUnescape(s)
		if e != nil || v == s {
			return "", ErrQR
		}
		s = strings.TrimSpace(v)
	}
	fields := Row{}
	switch {
	case strings.HasPrefix(s, "{"):
		d := json.NewDecoder(strings.NewReader(s))
		d.UseNumber()
		if !json.Valid([]byte(s)) {
			return "", ErrQR
		}
		if _, e := d.Token(); e != nil {
			return "", ErrQR
		}
		for d.More() {
			k, e := d.Token()
			key, ok := k.(string)
			if e != nil || !ok {
				return "", ErrQR
			}
			if _, dup := fields[key]; dup {
				return "", ErrQR
			}
			var v any
			if d.Decode(&v) != nil {
				return "", ErrQR
			}
			fields[key] = v
		}
	case strings.Contains(s, "?"):
		u, e := url.Parse(s)
		if e != nil {
			return "", ErrQR
		}
		q, e := url.ParseQuery(u.RawQuery)
		if e != nil {
			return "", ErrQR
		}
		for k, list := range q {
			if len(list) != 1 {
				return "", ErrQR
			}
			fields[k] = list[0]
		}
		if packed, ok := fields["p"].(string); ok {
			if _, exists := fields["data"]; exists {
				return "", ErrQR
			}
			m := Row{}
			for _, part := range strings.Split(packed, "!") {
				k, v, found := strings.Cut(part, "~")
				if !found {
					continue
				}
				if _, exists := m[k]; exists {
					return "", ErrQR
				}
				if strings.HasPrefix(v, "\x10") {
					value, e := strconv.ParseInt(v[1:], 36, 64)
					if e != nil {
						return "", ErrQR
					}
					m[k] = value
				} else {
					m[k] = strings.NewReplacer("\x1f", "~", "\x1e", "!").Replace(v)
				}
			}
			if x, ok := m["0"]; ok && Int(x) != course {
				return "", ErrTarget
			}
			if x, ok := m["4"]; ok && Int(x) != id {
				return "", ErrTarget
			}
			fields["data"] = m["3"]
		}
	default:
		if strings.ContainsAny(s, ":%{}<>") || strings.HasPrefix(s, "//") {
			return "", ErrQR
		}
		fields["data"] = s
	}
	for key, expected := range map[string]int{"courseId": course, "course_id": course, "rollcallId": id, "rollcall_id": id} {
		if v, present := fields[key]; present && Str(v) != strconv.Itoa(expected) {
			return "", ErrTarget
		}
	}
	token, ok := fields["data"].(string)
	token = strings.TrimSpace(token)
	if !ok || token == "" || len(token) > 4096 || strings.IndexFunc(token, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) != -1 {
		return "", ErrQR
	}
	return token, nil
}
