//go:build darwin && arm64 && vwvios

package system

import (
	"fmt"
	"sync"
	"unsafe"

	"vwebview/platform/darwin/objc"
)

const (
	// kSecAccessControlBiometryCurrentSet: ключ работает только после Face ID /
	// Touch ID и только с теми лицами и пальцами, что были при его создании.
	accessBiometryCurrentSet = 1 << 3
	// LAPolicyDeviceOwnerAuthenticationWithBiometrics.
	policyBiometrics = 1
)

var (
	laFramework   = sync.OnceValue(func() uintptr { return objc.Framework("LocalAuthentication") })
	secItemDelete = sync.OnceValue(func() uintptr { return objc.Symbol(objc.Framework("Security"), "SecItemDelete") })
)

// Biometry — "faceid", "touchid" или "opticid", если биометрия настроена и
// доступна сейчас; "" — нет, не настроена или заблокирована.
func Biometry() (kind string) {
	if laFramework() == 0 {
		return ""
	}
	objc.Pool(func() {
		ctx := objc.New("LAContext")
		if ctx == 0 {
			return
		}
		defer ctx.Release()
		if !ctx.Bool("canEvaluatePolicy:error:", policyBiometrics, nil) {
			return
		}
		switch ctx.Int("biometryType") {
		case 1:
			kind = BiometryTouchID
		case 2:
			kind = BiometryFaceID
		case 4:
			kind = BiometryOpticID
		}
	})
	return kind
}

// OpenBiometricKey — ключ входа name: найденный в Secure Enclave, а нет —
// заведённый. Face ID здесь не спрашивается: только при подписи.
func OpenBiometricKey(name string) (DeviceKey, error) {
	if !hasFaceIDUsage() {
		return DeviceKey{}, ErrBiometricNoUsage
	}
	if Biometry() == "" {
		return DeviceKey{}, ErrBiometricUnavailable
	}
	var (
		k   DeviceKey
		err error
	)
	objc.Pool(func() {
		s := keySec()
		if s.copyMatching == 0 || s.createRandomKey == 0 || s.accessCtl == 0 {
			err = errDeviceKey
			return
		}
		tag := bioTag(name)
		ref := findBioKey(s, tag, 0)
		if ref == 0 {
			ref = createBioKey(s, tag)
		}
		if ref == 0 {
			err = errDeviceKey
			return
		}
		defer ref.Release()
		public, perr := publicSPKI(s, ref)
		if perr != nil {
			err = perr
			return
		}
		k = DeviceKey{Public: public, Hardware: true}
	})
	return k, err
}

// SignBiometricKey показывает окно Face ID (reason — зачем, для Touch ID это
// текст окна) и подписывает message ключом входа name. Ждёт человека — не с
// главного потока.
func SignBiometricKey(name, message, reason string) (string, error) {
	if !hasFaceIDUsage() {
		return "", ErrBiometricNoUsage
	}
	if laFramework() == 0 {
		return "", ErrBiometricUnavailable
	}
	var (
		der []byte
		err error
	)
	objc.Pool(func() {
		s := keySec()
		if s.copyMatching == 0 || s.createSignature == 0 {
			err = errDeviceKey
			return
		}
		ctx := objc.New("LAContext")
		if ctx == 0 {
			err = ErrBiometricUnavailable
			return
		}
		defer ctx.Release()
		if reason != "" && ctx.Responds("setLocalizedReason:") {
			ctx.Send("setLocalizedReason:", reason)
		}
		ref := findBioKey(s, bioTag(name), ctx)
		if ref == 0 {
			err = ErrBiometricKeyGone
			return
		}
		defer ref.Release()
		algo := objc.Const("kSecKeyAlgorithmECDSASignatureMessageX962SHA256")
		cfErr := new(uintptr)
		sig := objc.ID(objc.Call(s.createSignature, ref, algo, objc.Data([]byte(message)), unsafe.Pointer(cfErr)).R0)
		if sig == 0 {
			code := 0
			if *cfErr != 0 {
				e := objc.ID(*cfErr)
				code = e.Int("code")
				e.Release()
			}
			err = biometricError(code)
			return
		}
		der = objc.GoBytes(sig)
		sig.Release()
	})
	if err != nil {
		return "", err
	}
	return rawSignature(der)
}

