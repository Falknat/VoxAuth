// Package voxauth — подтверждение действий с телефона, простой режим.
//
// ====== VoxAuth — подтверждение действий с телефона, простой режим ======
// Один файл, без зависимостей: Go 1.24+, только стандартная библиотека. Положить в свой проект
// (например, internal/voxauth/voxauth.go). Сервер vauth-server не нужен: программа VoxAuth сама
// опрашивает сайт раз в 3 секунды. Протокол — docs api.md, «Простой режим». То же, что class_VoxAuth.php, voxauth.py и voxauth.js.
//
// Пакет НЕ хранит данные: база, таблицы, ORM — свои у сайта. Пакет делает протокол: строку для
// QR, проверку подписи и времени, разбор запросов программы, проверку полей и формат ответов.
// Сайт отдаёт обработчики — что найти и что сохранить.
//
// Пакет — только связь: новые возможности программы не требуют его обновлять. Свои поля сайт
// кладёт в Extra (у вопроса, списка, строки, ответа OnPoll) — программа получит их рядом с
// остальными. Новый тип запроса программы приходит в OnCall целиком.
//
// --- ИНСТРУКЦИИ ---
//  1. ПРИ ДОБАВЛЕНИИ НОВЫХ МЕТОДОВ, ОБНОВИТЬ ИНСТРУКЦИЮ
//  2. ПАКЕТ ПОЛНОСТЬЮ УНИВЕРСАЛЬНЫЙ: никакой базы и сущностей сайта внутри
//  3. Подпись проверяется по СЫРОМУ телу запроса до вызова обработчиков — не менять порядок в Handle()
//  4. Не учить пакет новым полям и типам запросов: им место в Extra и OnCall
//
// --- ПОДКЛЮЧЕНИЕ ---
//
//	vox, err := voxauth.New(voxauth.Config{
//		URL:  "https://site.ru/api/vauth",
//		Name: "Мой сайт",
//		Pairing: func(ctx context.Context, id string) (*voxauth.Pairing, error) {
//			p, err := db.PairingByID(ctx, id) // нет — nil, nil
//			if p == nil || err != nil {
//				return nil, err
//			}
//			return &voxauth.Pairing{Key: p.Key, Data: p}, nil
//		},
//		OnPair:   func(ctx context.Context, in voxauth.PairIn) (voxauth.Paired, error) { ... },
//		OnPoll:   func(ctx context.Context, c *voxauth.Call) (voxauth.Poll, error) { ... },
//		OnAnswer: func(ctx context.Context, c *voxauth.Call) error { ... },
//	})
//	http.Handle("/api/vauth", vox) // адрес для программы
//
// --- ПОЛЯ Config ---
//
//	URL  — адрес, где висит обработчик; уходит в QR. https с настоящим сертификатом; http —
//	       если сертификата нет (сервер по IP): ответы сайта тогда не защищены от посредника
//	Pin  — сайт сам отдаёт https с самоподписанным сертификатом: PinOf(cert) уходит в QR,
//	       программа узнаёт сайт по ключу сертификата, а не по УЦ. Пусто — обычная проверка
//	Name — название проекта в программе, до 100 символов
//	Skew — допустимое расхождение часов устройства (5 минут)
//	Log  — куда писать ошибки обработчиков сайта (log.Printf)
//
// --- ЧТО ХРАНИТ САЙТ (как угодно) ---
//
//	токены привязки — token, user_id, хэш PIN, попытки, срок (10 минут), использован ли
//	привязки        — id, user_id, key (открытый ключ из pair), device, platform
//	вопросы         — Request из NewRequest() + user_id, статус, ответ, proof
//
// ────────────────────────────────────────────────────
// Обработчики (API для программы)
// ────────────────────────────────────────────────────
//
// Любой обработчик может вернуть *Error (ErrNotFound, BadPIN(...) и т.п.) — программа получит
// этот код. Другая ошибка (база упала) — в Log, наружу только bad_request и HTTP 500.
//
// Call — запрос программы, уже проверенный (подпись, время, привязка): Type, Pairing, Request и
// Button (answer), Link (revoke, extend), In — весь запрос, с полями, которых пакет не знает, и Proof.
//
//	Pairing(ctx, id) (*Pairing, error)            — ОБЯЗАТЕЛЬНО. Привязка по id: Key (как пришёл в pair)
//	                                                и Data — любые свои данные; нет — nil, nil.
//	                                                Эта привязка приходит в остальные обработчики (Call.Pairing)
//
//	OnPair(ctx, in) (Paired, error)               — привязать устройство. in: Token, PIN, Key, Device, Platform
//	                                                Сайт: найти токен, сверить PIN (PINOk), сохранить
//	                                                привязку с in.Key, пометить токен использованным.
//	                                                Вернуть Paired{ID: ...} | BadPIN(left) | ErrBadToken
//
//	OnPoll(ctx, c) (Poll, error)                  — что показать: Poll{Requests: ..., Links: ...}
//	                                                Requests — висящие вопросы (из NewRequest()),
//	                                                Links — список (необязательно, см. ниже)
//	                                                Можно задать Name и Comment — программа обновит их,
//	                                                Extra — свои поля ответа
//
//	OnAnswer(ctx, c) error                        — ответ (c.Request, c.Button). Сайт: найти вопрос пользователя
//	                                                этой привязки, проверить срок, статус, кнопку (Request.ButtonOK),
//	                                                сохранить ответ и c.Proof — первым ответом.
//	                                                Вернуть nil | ErrNotFound | ErrExpired | ErrDecided | ErrBadButton
//
//	OnRevoke(ctx, c) error                        — человек отозвал строку c.Link. ErrNotFound — строки нет
//
//	OnExtend(ctx, c) (time.Time, error)           — человек продлил строку c.Link. На сколько — решает сайт:
//	                                                сдвинуть срок у себя и вернуть новый. ErrNotFound — строки нет
//
//	OnCall(ctx, c) (map[string]any, error)        — любой другой запрос программы (её новые возможности):
//	                                                c.Type, c.In. Ответ уходит программе как есть (nil — ok).
//	                                                Нет обработчика — программа получит unsupported
//
//	OnUnpair(ctx, c) error                        — человек удалил проект в программе: удалить привязку
//
//	vox.ServeHTTP(w, r)                           — VoxAuth — это http.Handler: прочитать запрос, ответить JSON
//	vox.Handle(ctx, body, sig)                    — то же без HTTP, вернёт ответ для JSON (свой роутер, фреймворк).
//	                                                body — сырое тело, sig — заголовок X-VAuth-Signature
//
// ────────────────────────────────────────────────────
// Функции для сайта
// ────────────────────────────────────────────────────
//
// --- Привязка ---
//
//	Token()                                       — новый токен привязки (128 бит)
//	PIN()                                         — PIN из 6 цифр; хранить PINHash(pin)
//	PINHash(pin) / PINOk(pin, hash)               — хэш PIN и проверка (hash "" — PIN не нужен)
//	ID(prefix)                                    — случайный id: "pr_" для привязки, "rq_" для вопроса
//	PinOf(cert)                                   — отпечаток ключа самоподписанного сертификата для Config.Pin
//	vox.Start(token, comment, pin, bio)           — строка для QR и ручного ввода
//	                                                pin=true — программа спросит PIN (показать рядом с QR)
//	                                                bio=true — ответы с устройства только по отпечатку
//
// --- Вопросы ---
//
//	NewRequest(id, title, opts) (Request, error)  — вопрос в формате программы (проверен), хранить как есть
//	                                                (Request сериализуется в JSON и обратно).
//	                                                opts: Text, Fields [][2]string{{"IP", "1.2.3.4"}} (до 20),
//	                                                Buttons []Button{{ID: "allow", Label: "Пустить", Style: "primary"}} (1–3),
//	                                                TTL (180 с), Created (сейчас), Expires (Created + TTL),
//	                                                Extra — свои поля (до 4 КБ JSON)
//	                                                без Buttons — «Разрешить» (allow) и «Запретить» (deny)
//	r.ButtonOK(button)                            — есть ли такая кнопка у вопроса
//	r.Expired()                                   — истёк ли вопрос
//
// --- Список в программе ---
//
//	В OnPoll: Links: &voxauth.Links{Title: "Разрешённые IP", Action: "Отозвать", Extend: "Продлить",
//	                 Items: []voxauth.Link{{ID: "ip1", Title: "1.2.3.4", Text: "Москва", Expires: until}, ...}}
//	Expires — когда строка кончится: программа покажет таймер и сама уберёт строку по сроку.
//	Extend — надпись кнопки продления у строк со сроком; пусто — продлевать нельзя.
//	Пусто или nil — значка в программе нет. Лишнее обрезается: 100 строк, Title 200, Text 500,
//	ID до 128 (длиннее — строка пропускается). У списка и строк может быть Extra
//
// --- Доказательство ---
//
//	Proof{Body, Sig, Key, Pairing}: тело и подпись запроса, ключ и id привязки.
//	Хранить вместе с ответом (это JSON) — «кто и что нажал»
//	VerifyProof(proof)                            — проверить доказательство заново (bool)
//
// --- Ответы обработчиков ---
//
//	Paired{ID, Name, Comment}                     — успешная привязка (Name, Comment — необязательно)
//	BadPIN(left)                                  — неверный PIN, осталось попыток. 0 — сжечь токен и ErrBadToken
//	Коды: ErrBadToken, ErrNotFound, ErrExpired, ErrDecided, ErrBadButton, ErrUnsupported
//	В каждый ответ пакет сам кладёт now — часы сайта: по ним программа считает таймеры
//
// --- ПРИМЕР: вход с подтверждением ---
//
//	rq, err := voxauth.NewRequest(voxauth.ID("rq_"), "Вход в кабинет",
//		voxauth.RequestOptions{Fields: [][2]string{{"IP", ip}}})
//	db.SaveQuestion(ctx, userID, rq) // OnPoll отдаст его телефону
//	// страница ждёт, раз в 1–2 с спрашивает у сайта статус; OnAnswer сохранил кнопку — пускать при "allow"
//
// --- ПРИМЕР: разрешённый IP на час ---
//
//	OnExtend: func(ctx context.Context, c *voxauth.Call) (time.Time, error) {
//		until, ok := db.ExtendIP(ctx, userOf(c.Pairing), c.Link, time.Hour)
//		if !ok {
//			return time.Time{}, voxauth.ErrNotFound
//		}
//		return until, nil
//	},
package voxauth

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Error — код отказа для программы. Программа по нему решает, что делать: bad_token — попросит
// новый QR, not_found/expired/decided/bad_button — уберёт вопрос с экрана.
type Error struct {
	Code string
	Left int // только у bad_pin — сколько попыток осталось
}

