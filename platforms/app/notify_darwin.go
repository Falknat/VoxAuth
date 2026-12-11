//go:build darwin && !vauthandroid && !vwvios

package main

import (
	"encoding/json"

	"vauth-app/core"

	"vauth/protocol"
	"vwebview"
	"vwebview/engine/system"
)

// systemNotifier — уведомления macOS: приходят и при спрятанном окне, тег — id вопроса,
// снятый вопрос убирается из центра уведомлений.
type systemNotifier struct{}

func newNotifier(_ *vwebview.App, emit func(core.Event), show func(), _ func() bool) core.Notifier {
	system.WatchNotifications(func(json.RawMessage) {
		show()
		emit(core.Event{Type: "open"})
	})
	return systemNotifier{}
}

func (systemNotifier) Request(p core.Pairing, r protocol.Request) {
	system.Notify(p.Title()+": "+r.Title, core.RequestText(r), r.ID)
}

func (systemNotifier) Cancel(id string) { system.RemoveDelivered([]string{id}) }

// nativeAlert — на macOS сигнал нового вопроса при открытом окне даёт страница.
func nativeAlert() func() { return nil }

// askNotifications — спросить разрешение один раз, при первом запуске.
func askNotifications() { system.RequestNotifications() }
