package cli

import (
	"context"

	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/lifuyue/xmu-cli/internal/checkin"
	"github.com/lifuyue/xmu-cli/internal/relay"
	"github.com/lifuyue/xmu-cli/internal/school"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

const signCols = "profile id course type time status active signed"
const answerCols = "profile id course type verified dry_run status"

func signFlags(c *cobra.Command) {
	courseFlag(c)
	c.Flags().Bool("self", false, "只使用当前档案或 -p 指定档案，默认检查全部参与档案")
	c.Flags().Int("id", 0, "签到场次 ID，多场时用于消歧")
}
func signID(c *cobra.Command) int { i, _ := c.Flags().GetInt("id"); return i }
func (a *App) observe(c *cobra.Command, m *checkin.Manager) ([]checkin.Observation, error) {
	members, e := checkin.Members(c.Context(), a.profile, yes(c, "self"))
	if e != nil {
		return nil, e
	}
	return m.Observe(c.Context(), members, flag(c, "course"), signID(c)), nil
}
func (a *App) batchResult(c *cobra.Command, b checkin.Batch, w []string) (Rows, error) {
	if b.Err != nil {
		if a.out.structured() {
			a.partial = b.Rows
		} else if len(b.Rows) > 0 {
			table(a.stderr, b.Rows, strings.Fields(answerCols))
		}
		return nil, b.Err
	}
	for _, r := range b.Rows {
		if r["receipt_delivered"] == false {
			w = append(w, "手机回执未能送达，请以终端核验结果为准")
			break
		}
	}
	return nil, a.emit(name(c), b.Rows, answerCols, w)
}

// Validate input selection before opening a profile or contacting either site.
func validateSignInput(c *cobra.Command, args []string) error {
	switch c.Name() {
	case "number", "sign":
		if (c.Name() == "number" || len(args) > 0) && !school.Digits.MatchString(arg(args)) {
			return invalid("请输入数字码，或运行 xmucli sign --help")
		}
	case "qr":
		sources := 0
		for _, set := range []bool{len(args) > 0, yes(c, "stdin"), flag(c, "image") != ""} {
			if set {
				sources++
			}
		}
		if sources != 1 {
			return invalid("请只选择一种输入方式，传入二维码内容、--image 或 --stdin")
		}
	case "radar":
		if c.Flags().Changed("lat") != c.Flags().Changed("lon") {
			return invalid("--lat 和 --lon 需一并提供")
		}
		lat, _ := c.Flags().GetFloat64("lat")
		lon, _ := c.Flags().GetFloat64("lon")
		accuracy, _ := c.Flags().GetFloat64("accuracy")
		if math.IsNaN(lat) || math.IsNaN(lon) || math.Abs(lat) > 90 || math.Abs(lon) > 180 || math.IsInf(accuracy, 0) || math.IsNaN(accuracy) || accuracy <= 0 {
			return invalid("请提供有效纬度、经度及大于零的米制精度")
		}
	case "share":
		if len(args) > 0 {
			if c.Flags().Changed("course") {
				return invalid("课程只需指定一次")
			}
			if err := c.Flags().Set("course", args[0]); err != nil {
				return err
			}
		}
	case "demo":
		switch arg(args) {
		case "", "number", "qr", "radar":
		default:
			return invalid("演练方式为 number、qr 或 radar")
		}
	}
	return nil
}

func (a *App) signCommands() {
	g := a.group("sign [数字码]", "课堂签到、手机链接与考勤记录", "daily")
	g.Aliases = []string{"rollcall"}
	list := func(c *cobra.Command, _ []string) (Rows, error) {
		obs, e := a.observe(c, &checkin.Manager{})
		if e != nil {
			return nil, e
		}
		rows, w, e := checkin.Listing(obs)
		if e != nil {
			return nil, e
		}
		return nil, a.emit("sign.list", rows, signCols, w)
	}
	read := a.add(g, "list", "查看所有参与档案的当前签到，--self 只看本人", signCols, "lnt", "read", list)
	read.Aliases = []string{"status"}
	signFlags(read)
	number := &cobra.Command{Use: "number <数字码>", Short: "提交数字签到码，保留前导零", Aliases: []string{"checkin"}}
	radar := &cobra.Command{Use: "radar", Short: "用本人提供或配置的当前位置签到"}
	qr := &cobra.Command{Use: "qr [扫码结果]", Short: "从本地图片、管道或粘贴内容签到"}
	g.AddCommand(number, radar, qr)
	radar.Flags().Float64("lat", 0, "当前位置的纬度")
	radar.Flags().Float64("lon", 0, "当前位置的经度")
	radar.Flags().Float64("accuracy", 35, "位置精度，单位为米")
	qr.Flags().String("image", "", "读取本地 PNG 或 JPEG 二维码")
	qr.Flags().Bool("stdin", false, "从标准输入读取扫码内容")
	for _, cmd := range []*cobra.Command{g, number, radar, qr} {
		signFlags(cmd)
		cmd.PreRunE = validateSignInput
		cmd.Flags().Bool("dry-run", false, "仅校验目标和输入，不提交")
		a.bind(cmd, answerCols, "lnt", "write", func(c *cobra.Command, args []string) (Rows, error) {
			mode := c.Name()
			if c == g && len(args) == 0 {
				return list(c, args)
			}
			if c == g {
				mode = "number"
			}
			var in school.SignInput
			switch mode {
			case "number":
				in.Code = arg(args)
			case "qr":
				input := arg(args)
				path := flag(c, "image")
				if path != "" {
					f, e := os.Open(path)
					if e != nil {
						return nil, e
					}
					defer f.Close()
					b, e := io.ReadAll(io.LimitReader(f, 16<<20))
					if e != nil {
						return nil, e
					}
					input, e = decodeQR(b)
					if e != nil {
						return nil, e
					}
				} else if yes(c, "stdin") {
					b, e := io.ReadAll(io.LimitReader(a.stdin, 4097))
					if e != nil {
						return nil, e
					}
					input = string(b)
				}
				if strings.TrimSpace(input) == "" {
					return nil, invalid("请提供二维码内容、--image 或 --stdin")
				}
				in.QR = input
			case "radar":
				if c.Flags().Changed("lat") {
					lat, _ := c.Flags().GetFloat64("lat")
					lon, _ := c.Flags().GetFloat64("lon")
					in.Lat = &lat
					in.Lon = &lon
				}
				in.Accuracy, _ = c.Flags().GetFloat64("accuracy")
			}
			m := &checkin.Manager{}
			obs, e := a.observe(c, m)
			if e != nil {
				return nil, e
			}
			p, e := checkin.Choose(obs, mode)
			if e != nil {
				return nil, e
			}
			_, warnings, _ := checkin.Listing(obs)
			return a.batchResult(c, m.Dispatch(c.Context(), p, in, yes(c, "dry-run")), warnings)
		})
	}
	a.signGroupCommands(g)
	a.serviceCommands(g)
	example(g, "sign 0123 --course 高等数学")
	example(number, "sign number 0123 --id 123 --dry-run")
	example(radar, "sign radar --course 高等数学 --dry-run")
	example(qr, "sign qr --image ./code.png --course 高等数学")
	share := a.add(g, "share [课程]", "为指定课程生成一次性手机输入链接", "url expires course type", "lnt", "write", a.share)
	signFlags(share)
	example(share, "sign share 高等数学 --ttl 3m")
	demo := a.add(g, "demo [方式]", "演练共享链路，不访问学校（number、qr、radar）", "url expires course type", "relay", "relay", a.share)
	example(demo, "sign demo number")
	for _, c := range []*cobra.Command{share, demo} {
		c.PreRunE = validateSignInput
		c.Flags().Duration("ttl", 3*time.Minute, "链接有效期，30s 至 5m")
		c.Flags().Bool("no-qr", false, "仅显示链接")
	}
	history := a.business(g, "history [课程]", "查看本人的历史考勤", "id time title type status signed scored", "lnt", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		id, e := courseID(h, c, args)
		if e != nil {
			return nil, e
		}
		return h.SignHistory(id)
	})
	courseFlag(history)
	score := a.business(g, "score [课程]", "查询课程中心考勤成绩", "course_id count times score weight", "lnt", "read", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		id, e := courseID(h, c, args)
		if e != nil {
			return nil, e
		}
		r, e := h.SignScore(id)
		if e != nil {
			return nil, e
		}
		return Rows{r}, nil
	})
	courseFlag(score)
}

