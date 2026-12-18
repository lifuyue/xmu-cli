package cli

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lifuyue/xmu-cli/internal/school"
)

const todoCols = "id course title due status verified"

func within(raw string) (time.Duration, error) {
	if raw == "" {
		return 0, nil
	}
	if strings.HasSuffix(raw, "d") {
		n, e := strconv.Atoi(strings.TrimSuffix(raw, "d"))
		if e != nil || n < 1 || n > 3660 {
			return 0, invalid("天数应为 1d 至 3660d")
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, e := time.ParseDuration(raw)
	if e != nil || d <= 0 {
		return 0, invalid("时间范围可用 24h 或 7d")
	}
	return d, nil
}
func (a *App) hwCommands() {
	t := a.business(a.root, "todo", "查看平台待办，核对本人作业记录", todoCols, "lnt", "read", func(h *school.Hub, c *cobra.Command, _ []string) (Rows, error) {
		d, e := within(flag(c, "within"))
		if e != nil {
			return nil, e
		}
		return h.Todos(school.TodoFilter{Today: yes(c, "today"), Pending: yes(c, "pending"), Full: yes(c, "full"), Overdue: yes(c, "overdue"), Course: flag(c, "course"), Kind: flag(c, "type"), Within: d})
	})
	t.Aliases = []string{"ddl", "todos"}
	t.GroupID = "daily"
	f := t.Flags()
	f.Bool("today", false, "只显示北京时间今天截止的任务")
	f.Bool("pending", false, "补查各课程未交作业和草稿，保留无法核实项")
	f.Bool("overdue", false, "补查本学期已过期的未交作业和待办")
	f.Bool("full", false, "合并课程作业列表，含已交作业")
	f.String("type", "", "任务类型，如 homework 或 exam")
	f.String("within", "", "从现在起的时间范围，如 7d 或 12h")
	courseFlag(t)
	t.MarkFlagsMutuallyExclusive("today", "within", "overdue")
	example(t, "todo --within 7d --json")
	g := a.group("hw", "作业、个人提交记录、附件与批改反馈", "study")
	g.Aliases = []string{"homework", "assignments"}
	a.fileCommands(g)
	list := func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		r, e := h.Homeworks(courseQuery(c, args))
		if e != nil {
			return nil, e
		}
		if yes(c, "pending") {
			r = school.Select(r, func(x Row) bool { return x["status"] != "submitted" })
		}
		return r, nil
	}
	const cols = "id course title due status open"
	a.businessBind(g, cols, "lnt", "read", list)
	l := a.business(g, "list [课程]", "查看课程作业，默认本学期", cols, "lnt", "read", list)
	for _, cmd := range []*cobra.Command{g, l} {
		courseFlag(cmd)
		cmd.Flags().Bool("pending", false, "仅保留未交、草稿和状态不明的作业")
	}
	example(l, "hw list --course 高等数学")
	for _, item := range []struct{ use, desc, fields string }{
		{"get", "查看作业要求、截止时间和状态", "id course title start due status verified open group description attachments score feedback url"},
		{"status", "核对本人提交状态", "id title status count submitted_at verified"},
		{"history", "本人的历次提交、附件与评语", "id submitted_at draft score comment feedback uploads"},
		{"score", "查询已公布的分数与反馈", "id title score feedback status verified"},
	} {
		cmd := a.business(g, item.use+" <作业ID>", item.desc, item.fields, "lnt", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
			id, e := positive(args[0])
			if e != nil {
				return nil, e
			}
			if item.use == "history" {
				return h.History(id)
			}
			x, e := h.Homework(id)
			if e != nil {
				return nil, e
			}
			if item.use != "get" {
				r := Row{}
				for _, k := range strings.Fields(item.fields) {
					r[k] = x[k]
				}
				x = r
			}
			return Rows{x}, nil
		})
		if item.use == "score" {
			cmd.Aliases = []string{"feedback"}
		}
		example(cmd, fmt.Sprintf("hw %s 12345", item.use))
	}
}
