package school

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/lifuyue/xmu-cli/internal/auth"
)

const maxTransfer = 2 << 30

func media(ctx context.Context, method, raw, ct string, body io.Reader, size int64) (*http.Response, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.Host != "c-media.xmu.edu.cn" || u.User != nil {
		return nil, errors.New("学校未返回可用的 HTTPS 媒体地址")
	}
	r, e := http.NewRequestWithContext(ctx, method, raw, body)
	if e != nil {
		return nil, auth.ErrShape
	}
	auth.Identify(r)
	if ct != "" {
		r.Header.Set("Content-Type", ct)
	}
	if size > 0 {
		r.ContentLength = size
	}
	// Signed URLs need neither a campus cookie nor a referer. Do not follow redirects.
	client := &http.Client{Timeout: 8 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := client.Do(r)
	if e != nil {
		return nil, errors.New("课程媒体服务连接失败")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		res.Body.Close()
		return nil, fmt.Errorf("媒体服务请求失败 (HTTP %d)", res.StatusCode)
	}
	return res, nil
}
func diskName(id int, name string) string {
	name = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) || strings.ContainsRune("/\\<>:\"|?*", c) || c >= 0x202a && c <= 0x202e || c >= 0x2066 && c <= 0x2069 {
			return '_'
		}
		return c
	}, name)
	name = strings.Trim(name, ". ")
	if len(name) > 200 {
		ext := filepath.Ext(name)
		if len(ext) > 15 {
			ext = ""
		}
		a := []rune(name)
		for len(string(a)) > 180 {
			a = a[:len(a)-1]
		}
		name = string(a) + ext
	}
	if name == "" {
		name = "download"
	}
	return fmt.Sprintf("%d-%s", id, name)
}
func (h *Hub) Download(files Rows, dir string, sync, dry bool) (Rows, error) {
	if len(files) == 0 {
		return Rows{}, nil
	}
	if dir == "" {
		dir = "."
	}
	var root *os.Root
	if !dry {
		if e := os.MkdirAll(dir, 0700); e != nil {
			return nil, e
		}
		var e error
		root, e = os.OpenRoot(dir)
		if e != nil {
			return nil, e
		}
		defer root.Close()
	}
	out := Rows{}
	for _, file := range files {
		if e := h.Ctx.Err(); e != nil {
			return nil, e
		}
		id := Int(file["id"])
		name := diskName(id, field(file, "name"))
		if id <= 0 {
			return nil, auth.ErrShape
		}
		entry := Row{"id": id, "path": filepath.Join(dir, name), "bytes": file["size"], "status": "preview"}
		if file["downloadable"] != true {
			if len(files) == 1 {
				return nil, errors.New("教师未开放此文件下载，请在课程页面预览")
			}
			entry["status"] = "restricted"
		} else if !dry {
			if stat, e := root.Lstat(name); e == nil {
				if sync && stat.Mode().IsRegular() && stat.Size() == int64(Int(file["size"])) {
					entry["status"] = "unchanged"
				} else {
					return nil, fmt.Errorf("文件已存在且未覆盖 %s", name)
				}
			} else if !os.IsNotExist(e) {
				return nil, e
			} else {
				d, e := h.lnt(fmt.Sprintf("/api/uploads/%d/url", id), nil)
				if e != nil {
					return nil, e
				}
				hash, n, e := h.saveMedia(root, name, field(d, "url"), Int(file["size"]))
				if e != nil {
					return nil, fmt.Errorf("文件 %d 下载失败，%w", id, e)
				}
				entry["status"] = "downloaded"
				entry["bytes"] = n
				entry["sha256"] = hash
			}
		}
		out = append(out, entry)
	}
	return out, nil
}
func (h *Hub) saveMedia(root *os.Root, name, raw string, expected int) (string, int64, error) {
	if expected > maxTransfer {
		return "", 0, errors.New("单个文件上限 2 GiB")
	}
	res, e := media(h.Ctx, "GET", raw, "", nil, 0)
	if e != nil {
		return "", 0, e
	}
	defer res.Body.Close()
	if res.ContentLength > maxTransfer {
		return "", 0, errors.New("文件超过大小限制")
	}
	tmp := ".xmucli-" + rand.Text() + ".part"
	f, e := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return "", 0, e
	}
	defer root.Remove(tmp)
	hash := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, hash), io.LimitReader(res.Body, maxTransfer+1))
	if cerr := f.Close(); e == nil {
		e = cerr
	}
	if e != nil || n > maxTransfer || expected > 0 && int64(expected) != n || res.ContentLength >= 0 && n != res.ContentLength {
		return "", 0, errors.New("文件大小不符或传输中断，未保留不完整文件")
	}
	if e = root.Link(tmp, name); e != nil {
		return "", 0, e
	}
	return hex.EncodeToString(hash.Sum(nil)), n, nil
}

type localFile struct {
	name, mime string
	file       *os.File
	size       int64
}