func (a *App) share(c *cobra.Command, args []string) (Rows, error) {
	if a.out.Path != "" || a.out.All || a.out.Limit != 0 || a.out.Fields != "" || a.out.Sort != "" || len(a.out.Filter) > 0 || a.out.Format == "csv" || a.out.Format == "tsv" {
		return nil, invalid("链接模式支持终端或 --json 事件流，请勿保存临时链接")
	}
	ctx := c.Context()
	demo := c.Name() == "demo"
	d, e := vault.Open(ctx, a.profile)
	if e != nil {
		return nil, e
	}
	endpoint, secret, e := d.Relay()
	d.Close()
	if e != nil {
		return nil, e
	}
	ttl, _ := c.Flags().GetDuration("ttl")
	m := &checkin.Manager{}
	var room *checkin.Room
	var s *relay.Session
	var ready Row
	var warnings []string
	if demo {
		mode := arg(args)
		if mode == "" {
			mode = "number"
		}
		s, e = relay.Start(ctx, endpoint, secret, relay.Target{Mode: mode, Course: "课堂签到演练", Demo: true}, ttl)
		if e != nil {
			return nil, e
		}
		ready = Row{"event": "ready", "course": "课堂签到演练", "type": mode, "expires": s.Expires.In(school.China).Format(time.RFC3339), "url": s.Link, "demo": true}
	} else {
		obs, err := a.observe(c, m)
		if err != nil {
			return nil, err
		}
		p, err := checkin.Choose(obs, "")
		if err != nil {
			return nil, err
		}
		_, warnings, _ = checkin.Listing(obs)
		room, e = checkin.Start(ctx, endpoint, secret, p, ttl)
		if e != nil {
			return nil, e
		}
		s = room.Session
		ready = room.Ready()
	}
	if e = a.showLink(name(c), ready, yes(c, "no-qr"), warnings); e != nil {
		checkin.Cancel(s)
		return nil, e
	}
	if !a.out.structured() {
		fmt.Fprintln(a.stderr, "等待手机输入，保持此进程在线。Ctrl+C 可撤销。")
	}
	if !demo {
		return a.batchResult(c, room.Wait(ctx, m), warnings)
	}
	v, e := s.Await(ctx)
	if e != nil {
		checkin.Cancel(s)
		return nil, e
	}
	defer s.Clear()
	_, _, e = school.SignPayload(Row{"type": ready["type"], "course_id": 1, "id": 1}, school.SignInput{Code: v.Code, QR: v.QR, Lat: v.Lat, Lon: v.Lon, Accuracy: v.Accuracy}, "demo")
	msg := "手机输入已送达，没有提交到学校。"
	if e != nil {
		msg = "演练输入未通过校验，没有提交到学校。"
	}
	timeout, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	sent := s.Complete(timeout, relay.Receipt{OK: e == nil, Message: msg}) == nil
	if e != nil {
		return nil, e
	}
	return nil, a.emit(name(c), Rows{{"event": "result", "type": ready["type"], "demo": true, "delivered": true, "verified": false, "receipt_delivered": sent}}, "event type demo delivered receipt_delivered", nil)
}

func (a *App) showLink(command string, ready Row, noQR bool, w []string) error {
	if a.out.structured() {
		return a.emit(command, Rows{ready}, "", w)
	}
	for _, message := range w {
		fmt.Fprintln(a.stderr, safe(message))
	}
	count := ""
	if n := school.Int(ready["pending"]); n > 0 {
		count = fmt.Sprintf(" · 同场待签 %d 人", n)
	}
	if ready["type"] == "pair" {
		fmt.Fprintln(a.stdout, "仅在本人手机上确认配对 · 可查看及发起签到 · 请勿转发")
	}
	link := school.Str(ready["url"])
	fmt.Fprintf(a.stdout, "%s · %s%s · %s 前有效\n%s\n", safe(school.Str(ready["course"])), display("type", ready["type"]), count, school.ParseTime(ready["expires"]).In(school.China).Format("15:04:05"), link)
	if f, ok := a.stdout.(*os.File); ok && term.IsTerminal(int(f.Fd())) && !noQR {
		return terminalQR(a.stdout, link)
	}
	return nil
}
