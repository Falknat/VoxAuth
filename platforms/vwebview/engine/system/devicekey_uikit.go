//go:build darwin && arm64 && vwvios

package system

import (
	"crypto/ecdh"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"errors"
	"math/big"
	"sync"
	"unsafe"

	"vwebview/platform/darwin/objc"
)

// kSecAccessControlPrivateKeyUsage: ключом только подписывают. Без этого
// флага Secure Enclave ключ не создаёт.
const accessPrivateKeyUsage = 1 << 30

var errDeviceKey = errors.New("system: ключ устройства недоступен")

type keyAPI struct {
	copyMatching, createRandomKey uintptr
	copyPublicKey, copyExternal   uintptr
	createSignature, accessCtl    uintptr
}

var keySec = sync.OnceValue(func() keyAPI {
	lib := objc.Framework("Security")
	sym := func(name string) uintptr { return objc.Symbol(lib, name) }
	return keyAPI{
		copyMatching:    sym("SecItemCopyMatching"),
		createRandomKey: sym("SecKeyCreateRandomKey"),
		copyPublicKey:   sym("SecKeyCopyPublicKey"),
		copyExternal:    sym("SecKeyCopyExternalRepresentation"),
		createSignature: sym("SecKeyCreateSignature"),
		accessCtl:       sym("SecAccessControlCreateWithFlags"),
	}
})

type openKey struct {
	ref objc.ID // SecKeyRef приватной части, живёт до конца процесса
	key DeviceKey
}

var (
	openKeysMu sync.Mutex
	openKeys   = map[string]openKey{}
)

// OpenDeviceKey — ключ устройства с именем name: найденный в Secure Enclave
// (или связке ключей), а нет — заведённый. Доступен после первой
// разблокировки и только на этом устройстве.
func OpenDeviceKey(name string) (DeviceKey, error) {
	k, err := deviceKeyRef(name)
	return k.key, err
}

// SignDeviceKey подписывает message ключом name (заводит его, если нет).
func SignDeviceKey(name, message string) (string, error) {
	k, err := deviceKeyRef(name)
	if err != nil {
		return "", err
	}
	var der []byte
	objc.Pool(func() {
		s := keySec()
		if s.createSignature == 0 {
			return
		}
		algo := objc.Const("kSecKeyAlgorithmECDSASignatureMessageX962SHA256")
		sig := objc.ID(objc.Call(s.createSignature, k.ref, algo, objc.Data([]byte(message)), nil).R0)
		if sig == 0 {
			return
		}
		der = objc.GoBytes(sig)
		sig.Release()
	})
	return rawSignature(der)
}

// rawSignature — подпись Secure Enclave (DER) в r||s, base64url без дополнения.
func rawSignature(der []byte) (string, error) {
	var rs struct{ R, S *big.Int }
	if rest, err := asn1.Unmarshal(der, &rs); err != nil || len(rest) > 0 || rs.R == nil || rs.S == nil {
		return "", errDeviceKey
	}
	out := make([]byte, 64)
	rs.R.FillBytes(out[:32])
	rs.S.FillBytes(out[32:])
	return base64.RawURLEncoding.EncodeToString(out), nil
}

func deviceKeyRef(name string) (openKey, error) {
	openKeysMu.Lock()
	defer openKeysMu.Unlock()
	if k, ok := openKeys[name]; ok {
		return k, nil
	}
	var (
		k   openKey
		err error
	)
	objc.Pool(func() {
		s := keySec()
		if s.copyMatching == 0 || s.createRandomKey == 0 {
			err = errDeviceKey
			return
		}
		tag := objc.Data([]byte(account() + ".key." + name))
		ref, hardware := findDeviceKey(s, tag)
		if ref == 0 {
			ref, hardware = createDeviceKey(s, tag)
		}
		if ref == 0 {
			err = errDeviceKey
			return
		}
		public, perr := publicSPKI(s, ref)
		if perr != nil {
			ref.Release()
			err = perr
			return
		}
		k = openKey{ref: ref, key: DeviceKey{Public: public, Hardware: hardware}}
	})
	if err != nil {
		return openKey{}, err
	}
	openKeys[name] = k
	return k, nil
}