func (h *Hub) upload(f localFile) (string, error) {
	pre, e := h.C.LNT(h.Ctx, "POST", "/api/uploads", Row{"name": f.name, "size": f.size, "type": f.mime}, true)
	if e != nil {
		return "", e
	}
	obj, e := parse(pre)
	if e != nil {
		return "", e
	}
	id := Int(obj["id"])
	if id <= 0 {
		return "", auth.ErrShape
	}
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "file", "filename": f.name}))
	header.Set("Content-Type", f.mime)
	if _, e = writer.CreatePart(header); e != nil {
		return "", e
	}
	split := buf.Len()
	if e = writer.Close(); e != nil {
		return "", e
	}
	body := io.MultiReader(bytes.NewReader(buf.Bytes()[:split]), io.LimitReader(f.file, f.size), bytes.NewReader(buf.Bytes()[split:]))
	res, e := media(h.Ctx, "PUT", field(obj, "upload_url"), writer.FormDataContentType(), body, f.size+int64(buf.Len()))
	if e != nil {
		return "", e
	}
	res.Body.Close()
	if _, e = h.C.LNT(h.Ctx, "PUT", fmt.Sprintf("/api/uploads/%d/uploaded", id), nil, true); e != nil {
		return "", e
	}
	return strconv.Itoa(id), nil
}

type Submission struct {
	Files                    []string
	Text                     string
	Draft, Resubmit, Confirm bool
}

func (h *Hub) Submit(id int, opt Submission) (Row, error) {
	if strings.TrimSpace(opt.Text) == "" && len(opt.Files) == 0 {
		return nil, errors.New("请提供 --text 或至少一个 --file")
	}
	if len(opt.Files) > 20 {
		return nil, errors.New("一次最多选择 20 个文件")
	}
	item, e := h.Homework(id)
	if e != nil {
		return nil, e
	}
	if truth(item["group"]) {
		return nil, errors.New("小组作业请在课程页面确认组员和提交方式")
	}
	if !truth(item["verified"]) {
		return nil, ErrUnverified
	}
	if !truth(item["open"]) {
		return nil, errors.New("作业不在开放提交期")
	}
	if !opt.Draft && item["status"] == "submitted" && !opt.Resubmit {
		return nil, errors.New("已有正式提交，请确认后使用 hw resubmit")
	}
	if opt.Resubmit && item["status"] != "submitted" {
		return nil, errors.New("尚无正式提交，请使用 hw submit")
	}
	files := []localFile{}
	preview := Rows{}
	seen := map[string]bool{}
	for _, path := range opt.Files {
		name := filepath.Base(path)
		if seen[name] || strings.ContainsAny(name, "\r\n") {
			return nil, errors.New("文件名重复或含换行符")
		}
		seen[name] = true
		meta, e := os.Lstat(path)
		if e != nil || !meta.Mode().IsRegular() || meta.Size() <= 0 || meta.Size() > maxTransfer {
			return nil, fmt.Errorf("请选择 2 GiB 以内、非空的普通文件 %s", name)
		}
		f, e := os.Open(path)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		openMeta, e := f.Stat()
		if e != nil || !os.SameFile(meta, openMeta) {
			return nil, errors.New("文件在检查时发生变化")
		}
		typ := mime.TypeByExtension(filepath.Ext(name))
		if typ == "" {
			typ = "application/octet-stream"
		}
		files = append(files, localFile{name, typ, f, meta.Size()})
		preview = append(preview, Row{"name": name, "bytes": meta.Size()})
	}
	result := Row{"activity_id": id, "title": item["title"], "course": item["course"], "files": preview, "draft": opt.Draft, "text": opt.Text, "dry_run": !opt.Confirm, "verified": false}
	if !opt.Confirm {
		return result, nil
	}
	prior, e := h.History(id)
	if e != nil {
		return nil, e
	}
	previous := map[int]bool{}
	for _, p := range prior {
		previous[Int(p["id"])] = true
		if p["draft"] == false && !opt.Draft && !opt.Resubmit {
			return nil, errors.New("检测到新的提交，已停止")
		}
	}
	ids := []string{}
	for _, f := range files {
		ref, e := h.upload(f)
		if e != nil {
			return nil, fmt.Errorf("上传未完成，未发送作业正文，%w", e)
		}
		ids = append(ids, ref)
	}
	comment := strings.ReplaceAll(html.EscapeString(opt.Text), "\n", "<br>")
	data := Row{"mode": "normal", "comment": comment, "uploads": ids, "slides": []string{}, "is_draft": opt.Draft, "other_resources": []string{}, "uploads_in_rich_text": []string{}}
	b, e := h.C.LNT(h.Ctx, "POST", fmt.Sprintf("/api/course/activities/%d/submissions", id), data, true)
	if e != nil && !errors.Is(e, auth.ErrNetwork) && !errors.Is(e, auth.ErrShape) {
		return nil, e
	}
	ack, _ := parse(b)
	after, e := h.History(id)
	if e != nil {
		return nil, ErrUnverified
	}
	for _, v := range after {
		sid := Int(v["id"])
		if previous[sid] || opt.Draft != v["draft"] || Int(ack["id"]) > 0 && Int(ack["id"]) != sid {
			continue
		}
		got := map[string]bool{}
		for _, u := range rows(v["uploads"]) {
			got[Str(u["id"])] = true
		}
		for _, ref := range ids {
			if !got[ref] {
				return nil, ErrUnverified
			}
		}
		if strings.Join(strings.Fields(opt.Text), " ") != Str(v["comment"]) {
			return nil, ErrUnverified
		}
		result["verified"] = true
		result["submission_id"] = sid
		result["submitted_at"] = v["submitted_at"]
		return result, nil
	}
	return nil, ErrUnverified
}
