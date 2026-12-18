package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"time"

	"github.com/spf13/cobra"

	"github.com/lifuyue/xmu-cli/internal/school"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

const eventFields = "topic event title previous current id"

var subjects = []string{"todo", "sign", "grade", "exam", "schedule", "notice", "inbox"}

type stamp struct {
	Digest string `json:"hash"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
}
type snapshot map[string]stamp

func indexRows(topic string, rows Rows) (snapshot, error) {
	result := snapshot{}
	for _, r := range rows {
		id := school.Str(r["id"])
		if id == "" {
			return nil, errors.New("缺少记录标识，未覆盖原快照")
		}
		if _, ok := result[id]; ok {
			return nil, errors.New("记录标识重复，未覆盖原快照")
		}
		title := school.Str(r["title"])
		if title == "" {
			title = school.Str(r["course"])
		}
		detail := ""
		fields := map[string][]string{
			"todo": {"due", "status", "locked"}, "sign": {"time", "status", "active"}, "grade": {"score", "points"}, "exam": {"date", "time", "room", "seat"}, "schedule": {"time", "room", "teacher"}, "notice": {"time"}, "inbox": {"time", "unread"},
		}[topic]
		for _, k := range fields {
			if v := school.Str(r[k]); v != "" {
				if detail != "" {
					detail += " · "
				}
				detail += v
			}
		}
		raw, err := json.Marshal([]any{title, detail, r["body"]})
		if err != nil {
			return nil, err
		}
		result[id] = stamp{fmt.Sprintf("%x", sha256.Sum256(raw)), title, detail}
	}
	return result, nil
}
func compare(topic string, old, current snapshot, initial bool) Rows {
	changes := Rows{}
	if old == nil && !initial {
		return Rows{{"topic": topic, "event": "baseline", "title": fmt.Sprintf("已建立 %d 条记录的基线", len(current)), "count": len(current)}}
	}
	for id, s := range current {
		v, ok := old[id]
		if ok && v.Digest == s.Digest {
			continue
		}
		event := "added"
		if ok {
			event = "changed"
		}
		changes = append(changes, Row{"id": id, "topic": topic, "event": event, "title": s.Title, "previous": v.Detail, "current": s.Detail})
	}
	for id, s := range old {
		if _, ok := current[id]; ok {
			continue
		}
		changes = append(changes, Row{"id": id, "topic": topic, "event": "removed", "title": s.Title, "previous": s.Detail, "current": ""})
	}
	sort.SliceStable(changes, func(i, j int) bool { return school.Str(changes[i]["id"]) < school.Str(changes[j]["id"]) })
	return changes
}
func readTopic(h *school.Hub, topic string) (Rows, error) {
	switch topic {
	case "grade":
		return h.Grades("")
	case "exam":
		return h.Exams("")
	case "sign":
		return h.SignList()
	case "schedule":
		return h.Schedule("", "")
	case "notice":
		return h.Notices("")
	case "inbox":
		return h.Inbox(50, false)
	case "todo":
		return h.Todos(school.TodoFilter{})
	}
	return nil, invalid("不支持的监听主题")
}
func (a *App) diff(ctx context.Context, topic string, initial bool) (Rows, []string, error) {
	return a.withHub(ctx, func(h *school.Hub, d *vault.DB) (Rows, error) {
		if a.profile == "" {
			a.profile = d.Name
		}
		history := map[string]snapshot{}
		raw, e := d.ReadPrivate("changes")
		if e == nil {
			if json.Unmarshal(raw, &history) != nil || history == nil {
				return nil, errors.New("变化快照格式错误")
			}
		} else if !os.IsNotExist(e) {
			return nil, e
		}
		list := []string{topic}
		if topic == "all" {
			list = subjects
		}
		updates := Rows{}
		for _, name := range list {
			if !slices.Contains(subjects, name) {
				return nil, invalid("可选主题为 todo、sign、grade、exam、schedule、notice、inbox 或 all")
			}
			before := len(h.Warnings)
			r, e := readTopic(h, name)
			if e != nil {
				return nil, e
			}
			if len(h.Warnings) != before {
				return nil, errors.New("上游结果不完整，未覆盖原快照")
			}
			next, e := indexRows(name, r)
			if e != nil {
				return nil, e
			}
			updates = append(updates, compare(name, history[name], next, initial)...)
			history[name] = next
		}
		data, e := json.Marshal(history)
		if e != nil {
			return nil, e
		}
		if e = d.WritePrivate("changes", data); e != nil {
			return nil, e
		}
		return updates, nil
	})
}
func (a *App) eventCommands() {
	bind := func(parent *cobra.Command, use, topic string, loop bool) *cobra.Command {
		desc := "对比上次查询并更新本机加密快照"
		if loop {
			desc = "前台监听变化，只输出事件，不执行签到或提交"
		}
		if topic == "" {
			desc += "（默认 todo）"
		}
		source := "both"
		switch topic {
		case "sign", "todo", "notice", "inbox":
			source = "lnt"
		case "grade", "exam", "schedule":
			source = "jw"
		}
		cmd := a.add(parent, use, desc, eventFields, source, "local", func(c *cobra.Command, args []string) (Rows, error) {
			target := topic
			if target == "" {
				target = arg(args)
				if target == "" {
					target = "todo"
				}
			}
			if target == "rollcall" {
				target = "sign"
			}
			interval, _ := c.Flags().GetDuration("interval")
			count, _ := c.Flags().GetInt("count")
			if loop {
				if a.out.Path != "" {
					return nil, invalid("watch 输出是连续事件，请用 shell 重定向")
				}
				minInterval := time.Minute
				if target == "sign" {
					minInterval = 10 * time.Second
				}
				if interval == 0 {
					interval = minInterval
				}
				if interval < minInterval || count < 0 {
					return nil, invalid("监听间隔过短或次数无效。签到最短 10s，其他主题最短 1m")
				}
			}
			for n := 1; ; n++ {
				r, w, e := a.diff(c.Context(), target, yes(c, "initial"))
				if e != nil {
					return nil, e
				}
				if !loop || len(r) > 0 || count == 1 {
					if e = a.emit(name(c), r, eventFields, w); e != nil {
						return nil, e
					}
				}
				if !loop || count > 0 && n >= count {
					return nil, nil
				}
				select {
				case <-c.Context().Done():
					return nil, c.Context().Err()
				case <-time.After(interval):
				}
			}
		})
		cmd.Flags().Bool("initial", false, "首次运行时将已有记录视为新增")
		if loop {
			cmd.Flags().Duration("interval", 0, "轮询间隔，签到默认 10s，其他 1m")
			cmd.Flags().Int("count", 0, "轮询次数，0 为持续监听")
		}
		return cmd
	}
	changes := bind(a.root, "changes [主题]", "", false)
	changes.GroupID = "daily"
	example(changes, "changes all --json")
	watch := bind(a.root, "watch [主题]", "", true)
	watch.GroupID = "daily"
	example(watch, "watch sign --json")
	for _, c := range a.root.Commands() {
		if slices.Contains(subjects, c.Name()) {
			bind(c, "watch", c.Name(), true)
			if c.Name() != "schedule" {
				bind(c, "diff", c.Name(), false)
			}
		}
	}
}
