package cli

import (
	"slices"

	"github.com/spf13/cobra"

	"github.com/lifuyue/xmu-cli/internal/school"
)

func (a *App) dailyCommands() {
	for _, v := range []struct{ name, desc string }{{"today", "今日课表、考试、待办、签到和未读消息"}, {"tomorrow", "明日课表、考试和待办"}, {"week", "本周课程、考试、待办和近期消息"}} {
		c := a.business(a.root, v.name, v.desc, "at kind title detail", "both", "read", func(h *school.Hub, c *cobra.Command, _ []string) (Rows, error) {
			return h.Agenda(c.Name(), yes(c, "messages"))
		})
		c.GroupID = "daily"
		if v.name == "today" {
			c.Aliases = []string{"daily"}
		}
		if v.name != "tomorrow" {
			c.Flags().Bool("messages", false, "展开最近 50 条中的未读消息")
		}
		example(c, v.name+" --json")
	}
	search := a.business(a.root, "search <关键词>", "搜索课程、作业、课件和公告", "kind id title course", "lnt", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		scope := flag(c, "type")
		if !slices.Contains([]string{"all", "course", "homework", "material", "notice"}, scope) {
			return nil, invalid("不支持的搜索类型")
		}
		return h.Search(args[0], flag(c, "course"), scope)
	})
	search.GroupID = "daily"
	courseFlag(search)
	search.Flags().String("type", "all", "all、course、homework、material 或 notice")
	example(search, "search 实验 --type homework")
	a.eventCommands()
}
