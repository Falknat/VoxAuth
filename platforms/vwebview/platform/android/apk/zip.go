// Package apk собирает и подписывает APK: zip с выравниванием и подписью схемы
// v2. Своя запись zip, а не archive/zip: Android требует точного положения
// данных в файле (выравнивание несжатых записей по 4 байта, resources.arsc и
// нативные .so), а стандартный писатель этим не управляет.
package apk

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"hash/crc32"
)

// Entry — файл внутри APK.
type Entry struct {
	Name string
	Data []byte
	// Store — без сжатия. Обязательно для resources.arsc и lib/*/*.so на
	// Android 11+ (их читают прямо из APK, они должны быть выровнены).
	Store bool
	// Align — выравнивание начала данных несжатой записи. 0 → 4; у .so → 4096.
	Align int
}

type centralEntry struct {
	name       []byte
	extra      []byte
	method     uint16
	crc        uint32
	compressed uint32
	size       uint32
	offset     uint32
}

// Zip собирает архив. Возвращает байты и смещение центрального каталога:
// подписи v2 оно нужно, чтобы вставить блок подписи перед ним.
func Zip(entries []Entry) (data []byte, cdOffset int) {
	buf := &bytes.Buffer{}
	le := binary.LittleEndian
	var central []centralEntry

	for _, e := range entries {
		method := uint16(8) // deflate
		payload := e.Data
		if e.Store {
			method = 0
		} else {
			var z bytes.Buffer
			fw, _ := flate.NewWriter(&z, flate.BestCompression)
			fw.Write(e.Data)
			fw.Close()
			payload = z.Bytes()
		}

		name := []byte(e.Name)
		offset := buf.Len()

		// Выравнивание: дополняем extra так, чтобы данные несжатой записи
		// начинались с кратного адреса.
		var extra []byte
		if e.Store {
			align := e.Align
			if align == 0 {
				align = 4
			}
			dataStart := offset + 30 + len(name)
			if pad := (align - dataStart%align) % align; pad > 0 {
				extra = make([]byte, pad)
			}
		}

		crc := crc32.ChecksumIEEE(e.Data)

		// Локальный заголовок.
		le2 := func(v uint16) { binary.Write(buf, le, v) }
		le4 := func(v uint32) { binary.Write(buf, le, v) }
		le4(0x04034b50)
		le2(20) // версия
		le2(0)  // флаги
		le2(method)
		le2(0) // время
		le2(0) // дата
		le4(crc)
		le4(uint32(len(payload)))
		le4(uint32(len(e.Data)))
		le2(uint16(len(name)))
		le2(uint16(len(extra)))
		buf.Write(name)
		buf.Write(extra)
		buf.Write(payload)

		central = append(central, centralEntry{
			name: name, extra: extra, method: method, crc: crc,
			compressed: uint32(len(payload)), size: uint32(len(e.Data)),
			offset: uint32(offset),
		})
	}

	cdStart := buf.Len()
	for _, c := range central {
		le2 := func(v uint16) { binary.Write(buf, le, v) }
		le4 := func(v uint32) { binary.Write(buf, le, v) }
		le4(0x02014b50)
		le2(20) // версия создателя
		le2(20) // версия для чтения
		le2(0)  // флаги
		le2(c.method)
		le2(0) // время
		le2(0) // дата
		le4(c.crc)
		le4(c.compressed)
		le4(c.size)
		le2(uint16(len(c.name)))
		le2(0) // extra в каталоге не повторяем
		le2(0) // комментарий
		le2(0) // номер диска
		le2(0) // внутренние атрибуты
		le4(0) // внешние атрибуты
		le4(c.offset)
		buf.Write(c.name)
	}
	cdEnd := buf.Len()

	// Конец центрального каталога.
	le2 := func(v uint16) { binary.Write(buf, le, v) }
	le4 := func(v uint32) { binary.Write(buf, le, v) }
	le4(0x06054b50)
	le2(0)
	le2(0)
	le2(uint16(len(central)))
	le2(uint16(len(central)))
	le4(uint32(cdEnd - cdStart))
	le4(uint32(cdStart))
	le2(0) // комментарий

	return buf.Bytes(), cdStart
}