func (e *Error) Error() string { return "voxauth: " + e.Code }

// Коды, которые возвращают обработчики сайта.
var (
	ErrBadToken    = &Error{Code: "bad_token"}   // токен неверный, использован или истёк
	ErrNotFound    = &Error{Code: "not_found"}   // вопроса или строки списка нет
	ErrExpired     = &Error{Code: "expired"}     // срок вопроса вышел
	ErrDecided     = &Error{Code: "decided"}     // уже ответили (с другого устройства)
	ErrBadButton   = &Error{Code: "bad_button"}  // такой кнопки у вопроса нет
	ErrUnsupported = &Error{Code: "unsupported"} // сайт такого запроса не знает — программа спрячет возможность
)

// BadPIN — неверный PIN; left программа покажет человеку («осталось 3 попытки»).
func BadPIN(left int) error { return &Error{Code: codeBadPIN, Left: max(0, left)} }

// Эти коды выставляет только сам пакет — сайту их возвращать незачем.
const (
	codeBadPIN       = "bad_pin"
	codeBadRequest   = "bad_request"   // неверные поля или старый ts
	codeBadSignature = "bad_signature" // подпись не сошлась
	codeUnpaired     = "unpaired"      // привязки нет — программа удалит проект у себя
)

const (
	sigHeader = "X-VAuth-Signature"
	// Запросы программы — короткий JSON; больше 64 КБ — не программа, не читаем
	maxBody = 65536
	// Свои поля одной записи (Extra) — до 4 КБ JSON
	maxExtra   = 4096
	defaultTTL = 180 * time.Second
	minTTL     = 10 * time.Second
	pinIter    = 100_000
)

