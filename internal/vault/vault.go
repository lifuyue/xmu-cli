// Package vault owns all local state. A profile has one randomly generated key.
// Ciphertexts are bound to their profile, university identity and purpose.
package vault

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

var (
	ValidName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_-]{0,47}$")
	validID   = regexp.MustCompile("^[a-f0-9]{32}$")
	ErrLocked = errors.New("无法解锁本地凭据，请检查系统钥匙串或重新执行 xmucli auth login")
	ErrLogin  = errors.New("当前档案未登录，请运行 xmucli auth login")
)

type Location struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}
type Key struct {
	ID    string `json:"id"`
	Store string `json:"store"`
}
type Profile struct {
	Solo     bool      `json:"sign_self_only,omitempty"`
	Blocked  bool      `json:"reauth_paused,omitempty"`
	Device   string    `json:"device_id"`
	Username string    `json:"username"`
	Key      Key       `json:"key"`
	Password string    `json:"password_sealed,omitempty"`
	Location *Location `json:"location,omitempty"`
	Updated  time.Time `json:"updated_at"`
}
type Relay struct {
	URL   string `json:"url"`
	Key   Key    `json:"key"`
	Token string `json:"token_sealed"`
}
type Config struct {
	Remote   string              `json:"remote_sealed,omitempty"`
	Version  int                 `json:"version"`
	Active   string              `json:"active"`
	Profiles map[string]*Profile `json:"profiles"`
	Relay    *Relay              `json:"relay,omitempty"`
}

func (k Key) valid() bool {
	return validID.MatchString(k.ID) && (k.Store == "system" || k.Store == "file" || k.Store == "service")
}
func (c Config) valid() bool {
	if c.Version != 1 || c.Profiles == nil || !ValidName.MatchString(c.Active) {
		return false
	}
	for name, p := range c.Profiles {
		if !ValidName.MatchString(name) || p == nil || p.Username == "" || p.Device == "" || !p.Key.valid() {
			return false
		}
		if l := p.Location; l != nil && (l.Lat < -90 || l.Lat > 90 || l.Lon < -180 || l.Lon > 180) {
			return false
		}
	}
	return c.Relay == nil || (c.Relay.Key.valid() && c.Relay.URL != "" && c.Relay.Token != "")
}

type DB struct {
	Dir, Name string
	Config    Config
	lock      *flock.Flock
	keys      map[Key][]byte
}

func Home() (string, error) {
	if dir := os.Getenv("XMUCLI_HOME"); dir != "" {
		if !filepath.IsAbs(dir) {
			return "", errors.New("XMUCLI_HOME 必须是绝对路径")
		}
		return filepath.Clean(dir), nil
	}
	if dir := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "xmucli"), nil
	}
	d, e := os.UserHomeDir()
	if e != nil {
		return "", e
	}
	return filepath.Join(d, ".config", "xmucli"), nil
}

