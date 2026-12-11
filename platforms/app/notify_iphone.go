//go:build vwvios

package main

import (
	"sync"

	"vauth-app/core"

	"vauth/protocol"
	"vwebview"
	"vwebview/platform/darwin/objc"
)

// noNotifier — iOS без уведомлений: сайты опрашиваются, только пока программа открыта, а новый
// вопрос открывает страница (core.newRequest) под системный сигнал (nativeAlert).
type noNotifier struct{}

func newNotifier(*vwebview.App, func(core.Event), func(), func() bool) core.Notifier {
	return noNotifier{}
}

func (noNotifier) Request(core.Pairing, protocol.Request) {}
func (noNotifier) Cancel(string)                          {}

func askNotifications() {}

// soundReceived — системный звук входящего сообщения (SystemSoundID 1007, «Tri-tone»).
const soundReceived = 1007

var playAlertSound = sync.OnceValue(func() uintptr {
	return objc.Symbol(objc.Framework("AudioToolbox"), "AudioServicesPlayAlertSound")
})

// nativeAlert — core.Options.Alert: звук страницы iOS даёт только после касания, а вибрации у
// страниц нет вовсе. AudioServicesPlayAlertSound — звук входящего с вибрацией, на «Бесшумно» —
// только вибрация.
func nativeAlert() func() {
	return func() {
		if fn := playAlertSound(); fn != 0 {
			objc.Call(fn, uintptr(soundReceived))
		}
	}
}