var (
	// Кнопки, которые программа рисует, если у вопроса своих нет
	defaultButtons = []string{"allow", "deny"}
	styles         = []string{"primary", "danger", "normal"}
	platforms      = []string{"android", "ios", "windows", "macos", "linux"}

	// Поля, которые знает пакет: Extra их не перекрывает, чтобы не обойти проверки
	requestKeys = []string{"id", "title", "text", "fields", "buttons", "created", "expires", "biometric"}
	linkKeys    = []string{"id", "title", "text", "expires"}
	linksKeys   = []string{"title", "action", "extend", "items"}
	pollKeys    = []string{"requests", "links", "name", "comment", "now"}
)

// Config — настройка и обработчики сайта; пакет сам ничего не хранит.
type Config struct {
	URL  string        // адрес обработчика — уходит в QR, программа шлёт на него все запросы
	Pin  string        // отпечаток самоподписанного сертификата (PinOf), только с https; пусто — сертификат от УЦ
	Name string        // название проекта в программе
	Skew time.Duration // насколько часы устройства могут расходиться с сервером; 0 — 5 минут

	// Найти привязку по id. Нужен всегда: без открытого ключа привязки нельзя проверить подпись
	Pairing func(ctx context.Context, id string) (*Pairing, error)
	// Новое устройство сканировало QR
	OnPair func(ctx context.Context, in PairIn) (Paired, error)
	// Программа спрашивает вопросы (раз в 3 с, пока открыта)
	OnPoll func(ctx context.Context, c *Call) (Poll, error)
	// Человек нажал кнопку
	OnAnswer func(ctx context.Context, c *Call) error
	// Человек отозвал строку списка (сессию, IP)
	OnRevoke func(ctx context.Context, c *Call) error
	// Человек продлил строку списка: вернуть новый срок
	OnExtend func(ctx context.Context, c *Call) (time.Time, error)
	// Запрос программы, которого пакет не знает
	OnCall func(ctx context.Context, c *Call) (map[string]any, error)
	// Человек удалил проект в программе
	OnUnpair func(ctx context.Context, c *Call) error

	// Ошибки обработчиков сайта; nil — log.Printf
	Log func(error)
}

// VoxAuth — обработчик адреса для программы (http.Handler). После New не меняется — можно
// вызывать из разных горутин.
type VoxAuth struct{ c Config }

