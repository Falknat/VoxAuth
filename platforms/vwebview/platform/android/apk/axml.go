package apk

// Бинарный AndroidManifest.xml (формат AXML): Android читает манифест только
// в этом виде — дерево чанков со строковым пулом и картой ресурсов, не
// текстовый XML. Раскладка сверена с тем, что разбирает aapt2 dump xmltree.

import (
	"bytes"
	"encoding/binary"
	"sort"
	"unicode/utf16"
)

// Типы чанков ресурсного формата Android.
const (
	chunkStringPool   = 0x0001
	chunkXML          = 0x0003
	chunkResourceMap  = 0x0180
	chunkNamespaceBeg = 0x0100
	chunkNamespaceEnd = 0x0101
	chunkElementBeg   = 0x0102
	chunkElementEnd   = 0x0103
	chunkCDATA        = 0x0104
)

// Типы значений атрибутов (Res_value.dataType).
const (
	typeReference = 0x01
	typeString    = 0x03
	typeIntDec    = 0x10
	typeIntHex    = 0x11
	typeIntBool   = 0x12
	typeARGB8     = 0x1c
	typeRGB8      = 0x1d
)

const androidURI = "http://schemas.android.com/apk/res/android"

const noRef = 0xFFFFFFFF

// Value — значение атрибута. Ровно одно из полей задаёт его смысл.
type Value struct {
	kind uint8
	data uint32
	str  string // для kind == typeString: сырой текст
}

// Str — строковое значение.
func Str(s string) Value { return Value{kind: typeString, str: s} }

// Int — целое (десятичное в выводе).
func Int(v int) Value { return Value{kind: typeIntDec, data: uint32(v)} }

// Hex — целое (шестнадцатеричное в выводе): флаги вроде configChanges.
func Hex(v uint32) Value { return Value{kind: typeIntHex, data: v} }

// Bool — true/false.
func Bool(b bool) Value {
	var d uint32
	if b {
		d = 0xFFFFFFFF
	}
	return Value{kind: typeIntBool, data: d}
}

// Ref — ссылка на ресурс (@android:style/..., @mipmap/...).
func Ref(id uint32) Value { return Value{kind: typeReference, data: id} }

// Color — цвет 0xAARRGGBB.
func Color(argb uint32) Value {
	if argb>>24 == 0xFF {
		return Value{kind: typeRGB8, data: argb}
	}
	return Value{kind: typeARGB8, data: argb}
}

// Attr — атрибут элемента. ResID — идентификатор ресурса для атрибутов из
// пространства android (0 у обычных, как package у manifest).
type Attr struct {
	Android bool
	Name    string
	ResID   uint32
	Value   Value
}

// Node — элемент дерева манифеста.
type Node struct {
	Name  string
	Attrs []Attr
	Kids  []*Node
	// Text — текст внутри элемента (<domain>example.com</domain>).
	Text string
}

// Child добавляет вложенный элемент и возвращает его.
func (n *Node) Child(name string) *Node {
	kid := &Node{Name: name}
	n.Kids = append(n.Kids, kid)
	return kid
}

// Set добавляет атрибут из пространства android с идентификатором ресурса.
func (n *Node) Set(name string, id uint32, v Value) *Node {
	n.Attrs = append(n.Attrs, Attr{Android: true, Name: name, ResID: id, Value: v})
	return n
}

// SetPlain добавляет атрибут без пространства имён (package, platformBuild*).
func (n *Node) SetPlain(name string, v Value) *Node {
	n.Attrs = append(n.Attrs, Attr{Name: name, Value: v})
	return n
}

// строковый пул с резервом под атрибуты-ресурсы в начале.
type stringPool struct {
	items   []string
	index   map[string]int
	resMap  []uint32 // идентификаторы ресурсов для первых len(resMap) строк
	usesRes bool
}

func newStringPool() *stringPool {
	return &stringPool{index: map[string]int{}}
}

// reserveAttr кладёт имя атрибута-ресурса в начало пула, параллельно карте
// ресурсов. Android сопоставляет имя атрибута с идентификатором по индексу,
// поэтому такие строки обязаны идти первыми и в том же порядке, что и карта.
func (p *stringPool) reserveAttr(name string, id uint32) {
	if _, ok := p.index[name]; ok {
		return
	}
	p.index[name] = len(p.items)
	p.items = append(p.items, name)
	p.resMap = append(p.resMap, id)
}

