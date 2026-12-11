//go:build darwin && arm64

package system

import (
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"

	"vwebview/platform/darwin/objc"
)

// Уведомления macOS и iOS — один центр UserNotifications.

var presentAllABI0 uintptr

var errNoBundle = errors.New("system: уведомления есть только у бандла .app (cmd/vapp, cmd/vipa)")

var (
	openMu      sync.Mutex
	openHandler func(json.RawMessage)
)

// notifyDelegate — делегат центра уведомлений. Без него система не
// показывает уведомление, пока приложение на переднем плане, и никому не
// отдаёт нажатие на него.
var notifyDelegate = sync.OnceValue(func() objc.ID {
	cls := objc.Define("VWVNotifyDelegate", "NSObject", []string{"UNUserNotificationCenterDelegate"}, []objc.Method{
		{Sel: "userNotificationCenter:willPresentNotification:withCompletionHandler:", Types: "v@:@@@?", IMP: presentAllABI0},
		{Sel: "userNotificationCenter:didReceiveNotificationResponse:withCompletionHandler:", Types: "v@:@@@?", Fn: func(f *objc.Frame) {
			info := f.ArgID(1).Get("notification").Get("request").Get("content").Get("userInfo")
			raw := jsonOf(info)
			objc.CallBlock(objc.ID(f.Arg(2)))
			openMu.Lock()
			fn := openHandler
			openMu.Unlock()
			if fn != nil {
				fn(raw)
			}
		}},
	})
	d := cls.Get("new")
	notificationCenter().Send("setDelegate:", d)
	return d
})

// WatchNotifications ставит делегат центра уведомлений и отдаёт нажатия в
// fn: данные уведомления (userInfo) в JSON. Звать до конца запуска
// приложения — иначе нажатие, которым приложение запустили, теряется. Ядро
// iOS зовёт его само (AppOptions.OnNotification).
func WatchNotifications(fn func(userInfo json.RawMessage)) {
	openMu.Lock()
	openHandler = fn
	openMu.Unlock()
	objc.Pool(func() {
		if inApp() {
			notifyDelegate()
		}
	})
}

// JSONOf — словарь Foundation в JSON. Не JSON (даты, данные) — пустой объект.
// Нужен ядру iOS для userInfo тихого пуша.
func JSONOf(dict objc.ID) json.RawMessage { return jsonOf(dict) }

func jsonOf(dict objc.ID) json.RawMessage {
	if dict == 0 {
		return json.RawMessage("{}")
	}
	cls := objc.Class("NSJSONSerialization")
	if !cls.Bool("isValidJSONObject:", dict) {
		return json.RawMessage("{}")
	}
	data := cls.Send("dataWithJSONObject:options:error:", dict, 0, nil)
	if raw := objc.GoBytes(data); len(raw) > 0 {
		return raw
	}
	return json.RawMessage("{}")
}

// Notify показывает системное уведомление. tag — уведомление с тем же tag
// заменяет прежнее; пусто — новое. Нужно разрешение (RequestNotifications)
// и бандл .app.
func Notify(title, body, tag string) (err error) {
	objc.Pool(func() {
		if !inApp() {
			err = errNoBundle
			return
		}
		notifyDelegate()
		content := objc.New("UNMutableNotificationContent")
		defer content.Release()
		content.Send("setTitle:", title)
		content.Send("setBody:", body)
		content.Send("setSound:", objc.Class("UNNotificationSound").Get("defaultSound"))
		id := tag
		if id == "" {
			id = "vwv-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		}
		req := objc.Class("UNNotificationRequest").Send("requestWithIdentifier:content:trigger:", id, content, nil)
		notificationCenter().Send("addNotificationRequest:withCompletionHandler:", req, nil)
	})
	return err
}

// RemoveDelivered убирает из Центра уведомлений уже показанные уведомления,
// у которых thread-id (aps.thread-id пуша) или идентификатор — из keys.
// Чужие и неподходящие остаются. Без бандла .app ничего не делает.
func RemoveDelivered(keys []string) {
	if len(keys) == 0 {
		return
	}
	want := make(map[string]bool, len(keys))
	for _, k := range keys {
		want[k] = true
	}
	objc.Pool(func() {
		if !inApp() {
			return
		}
		center := notificationCenter()
		ans := objc.NewAnswer(true)
		center.Send("getDeliveredNotificationsWithCompletionHandler:", ans.Block())
		v, ok := ans.Wait(5 * time.Second)
		if !ok || v == 0 {
			return
		}
		list := objc.ID(v)
		defer list.Release()
		var ids []objc.ID
		for _, note := range objc.Items(list) {
			req := note.Get("request")
			id := req.Get("identifier")
			if want[objc.GoStr(req.Get("content").Get("threadIdentifier"))] || want[objc.GoStr(id)] {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			center.Send("removeDeliveredNotificationsWithIdentifiers:", objc.Array(ids...))
		}
	})
}

// RequestNotifications спрашивает разрешение на уведомления, звук и
// наклейку на значке и ждёт ответа человека. Уже решённое система не
// переспрашивает — тогда ответ сразу.
func RequestNotifications() string {
	var status string
	objc.Pool(func() {
		if inApp() {
			notifyDelegate()
		}
		status = notificationStatus()
		if status != PrivacyNotDetermined {
			return
		}
		ans := objc.NewAnswer(false)
		notificationCenter().Send("requestAuthorizationWithOptions:completionHandler:", 1|2|4, ans.Block()) // наклейка, звук, баннер
		v, ok := ans.Wait(5 * time.Minute)
		switch {
		case !ok:
			status = PrivacyNotDetermined
		case v&0xff != 0:
			status = PrivacyGranted
		default:
			status = PrivacyDenied
		}
	})
	return status
}

// SetBadge — число на значке приложения, 0 снимает. iOS 16+ и macOS 13+
// ставят его через центр уведомлений; старая iOS — через UIApplication.
// Видно, если человек разрешил наклейки (RequestNotifications).
func SetBadge(n int) {
	if n < 0 {
		n = 0
	}
	objc.Pool(func() {
		if !inApp() {
			return
		}
		if c := notificationCenter(); c.Responds("setBadgeCount:withCompletionHandler:") {
			c.Send("setBadgeCount:withCompletionHandler:", n, objc.NoopBlock())
			return
		}
		if app := objc.Class("UIApplication"); app != 0 {
			objc.Main(func() { app.Get("sharedApplication").Send("setApplicationIconBadgeNumber:", n) })
		}
	})
}