// Pairing — привязка, как её отдал сайт. ID пустой — подставится id из запроса.
type Pairing struct {
	ID   string
	Key  string // открытый ключ устройства — как пришёл в PairIn.Key
	Data any    // свои данные сайта: пользователь, строка из базы
}

// Call — запрос программы после проверки подписи, времени и привязки.
type Call struct {
	Type    string
	Pairing *Pairing
	Request string         // answer — id вопроса
	Button  string         // answer — нажатая кнопка
	Link    string         // revoke, extend и свои действия со строкой — id строки
	In      map[string]any // весь запрос: поля, которых пакет не знает, тоже здесь
	Proof   Proof
}

// PairIn — запрос привязки, поля устройства уже почищены.
type PairIn struct {
	Token    string
	PIN      string
	Key      string // сохранить в привязке — им проверяются все следующие запросы
	Device   string // до 100 символов
	Platform string // android, ios, windows, macos, linux или пусто
	In       map[string]any
}

// Paired — ответ OnPair при успехе. Name и Comment — если хотите сразу заменить то, что было в QR.
type Paired struct {
	ID      string // id привязки, до 128 символов
	Name    string
	Comment *string
}

// Poll — ответ OnPoll. Comment nil — не менять.
type Poll struct {
	Requests []Request
	Links    *Links
	Name     string
	Comment  *string
	Extra    map[string]any
}

// Request — вопрос в том виде, в каком его ждёт программа. Extra — свои поля: программа получит
// их рядом с остальными.
type Request struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Text    string         `json:"text,omitempty"`
	Fields  [][2]string    `json:"fields,omitempty"`
	Buttons []Button       `json:"buttons,omitempty"`
	Created int64          `json:"created"`
	Expires int64          `json:"expires"`
	Extra   map[string]any `json:"extra,omitempty"`
}

type Button struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Style string `json:"style"` // primary, danger, normal
}

// RequestOptions — необязательные поля NewRequest.
type RequestOptions struct {
	Text    string
	Fields  [][2]string
	Buttons []Button
	TTL     time.Duration // 0 — 180 с
	Created time.Time     // нулевое — сейчас
	Expires time.Time     // нулевое — Created + TTL
	Extra   map[string]any
}

// Links — список строк, которые человек может продлить или отозвать в программе.
type Links struct {
	Title  string         `json:"title,omitempty"`
	Action string         `json:"action,omitempty"` // кнопка отзыва; пусто — «Отменить»
	Extend string         `json:"extend,omitempty"` // кнопка продления у строк со сроком; пусто — нельзя
	Items  []Link         `json:"items"`
	Extra  map[string]any `json:"extra,omitempty"`
}

type Link struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Text    string         `json:"text,omitempty"`
	Expires time.Time      `json:"-"` // нулевое — бессрочно
	Extra   map[string]any `json:"extra,omitempty"`
}

// Proof — тело и подпись запроса с ключом: из них потом можно доказать, кто и что нажал.
type Proof struct {
	Body    string `json:"body"`
	Sig     string `json:"sig"`
	Key     string `json:"key"`
	Pairing string `json:"pairing,omitempty"`
}

// New — ошибки настройки сразу: с неверным URL программа не сможет привязаться, и лучше узнать
// это при запуске, а не по жалобам пользователей.
func New(c Config) (*VoxAuth, error) {
	c.Name = strings.TrimSpace(c.Name)
	if !urlOK(c.URL) {
		return nil, errors.New("voxauth: URL — https:// или http://")
	}
	if c.Pin != "" {
		raw, err := base64.RawURLEncoding.DecodeString(c.Pin)
		if err != nil || len(raw) != sha256.Size || !strings.HasPrefix(strings.ToLower(c.URL), "https://") {
			return nil, errors.New("voxauth: Pin — из PinOf и только с https://")
		}
	}
	if c.Name == "" || utf8.RuneCountInString(c.Name) > 100 {
		return nil, errors.New("voxauth: Name — от 1 до 100 символов")
	}
	if c.Pairing == nil {
		return nil, errors.New("voxauth: не задан обработчик Pairing")
	}
	if c.Skew <= 0 {
		c.Skew = 5 * time.Minute
	}
	if c.Log == nil {
		c.Log = func(err error) { log.Printf("voxauth: %v", err) }
	}
	return &VoxAuth{c: c}, nil
}

// ====== ПРИВЯЗКА ======

// Start — строка для QR: vauth1: + base64url(JSON). m=poll говорит программе «опрашивай сайт сам»,
// u — куда слать запросы, t — одноразовый токен, по которому сайт узнает пользователя в OnPair.
// PIN в строку не кладётся: его показывают отдельно, чтобы сфотографированного QR не хватило.
func (v *VoxAuth) Start(token, comment string, pin, bio bool) string {
	data := struct {
		V int      `json:"v"`
		M string   `json:"m"`
		N string   `json:"n"`
		U []string `json:"u"`
		T string   `json:"t"`
		C string   `json:"c,omitempty"`
		P bool     `json:"p,omitempty"`
		B bool     `json:"b,omitempty"`
		S string   `json:"s,omitempty"`
	}{1, "poll", v.c.Name, []string{v.c.URL}, token, cut(comment, 200), pin, bio, v.c.Pin}
	return "vauth1:" + base64.RawURLEncoding.EncodeToString(jsonBytes(data))
}

