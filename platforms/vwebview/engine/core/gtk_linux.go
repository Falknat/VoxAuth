//go:build linux && (amd64 || arm64)

package core

import (
	"sync"
	"unsafe"

	"vwebview/platform/linux/ffi"
)

// GTK 3 и WebKitGTK (API 4.1, запасной — 4.0) — системные библиотеки,
// подгружаются через dlopen. Окна, движок и сигналы — только на главном
// потоке: там крутится gtk_main.

// Функции GLib, GTK, GDK и WebKitGTK. Адрес 0 у необязательных — их нет в
// этой версии библиотеки.
var (
	gIdleAdd, gSignalConnectData, gObjectRef, gObjectUnref           uintptr
	gObjectNew, gObjectGet, gObjectSet, gFree, gMalloc               uintptr
	gTypeCheckInstanceIsA, gMemoryInputStreamNewFromData             uintptr
	gInputStreamRead, gByteArrayUnref                                uintptr
	gtkInitCheck, gtkMain, gtkMainQuit, gtkWindowNew                 uintptr
	gtkWindowSetTitle, gtkWindowSetDefaultSize, gtkWindowResize      uintptr
	gtkWindowMove, gtkWindowGetPosition, gtkWindowGetSize            uintptr
	gtkWindowSetResizable, gtkWindowSetDecorated, gtkWindowSetKeep   uintptr
	gtkWindowSetSkipTaskbar, gtkWindowSetFocusOnMap, gtkWindowPresent uintptr
	gtkWindowIconify, gtkWindowDeiconify, gtkWindowMaximize          uintptr
	gtkWindowUnmaximize, gtkWindowFullscreen, gtkWindowUnfullscreen  uintptr
	gtkWindowIsActive, gtkWindowBeginMoveDrag, gtkWindowSetIcon      uintptr
	gtkWindowSetUrgencyHint, gtkWindowSetPosition                    uintptr
	gtkWidgetShowAll, gtkWidgetHide, gtkWidgetGetVisible             uintptr
	gtkWidgetDestroy, gtkContainerAdd, gtkWidgetSetAppPaintable      uintptr
	gtkWidgetGetScreen, gtkWidgetSetVisual, gtkWidgetSetSizeRequest  uintptr
	gtkWidgetGrabFocus, gtkWidgetGetWindow, gtkSettingsGetDefault    uintptr
	gdkScreenGetRGBAVisual, gdkDisplayGetDefault                     uintptr
	gdkDisplayGetPrimaryMonitor, gdkDisplayGetMonitor                uintptr
	gdkDisplayGetMonitorAtWindow, gdkMonitorGetWorkarea              uintptr
	gdkPixbufNewFromData, gtkOverlayNew                              uintptr
	gtkBoxNew, gtkWidgetSetNoShowAll, gtkWindowSetTitlebar           uintptr
	wkGetMajor, wkGetMinor, wkGetMicro                               uintptr
	wkContextGetDefault, wkContextNewWithManager, wkDataManagerNew   uintptr
	wkContextRegisterScheme, wkContextGetSecurityManager             uintptr
	wkSecurityRegisterSecure, wkSecurityRegisterCORS                 uintptr
	wkContextAllowTLS, wkViewGetType, wkUCMNew, wkUCMRegisterHandler uintptr
	wkUCMAddScript, wkUserScriptNew, wkUserScriptUnref               uintptr
	wkJSResultGetValue, jscValueToString                             uintptr
	wkViewLoadURI, wkViewLoadHTML, wkViewReload, wkViewGetURI        uintptr
	wkViewGetTitle, wkViewRunJS, wkViewEvaluateJS, wkViewSetZoom     uintptr
	wkViewGetSettings, wkViewSetBackground, wkViewGetInspector       uintptr
	wkInspectorShow, wkSettingsSetDevExtras, wkSettingsSetJSWindows  uintptr
	wkSettingsSetMediaGesture, wkPolicyUse, wkPolicyIgnore           uintptr
	wkNavDecisionGetAction, wkNavActionGetRequest, wkNavActionGetType uintptr
	wkURIRequestGetURI, wkSchemeReqGetURI, wkSchemeReqGetView        uintptr
	wkSchemeReqGetMethod, wkSchemeReqGetHeaders, wkSchemeReqGetBody  uintptr
	wkSchemeReqFinish, wkSchemeReqFinishWithResponse                 uintptr
	wkSchemeRespNew, wkSchemeRespSetStatus, wkSchemeRespSetType      uintptr
	wkSchemeRespSetHeaders, soupHeadersNew, soupHeadersAppend        uintptr
	soupHeadersForeach                                               uintptr
	wkPermissionAllow, wkPermissionDeny, wkUserMediaType             uintptr
	wkUserMediaIsAudio, wkUserMediaIsVideo, wkGeolocationType        uintptr
	wkNotificationType                                               uintptr
)

