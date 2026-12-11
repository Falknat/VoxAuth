package protocol

import "encoding/json"

// Extra — поля, которых эта версия не знает. Проходят насквозь: проект кладёт в вопрос или
// список своё поле (у проекта — в "extra", на устройство — рядом с остальными), сервер и SDK его
// не трогают, новая программа показывает, старая не видит. Так новые возможности программы не
// требуют обновлять сервер и SDK у проектов.
type Extra map[string]json.RawMessage

// MaxExtra — предел своих полей одной записи, байт JSON.
const MaxExtra = 4 << 10

func (e Extra) Size() int {
	n := 0
	for k, v := range e {
		n += len(k) + len(v)
	}
	return n
}

// WithExtra — JSON полей v и полей e; поля из known e не перекрывает, даже пустые: своё поле не
// подменит id или срок в обход проверок.
func WithExtra(v any, e Extra, known ...string) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil || len(e) == 0 {
		return b, err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	for k, raw := range e {
		if _, set := m[k]; !set && !isKnown(k, known) {
			m[k] = raw
		}
	}
	return json.Marshal(m)
}

// SplitExtra — b в v и поля, которых среди known нет.
func SplitExtra(b []byte, v any, known ...string) (Extra, error) {
	if err := json.Unmarshal(b, v); err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	for _, k := range known {
		delete(m, k)
	}
	if len(m) == 0 {
		return nil, nil
	}
	return Extra(m), nil
}

func isKnown(k string, known []string) bool {
	for _, n := range known {
		if n == k {
			return true
		}
	}
	return false
}
