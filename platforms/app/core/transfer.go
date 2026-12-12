package core

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"vauth/protocol"
	"vauth/qr"
)

// Перенос на другое устройство — без сервера: привязки с их ключами (входа и ответов) уходят в
// QR открытыми, другое устройство сохраняет их у себя под своей защитой. Для проектов это одно и
// то же устройство. Ключ-замок биометрии в железе не переносится — новое устройство заводит свой.
// Старые привязки, чей ключ ответов в железе (Keystore, Secure Enclave), перенести нельзя.

// TransferPrefix — начало QR переноса.
const TransferPrefix = "vauthx1:"

// transferPerCode — привязок в одном QR: больше — код мельчает и плохо читается камерой.
const transferPerCode = 2

// transferItem — привязка в QR. Закрытые ключи — сырые 32 байта P-256: короче PKCS8.
type transferItem struct {
	Remote    string   `json:"r"`
	Name      string   `json:"n"`
	Label     string   `json:"l,omitempty"`
	Icon      string   `json:"i,omitempty"`
	Comment   string   `json:"c,omitempty"`
	URLs      []string `json:"u"`
	Project   string   `json:"k"`
	AuthKey   []byte   `json:"a"`
	DeviceKey []byte   `json:"d"`
	Biometric bool     `json:"b,omitempty"`
	Mode      string   `json:"m,omitempty"`
	Pin       string   `json:"s,omitempty"`
}

func (it transferItem) identity() string { return pairIdentity(it.Mode, it.URLs, it.Project, it.Remote) }

// TransferInput — подтверждения страницы (Android, биометрия): по id привязки.
type TransferInput struct {
	Sigs map[string]TransferSig `json:"sigs"`
}

type TransferSig struct {
	Message string `json:"message"`
	Sig     string `json:"sig"`
}

// TransferFail — привязка, которую нельзя перенести (или принять).
type TransferFail struct {
	ID    string `json:"id,omitempty"`
	Name  string `json:"name"`
	Error string `json:"error"`
}

// TransferOutcome — подтвердить ещё одну привязку (Sign + Pairing) или готовые коды.
type TransferOutcome struct {
	Sign    *SignRequest   `json:"sign,omitempty"`
	Pairing string         `json:"pairing,omitempty"`
	Codes   []string       `json:"codes,omitempty"` // SVG
	Names   [][]string     `json:"names,omitempty"` // проекты в каждом коде
	Failed  []TransferFail `json:"failed,omitempty"`
}

var errNothing = errors.New("нет привязанных проектов")

// Transfer — QR переноса всех проектов. Биометрический проект отдаёт ключи только после
// отпечатка / Face ID: иначе перенос обходил бы подтверждение.
func (c *Core) Transfer(_ context.Context, in TransferInput) (*TransferOutcome, error) {
	c.mu.Lock()
	all := make([]Pairing, 0, len(c.links))
	for _, l := range c.links {
		l.mu.Lock()
		all = append(all, l.p)
		l.mu.Unlock()
	}
	c.mu.Unlock()
	if len(all) == 0 {
		return nil, errNothing
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Created < all[j].Created })

	out := &TransferOutcome{}
	var items []transferItem
	var names []string
	for _, p := range all {
		if p.Mode == modeDemo {
			out.Failed = append(out.Failed, TransferFail{ID: p.ID, Name: p.Title(), Error: T("тестовый проект не переносится — привяжите его заново")})
			continue
		}
		if len(p.DeviceKey) == 0 {
			out.Failed = append(out.Failed, TransferFail{ID: p.ID, Name: p.Title(), Error: T("ключ в железе телефона — привяжите проект на новом устройстве заново")})
			continue
		}
		if p.Biometric {
			msg := protocol.Message("vauth1-transfer", p.ID, p.DevicePub)
			s := in.Sigs[p.ID]
			_, ask, err := c.signAs(p, msg, fmt.Sprintf(T("Перенос «%s» на другое устройство"), p.Title()), s.Message, s.Sig, 0)
			if err != nil {
				return nil, err
			}
			if ask != nil {
				return &TransferOutcome{Sign: ask, Pairing: p.ID}, nil
			}
		}
		auth, err1 := rawKey(p.AuthKey)
		dev, err2 := rawKey(p.DeviceKey)
		if err1 != nil || err2 != nil {
			out.Failed = append(out.Failed, TransferFail{ID: p.ID, Name: p.Title(), Error: T("ключ испорчен")})
			continue
		}
		items = append(items, transferItem{Remote: p.Remote, Name: p.Name, Label: p.Label, Icon: p.Icon, Comment: p.Comment,
			URLs: p.URLs, Project: p.Project, AuthKey: auth, DeviceKey: dev, Biometric: p.Biometric, Mode: p.Mode, Pin: p.Pin})
		names = append(names, p.Title())
	}
	for i := 0; i < len(items); i += transferPerCode {
		end := min(i+transferPerCode, len(items))
		s, err := encodeTransfer(items[i:end])
		if err != nil {
			return nil, err
		}
		code, err := qr.Encode([]byte(s), qr.L)
		if err != nil {
			return nil, err
		}
		out.Codes = append(out.Codes, code.SVG())
		out.Names = append(out.Names, names[i:end])
	}
	return out, nil
}

// ImportInput — QR переноса; Gates — ключи-замки от страницы (Android, биометрия): по alias.
type ImportInput struct {
	String string            `json:"string"`
	Gates  map[string]string `json:"gates"`
}

