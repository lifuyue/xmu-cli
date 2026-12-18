package school

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

func icalText(v string) string {
	return strings.NewReplacer("\\", "\\\\", "\r\n", "\\n", "\n", "\\n", "\r", "\\n", ";", "\\;", ",", "\\,").Replace(v)
}
func icalLine(b *strings.Builder, s string) {
	n := 0
	for _, c := range s {
		width := utf8.RuneLen(c)
		if width+n > 75 {
			b.WriteString("\r\n ")
			n = 1
		}
		b.WriteRune(c)
		n += width
	}
	b.WriteString("\r\n")
}

// Calendar uses UTC instants, includes no student's identifier, and folds
// physical lines on UTF-8 boundaries per RFC 5545.
func Calendar(items Rows, kind string, now time.Time) ([]byte, int, error) {
	var b strings.Builder
	line := func(s string) { icalLine(&b, s) }
	line("BEGIN:VCALENDAR")
	line("VERSION:2.0")
	line("PRODID:-//xmucli//Study calendar//ZH")
	line("CALSCALE:GREGORIAN")
	const timeFormat = "20060102T150405Z"
	n := 0
	seen := map[string]bool{}
	for _, r := range items {
		start, end := ParseTime(r["start"]), ParseTime(r["end"])
		if start.IsZero() || !end.After(start) {
			continue
		}
		label := field(r, "course")
		desc := field(r, "teacher")
		if kind == "exam" {
			label = "考试 · " + label
			desc = field(r, "name")
			if seat := field(r, "seat"); seat != "" {
				desc += "  座位 " + seat
			}
		}
		uid := fmt.Sprintf("%x@xmucli", sha256.Sum256([]byte(kind+"|"+field(r, "id")+"|"+start.UTC().Format(timeFormat)+"|"+field(r, "room"))))
		if seen[uid] {
			continue
		}
		seen[uid] = true
		line("BEGIN:VEVENT")
		line("UID:" + uid)
		line("DTSTAMP:" + now.UTC().Format(timeFormat))
		line("DTSTART:" + start.UTC().Format(timeFormat))
		line("DTEND:" + end.UTC().Format(timeFormat))
		line("SUMMARY:" + icalText(label))
		line("LOCATION:" + icalText(field(r, "room")))
		line("DESCRIPTION:" + icalText(strings.TrimSpace(desc)))
		line("END:VEVENT")
		n++
	}
	line("END:VCALENDAR")
	if n == 0 {
		return nil, 0, errors.New("暂无已确定起止时间的记录，未生成日历")
	}
	return []byte(b.String()), n, nil
}