// PinOf — отпечаток для Config.Pin: base64url(SHA-256) открытого ключа сертификата. От ключа, а
// не от сертификата: перевыпуск на том же ключе (срок, другой IP) привязки не ломает, новый
// ключ — ломает, устройства придётся привязать заново.
func PinOf(cert *x509.Certificate) string {
	h := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return base64.RawURLEncoding.EncodeToString(h[:])
}

// Token — токен привязки: 128 бит из crypto/rand, base64url — безопасен в QR и JSON.
func Token() string {
	return base64.RawURLEncoding.EncodeToString(random(16))
}

// PIN из 6 цифр. С 5 попытками шанс угадать — 1 из 200 000.
func PIN() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(1_000_000))
	return fmt.Sprintf("%06d", n.Int64())
}

// PINHash — PIN хранить хэшем, как пароль: утечка базы не даёт привязать чужой токен.
// Формат: pbkdf2-sha256$итерации$соль$хэш.
func PINHash(pin string) string {
	salt := random(16)
	sum, _ := pbkdf2.Key(sha256.New, pin, salt, pinIter, 32)
	enc := base64.RawStdEncoding
	return "pbkdf2-sha256$" + strconv.Itoa(pinIter) + "$" + enc.EncodeToString(salt) + "$" + enc.EncodeToString(sum)
}

// PINOk — hash пустой: токен выдан без PIN (Start(..., pin: false)), проверять нечего.
// Пустой PIN при заданном хэше — сразу нет.
func PINOk(pin, hash string) bool {
	if hash == "" {
		return true
	}
	parts := strings.Split(hash, "$")
	if pin == "" || len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1 || iter > 10_000_000 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[2])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[3])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pin, salt, iter, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

// ID — случайный id привязки или вопроса. Случайный, а не автоинкремент: по id нельзя перебрать
// чужие привязки (хотя без ключа устройства подпись всё равно не сойдётся).
func ID(prefix string) string {
	return prefix + hex.EncodeToString(random(16))
}

// ====== ВОПРОСЫ ======

// NewRequest — вопрос в формате программы. Проверка здесь, при создании: ошибку в полях сайт
// увидит сразу, а не тем, что телефон молча не показал вопрос. Expires обязателен: по нему
// программа сама убирает вопрос, даже если сайт недоступен.
func NewRequest(id, title string, o RequestOptions) (Request, error) {
	r := Request{ID: id, Title: title, Text: o.Text, Fields: o.Fields, Buttons: o.Buttons, Extra: o.Extra,
		Created: time.Now().Unix()}
	if !o.Created.IsZero() {
		r.Created = o.Created.Unix()
	}
	if !o.Expires.IsZero() {
		r.Expires = o.Expires.Unix()
	} else {
		r.Expires = r.Created + int64(max(cmp.Or(o.TTL, defaultTTL), minTTL)/time.Second)
	}
	return r.check()
}

// ButtonOK — есть ли кнопка у вопроса. Проверять в OnAnswer обязательно: подпись доказывает, кто
// ответил, но не то, что такая кнопка вообще была.
func (r Request) ButtonOK(button string) bool {
	if len(r.Buttons) == 0 {
		return slices.Contains(defaultButtons, button)
	}
	return slices.ContainsFunc(r.Buttons, func(b Button) bool { return b.ID == button })
}

// Expired — поздний ответ не должен пропустить, когда страница уже показала отказ.
func (r Request) Expired() bool {
	return r.Expires <= time.Now().Unix()
}

// check — поля к пределам программы; id кнопки уникален: по нему сайт узнаёт, что нажали.
func (r Request) check() (Request, error) {
	r.Title = strings.TrimSpace(r.Title)
	if r.ID == "" || len(r.ID) > 128 {
		return r, errors.New("voxauth: id вопроса — от 1 до 128 символов")
	}
	if r.Title == "" || utf8.RuneCountInString(r.Title) > 200 {
		return r, errors.New("voxauth: title — от 1 до 200 символов")
	}
	if len(r.Fields) > 20 {
		return r, errors.New("voxauth: fields — до 20")
	}
	if len(r.Buttons) > 3 {
		return r, errors.New("voxauth: buttons — от 1 до 3")
	}
	if len(r.Extra) > 0 && !extraOK(r.Extra) {
		return r, errors.New("voxauth: Extra вопроса — до 4 КБ JSON")
	}
	if r.Created == 0 {
		r.Created = time.Now().Unix()
	}
	if r.Expires == 0 {
		r.Expires = r.Created + int64(defaultTTL/time.Second)
	}
	if len(r.Buttons) > 0 {
		buttons := make([]Button, 0, len(r.Buttons))
		seen := map[string]bool{}
		for _, b := range r.Buttons {
			b.Label = strings.TrimSpace(b.Label)
			if b.ID == "" || len(b.ID) > 64 || seen[b.ID] || b.Label == "" {
				return r, errors.New("voxauth: у кнопки нужны уникальный id (до 64) и label")
			}
			seen[b.ID] = true
			if !slices.Contains(styles, b.Style) {
				b.Style = "normal"
			}
			buttons = append(buttons, b)
		}
		r.Buttons = buttons
	}
	return r, nil
}

