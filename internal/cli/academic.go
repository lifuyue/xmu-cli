package cli

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lifuyue/xmu-cli/internal/school"
)

const scheduleCols = "date time course room teacher period"
const examCols = "course date time room seat mode scheduled"
const gradeCols = "semester course credits score points category"
const summaryCols = "gpa gpa_credits average numeric_credits counted count estimate"
const groupCols = "id name required completed selected gap met"

func (a *App) academicCommands() {
	a.business(a.root, "apps [关键词]", "按当前账号发现教务应用及官方入口", "name category command url", "jw", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		r, e := h.Apps()
		if e != nil {
			return nil, e
		}
		return school.Select(r, func(x Row) bool { return school.Matches(x, arg(args), "name", "category") }), nil
	}).GroupID = "academic"
	a.business(a.root, "calendar", "校历、当前教学周和已开放的教务学期", "semester name current first_monday week weeks", "jw", "read", func(h *school.Hub, _ *cobra.Command, _ []string) (Rows, error) { return h.JWTerms() }).GroupID = "academic"
	a.scheduleCommands()
	a.gradeCommands()
	a.planCommands()
}
func scheduleFlags(c *cobra.Command) {
	termFlag(c)
	c.Flags().String("week1", "", "指定第一周周一 YYYY-MM-DD，默认使用校历")
}
func (a *App) scheduleCommands() {
	g := a.group("schedule", "我的课表、调停课和日历导出", "academic")
	const cols = scheduleCols
	lookup := func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		r, e := h.Schedule(flag(c, "semester"), flag(c, "week1"))
		if e != nil {
			return nil, e
		}
		day := h.Now
		switch c.Name() {
		case "today":
			return school.OnDay(r, day), nil
		case "tomorrow":
			return school.OnDay(r, day.AddDate(0, 0, 1)), nil
		case "date":
			t, e := time.ParseInLocation("2006-01-02", args[0], school.China)
			if e != nil {
				return nil, invalid("日期应为 YYYY-MM-DD")
			}
			return school.OnDay(r, t), nil
		case "next":
			for _, x := range r {
				if school.ParseTime(x["start"]).After(day) {
					return Rows{x}, nil
				}
			}
			return Rows{}, nil
		case "week", "schedule":
			if len(args) == 1 {
				n, e := positive(args[0])
				if e != nil || n > 60 {
					return nil, invalid("请提供有效的教学周次")
				}
				return school.Select(r, func(x Row) bool { return school.Int(x["week"]) == n }), nil
			}
			start := school.Monday(day)
			return school.Between(r, start, start.AddDate(0, 0, 7)), nil
		}
		return r, nil
	}
	scheduleFlags(g)
	a.businessBind(g, cols, "jw", "read", lookup)
	for _, v := range []struct{ use, label string }{{"today", "今日课程"}, {"tomorrow", "明日课程"}, {"date <日期>", "按日期查询"}, {"week [周次]", "本周或指定教学周"}, {"next", "下一节课及教室"}, {"semester", "按校历日期展开全学期"}} {
		cmd := a.business(g, v.use, v.label, cols, "jw", "read", lookup)
		scheduleFlags(cmd)
	}
	free := a.business(g, "free [日期]", "查询没有排课的节次（不含考试或私人安排）", "date time period", "jw", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		day := h.Now
		if len(args) == 1 {
			v, e := time.ParseInLocation("2006-01-02", args[0], school.China)
			if e != nil {
				return nil, invalid("日期应为 YYYY-MM-DD")
			}
			day = v
		}
		return h.FreeSlots(flag(c, "semester"), flag(c, "week1"), day)
	})
	scheduleFlags(free)
	change := a.business(g, "changes", "官方调停课记录", "course previous_weeks previous_day previous_period previous_room weeks day period room", "jw", "read", func(h *school.Hub, c *cobra.Command, _ []string) (Rows, error) {
		return h.Adjustments(flag(c, "semester"))
	})
	termFlag(change)
	change.Aliases = []string{"diff"}
	exam := a.group("exam", "教务考试、考场、座位与待排课程", "academic")
	exam.Aliases = []string{"exams"}
	exams := func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		r, e := h.Exams(flag(c, "semester"))
		if e != nil {
			return nil, e
		}
		switch c.Name() {
		case "upcoming", "countdown":
			return school.Select(r, func(x Row) bool { return x["upcoming"] == true }), nil
		case "pending":
			return school.Select(r, func(x Row) bool { return x["scheduled"] == false }), nil
		case "get", "seat":
			if len(args) == 0 {
				return r, nil
			}
			hits := school.Select(r, func(x Row) bool {
				return school.Str(x["id"]) == args[0] || school.Matches(x, args[0], "course", "code")
			})
			if len(hits) == 0 {
				return nil, errors.New("未找到匹配的考试")
			}
			return hits, nil
		}
		return r, nil
	}
	termFlag(exam)
	a.businessBind(exam, examCols, "jw", "read", exams)
	for _, v := range []struct{ use, label string }{{"list", "学期考试安排，含待排课程"}, {"upcoming", "尚未结束的已排考试"}, {"get <课程或ID>", "考试详情"}, {"seat [课程]", "考场及座位号"}, {"pending", "尚未公布安排的课程"}, {"countdown", "距离考试的天数"}} {
		keys := examCols
		if v.use == "countdown" {
			keys = "course date time days room seat"
		}
		cmd := a.business(exam, v.use, v.label, keys, "jw", "read", exams)
		termFlag(cmd)
	}
	for _, group := range []*cobra.Command{g, exam} {
		cmd := a.business(group, "export", "导出 ICS 日历到新文件", "path events omitted", "jw", "download", func(h *school.Hub, c *cobra.Command, _ []string) (Rows, error) {
			var r Rows
			var e error
			kind := group.Name()
			if kind == "exam" {
				r, e = h.Exams(flag(c, "semester"))
			} else {
				r, e = h.Schedule(flag(c, "semester"), flag(c, "week1"))
			}
			if e != nil {
				return nil, e
			}
			calendar, n, e := school.Calendar(r, kind, h.Now)
			if e != nil {
				return nil, e
			}
			path := a.out.Path
			if path == "" {
				path = kind + ".ics"
			}
			a.out.Path = ""
			if path == "-" {
				if a.out.structured() {
					return nil, invalid("输出到标准输出时请移除 --json")
				}
				_, e = a.stdout.Write(calendar)
				return nil, e
			}
			if e = saveNew(path, calendar); e != nil {
				return nil, e
			}
			return Rows{{"path": path, "events": n, "omitted": len(r) - n}}, nil
		})
		if group == g {
			scheduleFlags(cmd)
		} else {
			termFlag(cmd)
		}
		example(cmd, group.Name()+" export -o "+group.Name()+".ics")
	}
}
func (a *App) gradeCommands() {
	g := a.group("grade", "正式成绩、本地估算与教务排名", "academic")
	g.Aliases = []string{"grades"}
	grades := func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		term := flag(c, "semester")
		if c.Name() == "semester" && term == "" {
			term = arg(args)
			if term == "" {
				term = "current"
			}
		}
		r, e := h.Grades(term)
		if e != nil {
			return nil, e
		}
		switch c.Name() {
		case "latest":
			if len(r) > 0 {
				r = school.Select(r, func(x Row) bool { return x["semester"] == r[0]["semester"] })
			}
		case "gpa", "average":
			return Rows{school.Summary(r)}, nil
		case "target":
			average, _ := c.Flags().GetFloat64("average")
			credits, _ := c.Flags().GetFloat64("credits")
			row, e := school.Goal(r, average, credits)
			if e != nil {
				return nil, invalid(e.Error())
			}
			return Rows{row}, nil
		case "simulate":
			before := school.Summary(r)
			for _, s := range args {
				parts := strings.Split(s, ",")
				if len(parts) < 2 || len(parts) > 3 {
					return nil, invalid("每门假设课程按 学分,分数[,绩点] 提供")
				}
				credits, e := strconv.ParseFloat(parts[0], 64)
				score, f := strconv.ParseFloat(parts[1], 64)
				if e != nil || f != nil || math.IsNaN(credits) || math.IsNaN(score) || credits <= 0 || credits > 200 || score < 0 || score > 100 {
					return nil, invalid("学分或分数无效")
				}
				v := Row{"credits": credits, "numeric": score}
				if len(parts) == 3 {
					point, e := strconv.ParseFloat(parts[2], 64)
					if e != nil || math.IsNaN(point) || point < 0 || point > 5 {
						return nil, invalid("无效绩点")
					}
					v["included"] = true
					v["points"] = point
				}
				r = append(r, v)
			}
			after := school.Summary(r)
			before["scenario"] = "current"
			after["scenario"] = "simulated"
			return Rows{before, after}, nil
		}
		return r, nil
	}
	addTerm := func(c *cobra.Command) {
		c.Flags().String("semester", "", "教务学期，默认所有有效成绩，可传 current 或 20261")
	}
	a.businessBind(g, gradeCols, "jw", "read", grades)
	addTerm(g)
	for _, v := range []struct{ use, label, fields string }{
		{"list", "查看教务有效成绩", gradeCols}, {"semester [学期]", "指定学期成绩，默认本学期", gradeCols},
		{"latest", "最近一个有成绩的学期", gradeCols}, {"gpa", "学分加权绩点和百分制均分估算", summaryCols}, {"average", "百分制加权均分和绩点估算", summaryCols},
		{"target", "反推剩余百分制学分所需均分", "average target remaining_credits required_average possible estimate"},
		{"simulate <学分,分数[,绩点]>", "模拟增加课程后的均分与绩点", "scenario " + summaryCols},
	} {
		cmd := a.business(g, v.use, v.label, v.fields, "jw", "read", grades)
		addTerm(cmd)
		if v.use == "target" {
			cmd.Flags().Float64("average", -1, "目标均分")
			cmd.Flags().Float64("credits", 0, "预计剩余百分制学分")
			example(cmd, "grade target --average 85 --credits 30")
		}
		if cmd.Name() == "simulate" {
			cmd.Args = cobra.MinimumNArgs(1)
			example(cmd, "grade simulate 3,92,4 2,81,3")
		}
	}
	a.business(g, "rank", "查询已有的绩点排名报告，不发起申请", "scope gpa average rank participants date valid", "jw", "read", func(h *school.Hub, _ *cobra.Command, _ []string) (Rows, error) { return h.Rank() })
}
func (a *App) planCommands() {
	g := a.group("academic", "培养方案、学分进度与证明记录", "academic")
	credits := func(h *school.Hub, _ *cobra.Command, _ []string) (Rows, error) { return h.ProgressData("credits") }
	const cols = "plan required completed selected gap calculated_at"
	a.businessBind(g, cols, "jw", "read", credits)
	a.business(g, "plan", "个人培养方案", "id name major year required completed", "jw", "read", func(h *school.Hub, _ *cobra.Command, _ []string) (Rows, error) { return h.Plans() })
	a.business(g, "credits", "学分概览，缺口不等同于毕业结论", cols, "jw", "read", credits)
	for _, k := range []string{"groups", "remaining", "courses"} {
		fields := groupCols
		if k == "courses" {
			fields = "group code course credits nature status semester"
		}
		cmd := a.business(g, k, map[string]string{"groups": "分组要求和完成状态", "remaining": "尚未达标的课程组", "courses": "方案内课程及修读情况"}[k], fields, "jw", "read", func(h *school.Hub, _ *cobra.Command, _ []string) (Rows, error) { return h.ProgressData(k) })
		if k == "groups" {
			cmd.Aliases = []string{"requirements"}
		}
	}
	cert := a.business(g, "certificates", "已有证明申请记录，或可申请的证明类型", "name requested expires valid_days status", "jw", "read", func(h *school.Hub, c *cobra.Command, _ []string) (Rows, error) {
		return h.Certificates(yes(c, "available"))
	})
	cert.Aliases = []string{"certificate"}
	cert.Flags().Bool("available", false, "列出当前可申请的类型，不创建申请")
}
