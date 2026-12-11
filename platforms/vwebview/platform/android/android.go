// Package android — прокладка Android, собранная один раз (shim/build.ps1) и
// лежащая в git: shim.apk. Из неё vwebview/apk берёт только код — dex и
// ресурсы Java-библиотек; манифест и ресурсы пишутся под каждое приложение.
//
// Исходники прокладки — shim/ (Kotlin): окно с WebView, мост window.vwebview,
// фоновый сокет, уведомления, хранилища, ключи, файлы. Ничего от конкретного
// приложения в ней нет, и пересобирать её нужно только при правке её кода.
package android

import _ "embed"

//go:embed shim.apk
var Shim []byte
