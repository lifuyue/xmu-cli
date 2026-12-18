package cli

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/mattn/go-runewidth"

	"github.com/lifuyue/xmu-cli/internal/school"
)

type Row = school.Row
type Rows = school.Rows
type Output struct {
	JSON                       bool
	Format, Fields, Sort, Path string
	Filter                     []string
	Limit                      int
	All                        bool
}

func (o Output) kind() string {
	if o.JSON {
		return "json"
	}
	return o.Format
}
func (o Output) structured() bool { return o.kind() == "json" || o.kind() == "jsonl" }
func (o Output) validate() error {
	if o.Fields != "" && len(strings.Fields(strings.ReplaceAll(o.Fields, ",", " "))) == 0 {
		return invalid("--fields 不能为空")
	}
	if o.Limit < 0 {
		return invalid("--limit 不能为负数")
	}
	switch o.kind() {
	case "table", "json", "jsonl", "csv", "tsv":
	default:
		return invalid("--format 支持 table、json、jsonl、csv、tsv")
	}
	for _, f := range o.Filter {
		if strings.IndexAny(f, "=~") <= 0 {
			return invalid("--filter 格式应为 字段=值 或 字段~关键词")
		}
	}
	return nil
}
func (o Output) apply(r Rows, columns string) (Rows, []string, error) {
	if r == nil {
		r = Rows{}
	}
	for _, f := range o.Filter {
		i := strings.IndexAny(f, "=~")
		k, query := f[:i], f[i+1:]
		r = school.Select(r, func(v Row) bool {
			s, ok := v[k]
			if !ok {
				return false
			}
			if f[i] == '=' {
				return school.Str(s) == query
			}
			return strings.Contains(strings.ToLower(school.Str(s)), strings.ToLower(query))
		})
	}
	if o.Sort != "" {
		k := strings.TrimPrefix(o.Sort, "-")
		desc := k != o.Sort
		sort.SliceStable(r, func(i, j int) bool {
			a, b := school.Str(r[i][k]), school.Str(r[j][k])
			if a == "" || b == "" {
				return a != "" && b == ""
			}
			if desc {
				a, b = b, a
			}
			x, e := strconv.ParseFloat(a, 64)
			y, err := strconv.ParseFloat(b, 64)
			if e == nil && err == nil {
				return x < y
			}
			return a < b
		})
	}
	if o.Limit > 0 && !o.All && o.Limit < len(r) {
		r = r[:o.Limit]
	}
	keys := strings.Fields(columns)
	if len(keys) == 0 {
		keys = allKeys(r)
	}
	if o.Fields != "" {
		keys = strings.Fields(strings.ReplaceAll(o.Fields, ",", " "))
		if len(keys) == 0 {
			return nil, nil, invalid("--fields 不能为空")
		}
		values := make(Rows, len(r))
		for i, x := range r {
			v := Row{}
			for _, k := range keys {
				v[k] = x[k]
			}
			values[i] = v
		}
		r = values
	}
	return r, keys, nil
}
func allKeys(r Rows) []string {
	set := map[string]bool{}
	for _, x := range r {
		for k := range x {
			set[k] = true
		}
	}
	v := make([]string, 0, len(set))
	for k := range set {
		v = append(v, k)
	}
	sort.Strings(v)
	return v
}
func safe(s string) string {
	return strings.Map(func(c rune) rune {
		if unicode.IsControl(c) || c >= 0x202a && c <= 0x202e || c >= 0x2066 && c <= 0x2069 {
			return ' '
		}
		return c
	}, s)
}
func value(v any) string {
	switch v.(type) {
	case nil:
		return ""
	case Rows, Row, []any, []string:
		b, _ := json.Marshal(v)
		return string(b)
	}
	return school.Str(v)
}
func table(w io.Writer, rows Rows, keys []string) {
	if len(rows) == 0 {
		fmt.Fprintln(w, "暂无记录")
		return
	}
	if len(rows) == 1 && len(keys) > 6 {
		width := 0
		for _, k := range keys {
			width = max(width, runewidth.StringWidth(heading(k)))
		}
		for _, k := range keys {
			fmt.Fprintf(w, "%s  ", runewidth.FillRight(heading(k), width))
			if flags, ok := rows[0][k].(Rows); ok && k == "flags" && len(flags) > 0 {
				flagList(w, flags, width+2)
			} else {
				fmt.Fprintln(w, cell(k, rows[0]))
			}
		}
		return
	}
	lines := [][]string{make([]string, len(keys))}
	widths := make([]int, len(keys))
	for i, k := range keys {
		lines[0][i] = heading(k)
		widths[i] = runewidth.StringWidth(lines[0][i])
	}
	for _, r := range rows {
		line := make([]string, len(keys))
		for i, k := range keys {
			s := cell(k, r)
			if len(rows) > 1 && len(keys) > 1 && k != "url" && k != "path" && k != "example" && k != "usage" && k != "description" {
				s = runewidth.Truncate(s, 54, "…")
			}
			line[i] = s
			widths[i] = max(widths[i], runewidth.StringWidth(s))
		}
		lines = append(lines, line)
	}
	for _, line := range lines {
		for i, s := range line {
			if i > 0 {
				fmt.Fprint(w, "  ")
			}
			if i < len(line)-1 {
				s = runewidth.FillRight(s, widths[i])
			}
			fmt.Fprint(w, s)
		}
		fmt.Fprintln(w)
	}
}
func (a *App) emit(name string, r Rows, columns string, warnings []string) error {
	v, keys, e := a.out.apply(r, columns)
	if e != nil {
		return e
	}
	var b bytes.Buffer
	switch a.out.kind() {
	case "json", "jsonl":
		encoder := json.NewEncoder(&b)
		encoder.SetEscapeHTML(false)
		if a.out.kind() == "jsonl" {
			for _, x := range v {
				if e = encoder.Encode(x); e != nil {
					return e
				}
			}
		} else {
			meta := Row{"count": len(v)}
			if len(a.cacheHits) > 0 {
				meta["cached_at"] = a.cacheHits
			}
			if len(warnings) > 0 {
				meta["warnings"] = warnings
				meta["partial"] = true
			}
			if e = encoder.Encode(Row{"ok": true, "command": name, "data": v, "meta": meta}); e != nil {
				return e
			}
		}
	case "csv", "tsv":
		w := csv.NewWriter(&b)
		if a.out.kind() == "tsv" {
			w.Comma = '\t'
		}
		_ = w.Write(keys)
		for _, x := range v {
			cells := []string{}
			for _, k := range keys {
				s := value(x[k])
				if _, ok := x[k].(string); ok && strings.IndexAny(strings.TrimSpace(s), "=+-@") == 0 {
					s = "'" + s
				}
				cells = append(cells, s)
			}
			_ = w.Write(cells)
		}
		w.Flush()
		if w.Error() != nil {
			return w.Error()
		}
	default:
		table(&b, v, keys)
	}
	if a.out.kind() != "json" {
		for _, s := range warnings {
			fmt.Fprintln(a.stderr, "提示", safe(s))
		}
	}
	if a.out.Path != "" && a.out.Path != "-" {
		return saveNew(a.out.Path, b.Bytes())
	}
	_, e = a.stdout.Write(b.Bytes())
	return e
}
func saveNew(path string, b []byte) error {
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(e, os.ErrExist) {
		return errors.New("输出文件已存在，请选择新文件名")
	}
	if e != nil {
		return e
	}
	_, e = f.Write(b)
	if err := f.Close(); e == nil {
		e = err
	}
	if e != nil {
		_ = os.Remove(path)
	}
	return e
}
