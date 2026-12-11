package macapp

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/draw"
	"sort"
)

// Assets.car — скомпилированный каталог ресурсов (формат CoreUI 970, Xcode 26).
// App Store берёт иконку приложения только из него: без каталога сборку
// отклоняют (ITMS-90022, 90023, 91111), даже если PNG лежат в бандле.
//
// Пишем то же, что actool для иконки одним размером: мастер 1024×1024 дважды —
// для iPhone и для iPad — и по записи-указателю размеров на каждый. Маленькие
// размеры остаются PNG в корне бандла.
//
// Раскладка повторяет AssetKit (github.com/xtool-org/AssetKit, MIT) с правками,
// без которых App Store Connect не принимает каталог: длина ключа в заголовке
// дерева, копия ключей в листе и строки пикселей, выровненные до 32 байт.

const (
	carIconName       = "AppIcon"
	carIconIdentifier = 6849 // NameIdentifier, который actool даёт «AppIcon»
	carElementBitmap  = 85
	carPartAppIcon    = 220
	carPartIconSizes  = 218
	carIdiomPhone     = 1
	carIdiomPad       = 2
	carMasterSize     = 1024
	carMasterIndex    = 1 // Dimension2: номер размера внутри набора иконок
)

// Атрибуты ключа рендишена в порядке KEYFORMAT (CoreUI 970, десять атрибутов).
var carKeyFormat = []uint32{
	7,  // appearance
	13, // localization
	12, // scale
	15, // idiom
	16, // subtype
	9,  // dimension2
	8,  // dimension1
	17, // identifier
	1,  // element
	2,  // part
}

type carKey struct {
	scale, idiom, dimension2, part uint16
}

func (k carKey) encode() []byte {
	w := &carBuf{}
	for _, v := range []uint16{0, 0, k.scale, k.idiom, 0, k.dimension2, 0, carIconIdentifier, carElementBitmap, k.part} {
		w.le16(v)
	}
	return w.Bytes()
}

// appIconCar собирает Assets.car с иконкой; master — непрозрачный квадрат.
func appIconCar(master image.Image, minimum string) []byte {
	pixels := carPixels(resize(master, carMasterSize))
	var renditions []carEntry
	for _, idiom := range []uint16{carIdiomPhone, carIdiomPad} {
		renditions = append(renditions,
			carEntry{
				key:   carKey{scale: 1, idiom: idiom, dimension2: carMasterIndex, part: carPartAppIcon}.encode(),
				value: carBitmap("AppIcon.png", carMasterSize, pixels),
			},
			carEntry{
				key:   carKey{scale: 1, idiom: idiom, part: carPartIconSizes}.encode(),
				value: carIconSizes(carIconName, carMasterSize, carMasterIndex),
			},
		)
	}

	bom := &bomWriter{}
	bom.variable("CARHEADER", bom.add(carHeader(uint32(len(renditions)))))
	bom.variable("RENDITIONS", bom.tree(renditions))
	bom.variable("FACETKEYS", bom.tree([]carEntry{{key: []byte(carIconName), value: carFacet()}}))
	bom.variable("APPEARANCEKEYS", bom.tree([]carEntry{{key: []byte("UIAppearanceAny"), value: []byte{0, 0}}}))
	bom.variable("KEYFORMAT", bom.add(carKeyFormatBlock()))
	bom.variable("EXTENDED_METADATA", bom.add(carMetadata(minimum)))
	bom.variable("BITMAPKEYS", bom.inlineTree(carIconIdentifier, carBitmapKeys(), 1024))
	return bom.finish()
}

// carPixels — BGRA с предумноженной альфой, строки по 32 байта.
func carPixels(img *image.NRGBA) []byte {
	b := img.Bounds()
	stride := carRowBytes(b.Dx())
	out := make([]byte, stride*b.Dy())
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			p := img.Pix[y*img.Stride+x*4:]
			a := uint32(p[3])
			o := out[y*stride+x*4:]
			o[0] = byte((uint32(p[2])*a + 127) / 255)
			o[1] = byte((uint32(p[1])*a + 127) / 255)
			o[2] = byte((uint32(p[0])*a + 127) / 255)
			o[3] = p[3]
		}
	}
	return out
}

func carRowBytes(width int) int { return (width*4 + 31) &^ 31 }

// carOpaque кладёт картинку на белый фон: иконке App Store альфа-канал нельзя.
func carOpaque(src image.Image) *image.NRGBA {
	b := src.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(out, out.Bounds(), src, b.Min, draw.Over)
	return out
}

// ====== блоки CAR ======

func carHeader(renditions uint32) []byte {
	w := &carBuf{}
	w.WriteString("RATC")
	w.le32(970) // coreuiVersion
	w.le32(17)  // storageVersion
	w.le32(0)   // timestamp
	w.le32(renditions)
	w.padded("@(#)PROGRAM:CoreUI  PROJECT:CoreUI-970.1", 128)
	w.padded("vwebview", 256)
	w.Write(make([]byte, 16)) // uuid
	w.le32(0)                 // associatedChecksum
	w.le32(2)                 // schemaVersion
	w.le32(1)                 // colorSpaceID: sRGB
	w.le32(2)                 // keySemantics
	return w.Bytes()
}