// ====== ДОКАЗАТЕЛЬСТВО ======

// VerifyProof — проверить сохранённый proof в любой момент (спор «я не нажимал»): закрытый ключ
// есть только на устройстве, значит подпись мог сделать только его владелец.
func VerifyProof(p Proof) bool {
	pub := publicKey(p.Key)
	return pub != nil && verify(pub, []byte(p.Body), p.Sig)
}

// ====== API ДЛЯ ПРОГРАММЫ ======

// ServeHTTP — всё за сайт: прочитать запрос, обработать, ответить JSON. Ошибка в обработчике сайта
// (база упала) — в Log, наружу только код: текст ошибки с путями и SQL не должен уйти на чужое
// устройство.
func (v *VoxAuth) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	status, out := http.StatusOK, fail(codeBadRequest)
	if r.Method != http.MethodPost {
		status = http.StatusMethodNotAllowed
	} else {
		// На байт больше предела — чтобы Handle увидел, что тело длиннее, а не обрезанный JSON
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err == nil {
			out, err = v.Handle(r.Context(), body, r.Header.Get(sigHeader))
			if err != nil {
				v.c.Log(err)
				status, out = http.StatusInternalServerError, fail(codeBadRequest)
			}
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store") // ответ — вопросы конкретного человека, кэшировать нельзя
	w.WriteHeader(status)
	w.Write(jsonBytes(out))
}

// incoming — поля запроса, которые знает пакет; остальные — в Call.In.
type incoming struct {
	Type     *string `json:"type"`
	TS       *int64  `json:"ts"`
	ID       string  `json:"id"`
	Token    string  `json:"token"`
	PIN      string  `json:"pin"`
	Key      string  `json:"key"`
	Device   string  `json:"device"`
	Platform string  `json:"platform"`
	Request  string  `json:"request"`
	Button   string  `json:"button"`
	Link     string  `json:"link"`
}

// Handle — ядро: то же, что ServeHTTP, но без чтения и вывода — для своего роутера или фреймворка.
// Ответ — отдать как JSON; ошибка — сбой обработчика сайта (ответить 500 и bad_request).
// now — часы сайта в каждом ответе: часы телефона могут уходить на минуты, а таймеры строк
// программа считает от этих.
func (v *VoxAuth) Handle(ctx context.Context, body []byte, sig string) (map[string]any, error) {
	out, err := v.route(ctx, body, sig)
	if out != nil {
		out["now"] = time.Now().Unix()
	}
	return out, err
}

// route — порядок шагов важен: обработчики сайта вызываются только для запроса с верной подписью,
// поэтому в них можно доверять полям запроса.
func (v *VoxAuth) route(ctx context.Context, body []byte, sig string) (map[string]any, error) {
	// 1. Тело как есть — подпись считается от этих байтов. Разобранный и собранный заново
	//    JSON мог бы отличаться пробелами или порядком полей, и подпись бы не сошлась
	if len(body) > maxBody {
		return fail(codeBadRequest), nil
	}
	var in incoming
	all, err := decodeMap(body)
	if err != nil || json.Unmarshal(body, &in) != nil || in.Type == nil || in.TS == nil {
		return fail(codeBadRequest), nil
	}
	typ := *in.Type

	// 2. Открытый ключ: у pair — из тела (привязки ещё нет; подпись им доказывает, что
	//    устройство владеет парным закрытым ключом), у остальных — сохранённый ключ привязки
	var p *Pairing
	key := in.Key
	if typ == "pair" {
		if key == "" || len(key) > 512 {
			return fail(codeBadRequest), nil
		}
	} else {
		if in.ID != "" {
			if p, err = v.c.Pairing(ctx, in.ID); err != nil {
				return nil, err
			}
		}
		if p == nil || p.Key == "" {
			return fail(codeUnpaired), nil
		}
		if p.ID == "" {
			p.ID = in.ID
		}
		key = p.Key
	}

	// 3. Подпись ECDSA P-256 SHA-256, DER в base64. Ключ — только EC P-256, как у программы:
	//    иначе доказательство ответа стоило бы столько, сколько самый слабый ключ
	pub := publicKey(key)
	if pub == nil && typ == "pair" {
		return fail(codeBadRequest), nil
	}
	if pub == nil || !verify(pub, body, sig) {
		return fail(codeBadSignature), nil
	}

	// 4. Время устройства: перехваченный старый запрос нельзя повторить позже
	skew := int64(v.c.Skew / time.Second)
	if d := time.Now().Unix() - *in.TS; d > skew || d < -skew {
		return fail(codeBadRequest), nil
	}

	// 5. Действие. Неизвестный тип — не ошибка: это новая возможность программы, её решает OnCall
	if typ == "pair" {
		return v.doPair(ctx, in, key, all)
	}
	c := &Call{Type: typ, Pairing: p, Request: in.Request, Button: in.Button, Link: in.Link, In: all,
		Proof: Proof{Body: string(body), Sig: sig, Key: key, Pairing: in.ID}}
	switch typ {
	case "poll":
		return v.doPoll(ctx, c)
	case "answer":
		return v.doAnswer(ctx, c)
	case "revoke":
		return v.doRevoke(ctx, c)
	case "extend":
		return v.doExtend(ctx, c)
	case "unpair":
		return v.doUnpair(ctx, c)
	}
	return v.doCall(ctx, c)
}

// doPair — пакет чистит поля устройства, сайт проверяет токен и PIN и сохраняет привязку.
// Нет OnPair — привязка на этом сайте выключена, любой токен неверный.
func (v *VoxAuth) doPair(ctx context.Context, in incoming, key string, all map[string]any) (map[string]any, error) {
	if v.c.OnPair == nil || in.Token == "" {
		return fail(ErrBadToken.Code), nil
	}
	platform := in.Platform
	if !slices.Contains(platforms, platform) {
		platform = ""
	}
	res, err := v.c.OnPair(ctx, PairIn{Token: in.Token, PIN: in.PIN, Key: key, Device: cut(in.Device, 100),
		Platform: platform, In: all})
	if err != nil {
		return refuse(err)
	}
	// Без id программа не сможет слать poll — это ошибка кода сайта, а не человека
	if res.ID == "" || len(res.ID) > 128 {
		return nil, errors.New("voxauth: OnPair вернул привязку без ID (до 128 символов)")
	}
	out := map[string]any{"id": res.ID, "name": cmp.Or(res.Name, v.c.Name)}
	if res.Comment != nil {
		out["comment"] = *res.Comment
	}
	return out, nil
}

// doPoll — всё, что вернул сайт, проходит через ту же проверку, что NewRequest: истёкшие и
// неверные вопросы отбрасываются здесь, чтобы один кривой вопрос в базе не ломал показ остальных.
func (v *VoxAuth) doPoll(ctx context.Context, c *Call) (map[string]any, error) {
	var res Poll
	if v.c.OnPoll != nil {
		var err error
		if res, err = v.c.OnPoll(ctx, c); err != nil {
			return refuse(err)
		}
	}
	// requests всегда, даже пустой: пропавший из списка вопрос программа убирает с экрана
	requests := make([]map[string]any, 0, len(res.Requests))
	for _, r := range res.Requests {
		if r.Expired() {
			continue
		}
		if r, err := r.check(); err == nil {
			requests = append(requests, flat(r, requestKeys))
		}
	}
	out := map[string]any{"requests": requests}
	if res.Name != "" {
		out["name"] = res.Name
	}
	if res.Comment != nil {
		out["comment"] = *res.Comment
	}
	if l := cleanLinks(res.Links); l != nil {
		out["links"] = l
	}
	if extraOK(res.Extra) {
		mergeExtra(out, res.Extra, pollKeys)
	}
	return out, nil
}

// doAnswer — что вопрос принадлежит пользователю этой привязки, не истёк и отвечен впервые —
// проверяет сайт: вопросы хранит он.
func (v *VoxAuth) doAnswer(ctx context.Context, c *Call) (map[string]any, error) {
	if c.Request == "" || c.Button == "" {
		return fail(codeBadRequest), nil
	}
	if v.c.OnAnswer == nil {
		return fail(ErrNotFound.Code), nil
	}
	if err := v.c.OnAnswer(ctx, c); err != nil {
		return refuse(err)
	}
	return ok(), nil
}

// doRevoke — отзыв строки списка; not_found — программа просто уберёт строку.
func (v *VoxAuth) doRevoke(ctx context.Context, c *Call) (map[string]any, error) {
	if v.c.OnRevoke == nil || c.Link == "" {
		return fail(ErrNotFound.Code), nil
	}
	if err := v.c.OnRevoke(ctx, c); err != nil {
		return refuse(err)
	}
	return ok(), nil
}

// doExtend — продление строки списка. Срок решает сайт и отвечает новым: программа сразу покажет
// его, не дожидаясь следующего poll.
func (v *VoxAuth) doExtend(ctx context.Context, c *Call) (map[string]any, error) {
	if v.c.OnExtend == nil || c.Link == "" {
		return fail(ErrNotFound.Code), nil
	}
	until, err := v.c.OnExtend(ctx, c)
	if err != nil {
		return refuse(err)
	}
	if until.IsZero() {
		return fail(ErrNotFound.Code), nil
	}
	return map[string]any{"ok": true, "expires": until.Unix()}, nil
}

// doCall — запрос, которого пакет не знает: подпись, привязка и время уже проверены, остальное —
// дело сайта. Так новые возможности программы работают без обновления пакета.
func (v *VoxAuth) doCall(ctx context.Context, c *Call) (map[string]any, error) {
	if v.c.OnCall == nil {
		return fail(ErrUnsupported.Code), nil
	}
	res, err := v.c.OnCall(ctx, c)
	if err != nil {
		return refuse(err)
	}
	if res == nil {
		return ok(), nil
	}
	return res, nil
}

// doUnpair — программа удаляет проект у себя в любом случае, поэтому ответ всегда ok.
func (v *VoxAuth) doUnpair(ctx context.Context, c *Call) (map[string]any, error) {
	if v.c.OnUnpair != nil {
		if err := v.c.OnUnpair(ctx, c); err != nil {
			return nil, err
		}
	}
	return ok(), nil
}

// cleanLinks — список к пределам программы. Программа отбрасывает строку, нарушающую пределы,
// поэтому длинное обрезается, а строки без id или с повтором id пропускаются.
func cleanLinks(l *Links) map[string]any {
	if l == nil || len(l.Items) == 0 {
		return nil
	}
	var items []map[string]any
	seen := map[string]bool{}
	for _, it := range l.Items {
		title := cut(it.Title, 200)
		if it.ID == "" || len(it.ID) > 128 || seen[it.ID] || title == "" {
			continue
		}
		seen[it.ID] = true
		row := map[string]any{"id": it.ID, "title": title}
		if text := cut(it.Text, 500); text != "" {
			row["text"] = text
		}
		if !it.Expires.IsZero() {
			row["expires"] = it.Expires.Unix()
		}
		if extraOK(it.Extra) {
			mergeExtra(row, it.Extra, linkKeys)
		}
		items = append(items, row)
		if len(items) == 100 {
			break
		}
	}
	if len(items) == 0 {
		return nil
	}
	out := map[string]any{"items": items}
	for k, s := range map[string]string{"title": l.Title, "action": l.Action, "extend": l.Extend} {
		if s = cut(s, 64); s != "" {
			out[k] = s
		}
	}
	if extraOK(l.Extra) {
		mergeExtra(out, l.Extra, linksKeys)
	}
	return out
}

// ====== ВСПОМОГАТЕЛЬНЫЕ ======

// flat — v в JSON-объект, его Extra — к остальным полям.
func flat(v any, known []string) map[string]any {
	m, _ := decodeMap(jsonBytes(v))
	extra, _ := m["extra"].(map[string]any)
	delete(m, "extra")
	mergeExtra(m, extra, known)
	return m
}

// mergeExtra — свои поля к m. Поля из known Extra не перекрывает, даже если их нет: иначе своё
// поле обошло бы проверки id, сроков и кнопок.
func mergeExtra(m, extra map[string]any, known []string) {
	for k, x := range extra {
		if _, set := m[k]; !set && !slices.Contains(known, k) {
			m[k] = x
		}
	}
}

func extraOK(extra map[string]any) bool {
	return len(extra) > 0 && len(jsonBytes(extra)) <= maxExtra
}

// decodeMap — JSON-объект; числа — json.Number, чтобы большие id и сроки не стали float.
func decodeMap(b []byte) (map[string]any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var m map[string]any
	if err := d.Decode(&m); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("voxauth: не объект")
	}
	return m, nil
}

