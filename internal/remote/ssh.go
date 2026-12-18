// Package remote provides an SSH-only management channel. Host key verification
// uses the user's existing known_hosts file. No management port is exposed.
package remote

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/lifuyue/xmu-cli/internal/vault"
)

type Server struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Identity string `json:"identity,omitempty"`
}

var validHost = regexp.MustCompile(`^([A-Za-z0-9_][A-Za-z0-9_.-]*@)?[A-Za-z0-9][A-Za-z0-9.-]*$`)
var ErrSSH = errors.New("SSH 连接失败，请核对主机、身份文件和 known_hosts 中的主机指纹")

func (s Server) Validate() error {
	if !validHost.MatchString(s.Host) || s.Port < 1 || s.Port > 65535 {
		return errors.New("SSH 目标格式为 用户@主机 或已配置的别名")
	}
	if s.Identity != "" && (!filepath.IsAbs(s.Identity) || !strings.Contains(s.Host, "@")) {
		return errors.New("指定身份文件时须使用绝对路径和 用户@主机")
	}
	return nil
}
func Load(ctx context.Context) (Server, error) {
	var s Server
	d, e := vault.Open(ctx, "")
	if e != nil {
		return s, e
	}
	defer d.Close()
	b, e := d.Remote()
	if e != nil {
		return s, e
	}
	defer clear(b)
	if json.Unmarshal(b, &s) != nil {
		return s, vault.ErrLocked
	}
	return s, s.Validate()
}
func (s Server) Save(ctx context.Context) error {
	if e := s.Validate(); e != nil {
		return e
	}
	d, e := vault.Open(ctx, "")
	if e != nil {
		return e
	}
	defer d.Close()
	b, e := json.Marshal(s)
	if e != nil {
		return e
	}
	return d.SetRemote(b)
}

func readKey(path string) (ssh.Signer, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, errors.New("无法打开 SSH 身份文件")
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Size() > 2<<20 {
		return nil, errors.New("请提供单个 PEM 文件或密钥 ZIP 包")
	}
	var r io.Reader = f
	if strings.EqualFold(filepath.Ext(path), ".zip") {
		z, e := zip.NewReader(f, st.Size())
		if e != nil {
			return nil, ErrSSH
		}
		var key *zip.File
		for _, file := range z.File {
			if strings.HasSuffix(strings.ToLower(file.Name), ".pem") && !strings.HasPrefix(filepath.Base(file.Name), "._") {
				if key != nil {
					return nil, errors.New("压缩包包含多个 PEM 文件，请明确使用一个身份文件")
				}
				key = file
			}
		}
		if key == nil {
			return nil, errors.New("压缩包不包含 PEM 文件")
		}
		src, e := key.Open()
		if e != nil {
			return nil, ErrSSH
		}
		defer src.Close()
		r = src
	}
	b, e := io.ReadAll(io.LimitReader(r, 65537))
	defer clear(b)
	if e != nil || len(b) > 65536 {
		return nil, ErrSSH
	}
	signer, e := ssh.ParsePrivateKey(b)
	if e != nil {
		return nil, errors.New("无法使用 SSH 身份文件，加密密钥请交给本机 ssh-agent 并使用 SSH 别名")
	}
	return signer, nil
}

type Response struct {
	OK    bool             `json:"ok"`
	Data  []map[string]any `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}
type limited struct{ bytes.Buffer }

func (w *limited) Write(b []byte) (int, error) {
	if w.Len()+len(b) > 1<<20 {
		return 0, errors.New("远端输出过大")
	}
	return w.Buffer.Write(b)
}

func (s Server) Call(ctx context.Context, action string, in []byte) (Response, error) {
	var response Response
	if e := s.Validate(); e != nil {
		return response, e
	}
	switch action {
	case "version", "sync", "status", "refresh", "links", "receipts", "group", "results", "pair", "devices", "unpair", "remove":
	default:
		return response, errors.New("未支持的远端命令")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := "/usr/local/sbin/xmucli-admin " + action
	if user, _, ok := strings.Cut(s.Host, "@"); !ok || user != "root" {
		cmd = "sudo -n " + cmd
	}
	var out limited
	var runErr error
	if s.Identity == "" {
		args := []string{"-T", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oForwardAgent=no", "-oClearAllForwardings=yes", "-oConnectTimeout=12"}
		if s.Port != 22 {
			args = append(args, "-p", strconv.Itoa(s.Port))
		}
		proc := exec.CommandContext(ctx, "ssh", append(args, s.Host, cmd)...)
		proc.Stdin = bytes.NewReader(in)
		proc.Stdout = &out
		runErr = proc.Run()
	} else {
		who, host, _ := strings.Cut(s.Host, "@")
		home, e := os.UserHomeDir()
		if e != nil {
			return response, ErrSSH
		}
		check, e := knownhosts.New(filepath.Join(home, ".ssh", "known_hosts"))
		if e != nil {
			return response, ErrSSH
		}
		private, e := readKey(s.Identity)
		if e != nil {
			return response, e
		}
		cfg := ssh.ClientConfig{User: who, Auth: []ssh.AuthMethod{ssh.PublicKeys(private)}, HostKeyCallback: check}
		address := net.JoinHostPort(host, strconv.Itoa(s.Port))
		dialer := net.Dialer{Timeout: 12 * time.Second}
		conn, e := dialer.DialContext(ctx, "tcp", address)
		if e != nil {
			return response, ErrSSH
		}
		defer conn.Close()
		done := context.AfterFunc(ctx, func() { _ = conn.Close() })
		defer done()
		_ = conn.SetDeadline(time.Now().Add(18 * time.Second))
		c, ch, reqs, e := ssh.NewClientConn(conn, address, &cfg)
		if e != nil {
			return response, ErrSSH
		}
		deadline, _ := ctx.Deadline()
		_ = conn.SetDeadline(deadline)
		client := ssh.NewClient(c, ch, reqs)
		defer client.Close()
		sess, e := client.NewSession()
		if e != nil {
			return response, ErrSSH
		}
		defer sess.Close()
		sess.Stdin = bytes.NewReader(in)
		sess.Stdout = &out
		runErr = sess.Run(cmd)
	}
	if ctx.Err() != nil {
		return response, ctx.Err()
	}
	if json.Unmarshal(out.Bytes(), &response) != nil {
		if runErr != nil {
			return response, ErrSSH
		}
		return response, errors.New("远端管理程序没有返回预期的 JSON")
	}
	if !response.OK || runErr != nil {
		if response.Error != nil {
			return response, fmt.Errorf("VPS · %s", response.Error.Message)
		}
		return response, errors.New("VPS 操作未完成")
	}
	return response, nil
}
