//go:build (windows || linux) && !vauthandroid

package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"vauth-app/core"
	"vauth-app/web"

	"vauth/protocol"
	"vwebview"
)

// toastNotifier — свои уведомления в Windows и Linux: системный тост Windows показывается
// только приложению с ярлыком в «Пуске», а вид web Notification — чужой, с «заблокировать».
// Карточка — маленькое окно без рамки поверх всех в правом нижнем углу (фронт, Toast.vue),
// висит, пока вопрос жив. Окно программы открыто — карточек нет: вопрос и так перед глазами.
const (
	toastWidth  = 360 // с полями 14 под тень карточки
	toastHeight = 100
	toastGap    = -14 // тени соседних окон перекрываются
	toastMargin = 2
	toastMax    = 3
	toastFade   = 280 * time.Millisecond
)

type toastCard struct {
	id      string
	closing bool
	win     *vwebview.Window
}

type toastNotifier struct {
	vw      *vwebview.App
	emit    func(core.Event)
	show    func()
	visible func() bool

	mu    sync.Mutex
	cards []*toastCard
}

func newNotifier(vw *vwebview.App, emit func(core.Event), show func(), visible func() bool) core.Notifier {
	return &toastNotifier{vw: vw, emit: emit, show: show, visible: visible}
}

// toastData — содержимое карточки: кладётся в окно до разбора страницы (window.__TOAST__).
type toastData struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Icon    string `json:"icon,omitempty"`
	Created int64  `json:"created"`
	Expires int64  `json:"expires"`
}

func (n *toastNotifier) Request(p core.Pairing, r protocol.Request) {
	// окно на экране — вопрос открывает страница (core.newRequest), сюда не доходит
	if n.visible() {
		return
	}
	go notifySound()
	n.mu.Lock()
	for _, c := range n.cards {
		if c.id == r.ID {
			n.mu.Unlock()
			return
		}
	}
	n.mu.Unlock()
	for {
		oldest, alive := n.oldest()
		if alive < toastMax {
			break
		}
		n.Cancel(oldest)
	}

	data, _ := json.Marshal(toastData{ID: r.ID, Project: p.Title(), Icon: p.Icon, Created: r.Created, Expires: r.Expires})
	win, err := n.vw.NewWindow(vwebview.WindowOptions{
		Title:         title,
		Width:         toastWidth,
		Height:        toastHeight,
		Frameless:     true,
		Fixed:         true,
		Transparent:   true,
		SkipTaskbar:   true,
		NoActivate:    true,
		AlwaysOnTop:   true,
		Hidden:        true,
		NoContextMenu: true,
		NoBrowserKeys: true,
		Init:          []string{"window.__TOAST__ = " + string(data)},
		TrustOrigin:   func(origin string) bool { return strings.HasPrefix(origin+"/", base) },
		OnNavigate: func(_ *vwebview.Window, url string) bool {
			return strings.HasPrefix(url, base) || strings.HasPrefix(url, "about:")
		},
	})
	if err != nil {
		return
	}
	win.Bind("toast", func(args json.RawMessage) (any, error) {
		var a struct {
			Do string `json:"do"`
		}
		json.Unmarshal(args, &a)
		switch a.Do {
		case "open":
			n.show()
			n.emit(core.Event{Type: "open", Request: r.ID})
			n.clear()
		case "close":
			n.Cancel(r.ID)
		}
		return nil, nil
	})
	win.Serve(base, http.FileServerFS(web.FS()))
	win.Navigate(base)

	n.mu.Lock()
	n.cards = append(n.cards, &toastCard{id: r.ID, win: win})
	n.mu.Unlock()
	n.place()
	win.ShowInactive()

	if r.Expires > 0 {
		go func() {
			time.Sleep(time.Until(time.Unix(r.Expires, 0)) + time.Second)
			n.Cancel(r.ID)
		}()
	}
}

// Cancel — вопрос снят или отвечен: карточка уезжает.
func (n *toastNotifier) Cancel(id string) {
	n.mu.Lock()
	var c *toastCard
	for _, x := range n.cards {
		if x.id == id && !x.closing {
			c = x
		}
	}
	if c == nil {
		n.mu.Unlock()
		return
	}
	c.closing = true
	n.mu.Unlock()

	c.win.Eval("window.__TOAST__ && window.__TOAST__.hide && window.__TOAST__.hide()")
	go func() {
		time.Sleep(toastFade)
		c.win.Destroy()
		n.mu.Lock()
		for i, x := range n.cards {
			if x == c {
				n.cards = append(n.cards[:i], n.cards[i+1:]...)
				break
			}
		}
		n.mu.Unlock()
		n.place()
	}()
}

// clear — окно программы открыто: все вопросы видны в нём, карточки больше не нужны.
func (n *toastNotifier) clear() {
	n.mu.Lock()
	ids := make([]string, 0, len(n.cards))
	for _, c := range n.cards {
		ids = append(ids, c.id)
	}
	n.mu.Unlock()
	for _, id := range ids {
		n.Cancel(id)
	}
}

func (n *toastNotifier) oldest() (string, int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	oldest, alive := "", 0
	for _, c := range n.cards {
		if !c.closing {
			if oldest == "" {
				oldest = c.id
			}
			alive++
		}
	}
	return oldest, alive
}

// place — снизу вверх от правого нижнего угла рабочей области (не экрана: там панель задач),
// новая карточка — внизу.
func (n *toastNotifier) place() {
	area := vwebview.WorkArea()
	n.mu.Lock()
	stack := append([]*toastCard(nil), n.cards...)
	n.mu.Unlock()
	bottom := area.Y + area.Height - toastMargin
	for i := len(stack) - 1; i >= 0; i-- {
		bottom -= toastHeight
		stack[i].win.SetPosition(area.X+area.Width-toastWidth-toastMargin, bottom)
		bottom -= toastGap
	}
}

func askNotifications() {}

// nativeAlert — сигнал нового вопроса при открытом окне даёт страница.
func nativeAlert() func() { return nil }
