//go:build windows

package webview2

import "vwebview/platform/windows/com"

// Движок в «визуальном» режиме (CompositionController, движок 1.0.774+): страница выводится в
// визуальный слой DirectComposition окна, а не в дочернее окно; мышь передаёт окно.
var (
	IIDEnvironment3              = com.GUID("80a22ae3-be7c-4ce2-afe1-5a50056cdeeb")
	IIDCompositionControllerDone = com.GUID("02fab84b-1428-4fb7-ad45-1b2e64736184")
	IIDController                = com.GUID("4d00c0d1-9434-4eb6-8078-8697a560334f")
	IIDCursorChanged             = com.GUID("9da43ccc-26e1-4dad-b56c-d8961c94c571")
	IIDDCompositionDevice        = com.GUID("c37ea93a-e7aa-450d-b16f-9746cb0407f3")
)

// ICoreWebView2Environment3
const Env3CreateCompositionController = 9

// ICoreWebView2CompositionController
const (
	CompPutRootVisualTarget = 4
	CompSendMouseInput      = 5
	CompCursor              = 7
	CompAddCursorChanged    = 9
)

// IDCompositionDevice, IDCompositionTarget
const (
	DCompCommit              = 3
	DCompCreateTargetForHwnd = 6
	DCompCreateVisual        = 7
	DCompTargetSetRoot       = 3
)

// COREWEBVIEW2_MOUSE_EVENT_KIND — те же номера, что у сообщений окна WM_*.
const (
	MouseLeave = 0x2A3
)