func carMetadata(minimum string) []byte {
	w := &carBuf{}
	w.WriteString("META")
	w.Write(make([]byte, 252))
	for _, s := range []string{minimum, "ios", "vwebview"} {
		w.Write(make([]byte, 4))
		w.padded(s, 252)
	}
	w.Write(make([]byte, 4))
	return w.Bytes()
}

func carKeyFormatBlock() []byte {
	w := &carBuf{}
	w.WriteString("tmfk")
	w.le32(0)
	w.le32(uint32(len(carKeyFormat)))
	for _, a := range carKeyFormat {
		w.le32(a)
	}
	return w.Bytes()
}

func carFacet() []byte {
	w := &carBuf{}
	w.le16(0) // cursorHotSpot
	w.le16(0)
	w.le16(3)
	w.le16(1)
	w.le16(carElementBitmap)
	w.le16(2)
	w.le16(carPartAppIcon)
	w.le16(17)
	w.le16(carIconIdentifier)
	return w.Bytes()
}

// carBitmapKeys — описание набора иконок: идиомы iPhone и iPad, размеры 0 и 1.
func carBitmapKeys() []byte {
	w := &carBuf{}
	n := uint32(len(carKeyFormat))
	for _, v := range []uint32{1, 0, n*4 + 4, n, 0xffffffff, 1, 0x0e} {
		w.le32(v)
	}
	w.le32(1<<carIdiomPhone | 1<<carIdiomPad)
	w.le16(1)
	w.le16(1)
	w.le32(1 | 1<<carMasterIndex)
	w.le32(1) // dimension1 — всегда 0
	w.le32(0xffffffff)
	w.le32(0xffffffff)
	w.le32(0xffffffff)
	return w.Bytes()
}

// csiHeader — 184-байтный заголовок рендишена.
func csiHeader(flags, width, height, scale, pixelFormat, colorSpace uint32, layout uint16, name string, tvl, body int) []byte {
	w := &carBuf{}
	w.WriteString("ISTC")
	w.le32(1)
	w.le32(flags)
	w.le32(width)
	w.le32(height)
	w.le32(scale)
	w.le32(pixelFormat)
	w.le32(colorSpace)
	w.le32(0) // modtime
	w.le16(layout)
	w.le16(0)
	w.padded(name, 128)
	w.le32(uint32(tvl))
	w.le32(1) // bitmapCount
	w.le32(0)
	w.le32(uint32(body))
	return w.Bytes()
}

func carBitmap(name string, size int, pixels []byte) []byte {
	s := uint32(size)
	tvl := &carBuf{}
	for _, v := range []uint32{1001, 20, 1, 0, 0, s, s} { // описание картинки
		tvl.le32(v)
	}
	for _, v := range []uint32{1003, 28, 1, 0, 0, 0, 0, s, s} { // прямоугольник
		tvl.le32(v)
	}
	for _, v := range []uint32{1004, 8, 0, 0x3f800000} { // срез и масштаб 1.0
		tvl.le32(v)
	}
	for _, v := range []uint32{1006, 4, 1, 1007, 4, uint32(carRowBytes(size))} {
		tvl.le32(v)
	}

	body := &carBuf{}
	body.WriteString("MLEC")
	body.le32(3) // непрозрачная картинка иконки
	body.le32(4) // LZFSE
	body.le32(1) // один кусок на все строки
	chunk := lzfseStored(pixels)
	body.WriteString("KCBC")
	body.Write(make([]byte, 8))
	body.le32(s)
	body.le32(uint32(len(chunk)))
	body.Write(chunk)

	const argb = 0x41524742 // 'ARGB'
	h := csiHeader(0, s, s, 100, argb, 1, 12, name, tvl.Len(), body.Len())
	return append(append(h, tvl.Bytes()...), body.Bytes()...)
}

// carIconSizes — запись-указатель: какие размеры есть у набора иконок.
func carIconSizes(name string, points, index uint32) []byte {
	tvl := &carBuf{}
	for _, v := range []uint32{1004, 8, 0, 0, 1006, 4, 1} {
		tvl.le32(v)
	}
	body := &carBuf{}
	body.WriteString("SISM")
	body.le32(1)
	body.le32(1)
	body.le32(points)
	body.le32(points)
	body.le32(index)
	h := csiHeader(0, 0, 0, 0, 0, 0, 1010, name, tvl.Len(), body.Len())
	return append(append(h, tvl.Bytes()...), body.Bytes()...)
}

// lzfseStored — поток LZFSE из одного несжатого блока: его читает любой
// декодер LZFSE, сжимает потом zip самого .ipa.
func lzfseStored(raw []byte) []byte {
	w := &carBuf{}
	w.WriteString("bvx-")
	w.le32(uint32(len(raw)))
	w.Write(raw)
	w.WriteString("bvx$")
	return w.Bytes()
}

// ====== контейнер BOM (big-endian) ======

type carEntry struct{ key, value []byte }

type bomWriter struct {
	blocks [][]byte // блок 0 — пустой
	vars   []bomVar
}

