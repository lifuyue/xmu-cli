package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lifuyue/xmu-cli/internal/school"
)

const fileCols = "id status bytes path"
const materialCols = "id course name size downloadable"

func downloadFlags(c *cobra.Command) {
	c.Flags().StringP("dir", "d", ".", "目标目录，文件名带上文件 ID，不覆盖原文件")
	c.Flags().Bool("dry-run", false, "仅预览文件清单")
}
func (a *App) fileCommands(hw *cobra.Command) {
	down := a.business(hw, "download <作业ID>", "下载该作业允许下载的教师附件", fileCols, "lnt", "download", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		id, e := positive(args[0])
		if e != nil {
			return nil, e
		}
		item, e := h.Homework(id)
		if e != nil {
			return nil, e
		}
		files, _ := item["attachments"].(Rows)
		return h.Download(files, flag(c, "dir"), false, yes(c, "dry-run"))
	})
	downloadFlags(down)
	for _, action := range []string{"draft", "submit", "resubmit"} {
		label := map[string]string{"draft": "保存草稿", "submit": "正式提交", "resubmit": "重新提交"}[action]
		c := a.business(hw, action+" <作业ID>", label+"，默认预览，--yes 执行", "activity_id title course draft files text dry_run verified submission_id submitted_at", "lnt", "write", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
			id, e := positive(args[0])
			if e != nil {
				return nil, e
			}
			files, _ := c.Flags().GetStringArray("file")
			result, e := h.Submit(id, school.Submission{Text: flag(c, "text"), Files: files, Draft: action == "draft", Resubmit: action == "resubmit", Confirm: yes(c, "yes") && !yes(c, "dry-run")})
			if e != nil {
				return nil, e
			}
			return Rows{result}, nil
		})
		c.Flags().String("text", "", "纯文本作业内容")
		c.Flags().StringArrayP("file", "f", nil, "附件路径，可重复")
		c.Flags().Bool("yes", false, "确认向学校上传并"+label)
		c.Flags().Bool("dry-run", false, "预览，不上传")
		c.MarkFlagsMutuallyExclusive("yes", "dry-run")
		example(c, "hw "+action+" 12345 --file report.pdf --dry-run")
	}
	g := a.group("material", "课程资料与增量下载", "study")
	g.Aliases = []string{"materials", "files"}
	list := func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		return h.Materials(courseQuery(c, args))
	}
	courseFlag(g)
	a.businessBind(g, materialCols, "lnt", "read", list)
	l := a.business(g, "list [课程]", "课程资料列表，默认本学期", materialCols, "lnt", "read", list)
	courseFlag(l)
	s := a.business(g, "search <关键词>", "搜索文件名和学习活动标题", materialCols, "lnt", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		r, e := h.Materials(flag(c, "course"))
		if e != nil {
			return nil, e
		}
		return school.Select(r, func(x Row) bool { return school.Matches(x, args[0], "name", "title") }), nil
	})
	courseFlag(s)
	for _, action := range []string{"get", "download", "sync", "pull"} {
		use := action + " <文件ID>"
		effect, cols := "download", fileCols
		if action == "sync" || action == "pull" {
			use = action + " [课程]"
		}
		if action == "get" {
			effect = "read"
			cols = "id title course name type size downloadable url"
		}
		desc := map[string]string{"get": "查看文件元数据和学习活动入口", "download": "按文件 ID 下载", "sync": "增量同步指定课程的资料，跳过相同 ID 和大小的文件", "pull": "批量下载指定课程的资料"}[action]
		cmd := a.business(g, use, desc, cols, "lnt", effect, func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
			group := action == "sync" || action == "pull"
			q := flag(c, "course")
			target := 0
			if group {
				q = courseQuery(c, args)
				if strings.TrimSpace(q) == "" {
					return nil, invalid("批量下载需要指定课程")
				}
			} else {
				id, e := positive(args[0])
				if e != nil {
					return nil, e
				}
				target = id
			}
			files, e := h.Materials(q)
			if e != nil {
				return nil, e
			}
			if !group {
				files = school.Select(files, func(x Row) bool { return x["id"] == target })
				if len(files) != 1 {
					return nil, errors.New("未找到唯一的课程文件。历史课程请同时传入 --course")
				}
				if action == "get" {
					return files, nil
				}
			}
			return h.Download(files, flag(c, "dir"), action == "sync", yes(c, "dry-run"))
		})
		courseFlag(cmd)
		if effect == "download" {
			downloadFlags(cmd)
		}
	}
}
func (a *App) contentCommands(course *cobra.Command) {
	g := a.group("notice", "课程公告与平台消息", "study")
	const cols = "id time course title author"
	list := func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		return h.Notices(courseQuery(c, args))
	}
	a.businessBind(g, cols, "lnt", "read", list)
	courseFlag(g)
	l := a.business(g, "list [课程]", "查看已发布的课程公告", cols, "lnt", "read", list)
	courseFlag(l)
	r := a.business(g, "get <公告ID>", "读取指定课程的公告正文", "id title time author body attachments", "lnt", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		id, e := positive(args[0])
		if e != nil {
			return nil, e
		}
		course, e := courseID(h, c, nil)
		if e != nil {
			return nil, e
		}
		row, e := h.Notice(course, id)
		if e != nil {
			return nil, e
		}
		return Rows{row}, nil
	})
	courseFlag(r)
	x := a.business(g, "search <关键词>", "搜索公告标题和正文", cols, "lnt", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		items, e := h.Notices(flag(c, "course"))
		if e != nil {
			return nil, e
		}
		return school.Select(items, func(v Row) bool { return school.Matches(v, args[0], "title", "body") }), nil
	})
	courseFlag(x)
	const msg = "time course title type unread"
	inbox := func(h *school.Hub, c *cobra.Command, _ []string) (Rows, error) {
		n := max(50, a.out.Limit)
		if a.out.All {
			n = 500
		}
		return h.Inbox(n, c.Name() == "unread" || yes(c, "unread"))
	}
	a.business(g, "unread", "近期未读平台消息", msg, "lnt", "read", inbox)
	in := a.business(a.root, "inbox", "最近 50 条平台消息，可用 --all 取最多 500 条", msg, "lnt", "read", inbox)
	in.GroupID = "daily"
	in.Aliases = []string{"notifications"}
	in.Flags().Bool("unread", false, "只显示未读消息")
	quiz := a.group("quiz", "课堂测验与本人作答记录", "study")
	const quizCols = "id course title due submitted score closed"
	ql := func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		return h.Quizzes(courseQuery(c, args))
	}
	courseFlag(quiz)
	a.businessBind(quiz, quizCols, "lnt", "read", ql)
	q := a.business(quiz, "list [课程]", "列出课程中心的测验", quizCols, "lnt", "read", ql)
	courseFlag(q)
	a.business(quiz, "get <测验ID>", "测验开放时间和成绩状态", "id title start due questions submitted score closed reviewable", "lnt", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		id, e := positive(args[0])
		if e != nil {
			return nil, e
		}
		v, e := h.Quiz(id)
		if e != nil {
			return nil, e
		}
		return Rows{v}, nil
	})
	a.business(quiz, "history <测验ID>", "查看本人测验提交记录", "id submitted_at score method", "lnt", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		id, e := positive(args[0])
		if e != nil {
			return nil, e
		}
		return h.QuizHistory(id)
	})
	a.business(quiz, "review <测验ID> <提交ID>", "复盘教师已开放的本人测验", "order question score points my_answer explanation", "lnt", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		id, e := positive(args[0])
		if e != nil {
			return nil, e
		}
		sid, e := positive(args[1])
		if e != nil {
			return nil, e
		}
		return h.QuizReview(id, sid)
	})
	a.business(course, "progress <课程>", "本人学习活动阅读进度", "id type progress last_visited actions", "lnt", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		cid, e := courseID(h, c, args)
		if e != nil {
			return nil, e
		}
		return h.Progress(cid)
	})
	a.business(course, "overview <课程>", "汇总单门课的学习活动", "id name teacher term pending materials notices quizzes attendance", "lnt", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		item, e := h.Course(args[0])
		if e != nil {
			return nil, e
		}
		q := school.Str(item["id"])
		for _, ref := range []struct {
			k  string
			fn func(string) (Rows, error)
		}{{"homework", h.Homeworks}, {"materials", h.Materials}, {"notices", h.Notices}, {"quizzes", h.Quizzes}} {
			r, e := ref.fn(q)
			if e != nil {
				h.Warn(fmt.Sprintf("%s 查询失败，%v", ref.k, e))
				continue
			}
			if ref.k == "homework" {
				pending := school.Select(r, func(x Row) bool { return x["status"] != "submitted" })
				item["pending"] = len(pending)
			}
			item[ref.k] = len(r)
			item[ref.k+"_items"] = r
		}
		if score, err := h.SignScore(school.Int(item["id"])); err == nil {
			item["attendance"] = score["score"]
			item["attendance_detail"] = score
		} else {
			h.Warn(err.Error())
		}
		return Rows{item}, nil
	})
}
