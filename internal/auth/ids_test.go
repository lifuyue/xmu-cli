package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBrowserPasswordEncoding(t *testing.T) {
	const key = "0123456789abcdef"
	test := []byte("test-密码-00")
	block, _ := aes.NewCipher([]byte(key))
	for range 40 {
		encoded, e := encodeIDS(test, key)
		if e != nil {
			t.Fatal(e)
		}
		b, e := base64.StdEncoding.DecodeString(encoded)
		if e != nil || len(b)%16 != 0 {
			t.Fatal("bad base64 or length")
		}
		// The browser does not transmit its IV. Any 16 ASCII IV bytes used by
		// the peer must preserve the 64-character boundary before the password.
		cipher.NewCBCDecrypter(block, []byte("abcdefghijklmnop")).CryptBlocks(b, b)
		if !utf8.Valid(b) || utf8.RuneCount(b[:64]) != 64 {
			t.Fatal("non-ASCII IV changed the character boundary")
		}
		if string(b[64:len(b)-int(b[len(b)-1])]) != string(test) {
			t.Fatal("bad password suffix")
		}
	}
}
func TestSelectPasswordForm(t *testing.T) {
	doc := []byte(`<form id="phoneFromId"><input name="execution" value="wrong"></form>
 <form id="pwdFromId"><input value="0123456789abcdef" id="pwdEncryptSalt">
 <input value="right" name="execution" /></form>`)
	v, key, e := form(doc)
	if e != nil || v.Get("execution") != "right" || key != "0123456789abcdef" {
		t.Fatal("unexpected login form")
	}
	if !errors.Is(rejection([]byte(`<img alt="验证码错误"><span id="showErrorTip">用户名或者密码有误</span>`)), ErrRejected) {
		t.Fatal("static captcha placeholder")
	}
	if !errors.Is(rejection([]byte(`<span id="showErrorTip">验证码错误</span>`)), ErrChallenge) {
		t.Fatal("captcha error not detected")
	}
	for _, s := range strings.Fields("http://ids.xmu.edu.cn https://ids.xmu.edu.cn.example.com https://ids.xmu.edu.cn:8080 https://ids.xmu.edu.cn@evil.test/") {
		u, _ := url.Parse(s)
		if allowed(u) {
			t.Fatal("accepted foreign origin")
		}
	}
}
