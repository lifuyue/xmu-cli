package cli

import (
	"sort"

	"github.com/spf13/cobra"

	"github.com/lifuyue/xmu-cli/internal/checkin"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

func (a *App) signGroupCommands(g *cobra.Command) {
	group := a.add(g, "group", "查看同场参与范围，默认加入全部已授权档案", "profile account active included duplicate auto_login", "local", "read", func(c *cobra.Command, _ []string) (Rows, error) {
		d, e := vault.Open(c.Context(), a.profile)
		if e != nil {
			return nil, e
		}
		defer d.Close()
		var names []string
		for k := range d.Config.Profiles {
			names = append(names, k)
		}
		sort.Strings(names)
		out := Rows{}
		seen := map[string]bool{}
		for _, name := range names {
			p := d.Config.Profiles[name]
			duplicate := seen[p.Username]
			out = append(out, Row{"profile": name, "account": mask(p.Username), "active": name == d.Config.Active, "included": !p.Solo && !duplicate, "duplicate": duplicate, "auto_login": !p.Blocked && p.Password != ""})
			if !p.Solo {
				seen[p.Username] = true
			}
		}
		return out, nil
	})
	for _, action := range []string{"include", "exclude"} {
		label := "加入默认同场范围"
		if action == "exclude" {
			label = "退出同场范围，仍能用 --self"
		}
		a.add(group, action+" <档案>", label, "profile included", "local", "local", func(c *cobra.Command, v []string) (Rows, error) {
			d, e := vault.Open(c.Context(), v[0])
			if e != nil {
				return nil, e
			}
			defer d.Close()
			p := d.Profile()
			if p == nil {
				return nil, vault.ErrLogin
			}
			p.Solo = action == "exclude"
			return Rows{{"profile": d.Name, "included": !p.Solo}}, d.Save()
		})
	}
	receipts := a.add(g, "receipts", "本机近 30 天的提交记录，未确认请核对学校记录", "at profile course_id id type status verified", "local", "read", func(c *cobra.Command, _ []string) (Rows, error) {
		m, e := checkin.Members(c.Context(), a.profile, yes(c, "self"))
		if e != nil {
			return nil, e
		}
		return checkin.Receipts(c.Context(), m)
	})
	receipts.Flags().Bool("self", false, "只查看当前档案")
}
