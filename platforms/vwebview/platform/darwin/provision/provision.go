// Package provision — профиль подписи Apple (.mobileprovision): CMS, внутри
// которого лежит XML-plist. Только стандартная библиотека.
//
// Нужен двум сторонам. Сборке — чтобы entitlements подписи совпали с тем, что
// разрешает профиль: среда APNs и get-task-allow у профиля разработки и у Ad
// Hoc/App Store разные, и расхождение iOS не установит. Приложению — чтобы
// знать, в какую среду APNs зарегистрирован его токен: пуш по токену
// песочницы на боевой сервер Apple не дойдёт.
package provision

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"strconv"
	"strings"
)

// Среды APNs (значение aps-environment).
const (
	APSDevelopment = "development"
	APSProduction  = "production"
)

// Profile — то, что из профиля нужно сборке и приложению.
type Profile struct {
	Name     string
	TeamID   string
	AppID    string // application-identifier: TEAMID.bundle (или TEAMID.*)
	Expires  string // ExpirationDate как есть (ISO 8601)
	// APSEnvironment — среда APNs, если профиль разрешает пуши; пусто — нет.
	APSEnvironment string
	// GetTaskAllow — профиль разработки: к приложению можно подключить
	// отладчик. У Ad Hoc и App Store — false, и подпись обязана сказать то же.
	GetTaskAllow bool
	// Entitlements — все права профиля как есть.
	Entitlements map[string]any
}

var errNoPlist = errors.New("provision: в профиле нет plist")

// Parse разбирает .mobileprovision. Подпись CMS не проверяется: профиль
// проверяет iOS при установке, а здесь из него только читают.
func Parse(data []byte) (Profile, error) {
	start := bytes.Index(data, []byte("<?xml"))
	end := bytes.Index(data, []byte("</plist>"))
	if start < 0 || end < start {
		return Profile{}, errNoPlist
	}
	v, err := decodePlist(data[start : end+len("</plist>")])
	if err != nil {
		return Profile{}, err
	}
	root, _ := v.(map[string]any)
	if root == nil {
		return Profile{}, errNoPlist
	}
	p := Profile{Name: str(root["Name"]), Expires: str(root["ExpirationDate"])}
	if teams, ok := root["TeamIdentifier"].([]any); ok && len(teams) > 0 {
		p.TeamID = str(teams[0])
	}
	if ent, ok := root["Entitlements"].(map[string]any); ok {
		p.Entitlements = ent
		p.AppID = str(ent["application-identifier"])
		p.APSEnvironment = str(ent["aps-environment"])
		p.GetTaskAllow, _ = ent["get-task-allow"].(bool)
	}
	return p, nil
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// decodePlist — XML-plist в значения Go: dict → map[string]any, array →
// []any, string и date → string, integer → int64, real → float64, true/false
// → bool, data → []byte.
func decodePlist(doc []byte) (any, error) {
	d := xml.NewDecoder(bytes.NewReader(doc))
	d.Strict = false
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, err
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local != "plist" {
			return decodeValue(d, se)
		}
	}
}

func decodeValue(d *xml.Decoder, se xml.StartElement) (any, error) {
	switch se.Name.Local {
	case "dict":
		out := map[string]any{}
		key := ""
		for {
			tok, err := d.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.StartElement:
				if t.Name.Local == "key" {
					if key, err = text(d); err != nil {
						return nil, err
					}
					continue
				}
				v, err := decodeValue(d, t)
				if err != nil {
					return nil, err
				}
				out[key] = v
			case xml.EndElement:
				return out, nil
			}
		}
	case "array":
		var out []any
		for {
			tok, err := d.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.StartElement:
				v, err := decodeValue(d, t)
				if err != nil {
					return nil, err
				}
				out = append(out, v)
			case xml.EndElement:
				return out, nil
			}
		}
	case "true", "false":
		if err := d.Skip(); err != nil {
			return nil, err
		}
		return se.Name.Local == "true", nil
	}
	s, err := text(d)
	if err != nil {
		return nil, err
	}
	switch se.Name.Local {
	case "integer":
		return strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	case "real":
		return strconv.ParseFloat(strings.TrimSpace(s), 64)
	case "data":
		return base64.StdEncoding.DecodeString(strings.Join(strings.Fields(s), ""))
	}
	return s, nil
}

// text — текст элемента до его конца.
func text(d *xml.Decoder) (string, error) {
	var b strings.Builder
	for {
		tok, err := d.Token()
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.CharData:
			b.Write(t)
		case xml.EndElement:
			return b.String(), nil
		}
	}
}
