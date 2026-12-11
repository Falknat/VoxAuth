//go:build darwin && arm64 && !vwvios

package system

import (
	"errors"
	"os"
	"path/filepath"

	"vwebview/platform/darwin/objc"
)

var privacyPanes = map[string]string{
	"camera":        "x-apple.systempreferences:com.apple.preference.security?Privacy_Camera",
	"microphone":    "x-apple.systempreferences:com.apple.preference.security?Privacy_Microphone",
	"location":      "x-apple.systempreferences:com.apple.preference.security?Privacy_LocationServices",
	"screen":        "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture",
	"notifications": "x-apple.systempreferences:com.apple.preference.notifications",
	"files":         "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles",
}

var errPrivacyKind = errors.New("system: неизвестная возможность (camera, microphone, location, screen, notifications, files)")

// PrivacyStatus — что система ответит приложению на запрос возможности.
func PrivacyStatus(kind string) (status string) {
	status = PrivacyUnknown
	objc.Pool(func() {
		switch kind {
		case "camera", "microphone":
			status = mediaStatus(kind)
		case "location":
			status = locationStatus()
		case "notifications":
			status = notificationStatus()
		case "files":
			status = fullDiskStatus()
		case "screen":
			fn := objc.Symbol(objc.Framework("CoreGraphics"), "CGPreflightScreenCaptureAccess")
			if fn == 0 {
				return
			}
			if objc.Call(fn).Bool() {
				status = PrivacyGranted
			} else {
				// Отличить «не спрашивали» от «запретили» система не даёт.
				status = PrivacyNotDetermined
			}
		}
	})
	return status
}

// fullDiskStatus — есть ли «Полный доступ к диску». Спросить его программа
// не может: человек включает его сам. Узнать можно по файлу, который без
// него не читается.
func fullDiskStatus() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return PrivacyUnknown
	}
	f, err := os.Open(filepath.Join(home, "Library", "Application Support", "com.apple.TCC", "TCC.db"))
	switch {
	case err == nil:
		f.Close()
		return PrivacyGranted
	case errors.Is(err, os.ErrPermission):
		return PrivacyDenied
	}
	return PrivacyUnknown
}

// OpenPrivacySettings открывает раздел настроек macOS, где человек
// включает возможность приложению.
func OpenPrivacySettings(kind string) error {
	u, ok := privacyPanes[kind]
	if !ok {
		return errPrivacyKind
	}
	return OpenURL(u)
}
