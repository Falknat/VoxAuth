// Package domain — типы, общие для всех частей пакета и всех систем.
package domain

import "encoding/json"

// RuntimeSetupURL — страница установки WebView2 для систем, где его нет.
const RuntimeSetupURL = "https://go.microsoft.com/fwlink/p/?LinkId=2124703"

// Color — цвет RGBA.
type Color struct{ R, G, B, A uint8 }

// Point — точка в логических пикселях.
type Point struct{ X, Y int }

// Rect — положение окна и размер его содержимого, в логических пикселях.
type Rect struct{ X, Y, Width, Height int }

// Permission — вид разрешения, которое просит страница.
type Permission int

const (
	PermissionUnknown Permission = iota
	PermissionMicrophone
	PermissionCamera
	PermissionGeolocation
	PermissionNotifications
	PermissionOtherSensors
	PermissionClipboardRead
	PermissionAutomaticDownloads
	PermissionFileReadWrite
	PermissionAutoplay
	PermissionLocalFonts
	PermissionMIDI
	PermissionWindowManagement
	PermissionPersistentStorage
)

// PermissionScreen — показ экрана (getDisplayMedia). Номера выше — виды
// разрешений WebView2, этот — свой, поэтому далеко от них.
const PermissionScreen Permission = 1000

// Decision — ответ на запрос разрешения.
type Decision int

const (
	// DecisionDefault — решает движок (обычно отказ или его собственный вопрос).
	DecisionDefault Decision = iota
	DecisionAllow
	DecisionDeny
)

// BindFunc — Go-функция, доступная странице через vwebview.invoke. Аргументы
// приходят как есть в JSON, результат уходит в JSON. Вызывается в отдельной
// горутине: долгая работа окно не держит.
type BindFunc func(args json.RawMessage) (any, error)