// refuse — *Error сайта уходит программе кодом, остальное — сбой обработчика.
func refuse(err error) (map[string]any, error) {
	var e *Error
	if !errors.As(err, &e) {
		return nil, err
	}
	out := fail(e.Code)
	if e.Code == codeBadPIN {
		out["left"] = e.Left
	}
	return out, nil
}

func fail(code string) map[string]any { return map[string]any{"error": code} }

func ok() map[string]any { return map[string]any{"ok": true} }

// publicKey — ключ устройства: SPKI DER в обычном base64, только EC P-256.
func publicKey(b64 string) *ecdsa.PublicKey {
	der, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil
	}
	k, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil
	}
	pub, isEC := k.(*ecdsa.PublicKey)
	if !isEC || pub.Curve != elliptic.P256() {
		return nil
	}
	return pub
}

func verify(pub *ecdsa.PublicKey, body []byte, sigB64 string) bool {
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil || len(sig) == 0 {
		return false
	}
	sum := sha256.Sum256(body)
	return ecdsa.VerifyASN1(pub, sum[:], sig)
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

// jsonBytes — без экранирования <, >, &: строка QR и ответы короче, кириллица и так как есть.
func jsonBytes(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.Encode(v)
	return bytes.TrimRight(b.Bytes(), "\n")
}

// cut — обрезка по символам, а не байтам: иначе разрезало бы букву кириллицы пополам.
func cut(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// urlOK — https или http, как решил сайт. По https программа узнаёт сайт по настоящему
// сертификату. http — для сервера по IP без сертификата: запросы программы подписаны и ответ
// не подделать, но ответы сайта не защищены — посредник может показать чужой вопрос или скрыть
// настоящий.
func urlOK(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return scheme == "https" || scheme == "http"
}