var (
	engineOnce sync.Once
	engineOK   bool
)

// loadEngine загружает GTK и WebKitGTK: без них окон нет.
func loadEngine() bool {
	engineOnce.Do(func() {
		if ffi.Open("libgtk-3.so.0") == 0 {
			return
		}
		if ffi.Open("libwebkit2gtk-4.1.so.0") == 0 && ffi.Open("libwebkit2gtk-4.0.so.37") == 0 {
			return
		}
		engineOK = resolve()
	})
	return engineOK
}

func resolve() bool {
	ok := true
	need := func(p *uintptr, name string) {
		if *p = ffi.Symbol(0, name); *p == 0 {
			ok = false
		}
	}
	may := func(p *uintptr, name string) { *p = ffi.Symbol(0, name) }

	need(&gIdleAdd, "g_idle_add")
	need(&gSignalConnectData, "g_signal_connect_data")
	need(&gObjectRef, "g_object_ref")
	need(&gObjectUnref, "g_object_unref")
	need(&gObjectNew, "g_object_new")
	need(&gObjectGet, "g_object_get")
	need(&gObjectSet, "g_object_set")
	need(&gFree, "g_free")
	need(&gMalloc, "g_malloc")
	need(&gTypeCheckInstanceIsA, "g_type_check_instance_is_a")
	need(&gMemoryInputStreamNewFromData, "g_memory_input_stream_new_from_data")
	need(&gInputStreamRead, "g_input_stream_read")
	need(&gByteArrayUnref, "g_byte_array_unref")

	need(&gtkInitCheck, "gtk_init_check")
	need(&gtkMain, "gtk_main")
	need(&gtkMainQuit, "gtk_main_quit")
	need(&gtkWindowNew, "gtk_window_new")
	need(&gtkWindowSetTitle, "gtk_window_set_title")
	need(&gtkWindowSetDefaultSize, "gtk_window_set_default_size")
	need(&gtkWindowResize, "gtk_window_resize")
	need(&gtkWindowMove, "gtk_window_move")
	need(&gtkWindowGetPosition, "gtk_window_get_position")
	need(&gtkWindowGetSize, "gtk_window_get_size")
	need(&gtkWindowSetResizable, "gtk_window_set_resizable")
	need(&gtkWindowSetDecorated, "gtk_window_set_decorated")
	need(&gtkWindowSetKeep, "gtk_window_set_keep_above")
	need(&gtkWindowSetSkipTaskbar, "gtk_window_set_skip_taskbar_hint")
	need(&gtkWindowSetFocusOnMap, "gtk_window_set_focus_on_map")
	need(&gtkWindowPresent, "gtk_window_present")
	need(&gtkWindowIconify, "gtk_window_iconify")
	need(&gtkWindowDeiconify, "gtk_window_deiconify")
	need(&gtkWindowMaximize, "gtk_window_maximize")
	need(&gtkWindowUnmaximize, "gtk_window_unmaximize")
	need(&gtkWindowFullscreen, "gtk_window_fullscreen")
	need(&gtkWindowUnfullscreen, "gtk_window_unfullscreen")
	need(&gtkWindowIsActive, "gtk_window_is_active")
	need(&gtkWindowBeginMoveDrag, "gtk_window_begin_move_drag")
	need(&gtkWindowSetIcon, "gtk_window_set_icon")
	need(&gtkWindowSetUrgencyHint, "gtk_window_set_urgency_hint")
	need(&gtkWindowSetPosition, "gtk_window_set_position")
	need(&gtkWidgetShowAll, "gtk_widget_show_all")
	need(&gtkWidgetHide, "gtk_widget_hide")
	need(&gtkWidgetGetVisible, "gtk_widget_get_visible")
	need(&gtkWidgetDestroy, "gtk_widget_destroy")
	need(&gtkContainerAdd, "gtk_container_add")
	need(&gtkWidgetSetAppPaintable, "gtk_widget_set_app_paintable")
	need(&gtkWidgetGetScreen, "gtk_widget_get_screen")
	need(&gtkWidgetSetVisual, "gtk_widget_set_visual")
	need(&gtkWidgetSetSizeRequest, "gtk_widget_set_size_request")
	need(&gtkWidgetGrabFocus, "gtk_widget_grab_focus")
	need(&gtkWidgetGetWindow, "gtk_widget_get_window")
	need(&gtkSettingsGetDefault, "gtk_settings_get_default")
	need(&gdkScreenGetRGBAVisual, "gdk_screen_get_rgba_visual")
	need(&gdkDisplayGetDefault, "gdk_display_get_default")
	need(&gdkDisplayGetPrimaryMonitor, "gdk_display_get_primary_monitor")
	need(&gdkDisplayGetMonitor, "gdk_display_get_monitor")
	need(&gdkDisplayGetMonitorAtWindow, "gdk_display_get_monitor_at_window")
	need(&gdkMonitorGetWorkarea, "gdk_monitor_get_workarea")
	need(&gdkPixbufNewFromData, "gdk_pixbuf_new_from_data")
	need(&gtkOverlayNew, "gtk_overlay_new")
	need(&gtkBoxNew, "gtk_box_new")
	need(&gtkWidgetSetNoShowAll, "gtk_widget_set_no_show_all")
	need(&gtkWindowSetTitlebar, "gtk_window_set_titlebar")

	need(&wkGetMajor, "webkit_get_major_version")
	need(&wkGetMinor, "webkit_get_minor_version")
	need(&wkGetMicro, "webkit_get_micro_version")
	need(&wkContextGetDefault, "webkit_web_context_get_default")
	need(&wkContextNewWithManager, "webkit_web_context_new_with_website_data_manager")
	need(&wkDataManagerNew, "webkit_website_data_manager_new")
	need(&wkContextRegisterScheme, "webkit_web_context_register_uri_scheme")
	need(&wkContextGetSecurityManager, "webkit_web_context_get_security_manager")
	need(&wkSecurityRegisterSecure, "webkit_security_manager_register_uri_scheme_as_secure")
	need(&wkSecurityRegisterCORS, "webkit_security_manager_register_uri_scheme_as_cors_enabled")
	need(&wkContextAllowTLS, "webkit_web_context_allow_tls_certificate_for_host")
	need(&wkViewGetType, "webkit_web_view_get_type")
	need(&wkUCMNew, "webkit_user_content_manager_new")
	need(&wkUCMRegisterHandler, "webkit_user_content_manager_register_script_message_handler")
	need(&wkUCMAddScript, "webkit_user_content_manager_add_script")
	need(&wkUserScriptNew, "webkit_user_script_new")
	need(&wkUserScriptUnref, "webkit_user_script_unref")
	need(&wkJSResultGetValue, "webkit_javascript_result_get_js_value")
	need(&jscValueToString, "jsc_value_to_string")
	need(&wkViewLoadURI, "webkit_web_view_load_uri")
	need(&wkViewLoadHTML, "webkit_web_view_load_html")
	need(&wkViewReload, "webkit_web_view_reload")
	need(&wkViewGetURI, "webkit_web_view_get_uri")
	need(&wkViewGetTitle, "webkit_web_view_get_title")
	may(&wkViewRunJS, "webkit_web_view_run_javascript")
	may(&wkViewEvaluateJS, "webkit_web_view_evaluate_javascript")
	need(&wkViewSetZoom, "webkit_web_view_set_zoom_level")
	need(&wkViewGetSettings, "webkit_web_view_get_settings")
	need(&wkViewSetBackground, "webkit_web_view_set_background_color")
	need(&wkViewGetInspector, "webkit_web_view_get_inspector")
	need(&wkInspectorShow, "webkit_web_inspector_show")
	need(&wkSettingsSetDevExtras, "webkit_settings_set_enable_developer_extras")
	need(&wkSettingsSetJSWindows, "webkit_settings_set_javascript_can_open_windows_automatically")
	need(&wkSettingsSetMediaGesture, "webkit_settings_set_media_playback_requires_user_gesture")
	need(&wkPolicyUse, "webkit_policy_decision_use")
	need(&wkPolicyIgnore, "webkit_policy_decision_ignore")
	need(&wkNavDecisionGetAction, "webkit_navigation_policy_decision_get_navigation_action")
	need(&wkNavActionGetRequest, "webkit_navigation_action_get_request")
	need(&wkNavActionGetType, "webkit_navigation_action_get_navigation_type")
	need(&wkURIRequestGetURI, "webkit_uri_request_get_uri")
	need(&wkSchemeReqGetURI, "webkit_uri_scheme_request_get_uri")
	need(&wkSchemeReqGetView, "webkit_uri_scheme_request_get_web_view")
	need(&wkSchemeReqGetMethod, "webkit_uri_scheme_request_get_http_method")
	need(&wkSchemeReqFinish, "webkit_uri_scheme_request_finish")
	// Заголовки и тело запроса, ответ со статусом — WebKitGTK 2.36 и 2.40.
	may(&wkSchemeReqGetHeaders, "webkit_uri_scheme_request_get_http_headers")
	may(&wkSchemeReqGetBody, "webkit_uri_scheme_request_get_http_body")
	may(&wkSchemeReqFinishWithResponse, "webkit_uri_scheme_request_finish_with_response")
	may(&wkSchemeRespNew, "webkit_uri_scheme_response_new")
	may(&wkSchemeRespSetStatus, "webkit_uri_scheme_response_set_status")
	may(&wkSchemeRespSetType, "webkit_uri_scheme_response_set_content_type")
	may(&wkSchemeRespSetHeaders, "webkit_uri_scheme_response_set_http_headers")
	may(&soupHeadersNew, "soup_message_headers_new")
	may(&soupHeadersAppend, "soup_message_headers_append")
	may(&soupHeadersForeach, "soup_message_headers_foreach")
	need(&wkPermissionAllow, "webkit_permission_request_allow")
	need(&wkPermissionDeny, "webkit_permission_request_deny")
	need(&wkUserMediaType, "webkit_user_media_permission_request_get_type")
	need(&wkUserMediaIsAudio, "webkit_user_media_permission_is_for_audio_device")
	need(&wkUserMediaIsVideo, "webkit_user_media_permission_is_for_video_device")
	need(&wkGeolocationType, "webkit_geolocation_permission_request_get_type")
	need(&wkNotificationType, "webkit_notification_permission_request_get_type")
	return ok && (wkViewRunJS != 0 || wkViewEvaluateJS != 0)
}

