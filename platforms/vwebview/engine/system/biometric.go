package system

import "errors"

// Вход по Face ID / Touch ID — ключ входа: P-256 в Secure Enclave, подписать
// которым можно только после проверки лица или пальца. Окно Face ID показывает
// сама система в момент подписи. Сервер хранит публичную часть и проверяет
// подпись своего одноразового вызова (challenge) — пароль и лицо никуда не
// уходят, а украденная подпись не подходит к следующему входу.
//
// Ключ привязан к текущему набору лиц и пальцев: добавили новое лицо или палец —
// ключ больше не подпишет (ErrBiometricKeyGone), его заводят заново после входа
// паролем. Не покидает устройство и не попадает в резервную копию.
//
// Форматы те же, что у DeviceKey: Public — SPKI DER в base64, подпись — 64 байта
// r||s (ECDSA P-256 над SHA-256 сообщения) в base64url без дополнения.
//
// Пока есть только у iOS; на остальных системах — domain.ErrUnsupported.
// Подпись ждёт человека, поэтому SignBiometricKey не зовут с главного потока.

// Biometry — вид биометрии устройства.
const (
	BiometryFaceID  = "faceid"
	BiometryTouchID = "touchid"
	BiometryOpticID = "opticid"
)

var (
	// ErrBiometricCanceled — человек отменил окно Face ID или ввёл код вместо него.
	ErrBiometricCanceled = errors.New("system: вход по биометрии отменён")
	// ErrBiometricKeyGone — ключа входа нет: не заводили, удалили или на
	// устройстве сменились лица и пальцы. Нужен вход паролем и новый ключ.
	ErrBiometricKeyGone = errors.New("system: ключа входа нет — войдите паролем и включите вход по биометрии заново")
	// ErrBiometricLocked — биометрия заблокирована после неудачных попыток:
	// телефон надо разблокировать кодом.
	ErrBiometricLocked = errors.New("system: биометрия заблокирована — разблокируйте устройство кодом")
	// ErrBiometricUnavailable — Face ID и Touch ID нет или не настроены.
	ErrBiometricUnavailable = errors.New("system: Face ID и Touch ID не настроены на устройстве")
	// ErrBiometricNoUsage — нет текста NSFaceIDUsageDescription: без него iOS
	// закрывает приложение при первом Face ID. В app.json — право faceid.
	ErrBiometricNoUsage = errors.New("system: нет права faceid в app.json (NSFaceIDUsageDescription)")
)
