package cli

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"
	"github.com/spf13/cobra"

	"github.com/lifuyue/xmu-cli/internal/school"
)

// Localize only the terminal view. The schema, filters and machine formats
// always use stable field names and original enum values.
var labels = map[string]string{
	"device_id": "设备 ID", "last_seen": "最近活跃",
	"confirmed": "已核实", "failed": "未确认", "included": "参与共享", "duplicate": "重复", "window": "课时内", "boundary": "下一窗口边界", "last_check": "上次检查", "checks": "检查次数", "interval": "检查间隔", "host": "主机", "profiles": "档案数", "synced": "已同步", "running": "在线", "heartbeat": "心跳",
	"id": "ID", "course_id": "课程 ID", "profile": "档案", "account": "账号", "auto_login": "自动续登", "store": "密钥存储", "active": "启用", "location_set": "已配置位置", "relay": "签到中继", "lnt": "课程中心", "jw": "本研教务",
	"command": "命令", "commands": "命令数", "service": "服务", "description": "说明", "effect": "操作", "auth": "需登录", "flags": "选项", "source": "来源", "fields": "默认字段", "usage": "用法", "example": "示例", "version": "版本", "configured": "已配置", "removed": "已删除", "ms": "耗时(ms)", "ok": "正常",
	"date": "日期", "time": "时间", "at": "时间", "start": "开始", "end": "结束", "due": "截止时间", "course": "课程", "title": "标题", "status": "状态", "type": "类型", "kind": "类别", "name": "名称", "teacher": "教师", "term": "学期", "semester": "学期", "code": "代码", "year": "学年", "description_html": "内容",
	"detail": "详情", "credits": "学分", "hours": "学时", "progress": "进度", "completed": "已完成", "last_visited": "上次访问", "order": "序号", "score": "分数", "weight": "占比", "topics": "主题", "topic": "主题", "event": "事件", "current": "当前", "previous": "之前", "files": "文件", "url": "链接", "expires": "有效期至", "path": "路径", "bytes": "字节", "size": "大小", "downloadable": "可下载", "dry_run": "预览", "verified": "已核实", "valid": "有效", "unread": "未读", "author": "发布者", "body": "正文",
	"questions": "题目", "question": "题目", "my_answer": "我的作答", "possible": "可行", "reviewable": "可复盘", "explanation": "解析", "open": "开放", "closed": "已关闭", "draft": "草稿", "submitted": "已提交", "submitted_at": "提交时间", "feedback": "批改", "comment": "评语", "count": "数量", "times": "次数", "submission_id": "提交 ID", "activity_id": "活动 ID", "attachments": "附件", "uploads": "上传文件", "group": "分组", "text": "内容", "method": "方式", "mode": "方式",
	"room": "地点", "seat": "座位", "period": "节次", "week": "教学周", "weeks": "周次", "first_monday": "首周周一", "day": "星期", "previous_day": "原星期", "previous_period": "原节次", "previous_weeks": "原周次", "previous_room": "原地点", "days": "天数", "signed": "已签到", "scored": "已计分", "scheduled": "已排定", "attendance": "考勤", "pending": "待处理", "materials": "资料", "notices": "公告", "quizzes": "测验", "syllabuses": "教学大纲", "events": "日程数", "omitted": "已略过", "actions": "操作", "participants": "参与人数",
	"grade": "成绩", "gpa": "GPA", "gpa_credits": "绩点学分", "numeric_credits": "百分制学分", "points": "绩点", "counted": "计入课程", "estimate": "估算", "average": "加权均分", "required_average": "所需均分", "required": "要求", "selected": "已选", "gap": "差额", "met": "已达标", "calculated_at": "计算时间", "category": "类别", "rank": "排名", "scope": "范围", "major": "专业", "plan": "培养方案", "target": "目标", "scenario": "情景", "nature": "性质", "valid_days": "有效天数", "requested": "申请时间", "remaining_credits": "剩余学分",
	"demo": "演练", "delivered": "已送达", "receipt_delivered": "已回传手机", "output": "输出", "aliases": "别名", "positionals": "位置参数",
}
var translations = map[string]map[string]string{
	"status": {"invited": "待配对", "paired": "已绑定", "unchanged": "无需续登", "idle": "等待上课", "watching": "监听中", "calendar_error": "课表失败", "auth_required": "需要登录", "rate_limited": "限流退避", "preview": "预览", "verified": "已核实", "rejected": "未接受", "unverified": "待核实", "sending": "待核实", "already": "已签到", "profile_changed": "档案已更换", "changed": "场次变更", "offline": "已离线", "closed": "已关闭", "location_missing": "缺少位置", "no_profiles": "无参与档案", "submitted": "已提交", "draft": "草稿", "pending": "待交", "unknown": "待核实", "not_answered": "未签到", "unanswered": "未签到", "absent": "未到", "on_call": "已签到", "on_call_fine": "已签到", "late": "迟到", "downloaded": "已下载", "skipped": "已跳过"},
	"kind":   {"class": "上课", "exam": "考试", "sign": "签到", "deadline": "截止", "message": "消息", "course": "课程", "homework": "作业", "material": "资料", "notice": "公告"},
	"type":   {"waiting": "等待下一场", "pair": "首次配对", "number": "数字码", "qr": "二维码", "radar": "雷达", "homework": "作业", "exam": "考试", "quiz": "测验", "unknown": "未知", "discussion": "讨论"},
	"effect": {"read": "读取", "write": "写入", "local": "修改本机", "download": "下载", "relay": "中继演练"},
	"event":  {"ready": "等待输入", "result": "结果", "baseline": "建立基线", "added": "新增", "changed": "变更", "removed": "移出"},
	"store":  {"service": "服务密钥", "system": "系统密钥库", "file": "本地文件"},
}

