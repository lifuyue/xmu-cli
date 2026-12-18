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

// QRData decodes a classroom token without ever following a scanned URL.
// When the payload carries a course or roll call, require an exact match.
func QRData(raw string, course, id int) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 4096 || course <= 0 || id <= 0 {
		return "", ErrQR
	}
	for range 3 {
		if strings.HasPrefix(s, "{") || strings.Contains(s, "?") || !encodedQR.MatchString(s) {
			break
		}
		x, err := url.PathUnescape(s)
		if err != nil || x == s {
			return "", ErrQR
		}
		s = strings.TrimSpace(x)
	}
	var fields Row
	var err error
	switch {
	case strings.HasPrefix(s, "{"):
		fields, err = qrJSON(s)
	case strings.Contains(s, "?"):
		u, e := url.Parse(s)
		if e != nil || u.User != nil || u.Opaque != "" || u.Fragment != "" || u.Scheme != "" && u.Scheme != "https" || u.Scheme == "" && u.Host != "" {
			return "", ErrQR
		}
		q, e := url.ParseQuery(u.RawQuery)
		if e != nil {
			return "", ErrQR
		}
		fields = Row{}
		for k, values := range q {
			if len(values) != 1 {
				return "", ErrQR
			}
			fields[k] = values[0]
		}
		_, hasP := fields["p"]
		_, hasJSON := fields["_p"]
		if hasP || hasJSON {
			if _, hasToken := fields["data"]; hasToken || hasP && hasJSON {
				return "", ErrQR
			}
			if err := checkQRTarget(fields, course, id); err != nil {
				return "", err
			}
			if hasP {
				fields, err = qrPacked(q.Get("p"))
			} else {
				fields, err = qrJSON(q.Get("_p"))
			}
		}
	case strings.Contains(s, "~") && (strings.Contains(s, "!") || strings.HasPrefix(s, "3~") || strings.HasPrefix(s, "data~")):
		fields, err = qrPacked(s)
	default:
		if strings.ContainsAny(s, ":%{}<>") || strings.HasPrefix(s, "//") {
			return "", ErrQR
		}
		fields = Row{"data": s}
	}
	if err != nil {
		return "", err
	}
	if err = checkQRTarget(fields, course, id); err != nil {
		return "", err
	}
	token, ok := fields["data"].(string)
	token = strings.TrimSpace(token)
	if !ok || token == "" || len(token) > 4096 || strings.IndexFunc(token, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return "", ErrQR
	}
	return token, nil
}

func checkQRTarget(fields Row, course, id int) error {
	for key, expected := range map[string]int{"courseId": course, "course_id": course, "rollcallId": id, "rollcall_id": id} {
		if v, ok := fields[key]; ok && Str(v) != strconv.Itoa(expected) {
			return ErrTarget
		}
	}
	return nil
}

func qrJSON(s string) (Row, error) {
	if !json.Valid([]byte(s)) {
		return nil, ErrQR
	}
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	if k, err := d.Token(); err != nil || k != json.Delim('{') {
		return nil, ErrQR
	}
	fields := Row{}
	for d.More() {
		key, e := d.Token()
		k, ok := key.(string)
		if !ok || e != nil {
			return nil, ErrQR
		}
		if _, dupe := fields[k]; dupe {
			return nil, ErrQR
		}
		var v any
		if d.Decode(&v) != nil {
			return nil, ErrQR
		}
		fields[k] = v
	}
	return fields, nil
}

// Packed TronClass data uses base-36 integer fields and escapes for ! and ~.
// Normalize the short and long spellings before detecting duplicate fields.
func qrPacked(packed string) (Row, error) {
	fields := Row{}
	for _, part := range strings.Split(packed, "!") {
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "~")
		if !ok || k == "" {
			return nil, ErrQR
		}
		switch k {
		case "0", "course_id":
			k = "courseId"
		case "4", "rollcall_id":
			k = "rollcallId"
		case "3":
			k = "data"
		}
		if _, dupe := fields[k]; dupe {
			return nil, ErrQR
		}
		if (k == "courseId" || k == "rollcallId") && strings.HasPrefix(v, "\x10") {
			n, err := strconv.ParseUint(v[1:], 36, 63)
			if err != nil {
				return nil, ErrQR
			}
			v = strconv.FormatUint(n, 10)
		}
		fields[k] = strings.NewReplacer("\x1f", "~", "\x1e", "!").Replace(v)
	}
	return fields, nil
}
