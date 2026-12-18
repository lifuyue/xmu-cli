package cli

import (
	"github.com/spf13/cobra"

	"github.com/lifuyue/xmu-cli/internal/school"
)

func courseQuery(c *cobra.Command, args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return flag(c, "course")
}
func courseID(h *school.Hub, c *cobra.Command, args []string) (int, error) {
	if len(args) > 0 && flag(c, "course") != "" {
		return 0, invalid("请只指定一次课程")
	}
	v, e := h.Course(courseQuery(c, args))
	if e != nil {
		return 0, e
	}
	return school.Int(v["id"]), nil
}
func (a *App) studyCommands() {
	a.hwCommands()
	g := a.group("course", "课程、学期、章节与学习进度", "study")
	g.Aliases = []string{"courses"}
	a.contentCommands(g)
	list := func(h *school.Hub, c *cobra.Command, _ []string) (Rows, error) { return h.Courses(flag(c, "semester")) }
	const columns = "id name teacher code credits semester"
	termFlag(g)
	a.businessBind(g, columns, "lnt", "read", list)
	l := a.business(g, "list", "按学期查看课程", columns, "lnt", "read", list)
	termFlag(l)
	example(l, "course list --semester all")
	a.business(g, "semesters", "学期列表及当前学期", "id name active", "lnt", "read", func(h *school.Hub, _ *cobra.Command, _ []string) (Rows, error) { return h.Semesters() })
	search := a.business(g, "search <关键词>", "搜索课程名、课程代码或教师", columns, "lnt", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		r, e := h.Courses(flag(c, "semester"))
		if e != nil {
			return nil, e
		}
		return school.Select(r, func(item Row) bool { return school.Matches(item, args[0], "name", "code", "teacher") }), nil
	})
	termFlag(search)
	a.business(g, "get <课程>", "课程详情和学习进度", "id name code teacher credits term progress url", "lnt", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		r, e := h.Course(args[0])
		if e != nil {
			return nil, e
		}
		return Rows{r}, nil
	})
	a.business(g, "chapters <课程>", "课程章节和教学大纲", "id name hours syllabuses", "lnt", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		id, e := courseID(h, c, args)
		if e != nil {
			return nil, e
		}
		return h.Chapters(id)
	})
}