func (p *stringPool) add(s string) uint32 {
	if i, ok := p.index[s]; ok {
		return uint32(i)
	}
	i := len(p.items)
	p.index[s] = i
	p.items = append(p.items, s)
	return uint32(i)
}

func (p *stringPool) ref(s string) uint32 { return p.add(s) }

// Marshal собирает дерево в байты AXML.
func Marshal(root *Node) []byte {
	pool := newStringPool()

	// Сначала — все имена атрибутов-ресурсов, в порядке обхода: их индексы
	// должны совпасть с картой ресурсов.
	var collect func(n *Node)
	collect = func(n *Node) {
		for _, a := range n.Attrs {
			if a.ResID != 0 {
				pool.reserveAttr(a.Name, a.ResID)
			}
		}
		for _, k := range n.Kids {
			collect(k)
		}
	}
	collect(root)

	// Пространство android — если его хоть кто-то использует.
	usesAndroid := false
	var scan func(n *Node)
	scan = func(n *Node) {
		for _, a := range n.Attrs {
			if a.Android {
				usesAndroid = true
			}
		}
		for _, k := range n.Kids {
			scan(k)
		}
	}
	scan(root)

	var androidPrefix, androidURIRef uint32
	if usesAndroid {
		androidPrefix = pool.ref("android")
		androidURIRef = pool.ref(androidURI)
	}

	body := &bytes.Buffer{}
	if usesAndroid {
		writeNamespace(body, chunkNamespaceBeg, androidPrefix, androidURIRef)
	}
	writeNode(body, pool, root, usesAndroid, androidURIRef)
	if usesAndroid {
		writeNamespace(body, chunkNamespaceEnd, androidPrefix, androidURIRef)
	}

	poolChunk := writeStringPool(pool)
	resMapChunk := writeResourceMap(pool)

	inner := len(poolChunk) + len(resMapChunk) + body.Len()
	out := &bytes.Buffer{}
	writeChunkHeader(out, chunkXML, 8, uint32(8+inner))
	out.Write(poolChunk)
	out.Write(resMapChunk)
	out.Write(body.Bytes())
	return out.Bytes()
}

func writeChunkHeader(w *bytes.Buffer, typ, headerSize uint16, size uint32) {
	binary.Write(w, binary.LittleEndian, typ)
	binary.Write(w, binary.LittleEndian, headerSize)
	binary.Write(w, binary.LittleEndian, size)
}

func writeStringPool(p *stringPool) []byte {
	// Данные строк: UTF-16LE, длина в символах, нулевой терминатор.
	data := &bytes.Buffer{}
	offsets := make([]uint32, len(p.items))
	for i, s := range p.items {
		offsets[i] = uint32(data.Len())
		u := utf16.Encode([]rune(s))
		writeStrLen16(data, len(u))
		for _, c := range u {
			binary.Write(data, binary.LittleEndian, c)
		}
		binary.Write(data, binary.LittleEndian, uint16(0))
	}
	for data.Len()%4 != 0 {
		data.WriteByte(0)
	}

	const headerSize = 28
	stringsStart := headerSize + len(offsets)*4
	size := stringsStart + data.Len()

	w := &bytes.Buffer{}
	writeChunkHeader(w, chunkStringPool, headerSize, uint32(size))
	binary.Write(w, binary.LittleEndian, uint32(len(p.items))) // stringCount
	binary.Write(w, binary.LittleEndian, uint32(0))            // styleCount
	binary.Write(w, binary.LittleEndian, uint32(0))            // flags: UTF-16, не сортирован
	binary.Write(w, binary.LittleEndian, uint32(stringsStart)) // stringsStart
	binary.Write(w, binary.LittleEndian, uint32(0))            // stylesStart
	for _, off := range offsets {
		binary.Write(w, binary.LittleEndian, off)
	}
	w.Write(data.Bytes())
	return w.Bytes()
}

// writeStrLen16 — длина строки UTF-16. Для длинных строк (>0x7FFF) формат
// двухсловный; в манифесте таких нет.
func writeStrLen16(w *bytes.Buffer, n int) {
	binary.Write(w, binary.LittleEndian, uint16(n))
}

func writeResourceMap(p *stringPool) []byte {
	if len(p.resMap) == 0 {
		return nil
	}
	size := 8 + len(p.resMap)*4
	w := &bytes.Buffer{}
	writeChunkHeader(w, chunkResourceMap, 8, uint32(size))
	for _, id := range p.resMap {
		binary.Write(w, binary.LittleEndian, id)
	}
	return w.Bytes()
}