// ImportGate — страница должна завести ключ-замок alias (vwebview.bio.enable) и прислать его.
type ImportGate struct {
	Alias string `json:"alias"`
	Name  string `json:"name"`
}

// ImportOutcome — нужны ключи-замки (Gates) или итог: принятые и не принятые.
type ImportOutcome struct {
	Gates  []ImportGate   `json:"gates,omitempty"`
	Added  []string       `json:"added,omitempty"`
	Failed []TransferFail `json:"failed,omitempty"`
}

// Import принимает привязки из QR переноса.
func (c *Core) Import(in ImportInput) (*ImportOutcome, error) {
	items, err := decodeTransfer(in.String)
	if err != nil {
		return nil, err
	}
	keys := c.opt.Keys
	c.mu.Lock()
	have := map[string]bool{}
	for _, l := range c.links {
		l.mu.Lock()
		have[l.p.identity()] = true
		l.mu.Unlock()
	}
	c.mu.Unlock()

	// alias постоянный для привязки: страница заводит ключ-замок до повторного запроса
	alias := func(it transferItem) string {
		h := sha256.Sum256([]byte(it.identity()))
		return "vauth." + hex.EncodeToString(h[:8])
	}
	title := func(it transferItem) string {
		if it.Label != "" {
			return it.Label
		}
		return it.Name
	}
	if keys.External() {
		var need []ImportGate
		for _, it := range items {
			if it.Biometric && !have[it.identity()] && in.Gates[alias(it)] == "" {
				need = append(need, ImportGate{Alias: alias(it), Name: title(it)})
			}
		}
		if len(need) > 0 {
			return &ImportOutcome{Gates: need}, nil
		}
	}

	out := &ImportOutcome{}
	for _, it := range items {
		fail := func(msg string) { out.Failed = append(out.Failed, TransferFail{Name: title(it), Error: T(msg)}) }
		if have[it.identity()] {
			fail("уже привязан")
			continue
		}
		switch it.Mode {
		case "":
			if _, err := protocol.DecodePublic(it.Project); err != nil || len(it.URLs) == 0 || it.Remote == "" {
				fail("данные испорчены")
				continue
			}
		case protocol.ModePoll:
			if len(it.URLs) != 1 || protocol.CheckPollURL(it.URLs[0]) != nil || protocol.CheckPin(it.URLs[0], it.Pin) != nil || it.Remote == "" {
				fail("данные испорчены")
				continue
			}
		default:
			fail("проект от новой версии vAuth — обновите программу")
			continue
		}
		authKey, _, err1 := pkcs8Key(it.AuthKey)
		devKey, devPub, err2 := pkcs8Key(it.DeviceKey)
		if err1 != nil || err2 != nil {
			fail("ключ испорчен")
			continue
		}
		p := Pairing{
			ID: "p" + randHex(6), Remote: it.Remote, Name: it.Name, Label: it.Label, Icon: it.Icon, Comment: it.Comment,
			URLs: it.URLs, Project: it.Project, AuthKey: authKey, Alias: alias(it), DeviceKey: devKey, DevicePub: devPub,
			Biometric: it.Biometric, Created: time.Now().Unix(), Mode: it.Mode, Pin: it.Pin,
		}
		if it.Biometric {
			if keys.External() {
				if _, err := protocol.DecodePublic(in.Gates[p.Alias]); err != nil {
					fail("ключ отпечатка не заведён")
					continue
				}
				p.GatePub = in.Gates[p.Alias]
			} else if _, _, err := keys.Create(p.Alias, true); err != nil {
				fail(err.Error())
				continue
			}
		}
		if err := c.st.pairings.Put(p.ID, p); err != nil {
			fail(err.Error())
			continue
		}
		have[it.identity()] = true
		c.startLink(p, nil)
		out.Added = append(out.Added, title(it))
	}
	c.changed()
	return out, nil
}

func encodeTransfer(items []transferItem) (string, error) {
	j, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	w, _ := flate.NewWriter(&buf, flate.BestCompression)
	w.Write(j)
	w.Close()
	return TransferPrefix + base64.RawURLEncoding.EncodeToString(buf.Bytes()), nil
}

func decodeTransfer(s string) ([]transferItem, error) {
	s = strings.Join(strings.Fields(s), "")
	if !strings.HasPrefix(s, TransferPrefix) {
		return nil, errors.New("это не код переноса vAuth")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s[len(TransferPrefix):], "="))
	if err != nil {
		return nil, errors.New("код переноса испорчен")
	}
	j, err := io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(raw)), 1<<20))
	if err != nil {
		return nil, errors.New("код переноса испорчен")
	}
	var items []transferItem
	if json.Unmarshal(j, &items) != nil || len(items) == 0 {
		return nil, errors.New("код переноса испорчен")
	}
	return items, nil
}

// rawKey — PKCS8 → сырые 32 байта закрытого ключа P-256.
func rawKey(der []byte) ([]byte, error) {
	k, err := parseSoft(der)
	if err != nil {
		return nil, err
	}
	return k.Bytes()
}

// pkcs8Key — сырые 32 байта → PKCS8 и открытый ключ (SPKI base64).
func pkcs8Key(raw []byte) ([]byte, string, error) {
	k, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return nil, "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, "", err
	}
	pub, err := protocol.EncodePublic(&k.PublicKey)
	return der, pub, err
}
