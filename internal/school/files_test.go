package school

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDownloadsAreIsolatedAndConfined(t *testing.T) {
	gets := 0
	h := withServer(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" {
			t.Fatal("download made a write")
		}
		switch r.URL.Host {
		case "lnt.xmu.edu.cn":
			return reply(`{"url":"https://c-media.xmu.edu.cn/sample?signature=hidden"}`)
		case "c-media.xmu.edu.cn":
			if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Referer() != "" {
				t.Fatal("credential forwarded")
			}
			gets++
			resp, _ := reply("hello")
			resp.ContentLength = 5
			return resp, nil
		}
		t.Fatal("unknown media route")
		return nil, nil
	})
	dir := t.TempDir()
	files := Rows{{"id": 12, "name": "../../outside.pdf", "size": 5, "downloadable": true}}
	result, e := h.Download(files, dir, true, false)
	if e != nil || len(result) != 1 || gets != 1 {
		t.Fatal(result, e)
	}
	dest := field(result[0], "path")
	if filepath.Dir(dest) != dir {
		t.Fatal("file escaped")
	}
	if b, err := os.ReadFile(dest); err != nil || string(b) != "hello" {
		t.Fatal("wrong contents")
	}
	result, e = h.Download(files, dir, true, false)
	if e != nil || result[0]["status"] != "unchanged" || gets != 1 {
		t.Fatal("sync failed", e)
	}
	if _, e = h.Download(files, dir, false, false); e == nil {
		t.Fatal("overwrote existing file")
	}
	files[0]["id"] = 13
	files[0]["size"] = 10
	if _, e = h.Download(files, dir, true, false); e == nil {
		t.Fatal("wrong-size download accepted")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatal("partial download left behind")
	}
	files[0]["downloadable"] = false
	if _, e = h.Download(files, dir, true, false); e == nil || gets != 2 {
		t.Fatal("restrictions ignored")
	}
	for _, raw := range []string{"https://c-media.xmu.edu.cn@other.invalid/path", "http://c-media.xmu.edu.cn/path", "https://other.invalid/path"} {
		if _, e := media(t.Context(), "GET", raw, "", nil, 0); e == nil {
			t.Fatal("untrusted media URL")
		}
	}
}
func TestSubmitVerifiesHistoryAndAttachments(t *testing.T) {
	for _, mode := range []string{"preview", "submit", "missing", "draft", "resubmit", "ambiguous", "wrong-attachment", "group"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "report.txt")
			if e := os.WriteFile(path, []byte("sample"), 0600); e != nil {
				t.Fatal(e)
			}
			posted := 0
			writes := 0
			h := withServer(t, func(r *http.Request) (*http.Response, error) {
				if r.Method != "GET" && r.URL.Path != "/api/my-courses" {
					writes++
				}
				switch r.URL.Path {
				case "/api/activities/5":
					if mode == "group" {
						return reply(`{"id":5,"course_id":10,"type":"homework","is_in_progress":true,"submit_by_group":true}`)
					}
					return reply(`{"id":5,"course_id":10,"type":"homework","is_in_progress":true,"title":"sample"}`)
				case "/api/activities/5/students/7/submission_list":
					if posted == 0 || mode == "missing" {
						if mode == "resubmit" {
							return reply(`{"list":[{"id":77,"is_draft":false}]}`)
						}
						return reply(`{"list":[]}`)
					}
					entry := Row{"id": 78, "comment": "hello", "is_draft": mode == "draft", "uploads": Rows{{"id": 91, "name": "report.txt"}}}
					if mode == "wrong-attachment" {
						entry["uploads"] = Rows{{"id": 88, "name": "other.txt"}}
					}
					b, _ := json.Marshal(Row{"list": Rows{entry}})
					return reply(string(b))
				case "/api/my-courses":
					return reply(`{"courses":[{"id":10,"name":"sample"}]}`)
				case "/api/uploads":
					if r.Method != "POST" {
						t.Fatal("preupload method")
					}
					return reply(`{"id":91,"upload_url":"https://c-media.xmu.edu.cn/file?sig=hidden"}`)
				case "/file":
					if r.URL.Host != "c-media.xmu.edu.cn" || r.Method != "PUT" {
						t.Fatal("upload route")
					}
					part, header, e := r.FormFile("file")
					if e != nil {
						t.Fatal(e)
					}
					defer part.Close()
					b, _ := io.ReadAll(part)
					if string(b) != "sample" || header.Filename != "report.txt" {
						t.Fatal("bad upload contents")
					}
					return reply("{}")
				case "/api/uploads/91/uploaded":
					return reply("{}")
				case "/api/course/activities/5/submissions":
					posted++
					var m Row
					if json.NewDecoder(r.Body).Decode(&m) != nil {
						t.Fatal("malformed submission")
					}
					if m["uploads"].([]any)[0] != "91" || m["is_draft"] != (mode == "draft") {
						t.Fatal("expected string id and proper draft flag")
					}
					if mode == "ambiguous" {
						return nil, errors.New("timeout")
					}
					return reply(`{"id":78}`)
				}
				t.Fatal("unexpected request", r.URL.Path)
				return nil, nil
			})
			result, e := h.Submit(5, Submission{Text: "hello", Files: []string{path}, Draft: mode == "draft", Confirm: mode != "preview", Resubmit: mode == "resubmit"})
			switch mode {
			case "preview":
				if writes != 0 || e != nil || result["dry_run"] != true {
					t.Fatal("preview side effect", e)
				}
			case "group":
				if writes != 0 || e == nil || !strings.Contains(e.Error(), "小组") {
					t.Fatal("group preflight failed", e)
				}
			case "missing", "wrong-attachment":
				if !errors.Is(e, ErrUnverified) || posted != 1 {
					t.Fatal("missing receipt accepted", e)
				}
			default:
				if writes != 4 || posted != 1 || e != nil || result["verified"] != true {
					t.Fatal("verify", result, e, writes)
				}
			}
		})
	}
}