func writeNamespace(w *bytes.Buffer, typ uint16, prefix, uri uint32) {
	writeChunkHeader(w, typ, 16, 24)
	binary.Write(w, binary.LittleEndian, uint32(1))     // lineNumber
	binary.Write(w, binary.LittleEndian, uint32(noRef)) // comment
	binary.Write(w, binary.LittleEndian, prefix)
	binary.Write(w, binary.LittleEndian, uri)
}

// sortedAttrs — атрибуты в порядке, которого ждёт Android: с идентификатором
// ресурса — первыми и по возрастанию, остальные — по имени. Система разбирает
// атрибуты элемента слиянием с отсортированным списком своих, и атрибут,
// стоящий не на месте, молча пропускается (так терялась тема окна).
func sortedAttrs(attrs []Attr) []Attr {
	out := append([]Attr(nil), attrs...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.ResID != 0 && b.ResID != 0:
			return a.ResID < b.ResID
		case a.ResID != 0:
			return true
		case b.ResID != 0:
			return false
		}
		return a.Name < b.Name
	})
	return out
}

func writeNode(w *bytes.Buffer, p *stringPool, n *Node, usesAndroid bool, androidURIRef uint32) {
	nameRef := p.ref(n.Name)

	attrs := &bytes.Buffer{}
	for _, a := range sortedAttrs(n.Attrs) {
		var ns uint32 = noRef
		if a.Android {
			ns = androidURIRef
		}
		nameIdx := p.ref(a.Name)

		rawValue := uint32(noRef)
		data := a.Value.data
		if a.Value.kind == typeString {
			s := p.ref(a.Value.str)
			rawValue = s
			data = s
		}
		binary.Write(attrs, binary.LittleEndian, ns)
		binary.Write(attrs, binary.LittleEndian, nameIdx)
		binary.Write(attrs, binary.LittleEndian, rawValue)
		binary.Write(attrs, binary.LittleEndian, uint16(8)) // размер Res_value
		attrs.WriteByte(0)                                  // res0
		attrs.WriteByte(a.Value.kind)
		binary.Write(attrs, binary.LittleEndian, data)
	}

	const headerSize = 16
	size := headerSize + 8 /*ns+name*/ + 2*6 /*поля атрибутов*/ + attrs.Len()
	writeChunkHeader(w, chunkElementBeg, headerSize, uint32(size))
	binary.Write(w, binary.LittleEndian, uint32(1))     // lineNumber
	binary.Write(w, binary.LittleEndian, uint32(noRef)) // comment
	binary.Write(w, binary.LittleEndian, uint32(noRef)) // ns
	binary.Write(w, binary.LittleEndian, nameRef)
	binary.Write(w, binary.LittleEndian, uint16(20))           // attributeStart
	binary.Write(w, binary.LittleEndian, uint16(20))           // attributeSize
	binary.Write(w, binary.LittleEndian, uint16(len(n.Attrs))) // attributeCount
	binary.Write(w, binary.LittleEndian, uint16(0))            // idIndex
	binary.Write(w, binary.LittleEndian, uint16(0))            // classIndex
	binary.Write(w, binary.LittleEndian, uint16(0))            // styleIndex
	w.Write(attrs.Bytes())

	if n.Text != "" {
		writeChunkHeader(w, chunkCDATA, 16, 28)
		binary.Write(w, binary.LittleEndian, uint32(1))     // lineNumber
		binary.Write(w, binary.LittleEndian, uint32(noRef)) // comment
		binary.Write(w, binary.LittleEndian, p.ref(n.Text)) // data
		binary.Write(w, binary.LittleEndian, uint16(8))     // typedData: пустой
		w.WriteByte(0)
		w.WriteByte(0)
		binary.Write(w, binary.LittleEndian, uint32(0))
	}

	for _, k := range n.Kids {
		writeNode(w, p, k, usesAndroid, androidURIRef)
	}

	// Конец элемента.
	writeChunkHeader(w, chunkElementEnd, 16, 24)
	binary.Write(w, binary.LittleEndian, uint32(1))     // lineNumber
	binary.Write(w, binary.LittleEndian, uint32(noRef)) // comment
	binary.Write(w, binary.LittleEndian, uint32(noRef)) // ns
	binary.Write(w, binary.LittleEndian, nameRef)
}
