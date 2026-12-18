package vault

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func protect(b []byte, enc bool) ([]byte, error) {
	if len(b) == 0 {
		return nil, ErrLocked
	}
	in := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
	var out windows.DataBlob
	var e error
	if enc {
		e = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		e = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if e != nil {
		return nil, e
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}
func (d *DB) systemSet(k Key, raw []byte) error {
	b, e := protect(raw, true)
	if e != nil {
		return e
	}
	return Atomic(d.keyFile(k), b)
}
func (d *DB) systemGet(k Key) ([]byte, error) {
	b, e := Read(d.keyFile(k))
	if e != nil {
		return nil, e
	}
	return protect(b, false)
}
func (d *DB) systemDelete(k Key) error { return os.Remove(d.keyFile(k)) }