type bomVar struct {
	name  string
	block uint32
}

func (b *bomWriter) add(data []byte) uint32 {
	if b.blocks == nil {
		b.blocks = [][]byte{nil}
	}
	b.blocks = append(b.blocks, data)
	return uint32(len(b.blocks) - 1)
}

func (b *bomWriter) variable(name string, block uint32) {
	b.vars = append(b.vars, bomVar{name, block})
}

// tree — дерево в одном листе. Значение каждой записи — блоком раньше ключа:
// иначе iOS не находит рендишены.
func (b *bomWriter) tree(entries []carEntry) uint32 {
	sort.Slice(entries, func(i, j int) bool { return bytes.Compare(entries[i].key, entries[j].key) < 0 })
	const blockSize = 4096
	leaf := &carBuf{}
	leaf.be16(1) // isLeaf
	leaf.be16(uint16(len(entries)))
	leaf.be32(0) // forward
	leaf.be32(0) // backward
	ids := make([][2]uint32, len(entries))
	for i, e := range entries {
		ids[i] = [2]uint32{b.add(e.value), b.add(e.key)}
	}
	for _, id := range ids {
		leaf.be32(id[0])
		leaf.be32(id[1])
	}
	// Ключи одной длины: заголовок называет её, а лист после записей несёт
	// копию всех ключей — App Store Connect ищет иконку по этой копии.
	keyLen := uint32(0xffffffff)
	size := blockSize
	if fixedKeyLength(entries) {
		keyLen = uint32(len(entries[0].key))
		leaf.be32(0)
		for _, e := range entries {
			leaf.Write(e.key)
			size += len(e.key)
		}
	}
	leaf.Write(make([]byte, max(0, size-leaf.Len())))
	leafID := b.add(leaf.Bytes())

	h := &carBuf{}
	h.WriteString("tree")
	h.be32(1)
	h.be32(leafID)
	h.be32(blockSize)
	h.be32(uint32(len(entries)))
	h.WriteByte(0) // isPathInternal
	h.be32(keyLen)
	h.be32(0)
	return b.add(h.Bytes())
}

func fixedKeyLength(entries []carEntry) bool {
	for _, e := range entries {
		if len(e.key) != len(entries[0].key) {
			return false
		}
	}
	return len(entries) > 0
}

// inlineTree — дерево с ключом-числом прямо в листе (BITMAPKEYS).
func (b *bomWriter) inlineTree(key uint32, value []byte, blockSize int) uint32 {
	valueID := b.add(value)
	leaf := &carBuf{}
	leaf.be16(1)
	leaf.be16(1)
	leaf.be32(0)
	leaf.be32(0)
	leaf.be32(valueID)
	leaf.be32(key)
	leaf.Write(make([]byte, blockSize-leaf.Len()))
	leafID := b.add(leaf.Bytes())

	h := &carBuf{}
	h.WriteString("tree")
	h.be32(1)
	h.be32(leafID)
	h.be32(uint32(blockSize))
	h.be32(1)
	h.WriteByte(1) // isPathInternal
	h.Write(make([]byte, 8))
	return b.add(h.Bytes())
}

func (b *bomWriter) finish() []byte {
	w := &carBuf{}
	w.WriteString("BOMStore")
	w.be32(1)
	w.be32(uint32(len(b.blocks)))
	w.Write(make([]byte, 16)) // смещения и длины таблиц — ниже
	w.Write(make([]byte, 512-w.Len()))
	addrs := make([]uint32, len(b.blocks))
	for i, data := range b.blocks {
		if i > 0 {
			addrs[i] = uint32(w.Len())
			w.Write(data)
		}
	}
	indexOff := w.Len()
	w.be32(uint32(len(b.blocks)))
	for i, data := range b.blocks {
		w.be32(addrs[i])
		w.be32(uint32(len(data)))
	}
	varsOff := w.Len()
	w.be32(uint32(len(b.vars)))
	for _, v := range b.vars {
		w.be32(v.block)
		w.WriteByte(byte(len(v.name)))
		w.WriteString(v.name)
	}
	out := w.Bytes()
	be := binary.BigEndian
	be.PutUint32(out[0x10:], uint32(indexOff))
	be.PutUint32(out[0x14:], uint32(varsOff-indexOff))
	be.PutUint32(out[0x18:], uint32(varsOff))
	be.PutUint32(out[0x1c:], uint32(len(out)-varsOff))
	return out
}

type carBuf struct{ bytes.Buffer }

func (w *carBuf) le16(v uint16) { w.Write(binary.LittleEndian.AppendUint16(nil, v)) }
func (w *carBuf) le32(v uint32) { w.Write(binary.LittleEndian.AppendUint32(nil, v)) }
func (w *carBuf) be16(v uint16) { w.Write(binary.BigEndian.AppendUint16(nil, v)) }
func (w *carBuf) be32(v uint32) { w.Write(binary.BigEndian.AppendUint32(nil, v)) }

func (w *carBuf) padded(s string, n int) {
	b := make([]byte, n)
	copy(b, s)
	w.Write(b)
}