// DeleteBiometricKey стирает ключ входа name (выход, «отключить Face ID»).
// Ключа нет — не ошибка.
func DeleteBiometricKey(name string) error {
	var st int32 = -1
	objc.Pool(func() {
		fn := secItemDelete()
		if fn == 0 {
			return
		}
		query := objc.Dict(
			[]objc.ID{objc.Const("kSecClass"), objc.Const("kSecAttrKeyClass"), objc.Const("kSecAttrApplicationTag"), objc.Const("kSecAttrTokenID")},
			[]objc.ID{objc.Const("kSecClassKey"), objc.Const("kSecAttrKeyClassPrivate"), bioTag(name), objc.Const("kSecAttrTokenIDSecureEnclave")},
		)
		st = status(objc.Call(fn, query))
	})
	if st == errSecSuccess || st == errSecItemNotFound {
		return nil
	}
	return fmt.Errorf("system: ключ входа не удалён (код %d)", st)
}

func bioTag(name string) objc.ID { return objc.Data([]byte(account() + ".bio." + name)) }

// hasFaceIDUsage — в Info.plist есть NSFaceIDUsageDescription.
func hasFaceIDUsage() (ok bool) {
	objc.Pool(func() {
		ok = objc.Class("NSBundle").Get("mainBundle").Send("objectForInfoDictionaryKey:", "NSFaceIDUsageDescription") != 0
	})
	return ok
}

// findBioKey ищет ключ входа в Secure Enclave; ctx — окно Face ID, через
// которое пойдёт подпись (0 — только найти).
func findBioKey(s keyAPI, tag, ctx objc.ID) objc.ID {
	keys := []objc.ID{objc.Const("kSecClass"), objc.Const("kSecAttrKeyClass"), objc.Const("kSecAttrApplicationTag"),
		objc.Const("kSecAttrTokenID"), objc.Const("kSecReturnRef"), objc.Const("kSecMatchLimit")}
	values := []objc.ID{objc.Const("kSecClassKey"), objc.Const("kSecAttrKeyClassPrivate"), tag,
		objc.Const("kSecAttrTokenIDSecureEnclave"), objc.Const("kCFBooleanTrue"), objc.Const("kSecMatchLimitOne")}
	if ctx != 0 {
		keys, values = append(keys, objc.Const("kSecUseAuthenticationContext")), append(values, ctx)
	}
	result := new(uintptr)
	if status(objc.Call(s.copyMatching, objc.Dict(keys, values), unsafe.Pointer(result))) == errSecSuccess {
		return objc.ID(*result)
	}
	return 0
}

// createBioKey заводит ключ входа: только в Secure Enclave и только пока на
// устройстве стоит код-пароль.
func createBioKey(s keyAPI, tag objc.ID) objc.ID {
	accessible := objc.Const("kSecAttrAccessibleWhenPasscodeSetThisDeviceOnly")
	access := objc.ID(objc.Call(s.accessCtl, nil, accessible, uintptr(accessPrivateKeyUsage|accessBiometryCurrentSet), nil).R0)
	if access == 0 {
		return 0
	}
	defer access.Release()
	priv := objc.Dict(
		[]objc.ID{objc.Const("kSecAttrIsPermanent"), objc.Const("kSecAttrApplicationTag"), objc.Const("kSecAttrAccessControl")},
		[]objc.ID{objc.Const("kCFBooleanTrue"), tag, access},
	)
	attrs := objc.Dict(
		[]objc.ID{objc.Const("kSecAttrKeyType"), objc.Const("kSecAttrKeySizeInBits"), objc.Const("kSecAttrTokenID"), objc.Const("kSecPrivateKeyAttrs")},
		[]objc.ID{objc.Const("kSecAttrKeyTypeECSECPrimeRandom"), objc.NumInt(256), objc.Const("kSecAttrTokenIDSecureEnclave"), priv},
	)
	return objc.ID(objc.Call(s.createRandomKey, attrs, nil).R0)
}

// biometricError — код CFError подписи в понятную ошибку. Коды LAError и
// OSStatus связки ключей.
func biometricError(code int) error {
	switch code {
	case -128, -2, -3, -4, -9: // errSecUserCanceled, UserCancel, UserFallback, SystemCancel, AppCancel
		return ErrBiometricCanceled
	case -8, -25293: // BiometryLockout, errSecAuthFailed
		return ErrBiometricLocked
	case -5, -6, -7: // PasscodeNotSet, BiometryNotAvailable, BiometryNotEnrolled
		return ErrBiometricUnavailable
	case errSecItemNotFound:
		return ErrBiometricKeyGone
	}
	return fmt.Errorf("system: подпись ключом входа не удалась (код %d) — если на устройстве меняли лица или пальцы, заведите ключ заново", code)
}
