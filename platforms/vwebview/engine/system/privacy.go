package system

// Возможности, на которые нужно согласие человека в настройках системы:
// "camera", "microphone", "location", "screen", "notifications", "files"
// (в macOS — «Полный доступ к диску»).
//
// Отказ в настройках приложение отменить не может: система больше не
// спрашивает, а сразу отказывает. Вернуть доступ может только сам человек —
// для этого OpenPrivacySettings открывает нужный раздел.

// Ответы PrivacyStatus.
const (
	PrivacyGranted       = "granted"        // разрешено
	PrivacyDenied        = "denied"         // запрещено человеком — только через настройки
	PrivacyRestricted    = "restricted"     // запрещено политикой (родительский контроль, MDM)
	PrivacyNotDetermined = "not-determined" // ещё не спрашивали — система спросит при первом запросе
	PrivacyUnknown       = "unknown"        // система не говорит
)