func heading(k string) string {
	if label := labels[k]; label != "" {
		return label
	}
	return safe(k)
}
func cell(k string, r Row) string {
	if k == "lnt" || k == "jw" {
		switch r[k+"_state"] {
		case "ready":
			return "在线"
		case "renewable":
			return "待自动续登"
		case "expired":
			return "已过期"
		case "unavailable":
			return safe(value(r[k+"_error"]))
		case "not_checked":
			return "未检查"
		}
	}
	if k == "detail" && r["kind"] == "sign" {
		return display("type", r[k])
	}
	return display(k, r[k])
}
func display(k string, v any) string {
	switch x := v.(type) {
	case bool:
		if x {
			return "是"
		}
		return "否"
	case []string:
		return safe(strings.Join(x, " · "))
	}
	s := safe(value(v))
	if s == "" {
		return "–"
	}
	if word := translations[k][s]; word != "" {
		return word
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		format := "2006-01-02 15:04"
		if k == "expires" {
			format += ":05"
		}
		return t.In(school.China).Format(format)
	}
	return s
}
func flagList(w io.Writer, rows Rows, indent int) {
	width := 0
	for _, r := range rows {
		width = max(width, runewidth.StringWidth(value(r["name"])))
	}
	for i, r := range rows {
		if i > 0 {
			fmt.Fprint(w, strings.Repeat(" ", indent))
		}
		fmt.Fprintf(w, "%s  %s\n", runewidth.FillRight(safe(value(r["name"])), width), safe(value(r["description"])))
	}
}
func localHelp(r *cobra.Command) {
	r.SetUsageTemplate(strings.NewReplacer(
		"Usage:", "用法", "Aliases:", "别名", "Examples:", "示例", "Available Commands:", "子命令",
		"Additional Commands:", "其他命令", "Global Flags:", "通用选项", "Flags:", "选项", "Additional help topics:", "相关帮助",
		`Use "{{.CommandPath}} [command] --help" for more information about a command.`, "运行 {{.CommandPath}} <子命令> --help 查看详细用法。",
		"[command]", "<子命令>",
	).Replace(r.UsageTemplate()))
	r.InitDefaultHelpCmd()
	r.InitDefaultCompletionCmd()
	for _, c := range r.Commands() {
		switch c.Name() {
		case "completion":
			c.Short = "生成 Shell 自动补全脚本"
		case "help":
			c.Short = "查看命令帮助"
		}
	}
	var visit func(*cobra.Command)
	visit = func(c *cobra.Command) {
		c.InitDefaultHelpFlag()
		if f := c.Flags().Lookup("help"); f != nil {
			f.Usage = "显示帮助"
		}
		for _, sub := range c.Commands() {
			visit(sub)
		}
	}
	visit(r)
	r.InitDefaultVersionFlag()
	r.Flags().Lookup("version").Usage = "显示版本"
}