// findDeviceKey ищет приватный ключ по метке: сперва в Secure Enclave.
func findDeviceKey(s keyAPI, tag objc.ID) (objc.ID, bool) {
	for _, hardware := range []bool{true, false} {
		keys := []objc.ID{objc.Const("kSecClass"), objc.Const("kSecAttrKeyClass"), objc.Const("kSecAttrApplicationTag"),
			objc.Const("kSecReturnRef"), objc.Const("kSecMatchLimit")}
		values := []objc.ID{objc.Const("kSecClassKey"), objc.Const("kSecAttrKeyClassPrivate"), tag,
			objc.Const("kCFBooleanTrue"), objc.Const("kSecMatchLimitOne")}
		if hardware {
			keys = append(keys, objc.Const("kSecAttrTokenID"))
			values = append(values, objc.Const("kSecAttrTokenIDSecureEnclave"))
		}
		result := new(uintptr)
		if status(objc.Call(s.copyMatching, objc.Dict(keys, values), unsafe.Pointer(result))) == errSecSuccess {
			return objc.ID(*result), hardware
		}
	}
	return 0, false
}

// createDeviceKey заводит постоянный ключ P-256: в Secure Enclave, а где его
// нет (симулятор) — в связке ключей.
func createDeviceKey(s keyAPI, tag objc.ID) (objc.ID, bool) {
	accessible := objc.Const("kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly")
	for _, hardware := range []bool{true, false} {
		privKeys := []objc.ID{objc.Const("kSecAttrIsPermanent"), objc.Const("kSecAttrApplicationTag")}
		privValues := []objc.ID{objc.Const("kCFBooleanTrue"), tag}
		keys := []objc.ID{objc.Const("kSecAttrKeyType"), objc.Const("kSecAttrKeySizeInBits")}
		values := []objc.ID{objc.Const("kSecAttrKeyTypeECSECPrimeRandom"), objc.NumInt(256)}
		var access objc.ID
		if hardware {
			if s.accessCtl == 0 {
				continue
			}
			access = objc.ID(objc.Call(s.accessCtl, nil, accessible, uintptr(accessPrivateKeyUsage), nil).R0)
			if access == 0 {
				continue
			}
			privKeys, privValues = append(privKeys, objc.Const("kSecAttrAccessControl")), append(privValues, access)
			keys, values = append(keys, objc.Const("kSecAttrTokenID")), append(values, objc.Const("kSecAttrTokenIDSecureEnclave"))
		} else {
			privKeys, privValues = append(privKeys, objc.Const("kSecAttrAccessible")), append(privValues, accessible)
		}
		keys, values = append(keys, objc.Const("kSecPrivateKeyAttrs")), append(values, objc.Dict(privKeys, privValues))
		ref := objc.ID(objc.Call(s.createRandomKey, objc.Dict(keys, values), nil).R0)
		access.Release()
		if ref != 0 {
			return ref, hardware
		}
	}
	return 0, false
}

// publicSPKI — публичная часть в SPKI DER, base64. Система отдаёт её в X9.63
// (0x04 || X || Y).
func publicSPKI(s keyAPI, priv objc.ID) (string, error) {
	if s.copyPublicKey == 0 || s.copyExternal == 0 {
		return "", errDeviceKey
	}
	pub := objc.ID(objc.Call(s.copyPublicKey, priv).R0)
	if pub == 0 {
		return "", errDeviceKey
	}
	defer pub.Release()
	data := objc.ID(objc.Call(s.copyExternal, pub, nil).R0)
	if data == 0 {
		return "", errDeviceKey
	}
	defer data.Release()
	key, err := ecdh.P256().NewPublicKey(objc.GoBytes(data))
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(der), nil
}
