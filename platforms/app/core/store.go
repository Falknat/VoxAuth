package core

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"dbvox"
)

// Pairing — привязка к проекту, как её помнит устройство.
type Pairing struct {
	ID        string   `json:"id"`     // свой, локальный
	Remote    string   `json:"remote"` // pairing_id на сервере проекта
	Name      string   `json:"name"`   // имя проекта
	Label     string   `json:"label,omitempty"`
	Icon      string   `json:"icon,omitempty"` // своя иконка из набора страницы
	Comment   string   `json:"comment,omitempty"`
	URLs      []string `json:"urls"`
	Project   string   `json:"project"`  // открытый ключ проекта
	AuthKey   []byte   `json:"auth_key"` // закрытый ключ входа, PKCS8
	Alias     string   `json:"alias"`    // имя ключа в железе: ключ-замок биометрии (у старых привязок — ключ ответов)
	DeviceKey []byte   `json:"device_key,omitempty"` // закрытый ключ ответов, PKCS8; пусто — ключ в железе (старые привязки)
	DevicePub string   `json:"device_pub"`
	GatePub   string   `json:"gate_pub,omitempty"` // ключ-замок (Android): его подпись — подтверждение отпечатком
	Biometric bool     `json:"biometric,omitempty"`
	Created   int64    `json:"created"`
	Mode      string   `json:"mode,omitempty"` // protocol.ModePoll — простой режим: Project пуст, URLs — один адрес сайта
	Pin       string   `json:"pin,omitempty"`  // простой режим: отпечаток самоподписанного сертификата сайта (protocol.PinOf)
	Folder    string   `json:"folder,omitempty"` // своя папка (folders.go); "" — общий список
	Order     int      `json:"order,omitempty"`  // место в папке или общем списке; 0 — не задано
}

// identity — проект и привязка в нём: одну и ту же привязку дважды не принимаем.
func (p Pairing) identity() string { return pairIdentity(p.Mode, p.URLs, p.Project, p.Remote) }

func pairIdentity(mode string, urls []string, project, remote string) string {
	if mode == "" {
		return project + " " + remote
	}
	u := ""
	if len(urls) > 0 {
		u = urls[0]
	}
	return mode + " " + u + " " + remote
}

type store struct {
	db       *dbvox.DB
	pairings dbvox.Table[Pairing]
	folders  dbvox.Table[Folder]
}

// openStore — база в dir; значения шифруются ключом из файла db.key. Файл ключа закрыт protect
// (DPAPI, Связка ключей): база без него не читается, даже скопированная. protect == nil —
// ключ лежит как есть (Android: папка приложения и так закрыта от других).
func openStore(dir string, protect, unprotect func([]byte) ([]byte, error)) (*store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	key, err := dbKey(filepath.Join(dir, "db.key"), protect, unprotect)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	db, err := dbvox.Open(filepath.Join(dir, "vauth.vdb"), dbvox.Options{
		OnLocked: func(string) error { return errors.New("программа уже запущена") },
	})
	if err != nil {
		return nil, err
	}
	db.SetCipher(&dbvox.Cipher{
		Seal: func(_ string, plain []byte) ([]byte, error) {
			nonce := make([]byte, gcm.NonceSize())
			rand.Read(nonce)
			return gcm.Seal(nonce, nonce, plain, nil), nil
		},
		Open: func(sealed []byte) ([]byte, error) {
			if len(sealed) < gcm.NonceSize() {
				return nil, errors.New("запись испорчена")
			}
			n := gcm.NonceSize()
			return gcm.Open(nil, sealed[:n], sealed[n:], nil)
		},
	})
	return &store{
		db:       db,
		pairings: dbvox.NewTable[Pairing](db, "pairings").Key("id"),
		folders:  dbvox.NewTable[Folder](db, "folders").Key("id"),
	}, nil
}

func dbKey(file string, protect, unprotect func([]byte) ([]byte, error)) ([]byte, error) {
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		key := make([]byte, 32)
		rand.Read(key)
		out := key
		if protect != nil {
			if out, err = protect(key); err != nil {
				return nil, fmt.Errorf("ключ базы не защитить: %w", err)
			}
		}
		if err := os.WriteFile(file, out, 0o600); err != nil {
			return nil, err
		}
		return key, nil
	}
	if err != nil {
		return nil, err
	}
	if unprotect != nil {
		if raw, err = unprotect(raw); err != nil {
			return nil, fmt.Errorf("ключ базы не открыть (другой пользователь или компьютер?): %w", err)
		}
	}
	if len(raw) != 32 {
		return nil, errors.New("ключ базы испорчен")
	}
	return raw, nil
}

func (s *store) close() error { return s.db.Close() }

func (s *store) allPairings() ([]Pairing, error) {
	list, err := s.pairings.List()
	sort.Slice(list, func(i, j int) bool { return list[i].Created < list[j].Created })
	return list, err
}
