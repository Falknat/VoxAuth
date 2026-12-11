//go:build darwin && arm64 && vwvios

package system

import "vwebview/platform/darwin/objc"

// PrivacyStatus — что iOS ответит приложению на запрос возможности: camera,
// microphone, location, notifications. Показа экрана и «Полного доступа к
// диску» в iOS нет — unknown.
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
		}
	})
	return status
}
