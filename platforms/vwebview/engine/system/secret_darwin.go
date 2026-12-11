//go:build darwin && arm64

package system

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"unsafe"

	"vwebview/platform/darwin/objc"
)

// DPAPI в macOS и iOS нет. Его место занимает связка ключей: в ней лежит ключ
// AES-256 приложения, им Protect и шифрует (AES-GCM). Ключ доступен только
// этой учётной записи и только этому приложению: связка спросит человека,
// если запись читает другая программа или другая сборка без постоянной
// подписи. На iOS запись ещё и не покидает устройство (secretAccess).

const (
	keychainService = "vwebview.protect"
	sealVersion     = 1

	errSecSuccess       = 0
	errSecDuplicateItem = -25299
	errSecItemNotFound  = -25300
)

var (
	errKeychain = errors.New("system: связка ключей не отдала ключ")
	errSealed   = errors.New("system: данные повреждены или зашифрованы другим ключом")

	keyMu  sync.Mutex
	keyVal []byte
)

// Protect шифрует данные ключом приложения из связки ключей.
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

// appKey — ключ из связки; нет — новый, записанный туда же.
func appKey() ([]byte, error) {
	keyMu.Lock()
	defer keyMu.Unlock()
	if keyVal != nil {
		return keyVal, nil
	}
	var (
		key []byte
		err error
	)
	objc.Pool(func() { key, err = loadOrCreateKey() })
	if err == nil {
		keyVal = key
	}
	return key, err
}

type security struct {
	copyMatching, add uintptr
}

var sec = sync.OnceValue(func() security {
	lib := objc.Framework("Security")
	return security{
		copyMatching: objc.Symbol(lib, "SecItemCopyMatching"),
		add:          objc.Symbol(lib, "SecItemAdd"),
	}
})

func status(r objc.Ret) int32 { return int32(uint32(r.R0)) }

// account — запись приложения: идентификатор бандла или имя программы.
func account() string {
	if id := objc.Class("NSBundle").Get("mainBundle").Get("bundleIdentifier"); id != 0 {
		if s := objc.GoStr(id); s != "" {
			return s
		}
	}
	exe, _ := os.Executable()
	return filepath.Base(exe)
}

func loadOrCreateKey() ([]byte, error) {
	s := sec()
	if s.copyMatching == 0 || s.add == 0 {
		return nil, errKeychain
	}
	base := func() ([]objc.ID, []objc.ID) {
		return []objc.ID{objc.Const("kSecClass"), objc.Const("kSecAttrService"), objc.Const("kSecAttrAccount")},
			[]objc.ID{objc.Const("kSecClassGenericPassword"), objc.Str(keychainService), objc.Str(account())}
	}

	read := func() ([]byte, int32) {
		keys, values := base()
		keys = append(keys, objc.Const("kSecReturnData"), objc.Const("kSecMatchLimit"))
		values = append(values, objc.Const("kCFBooleanTrue"), objc.Const("kSecMatchLimitOne"))
		result := new(uintptr)
		st := status(objc.Call(s.copyMatching, objc.Dict(keys, values), unsafe.Pointer(result)))
		if st != errSecSuccess {
			return nil, st
		}
		data := objc.ID(*result)
		defer data.Release()
		return objc.GoBytes(data), st
	}

	if key, st := read(); st == errSecSuccess && len(key) == 32 {
		return key, nil
	} else if st != errSecItemNotFound && st != errSecSuccess {
		return nil, keychainError(st)
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	keys, values := base()
	keys = append(keys, objc.Const("kSecValueData"), objc.Const("kSecAttrLabel"))
	values = append(values, objc.Data(key), objc.Str(keychainService+" ("+account()+")"))
	if k, v := secretAccess(); k != 0 {
		keys, values = append(keys, k), append(values, v)
	}
	st := status(objc.Call(s.add, objc.Dict(keys, values), nil))
	switch st {
	case errSecSuccess:
		return key, nil
	case errSecDuplicateItem:
		// Другой экземпляр успел записать свой ключ — берём его.
		if key, st := read(); st == errSecSuccess && len(key) == 32 {
			return key, nil
		}
	}
	return nil, keychainError(st)
}

func keychainError(st int32) error {
	return errors.New("system: связка ключей ответила " + strconv.Itoa(int(st)))
}