// --- Мелочи. ---

func call(fn uintptr, args ...any) ffi.Ret { return ffi.Call(fn, args...) }

// cstr — строка C в куче Go: живёт, пока идёт вызов.
func cstr(s string) *byte { return ffi.CStr(s) }

// gstr читает строку, которую библиотека оставляет себе (const gchar*).
func gstr(p uintptr) string { return ffi.GoStr(p) }

// gtake читает строку, которую надо освободить (g_free).
func gtake(p uintptr) string {
	if p == 0 {
		return ""
	}
	s := ffi.GoStr(p)
	call(gFree, p)
	return s
}

// gcopy — копия байт в памяти GLib: её освобождает тот, кому её отдали (g_free).
func gcopy(b []byte) uintptr {
	if len(b) == 0 {
		return 0
	}
	p := call(gMalloc, uintptr(len(b))).R0
	copy(unsafe.Slice((*byte)(ffi.Ptr(p)), len(b)), b)
	return p
}

// connect — g_signal_connect: обработчик cb с данными data.
func connect(obj uintptr, signal string, cb, data uintptr) {
	call(gSignalConnectData, obj, cstr(signal), cb, data, uintptr(0), 0)
}

func isA(obj, typeFn uintptr) bool {
	return call(gTypeCheckInstanceIsA, obj, call(typeFn).R0).Bool()
}

// Поля событий GDK (LP64, одинаково в amd64 и arm64).
func i32At(p uintptr, off uintptr) int32   { return *(*int32)(ffi.Ptr(p + off)) }
func u32At(p uintptr, off uintptr) uint32  { return *(*uint32)(ffi.Ptr(p + off)) }
func f64At(p uintptr, off uintptr) float64 { return *(*float64)(ffi.Ptr(p + off)) }
func ptrAt(p uintptr, off uintptr) uintptr { return *(*uintptr)(ffi.Ptr(p + off)) }

// gdkRect — GdkRectangle.
type gdkRect struct{ X, Y, Width, Height int32 }

// gdkRGBA — GdkRGBA.
type gdkRGBA struct{ R, G, B, A float64 }
