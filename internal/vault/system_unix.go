//go:build !darwin && !windows

package vault

import (
	"encoding/hex"
	"errors"
	"os/exec"
	"strings"
)

func (d *DB) systemSet(k Key, raw []byte) error {
	cmd := exec.Command("secret-tool", "store", "--label=xmucli", "service", "xmucli", "key", k.ID)
	cmd.Stdin = strings.NewReader(hex.EncodeToString(raw))
	if cmd.Run() != nil {
		return errors.New("无法写入 Secret Service，请安装并解锁 secret-tool，或明确选择 --store file")
	}
	return nil
}
func (d *DB) systemGet(k Key) ([]byte, error) {
	out, e := exec.Command("secret-tool", "lookup", "service", "xmucli", "key", k.ID).Output()
	if e != nil {
		return nil, ErrLocked
	}
	defer clear(out)
	return hex.DecodeString(strings.TrimSpace(string(out)))
}
func (d *DB) systemDelete(k Key) error {
	return exec.Command("secret-tool", "clear", "service", "xmucli", "key", k.ID).Run()
}
