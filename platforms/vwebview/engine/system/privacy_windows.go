//go:build windows

package system

import (
	"encoding/json"
	"errors"
)

var privacyPanes = map[string]string{
	"camera":        "ms-settings:privacy-webcam",
	"microphone":    "ms-settings:privacy-microphone",
	"location":      "ms-settings:privacy-location",
	"screen":        "ms-settings:privacy-graphicscaptureprogrammatic",
	"notifications": "ms-settings:notifications",
	"files":         "ms-settings:privacy-broadfilesystemaccess",
}

// PrivacyStatus — в Windows доступ решает WebView2 со своим вопросом, система
// приложению ответа заранее не даёт.
func PrivacyStatus(string) string { return PrivacyUnknown }

// RequestNotifications — в Windows уведомлениям приложения отдельное
// согласие не нужно.
func RequestNotifications() string { return PrivacyUnknown }

// Notify — системные уведомления пока есть только в macOS и iOS.
func Notify(title, body, tag string) error {
	return errors.New("system: уведомления в Windows пока не сделаны")
}

// WatchNotifications — нажатий на уведомления в Windows пока не бывает.
func WatchNotifications(func(userInfo json.RawMessage)) {}

// SetBadge — числа на значке в Windows нет: наклейку панели задач ставит
// Window.SetOverlay.
func SetBadge(int) {}

func RemoveDelivered([]string) {}

// OpenPrivacySettings открывает раздел «Конфиденциальность» параметров
// Windows для возможности.
func OpenPrivacySettings(kind string) error {
	u, ok := privacyPanes[kind]
	if !ok {
		return errors.New("system: неизвестная возможность (camera, microphone, location, screen, notifications)")
	}
	return OpenURL(u)
}
