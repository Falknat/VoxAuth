package apk

// Таблица ресурсов (resources.arsc): по ней система находит иконку, значок
// уведомлений, тему окна и файлы xml по их идентификаторам. Таблица пишется
// под каждое приложение, поэтому цвет темы и состав файлов — его, а не
// прокладки. Одна конфигурация (по умолчанию) на всё: плотностей и языков у
// этих ресурсов нет.

import (
	"bytes"
	"encoding/binary"
	"sort"
	"unicode/utf16"
)

const (
	chunkTable    = 0x0002
	chunkPackage  = 0x0200
	chunkType     = 0x0201
	chunkTypeSpec = 0x0202

	packageID = 0x7f
)

// ResType — тип ресурсов (mipmap, drawable, xml, style) и его записи по порядку.
type ResType struct {
	Name    string
	Entries []ResEntry
}

// ResEntry — запись: файл в APK, простое значение или стиль.
type ResEntry struct {
	Name string
	// File — путь файла внутри APK (res/mipmap/ic_launcher_foreground.png).
	File string
	// Value — простое значение (цвет).
	Value *Value
	// Style — тема: родитель и значения атрибутов.
	Style *Style
}

// Style — значения стиля поверх родителя.
type Style struct {
	Parent uint32
	Items  map[uint32]Value
}

// ResID — идентификатор записи по номерам типа и записи (с нуля).
func ResID(typeIdx, entryIdx int) uint32 {
	return packageID<<24 | uint32(typeIdx+1)<<16 | uint32(entryIdx)
}

// Table собирает resources.arsc.
func Table(pkg string, types []ResType) []byte {
	global := newStringPool()
	typeNames := newStringPool()
	keys := newStringPool()
	for _, t := range types {
		typeNames.add(t.Name)
		for _, e := range t.Entries {
			keys.add(e.Name)
			if e.File != "" {
				global.add(e.File)
			}
		}
	}

	body := &bytes.Buffer{}
	for ti, t := range types {
		id := byte(ti + 1)

		writeChunkHeader(body, chunkTypeSpec, 16, uint32(16+4*len(t.Entries)))
		body.WriteByte(id)
		body.WriteByte(0)
		binary.Write(body, binary.LittleEndian, uint16(0))
		binary.Write(body, binary.LittleEndian, uint32(len(t.Entries)))
		for range t.Entries {
			binary.Write(body, binary.LittleEndian, uint32(0))
		}

		entries := &bytes.Buffer{}
		offsets := make([]uint32, 0, len(t.Entries))
		for _, e := range t.Entries {
			offsets = append(offsets, uint32(entries.Len()))
			writeEntry(entries, keys.add(e.Name), e, global)
		}
		const configSize = 64
		const headerSize = 20 + configSize
		start := headerSize + 4*len(offsets)
		writeChunkHeader(body, chunkType, headerSize, uint32(start+entries.Len()))
		body.WriteByte(id)
		body.WriteByte(0)
		binary.Write(body, binary.LittleEndian, uint16(0))
		binary.Write(body, binary.LittleEndian, uint32(len(offsets)))
		binary.Write(body, binary.LittleEndian, uint32(start))
		binary.Write(body, binary.LittleEndian, uint32(configSize))
		body.Write(make([]byte, configSize-4))
		for _, off := range offsets {
			binary.Write(body, binary.LittleEndian, off)
		}
		body.Write(entries.Bytes())
	}

	typePool := writeStringPool(typeNames)
	keyPool := writeStringPool(keys)

	const pkgHeader = 288
	pk := &bytes.Buffer{}
	writeChunkHeader(pk, chunkPackage, pkgHeader, uint32(pkgHeader+len(typePool)+len(keyPool)+body.Len()))
	binary.Write(pk, binary.LittleEndian, uint32(packageID))
	name := make([]uint16, 128)
	copy(name[:127], utf16.Encode([]rune(pkg)))
	binary.Write(pk, binary.LittleEndian, name)
	binary.Write(pk, binary.LittleEndian, uint32(pkgHeader))               // typeStrings
	binary.Write(pk, binary.LittleEndian, uint32(len(types)))              // lastPublicType
	binary.Write(pk, binary.LittleEndian, uint32(pkgHeader+len(typePool))) // keyStrings
	binary.Write(pk, binary.LittleEndian, uint32(len(keys.items)))         // lastPublicKey
	binary.Write(pk, binary.LittleEndian, uint32(0))                       // typeIdOffset
	pk.Write(typePool)
	pk.Write(keyPool)
	pk.Write(body.Bytes())

	globalPool := writeStringPool(global)
	out := &bytes.Buffer{}
	writeChunkHeader(out, chunkTable, 12, uint32(12+len(globalPool)+pk.Len()))
	binary.Write(out, binary.LittleEndian, uint32(1))
	out.Write(globalPool)
	out.Write(pk.Bytes())
	return out.Bytes()
}

func writeEntry(w *bytes.Buffer, key uint32, e ResEntry, global *stringPool) {
	if e.Style == nil {
		v := Value{kind: typeString, data: global.add(e.File)}
		if e.Value != nil {
			v = *e.Value
		}
		binary.Write(w, binary.LittleEndian, uint16(8))
		binary.Write(w, binary.LittleEndian, uint16(0))
		binary.Write(w, binary.LittleEndian, key)
		writeValue(w, v)
		return
	}
	// Значения стиля — по возрастанию идентификатора атрибута.
	attrs := make([]uint32, 0, len(e.Style.Items))
	for a := range e.Style.Items {
		attrs = append(attrs, a)
	}
	sort.Slice(attrs, func(i, j int) bool { return attrs[i] < attrs[j] })

	binary.Write(w, binary.LittleEndian, uint16(16))
	binary.Write(w, binary.LittleEndian, uint16(0x0001)) // FLAG_COMPLEX
	binary.Write(w, binary.LittleEndian, key)
	binary.Write(w, binary.LittleEndian, e.Style.Parent)
	binary.Write(w, binary.LittleEndian, uint32(len(attrs)))
	for _, a := range attrs {
		binary.Write(w, binary.LittleEndian, a)
		writeValue(w, e.Style.Items[a])
	}
}

func writeValue(w *bytes.Buffer, v Value) {
	binary.Write(w, binary.LittleEndian, uint16(8))
	w.WriteByte(0)
	w.WriteByte(v.kind)
	binary.Write(w, binary.LittleEndian, v.data)
}
