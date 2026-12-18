package vault

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os/exec"
	"strings"
)

const service = "com.github.xmucli.vault"
const security = "/usr/bin/security"

func (d *DB) systemSet(k Key, raw []byte) error {
	// The only interpolated values are hex. Keep key material out of argv and
	// use the system tool's own access control across binary upgrades.
	cmd := exec.Command(security, "-i")
	cmd.Stdin = strings.NewReader("add-generic-password -s " + service + " -a " + k.ID + " -w " + hex.EncodeToString(raw) + "\n")
	if cmd.Run() == nil {
		b, e := d.systemGet(k)
		defer clear(b)
		if e == nil && bytes.Equal(b, raw) {
			return nil
		}
	}
	return errors.New("无法写入 macOS 登录钥匙串，请解锁后重试，或明确选择 --store file")
}
func (d *DB) systemGet(k Key) ([]byte, error) {
	out, e := exec.Command(security, "find-generic-password", "-s", service, "-a", k.ID, "-w").Output()
	if e != nil {
		return nil, ErrLocked
	}
	defer clear(out)
	return hex.DecodeString(strings.TrimSpace(string(out)))
}
func (d *DB) systemDelete(k Key) error {
	if exec.Command(security, "delete-generic-password", "-s", service, "-a", k.ID).Run() != nil {
		return errors.New("配置已清除，钥匙串旧密钥未能移除")
	}
	return nil
}
