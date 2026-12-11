// Package store — то, что сервер хранит на диске: проекты (ключ подписи, ключ API), привязки и
// действия с устройств (отзыв, продление строк), пока проект их не забрал. Больше ничего: вопросы, ответы, токены
// привязки и сессии живут в памяти и пропадают при перезапуске. База — dbvox, файл data/vauth.vdb.
package store

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"time"

	"dbvox"
	"vauth/protocol"
)

// Project — проект на сервере. Ключ подписи закреплён в устройствах при привязке: потерять его —
// все устройства проекта перестанут доверять серверу, поэтому базу беречь при переносе.
type Project struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Key     []byte `json:"key"`     // закрытый ключ подписи, PKCS8
	APIKey  string `json:"api_key"` // Bearer-ключ API
	Webhook string `json:"webhook,omitempty"`
	Created int64  `json:"created"`
}

// Signer — закрытый ключ проекта.
func (p Project) Signer() (*ecdsa.PrivateKey, error) {
	k, err := x509.ParsePKCS8PrivateKey(p.Key)
	if err != nil {
		return nil, err
	}
	ek, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("store: ключ проекта — не ECDSA")
	}
	return ek, nil
}

// Pairing — привязка устройства. Секретов устройства здесь нет: только открытый ключ —
// утечка базы не даёт ответить от имени телефона.
type Pairing struct {
	ID        string `json:"id"`
	Project   string `json:"project"`
	Subject   string `json:"subject"`
	Comment   string `json:"comment,omitempty"`
	Name      string `json:"name"`     // имя устройства, задаёт программа
	Platform  string `json:"platform"` // android, windows, macos, linux, ios
	PubKey    string `json:"pub_key"`  // ключ ответов, SPKI DER base64
	AuthKey   string `json:"auth_key"` // ключ входа в сессию, SPKI DER base64
	Biometric bool   `json:"biometric,omitempty"`
	Created   int64  `json:"created"`
	// Links — список привязок от проекта (PUT /api/links): что показать на устройстве и что
	// устройство может отменить. nil — проект списка не задавал.
	Links *protocol.Links `json:"links,omitempty"`
}

// Action — действие с устройства (отзыв, продление строки списка привязок, новое действие
// программы), которое проект ещё не забрал (GET /api/actions → POST /api/actions/ack). Забрал —
// запись удаляется: истории нет.
type Action struct {
	ID        string          `json:"id"`
	Project   string          `json:"project"`
	Subject   string          `json:"subject"`
	Device    string          `json:"device"` // id привязки
	Name      string          `json:"name"`   // имя устройства на момент действия
	Platform  string          `json:"platform"`
	Type      string          `json:"type"`
	Link      *protocol.Link  `json:"link,omitempty"` // строка, как она была; nil — действие без строки
	Data      json.RawMessage `json:"data,omitempty"`
	DevicePub string          `json:"device_pub"`
	Message   string          `json:"message"` // protocol.ActionMessage
	Sig       string          `json:"sig"`
	Created   int64           `json:"created"`
}

// Store — база в папке данных.
type Store struct {
	db       *dbvox.DB
	projects dbvox.Table[Project]
	pairings dbvox.Table[Pairing]
	actions  dbvox.Table[Action]
}

const dbFile = "vauth.vdb"

// Open открывает базу на запись; второй процесс получит ошибку.
func Open(dir string) (*Store, error) {
	db, err := dbvox.Open(filepath.Join(dir, dbFile), dbvox.Options{
		OnLocked: func(string) error { return errors.New("store: база занята — сервер уже запущен") },
	})
	if err != nil {
		return nil, err
	}
	return wrap(db), nil
}

// OpenReadOnly — снимок базы без блокировки: работает при запущенном сервере. Нет базы — ошибка ФС.
func OpenReadOnly(dir string) (*Store, error) {
	db, err := dbvox.Open(filepath.Join(dir, dbFile), dbvox.Options{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	return wrap(db), nil
}

func wrap(db *dbvox.DB) *Store {
	return &Store{
		db:       db,
		projects: dbvox.NewTable[Project](db, "projects").Key("id"),
		pairings: dbvox.NewTable[Pairing](db, "pairings").Key("id"),
		actions:  dbvox.NewTable[Action](db, "actions").Key("id"),
	}
}

// Actions — все незабранные действия.
func (s *Store) Actions() ([]Action, error) { return s.actions.List() }

func (s *Store) PutAction(a *Action) error { return s.actions.Put(a.ID, *a) }

func (s *Store) DeleteAction(id string) error { return s.actions.Delete(id) }

func (s *Store) Close() error { return s.db.Close() }

// Projects — все проекты по дате создания.
func (s *Store) Projects() ([]Project, error) {
	list, err := s.projects.List()
	sort.Slice(list, func(i, j int) bool { return list[i].Created < list[j].Created })
	return list, err
}

func (s *Store) PutProject(p Project) error { return s.projects.Put(p.ID, p) }

// DeleteProject удаляет проект вместе с его привязками и незабранными действиями.
func (s *Store) DeleteProject(id string, pairings, actions []string) error {
	return s.db.Tx(func(tx *dbvox.Tx) error {
		pt := s.pairings.In(tx)
		for _, pid := range pairings {
			pt.Delete(pid)
		}
		at := s.actions.In(tx)
		for _, aid := range actions {
			at.Delete(aid)
		}
		s.projects.In(tx).Delete(id)
		return nil
	})
}

// Pairings — все привязки по id.
func (s *Store) Pairings() (map[string]*Pairing, error) {
	list, err := s.pairings.List()
	if err != nil {
		return nil, err
	}
	out := make(map[string]*Pairing, len(list))
	for i := range list {
		out[list[i].ID] = &list[i]
	}
	return out, nil
}

func (s *Store) PutPairing(p *Pairing) error { return s.pairings.Put(p.ID, *p) }

func (s *Store) DeletePairing(id string) error { return s.pairings.Delete(id) }

// NewProject — проект с новым ключом подписи и ключом API.
func NewProject(name string) (Project, error) {
	k, err := protocol.NewKey()
	if err != nil {
		return Project{}, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return Project{}, err
	}
	return Project{ID: newID(), Name: name, Key: der, APIKey: NewAPIKey(), Created: time.Now().Unix()}, nil
}

// NewAPIKey — 192 бита base64url.
func NewAPIKey() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}
