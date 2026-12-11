package protocol

import (
	"encoding/json"
	"errors"
	"strconv"
)

// Пути протокола относительно базового адреса из строки привязки (поле u).
const (
	PathHello  = "/hello"  // открытый JSON: Hello → HelloReply
	PathPair   = "/pair"   // в канале: PairRequest → PairResponse
	PathAuth   = "/auth"   // в канале: AuthRequest → Result
	PathEvents = "/events" // SSE, ?s=<session>; data: — SealEvent(Event)
	PathAnswer = "/answer" // в канале: AnswerRequest → Result
	PathUnpair = "/unpair" // в канале: пустой объект → Result
	PathAction = "/action" // в канале: ActionRequest → Result
)

// QuerySession — параметр URL с id сессии у запросов в канале и /events.
const QuerySession = "s"

// Коды ошибок в Result.Error / PairResponse.Error.
const (
	ErrUnpaired = "unpaired"      // привязки нет: проект отвязал — программа удаляет её у себя
	ErrBadToken = "bad_token"     // токен неверный, сгорел или истёк
	ErrBadPIN   = "bad_pin"       // PIN неверный; Left — сколько попыток осталось
	ErrBadSig   = "bad_signature" // подпись устройства не сошлась
	ErrNotAuth  = "not_auth"      // сессия ещё не прошла pair / auth
	ErrNotFound = "not_found"     // вопроса нет (снят или забыт)
	ErrExpired  = "expired"       // срок вопроса вышел
	ErrDecided  = "decided"       // на вопрос уже ответили
	ErrButton   = "bad_button"    // такой кнопки у вопроса нет
	ErrBadInput = "bad_request"
	// ErrUnsupported — проект или сервер такого действия не знает: программа прячет возможность.
	ErrUnsupported = "unsupported"
)

// PairRequest — новая привязка. Sig — ключом устройства над PairMessage: доказывает владение
// ключом, а Binding привязывает подпись к этой сессии.
//
// Ключей у устройства два. DevicePub подписывает ответы: он в Keystore, Secure Enclave или под
// биометрией, и подпись им может требовать человека. AuthPub подписывает только вход в сессию
// (AuthMessage): программа держит связь в фоне, без человека, и таким ключом подписать вход не
// смогла бы. Утечка ключа входа даёт читать вопросы, но не отвечать на них.
type PairRequest struct {
	Token      string `json:"token"`
	PIN        string `json:"pin,omitempty"`
	DevicePub  string `json:"device_pub"` // SPKI DER base64
	AuthPub    string `json:"auth_pub"`   // SPKI DER base64
	DeviceName string `json:"device_name"`
	Platform   string `json:"platform"` // android, windows, macos, linux, ios
	Sig        string `json:"sig"`
}

// PairMessage — что подписывает устройство ключом ответов при привязке.
func PairMessage(binding, token, devicePub, authPub string) string {
	return Message("vauth1-pair", binding, token, devicePub, authPub)
}

// PairResponse — итог привязки. После успеха сессия уже вошла под этой привязкой (auth не нужен).
type PairResponse struct {
	PairingID string `json:"pairing_id,omitempty"`
	Name      string `json:"name,omitempty"` // имя проекта — могло смениться после выдачи строки
	Error     string `json:"error,omitempty"`
	Left      int    `json:"left,omitempty"` // при bad_pin
}

// AuthRequest — вход существующей привязки. DeviceName и Platform — какое устройство вошло:
// привязку могли перенести на несколько устройств, проект видит подключения каждого.
type AuthRequest struct {
	PairingID  string `json:"pairing_id"`
	Sig        string `json:"sig"`
	DeviceName string `json:"device_name,omitempty"`
	Platform   string `json:"platform,omitempty"`
}

// AuthMessage — что подписывает устройство ключом входа (AuthPub).
func AuthMessage(binding, pairingID string) string {
	return Message("vauth1-auth", binding, pairingID)
}

// AnswerRequest — нажатая кнопка. TS — секунды Unix на устройстве.
type AnswerRequest struct {
	RequestID string `json:"request_id"`
	Button    string `json:"button"`
	TS        int64  `json:"ts"`
	Sig       string `json:"sig"`
}

// AnswerMessage — что подписывает устройство при ответе. Ключ проекта внутри: подпись ответа
// одному проекту не предъявить другому. Сессии внутри нет — подпись живёт дольше сессии как
// доказательство «кто и что нажал».
func AnswerMessage(projectPub, requestID, button string, ts int64) string {
	return Message("vauth1-answer", projectPub, requestID, button, strconv.FormatInt(ts, 10))
}

