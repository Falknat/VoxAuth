package engine

import (
	"errors"
	"strings"

	"dbvox/internal/storage"
)

// Cipher — значения на диске зашифрованы: база держит в файле шифр, а индексы, Key, Serial,
// Unique и Secret видят открытый текст (шифруется при записи пакета, открывается при чтении).
// Зашифрованное значение в файле начинается с sealedMark — так его отличает чтение, имя
// коллекции ему не нужно. С кодеком, чьи значения могут начинаться с нуля, шифр не совместим
// (JSON — никогда). Шифр нужен с открытия базы: без него метка не смотрится и шифр отдаётся
// как есть.
type Cipher struct {
	// Seal — значение коллекции coll для файла; nil без ошибки — пишется открытым.
	Seal func(coll string, plain []byte) ([]byte, error)
	// Open — открытое значение из того, что вернул Seal.
	Open func(sealed []byte) ([]byte, error)
}

const sealedMark = 0

// ErrSealed — значение в файле зашифровано, а шифра нет (или он его не открыл).
var ErrSealed = errors.New("dbvox: запись зашифрована, ключа нет")

// SetCipher — шифр значений; nil — без шифра. Уже записанное не перешифровывается: старое
// открывается тем же Open, а переписать базу — прочитать и записать записи заново пакетом, затем
// Compact (иначе в файле остаются прежние версии).
func (d *DB) SetCipher(c *Cipher) {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cipher = c
}

// sealOps — значения пакета для файла (служебные коллекции — открыто). Возвращает открытые
// значения тех же операций: индексам и метаданным нужен открытый текст. Вызывающий держит wmu.
func (d *DB) sealOps(ops []storage.Op) ([][]byte, error) {
	c := d.cipher
	if c == nil || c.Seal == nil {
		return nil, nil
	}
	plain := make([][]byte, len(ops))
	for i, o := range ops {
		plain[i] = o.Val
		if o.Kind != storage.OpPut || strings.HasPrefix(o.Coll, reservedPrefix) {
			continue
		}
		s, err := c.Seal(o.Coll, o.Val)
		if err != nil {
			return nil, err
		}
		if s != nil {
			ops[i].Val = append([]byte{sealedMark}, s...)
		}
	}
	return plain, nil
}

// open — значение из файла: зашифрованное — открытым. Без шифра значения как есть: метку
// смотрим, только когда шифр задан. Вызывающий держит d.mu.
func (d *DB) open(b []byte) ([]byte, error) {
	c := d.cipher
	if c == nil || len(b) == 0 || b[0] != sealedMark {
		return b, nil
	}
	if c.Open == nil {
		return nil, ErrSealed
	}
	out, err := c.Open(b[1:])
	if err != nil {
		return nil, errors.Join(ErrSealed, err)
	}
	return out, nil
}
