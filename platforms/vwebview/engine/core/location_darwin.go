//go:build darwin && arm64 && !vwvios

package core

import (
	"encoding/json"
	"sync"
	"time"

	"vwebview/engine/domain"
	"vwebview/platform/darwin/objc"
)

// Геопозиция. WebKit в macOS координаты сам не получает — запрос страницы
// висит вечно. navigator.geolocation заменяет свой скрипт, а координаты
// берёт CoreLocation приложения: macOS спрашивает человека от имени
// приложения (нужен NSLocationUsageDescription — его кладёт vapp).

const geolocationScript = `(() => {
  if (!window.vwebview || !navigator.geolocation) return
  const call = (opts) => window.vwebview.invoke('vwv:geo', { timeout: (opts && opts.timeout) || 30000 })
  const fail = (err, code, message) => { if (err) err({ code, message, PERMISSION_DENIED: 1, POSITION_UNAVAILABLE: 2, TIMEOUT: 3 }) }
  const once = (ok, err, opts) => call(opts).then((p) => {
    if (p.error) return fail(err, p.error, p.message)
    ok({ coords: { latitude: p.latitude, longitude: p.longitude, accuracy: p.accuracy, altitude: p.altitude,
      altitudeAccuracy: p.altitudeAccuracy, heading: null, speed: null }, timestamp: p.timestamp })
  }, (e) => fail(err, 2, String(e && e.message || e)))
  const watches = new Map()
  let seq = 0
  const geo = {
    getCurrentPosition: (ok, err, opts) => { once(ok, err, opts) },
    watchPosition: (ok, err, opts) => {
      const id = ++seq
      once(ok, err, opts)
      watches.set(id, setInterval(() => once(ok, err, opts), 10000))
      return id
    },
    clearWatch: (id) => { clearInterval(watches.get(id)); watches.delete(id) },
  }
  Object.defineProperty(navigator, 'geolocation', { value: geo, configurable: true })
})()`

type geoResult struct {
	Latitude         float64 `json:"latitude"`
	Longitude        float64 `json:"longitude"`
	Accuracy         float64 `json:"accuracy"`
	Altitude         float64 `json:"altitude"`
	AltitudeAccuracy float64 `json:"altitudeAccuracy"`
	Timestamp        int64   `json:"timestamp"`
	Error            int     `json:"error,omitempty"`
	Message          string  `json:"message,omitempty"`
}

const (
	clDenied              = 1 // kCLErrorDenied
	clStatusNotDetermined = 0
	clStatusRestricted    = 1
	clStatusDenied        = 2
)

// Один CLLocationManager на приложение, только главный поток.
var (
	locOnce    sync.Once
	locManager objc.ID
	locWaiters []chan geoResult
)

func defineLocation() {
	locOnce.Do(func() {
		objc.Framework("CoreLocation")
		deliver := func(r geoResult) {
			for _, ch := range locWaiters {
				ch <- r
			}
			locWaiters = nil
		}
		cls := objc.Define("VWVLocation", "NSObject", []string{"CLLocationManagerDelegate"}, []objc.Method{
			{Sel: "locationManager:didUpdateLocations:", Types: "v@:@@", Fn: func(f *objc.Frame) {
				items := objc.Items(f.ArgID(1))
				if len(items) == 0 {
					return
				}
				l := items[len(items)-1]
				c := l.Msg("coordinate")
				deliver(geoResult{
					Latitude:         c.F[0],
					Longitude:        c.F[1],
					Accuracy:         l.Msg("horizontalAccuracy").Float(),
					Altitude:         l.Msg("altitude").Float(),
					AltitudeAccuracy: l.Msg("verticalAccuracy").Float(),
					Timestamp:        int64(l.Get("timestamp").Msg("timeIntervalSince1970").Float() * 1000),
				})
			}},
			{Sel: "locationManager:didFailWithError:", Types: "v@:@@", Fn: func(f *objc.Frame) {
				err := f.ArgID(1)
				code := 2
				if err.Int("code") == clDenied {
					code = 1
				}
				deliver(geoResult{Error: code, Message: objc.GoStr(err.Get("localizedDescription"))})
			}},
			// Человек ответил на вопрос macOS — повторить запрос.
			{Sel: "locationManagerDidChangeAuthorization:", Types: "v@:@", Fn: func(f *objc.Frame) {
				if len(locWaiters) == 0 {
					return
				}
				switch f.ArgID(0).Int("authorizationStatus") {
				case clStatusNotDetermined:
				case clStatusRestricted, clStatusDenied:
					deliver(geoResult{Error: 1, Message: "доступ к геопозиции запрещён в настройках macOS"})
				default:
					f.ArgID(0).Send("requestLocation")
				}
			}},
		})
		locManager = objc.New("CLLocationManager")
		locManager.Send("setDelegate:", cls.Get("new"))
	})
}

// locate — координаты одним запросом. Зовётся с горутины моста.
func (w *Window) locate(timeout time.Duration) geoResult {
	if w.decideAsync(domain.PermissionGeolocation) == domain.DecisionDeny {
		return geoResult{Error: 1, Message: "приложению не разрешена геопозиция (permissions в app.json)"}
	}
	ch := make(chan geoResult, 1)
	if !w.app.sync(func() {
		defineLocation()
		locWaiters = append(locWaiters, ch)
		if locManager.Int("authorizationStatus") == clStatusNotDetermined {
			locManager.Send("requestWhenInUseAuthorization")
		}
		locManager.Send("requestLocation")
	}) {
		return geoResult{Error: 2, Message: "приложение закрыто"}
	}
	select {
	case r := <-ch:
		return r
	case <-time.After(timeout):
		return geoResult{Error: 3, Message: "геопозиция не пришла вовремя"}
	}
}

func (w *Window) geoBind(args json.RawMessage) (any, error) {
	var in struct{ Timeout int }
	json.Unmarshal(args, &in)
	t := time.Duration(in.Timeout) * time.Millisecond
	if t <= 0 || t > 5*time.Minute {
		t = 30 * time.Second
	}
	return w.locate(t), nil
}
