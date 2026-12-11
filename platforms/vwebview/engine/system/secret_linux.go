//go:build linux && (amd64 || arm64)

package system

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"vwebview/platform/linux/ffi"
)

// DPAPI в Linux нет. Его место — Secret Service (GNOME Keyring, KWallet,
// KeePassXC) через системную libsecret: в нём лежит ключ AES-256 приложения,
// им Protect и шифрует (AES-GCM), как в macOS. Связка открывается входом в
// систему; нет ни libsecret, ни службы — ошибка, секреты не сохраняются.

const (
	secretService = "vwebview.protect"
	sealVersion   = 1
)

var (
	errKeyring = errors.New("system: Secret Service не отдал ключ (нет libsecret или связки ключей)")
	errSealed  = errors.New("system: данные повреждены или зашифрованы другим ключом")

	keyMu  sync.Mutex
	keyVal []byte
)

// secretSchema — SecretSchema из libsecret: имя, флаги и до 32 атрибутов.
// Живёт всё время программы: библиотека держит адрес схемы.
type secretSchema struct {
	name  *byte
	flags int32
	_     int32
	attrs [32]struct {
		name *byte
		typ  int32
		_    int32
	}
	reserved int32
	_        int32
	_        [7]uintptr
}

var (
	schema     secretSchema
	attrApp    = ffi.CStr("application")
	schemaName = ffi.CStr(secretService)
)

var libsecret = sync.OnceValue(func() (l struct{ lookup, store, free, errFree uintptr }) {
	if ffi.Open("libsecret-1.so.0") == 0 {
		return
	}
	l.lookup = ffi.Symbol(0, "secret_password_lookup_sync")
	l.store = ffi.Symbol(0, "secret_password_store_sync")
	l.free = ffi.Symbol(0, "secret_password_free")
	l.errFree = ffi.Symbol(0, "g_error_free")
	schema.name = schemaName
	schema.attrs[0].name = attrApp
	return l
})

// Protect шифрует данные ключом приложения из Secret Service.
func Protect(data []byte) ([]byte, error) {
	gcm, err := sealer()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := append([]byte{sealVersion}, nonce...)
	return gcm.Seal(out, nonce, data, []byte{sealVersion}), nil
}

// Unprotect расшифровывает то, что зашифровал Protect.
func Unprotect(data []byte) ([]byte, error) {
	gcm, err := sealer()
	if err != nil {
		return nil, err
	}
	if len(data) < 1+gcm.NonceSize()+gcm.Overhead() || data[0] != sealVersion {
		return nil, errSealed
	}
	nonce, sealed := data[1:1+gcm.NonceSize()], data[1+gcm.NonceSize():]
	out, err := gcm.Open(nil, nonce, sealed, []byte{sealVersion})
	if err != nil {
		return nil, errSealed
	}
	return out, nil
}

func sealer() (cipher.AEAD, error) {
	key, err := appKey()
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// account — запись приложения: имя программы.
func account() string {
	exe, _ := os.Executable()
	return filepath.Base(exe)
}

// appKey — ключ из Secret Service; нет — новый, записанный туда же.
func appKey() ([]byte, error) {
	keyMu.Lock()
	defer keyMu.Unlock()
	if keyVal != nil {
		return keyVal, nil
	}
	l := libsecret()
	if l.lookup == 0 || l.store == 0 || l.free == 0 || l.errFree == 0 {
		return nil, errKeyring
	}
	app := ffi.CStr(account())
	var gerr uintptr
	p := ffi.Call(l.lookup, unsafe.Pointer(&schema), uintptr(0), unsafe.Pointer(&gerr), attrApp, app, uintptr(0)).R0
	if gerr != 0 {
		ffi.Call(l.errFree, gerr)
		return nil, errKeyring
	}
	if p != 0 {
		key, err := base64.StdEncoding.DecodeString(ffi.GoStr(p))
		ffi.Call(l.free, p)
		if err == nil && len(key) == 32 {
			keyVal = key
			return key, nil
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	label := ffi.CStr(secretService + " (" + account() + ")")
	pass := ffi.CStr(base64.StdEncoding.EncodeToString(key))
	ok := ffi.Call(l.store, unsafe.Pointer(&schema), uintptr(0), label, pass, uintptr(0), unsafe.Pointer(&gerr),
		attrApp, app, uintptr(0)).Bool()
	if gerr != 0 {
		ffi.Call(l.errFree, gerr)
		ok = false
	}
	if !ok {
		return nil, errKeyring
	}
	keyVal = key
	return key, nil
}
