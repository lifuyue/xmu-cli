package cli

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/lifuyue/xmu-cli/internal/checkin"
	"github.com/lifuyue/xmu-cli/internal/school"
	"github.com/lifuyue/xmu-cli/internal/signweb"
)

const serviceColumns = "profile status window boundary last_check checks interval"
const linkColumns = "id course type pending expires url"

func (a *App) serviceCommands(sign *cobra.Command) {
	srv := &cobra.Command{Use: "serve", Short: "在本机运行可选的 Sign Server，供隧道连接"}
	sign.AddCommand(srv)
	var cfg checkin.Settings
	f := srv.Flags()
	f.String("listen", "127.0.0.1:18173", "本机监听地址，仅允许回环地址")
	f.DurationVar(&cfg.Interval, "interval", 15*time.Second, "窗口内查询间隔，10s 至 5m")
	f.DurationVar(&cfg.Pad, "pad", 5*time.Minute, "课前和课后缓冲时间，各 0 至 1h")
	f.DurationVar(&cfg.Refresh, "calendar-refresh", 6*time.Hour, "刷新课表的间隔，30m 至 24h")
	f.DurationVar(&cfg.TTL, "ttl", 3*time.Minute, "链接有效期，30s 至 5m")
	f.BoolVar(&cfg.Once, "once", false, "只读检查一次课表与场次，不生成链接，不提交")
	a.bind(srv, serviceColumns, "both", "write", func(c *cobra.Command, _ []string) (Rows, error) {
		if e := cfg.Validate(); e != nil {
			return nil, invalid(e.Error())
		}
		if a.profile != "" {
			return nil, invalid("服务按 sign group 中的全部参与档案运行，不接受 -p")
		}
		if !cfg.Once && a.out.Path != "" {
			return nil, invalid("常驻服务不将事件写入文件，请用 sign serve status 查询")
		}
		return signweb.Run(c.Context(), cfg, flag(c, "listen"))
	})
	example(srv, "sign serve --once --json")
	a.add(srv, "status", "查看本机服务心跳、下次窗口边界和最近检查", serviceColumns, "local", "read", a.serviceRead)
	a.add(srv, "results", "查看最近 20 场的汇总回执", "at id course type confirmed failed status", "local", "read", a.serviceRead)
	a.add(srv, "refresh", "请求服务立即补查并为仍开放的未完成场次重新发链接", "requested", "local", "local", a.serviceRead)
	links := a.add(srv, "links", "查看本机服务已生成的有效链接", linkColumns, "local", "read", a.serviceRead)
	links.Flags().Bool("no-qr", false, "仅显示链接")
	a.remoteCommands(sign)
}
func (a *App) serviceRead(c *cobra.Command, _ []string) (Rows, error) {
	st, e := checkin.ReadState(c.Context())
	if os.IsNotExist(e) {
		return nil, errors.New("本机服务没有状态，请启动 xmucli sign serve 或使用 xmucli sign server status")
	}
	if e != nil {
		return nil, e
	}
	live := st.Online(time.Now())
	switch c.Name() {
	case "results":
		if st.Last == nil {
			return Rows{}, nil
		}
		for _, r := range st.Last {
			delete(r, "details")
		}
		return st.Last, nil
	case "links":
		if !live {
			return nil, errors.New("服务离线或心跳已失效")
		}
		rows := school.Select(st.Links, func(v Row) bool { return school.ParseTime(v["expires"]).After(time.Now()) })
		return a.presentLinks(c, rows)
	case "refresh":
		if !live {
			return nil, errors.New("服务离线或心跳已失效")
		}
		return Rows{{"requested": true}}, checkin.RequestRefresh(c.Context())
	default:
		for _, r := range st.Accounts {
			r["running"] = live
			r["heartbeat"] = st.Heartbeat
			r["links"] = len(st.Links)
			r["relay_error"] = st.RelayError
			if !live {
				r["status"] = "offline"
			}
		}
		if len(st.Accounts) == 0 {
			return Rows{{"running": live, "status": "no_profiles", "heartbeat": st.Heartbeat}}, nil
		}
		return st.Accounts, nil
	}
}
func (a *App) presentLinks(c *cobra.Command, rows Rows) (Rows, error) {
	if a.out.Path != "" || a.out.Fields != "" || len(a.out.Filter) > 0 || a.out.Format == "csv" || a.out.Format == "tsv" {
		return nil, invalid("请勿将有效链接导出到文件")
	}
	if a.out.structured() {
		return rows, nil
	}
	if len(rows) == 0 {
		fmt.Fprintln(a.stdout, "暂无有效链接。可用 xmucli sign refresh 补查，或运行 xmucli sign home 打开已配对设备的首页。")
	}
	for _, r := range rows {
		if e := a.showLink(name(c), r, yes(c, "no-qr"), nil); e != nil {
			return nil, e
		}
	}
	return nil, nil
}
