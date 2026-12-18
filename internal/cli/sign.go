package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/lifuyue/xmu-cli/internal/relay"
	"github.com/lifuyue/xmu-cli/internal/school"
	"github.com/lifuyue/xmu-cli/internal/vault"
)

const signCols = "id course type time status active signed"
const answerCols = "id course type verified dry_run status"

func signFlags(c *cobra.Command) {
	courseFlag(c)
	c.Flags().Int("id", 0, "签到场次 ID，多场时用于消歧")
}
func signID(c *cobra.Command) int { i, _ := c.Flags().GetInt("id"); return i }
func signTarget(h *school.Hub, c *cobra.Command, mode string) (Row, error) {
	list, e := h.SignCandidates(flag(c, "course"), signID(c))
	if e != nil {
		return nil, e
	}
	return school.PickSign(list, "", signID(c), mode)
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
		if strings.TrimSpace(flag(c, "course")) == "" && signID(c) <= 0 {
			return invalid("请先用 xmucli sign list 选定场次，再传课程名、--course 或 --id")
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
	list := func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
		return h.SignCandidates(flag(c, "course"), signID(c))
	}
	read := a.business(g, "list", "列出当前签到和本人状态", signCols, "lnt", "read", list)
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
		a.businessBind(cmd, answerCols, "lnt", "write", func(h *school.Hub, c *cobra.Command, args []string) (Rows, error) {
			mode := c.Name()
			if c == g && len(args) == 0 {
				rows, e := list(h, c, args)
				if e != nil {
					return nil, e
				}
				return nil, a.emit("sign.list", rows, signCols, nil)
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
				} else if h.Location != nil {
					in.Lat = &h.Location[0]
					in.Lon = &h.Location[1]
				} else {
					return nil, invalid("请提供 --lat 和 --lon，或先用 xmucli config location 设置位置")
				}
				in.Accuracy, _ = c.Flags().GetFloat64("accuracy")
			}
			target, e := signTarget(h, c, mode)
			if e != nil {
				return nil, e
			}
			result, e := h.Answer(target, in, yes(c, "dry-run"))
			if e != nil {
				return nil, e
			}
			return Rows{result}, nil
		})
	}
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
	profile := d.Name
	var binding string
	if d.Profile() != nil {
		binding = d.Profile().Key.ID
	}
	d.Close()
	if e != nil {
		return nil, e
	}
	// Resolve the active profile once. Never switch accounts while the phone is open.
	a.profile = profile
	var selected Row
	if demo {
		mode := arg(args)
		if mode == "" {
			mode = "number"
		}
		selected = Row{"type": mode, "course": "课堂签到演练", "course_id": 1, "id": 1}
	} else {
		_, _, e = a.withHub(ctx, func(h *school.Hub, d *vault.DB) (Rows, error) {
			if d.Profile().Key.ID != binding {
				return nil, errors.New("账号档案已更换")
			}
			row, err := signTarget(h, c, "")
			selected = row
			return nil, err
		})
		if e != nil {
			return nil, e
		}
	}
	ttl, _ := c.Flags().GetDuration("ttl")
	t := relay.Target{Course: school.Str(selected["course"]), Mode: school.Str(selected["type"]), Label: school.Str(selected["title"]), Demo: demo}
	session, e := relay.Start(ctx, endpoint, secret, t, ttl)
	if e != nil {
		return nil, e
	}
	finished := false
	defer func() {
		defer session.Clear()
		if !finished {
			timeout, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = session.Cancel(timeout)
		}
	}()
	ready := Row{"event": "ready", "course": t.Course, "type": t.Mode, "expires": session.Expires.In(school.China).Format(time.RFC3339), "url": session.Link, "demo": demo}
	if a.out.structured() {
		if e := a.emit(name(c), Rows{ready}, "", nil); e != nil {
			return nil, e
		}
	} else {
		fmt.Fprintf(a.stdout, "%s · %s · %s 前有效\n%s\n", safe(t.Course), display("type", t.Mode), session.Expires.In(school.China).Format("15:04:05"), session.Link)
		if f, ok := a.stdout.(*os.File); ok && term.IsTerminal(int(f.Fd())) && !yes(c, "no-qr") {
			_ = terminalQR(a.stdout, session.Link)
		}
		fmt.Fprintln(a.stderr, "等待手机输入，保持本机在线。按 Ctrl+C 关闭链接。")
	}
	v, e := session.Await(ctx)
	if e != nil {
		return nil, e
	}
	in := school.SignInput{Code: v.Code, QR: v.QR, Lat: v.Lat, Lon: v.Lon, Accuracy: v.Accuracy}
	var result Row
	if demo {
		_, _, e = school.SignPayload(selected, in, "demo")
		result = Row{"type": t.Mode, "demo": true, "verified": false, "delivered": e == nil}
	} else {
		_, _, e = a.withHub(ctx, func(h *school.Hub, d *vault.DB) (Rows, error) {
			if d.Profile().Key.ID != binding {
				return nil, errors.New("账号档案已更换，链接作废")
			}
			list, err := h.SignList()
			if err != nil {
				return nil, err
			}
			r, err := school.PickSign(list, school.Str(selected["course_id"]), school.Int(selected["id"]), t.Mode)
			if err != nil {
				return nil, err
			}
			result, err = h.Answer(r, in, false)
			return nil, err
		})
	}
	message := "课程中心已确认本人的签到记录。"
	if demo {
		message = "手机输入已送达本机，没有提交到学校。"
	}
	if e != nil {
		message = "本机未确认签到。请在终端查看详情，核对记录后再决定是否重试。"
	}
	timeout, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	notifyErr := session.Complete(timeout, relay.Receipt{OK: e == nil, Message: message})
	finished = true
	if e != nil {
		return nil, e
	}
	result["event"] = "result"
	result["receipt_delivered"] = notifyErr == nil
	var warnings []string
	if notifyErr != nil {
		warnings = append(warnings, "手机回执未能送达，请以终端核验结果为准")
	}
	fields := "event course type verified status receipt_delivered"
	if demo {
		fields = "event type demo delivered receipt_delivered"
	}
	return nil, a.emit(name(c), Rows{result}, fields, warnings)
}