func Open(ctx context.Context, name string) (*DB, error) {
	dir, err := Home()
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0 {
		return nil, errors.New("配置目录须为本机私有目录（权限 0700），不能使用符号链接")
	}
	d := &DB{Dir: dir, Name: name, keys: make(map[Key][]byte), lock: flock.New(filepath.Join(dir, ".lock"), flock.SetPermissions(0600))}
	wait, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ok, err := d.lock.TryLockContext(wait, 100*time.Millisecond)
	if err != nil || !ok {
		return nil, errors.New("配置正在被另一个 xmucli 进程使用，请稍后重试")
	}
	d.Config = Config{Version: 1, Active: "default", Profiles: make(map[string]*Profile)}
	data, err := Read(filepath.Join(dir, "config.json"))
	if err == nil {
		if json.Unmarshal(data, &d.Config) != nil || !d.Config.valid() {
			d.Close()
			return nil, errors.New("配置文件格式或版本错误，已停止以保护原有配置")
		}
	} else if !os.IsNotExist(err) {
		d.Close()
		return nil, err
	}
	if d.Name == "" {
		d.Name = d.Config.Active
	}
	if !ValidName.MatchString(d.Name) {
		d.Close()
		return nil, errors.New("档案名须为 1–48 位 ASCII 字母、数字、下划线或连字符，首位须为字母或数字")
	}
	return d, nil
}
func (d *DB) Close() {
	for _, k := range d.keys {
		clear(k)
	}
	d.keys = nil
	_ = d.lock.Unlock()
}
func (d *DB) Profile() *Profile { return d.Config.Profiles[d.Name] }
func Read(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0 {
		return nil, errors.New("本地凭据文件必须是权限 0600 的普通文件")
	}
	if st.Size() > 16<<20 {
		return nil, errors.New("配置文件超过大小限制")
	}
	return os.ReadFile(path)
}
func Atomic(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".xmucli-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func (d *DB) Save() error {
	b, err := json.MarshalIndent(d.Config, "", "  ")
	if err != nil {
		return err
	}
	return Atomic(filepath.Join(d.Dir, "config.json"), append(b, '\n'))
}
func (d *DB) newKey(store string) (Key, error) {
	if store == "" {
		store = "system"
	}
	if store != "system" && store != "file" && store != "service" {
		return Key{}, errors.New("--store 可选 system 或 file")
	}
	var id [16]byte
	var key [32]byte
	if _, err := io.ReadFull(rand.Reader, id[:]); err != nil {
		return Key{}, err
	}
	if _, err := io.ReadFull(rand.Reader, key[:]); err != nil {
		return Key{}, err
	}
	k := Key{hex.EncodeToString(id[:]), store}
	if store == "service" {
		b, e := serviceKey(k)
		if e != nil {
			return Key{}, e
		}
		clear(key[:])
		copy(key[:], b)
		clear(b)
	} else if store == "file" {
		if err := Atomic(d.keyFile(k), key[:]); err != nil {
			return Key{}, err
		}
	} else if err := d.systemSet(k, key[:]); err != nil {
		return Key{}, err
	}
	d.keys[k] = key[:]
	return k, nil
}
func (d *DB) keyFile(k Key) string { return filepath.Join(d.Dir, k.ID+".key") }
func (d *DB) drop(k Key) error {
	if !validID.MatchString(k.ID) {
		return ErrLocked
	}
	if k.Store == "file" {
		err := os.Remove(d.keyFile(k))
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if k.Store == "service" {
		return nil
	}
	return d.systemDelete(k)
}
func (d *DB) crypt(k Key) (cipher.AEAD, error) {
	if !validID.MatchString(k.ID) {
		return nil, ErrLocked
	}
	raw, ok := d.keys[k]
	if !ok {
		var err error
		switch k.Store {
		case "service":
			raw, err = serviceKey(k)
		case "system":
			raw, err = d.systemGet(k)
		case "file":
			raw, err = Read(d.keyFile(k))
		default:
			return nil, ErrLocked
		}
		if err != nil || len(raw) != 32 {
			return nil, ErrLocked
		}
		d.keys[k] = raw
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, ErrLocked
	}
	return cipher.NewGCMWithRandomNonce(block)
}
func (d *DB) seal(k Key, aad string, b []byte) (string, error) {
	a, e := d.crypt(k)
	if e != nil {
		return "", e
	}
	return base64.RawStdEncoding.EncodeToString(a.Seal(nil, nil, b, []byte(aad))), nil
}
func (d *DB) unlock(k Key, aad, value string) ([]byte, error) {
	a, e := d.crypt(k)
	if e != nil {
		return nil, e
	}
	b, e := base64.RawStdEncoding.DecodeString(value)
	if e != nil {
		return nil, ErrLocked
	}
	r, e := a.Open(nil, nil, b, []byte(aad))
	if e != nil {
		return nil, ErrLocked
	}
	return r, nil
}
func (d *DB) purpose(name string) string {
	return strings.Join([]string{"xmucli", "1", d.Name, d.Profile().Username, name}, "\x00")
}
func (d *DB) Password() ([]byte, error) {
	p := d.Profile()
	if p == nil || p.Password == "" {
		return nil, ErrLogin
	}
	return d.unlock(p.Key, d.purpose("ids"), p.Password)
}
func (d *DB) path(kind string) string { return filepath.Join(d.Dir, d.Name+"."+kind+".sealed") }
func (d *DB) ReadPrivate(kind string) ([]byte, error) {
	p := d.Profile()
	if p == nil {
		return nil, ErrLogin
	}
	b, err := Read(d.path(kind))
	if err != nil {
		return nil, err
	}
	return d.unlock(p.Key, d.purpose(kind), string(b))
}
func (d *DB) WritePrivate(kind string, b []byte) error {
	p := d.Profile()
	if p == nil {
		return ErrLogin
	}
	s, err := d.seal(p.Key, d.purpose(kind), b)
	if err != nil {
		return err
	}
	return Atomic(d.path(kind), []byte(s))
}
func (d *DB) ClearPrivate(kind string) error {
	err := os.Remove(d.path(kind))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// Login is called only after verifying the campus identity.
func (d *DB) Login(user string, pass, session []byte, store string) error {
	old := d.Profile()
	if old != nil && old.Username != user {
		return errors.New("档案已绑定其他账号，请用 --profile 指定新档案，或先 auth logout")
	}
	k, err := d.newKey(store)
	if err != nil {
		return err
	}
	p := &Profile{Username: user, Key: k, Updated: time.Now().UTC()}
	if old != nil {
		p.Location = old.Location
		p.Solo = old.Solo
		p.Device = old.Device
	}
	if p.Device == "" {
		var v [16]byte
		_, _ = rand.Read(v[:])
		v[6] = v[6]&15 | 64
		v[8] = v[8]&63 | 128
		p.Device = fmt.Sprintf("%x-%x-%x-%x-%x", v[:4], v[4:6], v[6:8], v[8:10], v[10:])
	}
	d.Config.Profiles[d.Name] = p
	d.Config.Active = d.Name
	if len(pass) > 0 {
		p.Password, err = d.seal(k, d.purpose("ids"), pass)
	}
	if err == nil {
		err = d.Save()
	}
	if err != nil {
		_ = d.drop(k)
		return err
	}
	if old != nil {
		_ = d.drop(old.Key)
		_ = d.ClearPrivate("changes")
		_ = d.ClearPrivate("cache")
		_ = d.ClearPrivate("receipts")
	}
	return d.WritePrivate("session", session)
}
func (d *DB) Logout() error {
	p := d.Profile()
	if p == nil {
		return nil
	}
	delete(d.Config.Profiles, d.Name)
	if d.Config.Active == d.Name {
		d.Config.Active = "default"
	}
	if err := d.Save(); err != nil {
		return err
	}
	return errors.Join(d.drop(p.Key), d.ClearPrivate("session"), d.ClearPrivate("changes"), d.ClearPrivate("cache"), d.ClearPrivate("receipts"))
}
func (d *DB) SetRelay(endpoint string, token []byte, store string) error {
	if len(token) < 32 || len(token) > 256 {
		return errors.New("中继令牌长度必须为 32–256 字节")
	}
	k, e := d.newKey(store)
	if e != nil {
		return e
	}
	old := d.Config.Relay
	s, e := d.seal(k, "relay:"+endpoint, token)
	if e == nil {
		d.Config.Remote = ""
		d.Config.Relay = &Relay{URL: endpoint, Key: k, Token: s}
		e = d.Save()
	}
	if e != nil {
		_ = d.drop(k)
	} else if old != nil {
		_ = d.drop(old.Key)
	}
	return e
}
func (d *DB) Relay() (string, string, error) {
	r := d.Config.Relay
	if r == nil {
		return "", "", errors.New("请先用 xmucli sign connect 绑定签到服务，已有令牌可用 config relay 配对")
	}
	b, e := d.unlock(r.Key, "relay:"+r.URL, r.Token)
	if e != nil {
		return "", "", e
	}
	defer clear(b)
	return r.URL, string(b), nil
}

// systemd decrypts the per-host secret only into the service's credential directory.
func serviceKey(k Key) ([]byte, error) {
	dir := os.Getenv("CREDENTIALS_DIRECTORY")
	if !filepath.IsAbs(dir) {
		return nil, ErrLocked
	}
	b, e := Read(filepath.Join(dir, "xmucli.key"))
	if e != nil || len(b) != 32 {
		return nil, ErrLocked
	}
	defer clear(b)
	mac := hmac.New(sha256.New, b)
	mac.Write([]byte("xmucli/service/v1/" + k.ID))
	return mac.Sum(nil), nil
}

func (d *DB) ReadService() ([]byte, error) { return d.readRelayFile("serve") }
func (d *DB) ReadDevices() ([]byte, error) { return d.readRelayFile("devices") }
func (d *DB) readRelayFile(kind string) ([]byte, error) {
	r := d.Config.Relay
	if r == nil {
		return nil, ErrLogin
	}
	b, e := Read(filepath.Join(d.Dir, kind+".sealed"))
	if e != nil {
		return nil, e
	}
	return d.unlock(r.Key, "xmucli/"+kind+"/v1/"+r.URL, string(b))
}
func (d *DB) WriteService(b []byte) error { return d.writeRelayFile("serve", b) }
func (d *DB) WriteDevices(b []byte) error { return d.writeRelayFile("devices", b) }
func (d *DB) writeRelayFile(kind string, b []byte) error {
	r := d.Config.Relay
	if r == nil {
		return ErrLogin
	}
	value, e := d.seal(r.Key, "xmucli/"+kind+"/v1/"+r.URL, b)
	if e != nil {
		return e
	}
	return Atomic(filepath.Join(d.Dir, kind+".sealed"), []byte(value))
}

func (d *DB) SetRemote(b []byte) error {
	r := d.Config.Relay
	if r == nil {
		return errors.New("请先配对签到中继")
	}
	sealed, e := d.seal(r.Key, "xmucli/remote/v1", b)
	if e != nil {
		return e
	}
	d.Config.Remote = sealed
	return d.Save()
}
func (d *DB) Remote() ([]byte, error) {
	r := d.Config.Relay
	if r == nil || d.Config.Remote == "" {
		return nil, errors.New("请先用 xmucli sign server setup 配对 VPS")
	}
	return d.unlock(r.Key, "xmucli/remote/v1", d.Config.Remote)
}
