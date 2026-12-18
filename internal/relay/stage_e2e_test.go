//go:build stage

package relay

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/lifuyue/xmu-cli/internal/vault"
)

func TestPhoneHandOff(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	d, e := vault.Open(ctx, "")
	if e != nil {
		t.Fatal(e)
	}
	origin, token, e := d.Relay()
	d.Close()
	if e != nil {
		t.Fatal(e)
	}
	for _, mode := range []string{"single", "multi"} {
		t.Run(mode, func(t *testing.T) {
			wait, e := Reserve(ctx, origin, token)
			if e != nil {
				t.Fatal(e)
			}
			defer wait.Clear()
			defer wait.Cancel(ctx)
			phone := exec.CommandContext(ctx, "node", "../../relay/test/phone.mjs", mode)

			phone.Env = append(os.Environ(), "XMUCLI_TEST_ORIGIN="+origin)
			phone.Stdin = strings.NewReader(wait.Link)
			phone.Stderr = os.Stderr
			if e = phone.Start(); e != nil {
				t.Fatal(e)
			}
			defer phone.Process.Kill()
			time.Sleep(2200 * time.Millisecond)
			session, e := Start(ctx, origin, token, Target{Course: "模拟课堂", Count: 2, Mode: "number", Demo: true}, time.Minute)
			if e != nil {
				t.Fatal(e)
			}
			defer session.Clear()
			defer session.Cancel(ctx)
			items := []Choice{{Link: session.Link, Course: "模拟课堂", Mode: "number", ID: 1, Expires: session.Expires.UnixMilli()}}
			if mode == "multi" {
				alt, e := Start(ctx, origin, token, Target{Course: "模拟课堂 B", Mode: "qr", Demo: true}, time.Minute)
				if e != nil {
					t.Fatal(e)
				}
				defer alt.Clear()
				defer alt.Cancel(ctx)
				items = append(items, Choice{Link: alt.Link, Course: "模拟课堂 B", Mode: "qr", ID: 2, Expires: alt.Expires.UnixMilli()})
			}
			if e = wait.Forward(ctx, items); e != nil {
				t.Fatal(e)
			}
			input, e := session.Await(ctx)
			if e != nil || input.Code != "0018" {
				t.Fatal("no input", e)
			}
			if e = session.Complete(ctx, Receipt{OK: true, Message: "演练输入已送达，没有提交到学校。"}); e != nil {
				t.Fatal(e)
			}
			if e = phone.Wait(); e != nil {
				t.Fatal(e)
			}
		})
	}
}