// Действия со строкой списка привязок. Это только те, что программа рисует сама; тип — любая
// строка (ValidAction): новое действие появляется в программе, а сервер и SDK лишь пересылают его
// проекту.
const (
	ActionRevoke = "revoke" // отозвать строку: сервер сам убирает её из списков
	ActionExtend = "extend" // продлить срок строки: насколько — решает проект
)

// ValidAction — тип действия: 1–32 знака a-z, 0-9, _.
func ValidAction(t string) bool {
	if t == "" || len(t) > 32 {
		return false
	}
	for _, c := range t {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

// MaxActionData — предел Data действия, байт.
const MaxActionData = 4 << 10

// ActionRequest — действие человека: со строкой списка (Link) или без. Data — любой JSON-объект
// для проекта (новые действия программы).
type ActionRequest struct {
	Type string          `json:"type"`
	Link string          `json:"link,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
	TS   int64           `json:"ts"`
	Sig  string          `json:"sig"`
}

// ActionMessage — что подписывает устройство ключом ответов. Как и в ответе, ключ проекта внутри:
// подпись одному проекту не предъявить другому. data — последней: переносы строк в ней не
// сдвигают остальные части.
func ActionMessage(projectPub, pairingID, typ, linkID string, data []byte, ts int64) string {
	return Message("vauth1-action", projectPub, pairingID, typ, linkID, strconv.FormatInt(ts, 10), string(data))
}

// Links — список привязок, который ведёт проект: разрешённые IP, сессии, доверенные браузеры.
// Программа показывает его и шлёт действия со строками (revoke, extend); что они значат — решает
// проект. Поля, которых эта версия не знает, — в Extra и проходят насквозь.
type Links struct {
	Title  string `json:"title,omitempty"`  // заголовок экрана; пусто — «Привязки»
	Action string `json:"action,omitempty"` // кнопка отзыва; пусто — «Отменить»
	Extend string `json:"extend,omitempty"` // кнопка продления у строк со сроком; пусто — продлевать нельзя
	Items  []Link `json:"items"`
	Extra  Extra  `json:"-"`
}

// Link — строка списка. Expires — когда кончится, секунды Unix по часам проекта (не устройства);
// 0 — бессрочно. Истёкшую программа убирает сама.
type Link struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Text    string `json:"text,omitempty"`
	Expires int64  `json:"expires,omitempty"`
	Extra   Extra  `json:"-"`
}

var (
	linksKeys   = []string{"title", "action", "extend", "items"}
	linkKeys    = []string{"id", "title", "text", "expires"}
	requestKeys = []string{"id", "title", "text", "fields", "buttons", "created", "expires", "biometric"}
)

func (l Links) MarshalJSON() ([]byte, error) {
	type plain Links
	return WithExtra(plain(l), l.Extra, linksKeys...)
}

func (l *Links) UnmarshalJSON(b []byte) error {
	type plain Links
	var p plain
	extra, err := SplitExtra(b, &p, linksKeys...)
	if err != nil {
		return err
	}
	*l = Links(p)
	l.Extra = extra
	return nil
}

func (l Link) MarshalJSON() ([]byte, error) {
	type plain Link
	return WithExtra(plain(l), l.Extra, linkKeys...)
}

func (l *Link) UnmarshalJSON(b []byte) error {
	type plain Link
	var p plain
	extra, err := SplitExtra(b, &p, linkKeys...)
	if err != nil {
		return err
	}
	*l = Link(p)
	l.Extra = extra
	return nil
}

// Пределы списка привязок.
const (
	MaxLinks      = 100
	maxLinkID     = 128
	maxLinkTitle  = 200
	maxLinkText   = 500
	maxLinksLabel = 64
)

// Check — список в пределах; ошибка — текстом для человека.
func (l *Links) Check() error {
	if len([]rune(l.Title)) > maxLinksLabel || len([]rune(l.Action)) > maxLinksLabel || len([]rune(l.Extend)) > maxLinksLabel {
		return errors.New("title, action и extend — до 64 знаков")
	}
	if l.Extra.Size() > MaxExtra {
		return errors.New("свои поля списка — до 4 КБ")
	}
	if len(l.Items) > MaxLinks {
		return errors.New("items — до 100")
	}
	seen := map[string]bool{}
	for _, it := range l.Items {
		if it.ID == "" || len(it.ID) > maxLinkID || seen[it.ID] {
			return errors.New("id строки пуст, длиннее 128 или повторяется")
		}
		seen[it.ID] = true
		if it.Title == "" || len([]rune(it.Title)) > maxLinkTitle || len([]rune(it.Text)) > maxLinkText {
			return errors.New("title строки пуст или длиннее 200, text — до 500")
		}
		if it.Expires < 0 {
			return errors.New("expires строки — секунды Unix или 0")
		}
		if it.Extra.Size() > MaxExtra {
			return errors.New("свои поля строки — до 4 КБ")
		}
	}
	return nil
}

// Clip — список к пределам: длинное обрезается, строки без id, без title, с повтором id и
// лишние сверх MaxLinks выбрасываются. Один кривой ряд не должен прятать весь список.
func (l *Links) Clip() {
	l.Title, l.Action, l.Extend = clip(l.Title, maxLinksLabel), clip(l.Action, maxLinksLabel), clip(l.Extend, maxLinksLabel)
	if l.Extra.Size() > MaxExtra {
		l.Extra = nil
	}
	items := make([]Link, 0, min(len(l.Items), MaxLinks))
	seen := map[string]bool{}
	for _, it := range l.Items {
		it.Title, it.Text = clip(it.Title, maxLinkTitle), clip(it.Text, maxLinkText)
		if it.ID == "" || len(it.ID) > maxLinkID || seen[it.ID] || it.Title == "" {
			continue
		}
		seen[it.ID] = true
		it.Expires = max(it.Expires, 0)
		if it.Extra.Size() > MaxExtra {
			it.Extra = nil
		}
		items = append(items, it)
		if len(items) == MaxLinks {
			break
		}
	}
	l.Items = items
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// Result — ответ на auth, answer, unpair, action.
type Result struct {
	OK    bool   `json:"ok,omitempty"`
	Error string `json:"error,omitempty"`
}

// Типы событий SSE.
const (
	EventRequest   = "request"   // Request — новый вопрос
	EventCancel    = "cancel"    // ID — вопрос снят: ответило другое устройство, истёк, проект отменил
	EventAddresses = "addresses" // URLs — новый список адресов проекта, заменяет u
	EventUnpaired  = "unpaired"  // проект отвязал устройство
	EventPing      = "ping"      // раз в 25 с, чтобы прокси и NAT не рвали соединение
	// EventInfo — Name и Comment: имя проекта и комментарий привязки, оба действующие (пустой
	// Comment — комментария нет). Приходит при подключении и когда проект их меняет: имя и
	// комментарий из строки привязки устаревают, перепривязывать ради них не нужно.
	EventInfo = "info"
	// EventLinks — Links: список привязок целиком, заменяет прежний. Приходит при подключении,
	// если проект его задал, и при каждом изменении; пустой Items — списка нет. Now — часы
	// сервера: по ним программа считает сроки строк.
	EventLinks = "links"
)

// Event — событие SSE.
type Event struct {
	Type    string   `json:"type"`
	Links   *Links   `json:"links,omitempty"`
	Request *Request `json:"request,omitempty"`
	ID      string   `json:"id,omitempty"`
	URLs    []string `json:"urls,omitempty"`
	Name    string   `json:"name,omitempty"`
	Comment string   `json:"comment,omitempty"`
	Now     int64    `json:"now,omitempty"`
}

// Стили кнопок.
const (
	StylePrimary = "primary"
	StyleDanger  = "danger"
	StyleNormal  = "normal"
)

// Button — кнопка вопроса. Смысл кнопок программе неизвестен: она возвращает ID.
type Button struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Style string `json:"style,omitempty"`
}

// Request — вопрос, как его видит устройство. Fields — пары «название, значение», порядок
// задаёт проект; в уведомлении — первые два. Поля, которых эта версия не знает, — в Extra.
type Request struct {
	ID        string      `json:"id"`
	Title     string      `json:"title"`
	Text      string      `json:"text,omitempty"`
	Fields    [][2]string `json:"fields,omitempty"`
	Buttons   []Button    `json:"buttons"`
	Created   int64       `json:"created"`
	Expires   int64       `json:"expires"`
	Biometric bool        `json:"biometric,omitempty"`
	Extra     Extra       `json:"-"`
}

func (r Request) MarshalJSON() ([]byte, error) {
	type plain Request
	return WithExtra(plain(r), r.Extra, requestKeys...)
}

func (r *Request) UnmarshalJSON(b []byte) error {
	type plain Request
	var p plain
	extra, err := SplitExtra(b, &p, requestKeys...)
	if err != nil {
		return err
	}
	*r = Request(p)
	r.Extra = extra
	return nil
}
