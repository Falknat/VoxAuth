//go:build darwin && arm64

package system

import (
	"strings"
	"time"

	"vwebview/platform/darwin/objc"
)

// Общее для macOS и iOS: состояние разрешений, которые обе системы отдают
// одними и теми же API (AVFoundation, CoreLocation, UserNotifications).

// mediaStatus — камера или микрофон.
func mediaStatus(kind string) string {
	objc.Framework("AVFoundation")
	media := objc.Const("AVMediaTypeVideo")
	if kind == "microphone" {
		media = objc.Const("AVMediaTypeAudio")
	}
	if media == 0 {
		return PrivacyUnknown
	}
	return avStatus(objc.Class("AVCaptureDevice").Int("authorizationStatusForMediaType:", media))
}

func locationStatus() string {
	objc.Framework("CoreLocation")
	cls := objc.Class("CLLocationManager")
	if !cls.Bool("locationServicesEnabled") {
		return PrivacyDenied
	}
	m := cls.Get("new")
	defer m.Release()
	return clStatus(m.Int("authorizationStatus"))
}

// inApp — программа запущена бандлом .app: центр уведомлений без бандла
// роняет процесс.
func inApp() bool {
	b := objc.Class("NSBundle").Get("mainBundle")
	return strings.HasSuffix(objc.GoStr(b.Get("bundlePath")), ".app") && objc.GoStr(b.Get("bundleIdentifier")) != ""
}

func notificationCenter() objc.ID {
	objc.Framework("UserNotifications")
	return objc.Class("UNUserNotificationCenter").Get("currentNotificationCenter")
}

func notificationStatus() string {
	if !inApp() {
		return PrivacyUnknown
	}
	ans := objc.NewAnswer(true)
	notificationCenter().Send("getNotificationSettingsWithCompletionHandler:", ans.Block())
	v, ok := ans.Wait(5 * time.Second)
	if !ok || v == 0 {
		return PrivacyUnknown
	}
	settings := objc.ID(v)
	defer settings.Release()
	switch settings.Int("authorizationStatus") {
	case 0:
		return PrivacyNotDetermined
	case 1:
		return PrivacyDenied
	case 2, 3, 4:
		return PrivacyGranted
	}
	return PrivacyUnknown
}

func avStatus(v int) string {
	switch v {
	case 0:
		return PrivacyNotDetermined
	case 1:
		return PrivacyRestricted
	case 2:
		return PrivacyDenied
	case 3:
		return PrivacyGranted
	}
	return PrivacyUnknown
}

func clStatus(v int) string {
	switch v {
	case 0:
		return PrivacyNotDetermined
	case 1:
		return PrivacyRestricted
	case 2:
		return PrivacyDenied
	case 3, 4:
		return PrivacyGranted
	}
	return PrivacyUnknown
}
