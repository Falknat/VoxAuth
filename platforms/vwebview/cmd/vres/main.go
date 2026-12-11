// vres — ресурсы Windows для exe без сторонних инструментов: иконка файла,
// манифест и сведения о версии (вкладка «Подробно» в свойствах файла). Пишет
// объектный файл .syso, который go build подхватывает сам.
//
//	go run vwebview/cmd/vres -png build/icon.png -o rsrc_windows_amd64.syso
//	go run vwebview/cmd/vres -ico app.ico -manifest none -o rsrc_windows_amd64.syso
//	go run vwebview/cmd/vres -png icon.png -info version.json -o rsrc_windows_amd64.syso
//
// version.json — {"version":"1.2.3","product":"…","description":"…","company":"…",
// "copyright":"…","file":"app.exe"}; из файла, а не флагами: так не портится не-ASCII
// текст в командной строке Windows.
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Размеры, которые Windows берёт для проводника, панели задач и ярлыков.
var iconSizes = []int{16, 20, 24, 32, 40, 48, 64, 128, 256}

const (
	rtIcon      = 3
	rtGroupIcon = 14
	rtVersion   = 16
	rtManifest  = 24
	langNeutral = 0x0409
)

// Манифест по умолчанию: современные элементы управления (иначе системные
// диалоги старого вида), DPI на каждый монитор, длинные пути, Windows 10+.
const defaultManifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0"
        processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2</dpiAwareness>
      <longPathAware xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">true</longPathAware>
    </windowsSettings>
  </application>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>
</assembly>
`

type resource struct {
	typ, id uint32
	data    []byte
}

func main() {
	ico := flag.String("ico", "", "файл .ico — иконка exe")
	pngPath := flag.String("png", "", "квадратный PNG — иконка exe всех размеров")
	manifest := flag.String("manifest", "", "свой манифест; пусто — встроенный, none — без манифеста")
	info := flag.String("info", "", "JSON со сведениями о версии: version, product, description, company, copyright, file")
	arch := flag.String("arch", "amd64", "amd64 | arm64 | 386")
	out := flag.String("o", "rsrc_windows_amd64.syso", "куда писать")
	flag.Parse()

	var res []resource
	if *info != "" {
		v, err := versionResource(*info)
		if err != nil {
			fail(err)
		}
		res = append(res, v)
	}
	switch {
	case *pngPath != "":
		icons, err := pngResources(*pngPath)
		if err != nil {
			fail(err)
		}
		res = append(res, icons...)
	case *ico != "":
		icons, err := iconResources(*ico)
		if err != nil {
			fail(err)
		}
		res = append(res, icons...)
	}
	switch *manifest {
	case "none":
	case "":
		res = append(res, resource{typ: rtManifest, id: 1, data: []byte(defaultManifest)})
	default:
		m, err := os.ReadFile(*manifest)
		if err != nil {
			fail(err)
		}
		res = append(res, resource{typ: rtManifest, id: 1, data: m})
	}
	if len(res) == 0 {
		fail(errors.New("нечего вшивать"))
	}

	obj, err := coff(res, *arch)
	if err != nil {
		fail(err)
	}
	if err := os.WriteFile(*out, obj, 0o644); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "vres:", err)
	os.Exit(1)
}

// versionInfo — сведения о версии из -info.
type versionInfo struct {
	Version     string `json:"version"`
	Product     string `json:"product"`
	Description string `json:"description"`
	Company     string `json:"company"`
	Copyright   string `json:"copyright"`
	File        string `json:"file"`
}

// versionResource — RT_VERSION: числовая версия (VS_FIXEDFILEINFO) и строки
// (StringFileInfo, таблица 040904B0 — английский, Юникод), которые проводник
// показывает в свойствах файла.
func versionResource(path string) (resource, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return resource{}, err
	}
	var v versionInfo
	// метку BOM ставят редакторы Windows и PowerShell — JSON без неё
	if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")), &v); err != nil {
		return resource{}, fmt.Errorf("%s: %w", path, err)
	}
	var n [4]uint16
	for i, part := range strings.SplitN(strings.TrimPrefix(v.Version, "v"), ".", 4) {
		x, err := strconv.ParseUint(part, 10, 16)
		if err != nil {
			return resource{}, fmt.Errorf("%s: версия %q — числа через точку", path, v.Version)
		}
		n[i] = uint16(x)
	}
	ms, ls := uint32(n[0])<<16|uint32(n[1]), uint32(n[2])<<16|uint32(n[3])

	fixed := new(bytes.Buffer)
	for _, x := range []uint32{
		0xFEEF04BD, 0x00010000, // подпись и версия структуры
		ms, ls, ms, ls, // версия файла и продукта
		0x3F, 0, // маска и флаги
		0x00040004, // VOS_NT_WINDOWS32
		1, 0,       // VFT_APP
		0, 0, // дата
	} {
		binary.Write(fixed, binary.LittleEndian, x)
	}

	var strs [][]byte
	for _, kv := range [][2]string{
		{"CompanyName", v.Company},
		{"FileDescription", v.Description},
		{"FileVersion", v.Version},
		{"InternalName", strings.TrimSuffix(v.File, ".exe")},
		{"LegalCopyright", v.Copyright},
		{"OriginalFilename", v.File},
		{"ProductName", v.Product},
		{"ProductVersion", v.Version},
	} {
		if kv[1] == "" {
			continue
		}
		val := utf16z(kv[1])
		strs = append(strs, verNode(kv[0], 1, val, uint16(len(val)/2)))
	}
	table := verNode("040904B0", 1, nil, 0, strs...)
	stringInfo := verNode("StringFileInfo", 1, nil, 0, table)
	translation := make([]byte, 4)
	binary.LittleEndian.PutUint16(translation, 0x0409)
	binary.LittleEndian.PutUint16(translation[2:], 1200)
	varInfo := verNode("VarFileInfo", 1, nil, 0, verNode("Translation", 0, translation, 4))
	root := verNode("VS_VERSION_INFO", 0, fixed.Bytes(), uint16(fixed.Len()), stringInfo, varInfo)
	return resource{typ: rtVersion, id: 1, data: root}, nil
}

// verNode — узел дерева версии: длина, длина значения (у строк — в символах),
// тип (0 — двоичное, 1 — текст), ключ, значение и дети, каждый — с границы 4 байт.
func verNode(key string, typ uint16, value []byte, valueLen uint16, children ...[]byte) []byte {
	b := new(bytes.Buffer)
	b.Write(make([]byte, 6))
	b.Write(utf16z(key))
	pad4(b)
	b.Write(value)
	for _, c := range children {
		pad4(b)
		b.Write(c)
	}
	out := b.Bytes()
	binary.LittleEndian.PutUint16(out[0:], uint16(len(out)))
	binary.LittleEndian.PutUint16(out[2:], valueLen)
	binary.LittleEndian.PutUint16(out[4:], typ)
	return out
}

func utf16z(s string) []byte {
	u := append(utf16.Encode([]rune(s)), 0)
	b := make([]byte, len(u)*2)
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[i*2:], c)
	}
	return b
}

func pad4(b *bytes.Buffer) {
	for b.Len()%4 != 0 {
		b.WriteByte(0)
	}
}

// iconResources — каждая картинка .ico отдельным RT_ICON и группа RT_GROUP_ICON
// с их списком: так иконку хранит exe.
func iconResources(path string) ([]resource, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) < 6 || binary.LittleEndian.Uint16(raw[2:]) != 1 {
		return nil, errors.New(path + ": не .ico")
	}
	count := int(binary.LittleEndian.Uint16(raw[4:]))
	if len(raw) < 6+count*16 {
		return nil, errors.New(path + ": обрезан")
	}

	var res []resource
	group := new(bytes.Buffer)
	binary.Write(group, binary.LittleEndian, [3]uint16{0, 1, uint16(count)})
	for i := 0; i < count; i++ {
		e := raw[6+i*16 : 6+(i+1)*16]
		size := binary.LittleEndian.Uint32(e[8:])
		offset := binary.LittleEndian.Uint32(e[12:])
		if int(offset+size) > len(raw) {
			return nil, errors.New(path + ": картинка за пределами файла")
		}
		id := uint32(i + 1)
		res = append(res, resource{typ: rtIcon, id: id, data: raw[offset : offset+size]})
		group.Write(e[:12])
		binary.Write(group, binary.LittleEndian, uint16(id))
	}
	res = append(res, resource{typ: rtGroupIcon, id: 1, data: group.Bytes()})
	return res, nil
}

// pngResources — иконка всех размеров из одного PNG. Каждый размер хранится
// PNG-картинкой внутри иконки: так Windows умеет с Vista.
func pngResources(path string) ([]resource, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	src, err := png.Decode(f)
	f.Close()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	var res []resource
	group := new(bytes.Buffer)
	binary.Write(group, binary.LittleEndian, [3]uint16{0, 1, uint16(len(iconSizes))})
	for i, size := range iconSizes {
		buf := new(bytes.Buffer)
		if err := png.Encode(buf, resize(src, size)); err != nil {
			return nil, err
		}
		id := uint32(i + 1)
		res = append(res, resource{typ: rtIcon, id: id, data: buf.Bytes()})
		dim := byte(size)
		if size >= 256 {
			dim = 0
		}
		group.Write([]byte{dim, dim, 0, 0})
		binary.Write(group, binary.LittleEndian, uint16(1))
		binary.Write(group, binary.LittleEndian, uint16(32))
		binary.Write(group, binary.LittleEndian, uint32(buf.Len()))
		binary.Write(group, binary.LittleEndian, uint16(id))
	}
	res = append(res, resource{typ: rtGroupIcon, id: 1, data: group.Bytes()})
	return res, nil
}

// resize ужимает картинку усреднением по площади, в предумноженной альфе: так
// полупрозрачный край не темнеет.
func resize(src image.Image, size int) *image.NRGBA {
	b := src.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Src)
	sw, sh := b.Dx(), b.Dy()

	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		y0, y1 := y*sh/size, (y+1)*sh/size
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < size; x++ {
			x0, x1 := x*sw/size, (x+1)*sw/size
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bl, a, n uint64
			for sy := y0; sy < y1 && sy < sh; sy++ {
				for sx := x0; sx < x1 && sx < sw; sx++ {
					i := sy*rgba.Stride + sx*4
					p := rgba.Pix[i : i+4]
					r, g, bl, a = r+uint64(p[0]), g+uint64(p[1]), bl+uint64(p[2]), a+uint64(p[3])
					n++
				}
			}
			if a == 0 || n == 0 {
				continue
			}
			i := y*out.Stride + x*4
			out.Pix[i+0] = byte(r * 255 / a)
			out.Pix[i+1] = byte(g * 255 / a)
			out.Pix[i+2] = byte(bl * 255 / a)
			out.Pix[i+3] = byte(a / n)
		}
	}
	return out
}

// coff собирает объектный файл с одной секцией .rsrc: дерево каталогов
// «тип → номер → язык», записи данных и сами данные. Адреса данных — RVA,
// поэтому на каждую запись стоит перемещение относительно начала секции.
func coff(res []resource, arch string) ([]byte, error) {
	var machine, relType uint16
	switch arch {
	case "amd64":
		machine, relType = 0x8664, 0x0003 // IMAGE_REL_AMD64_ADDR32NB
	case "arm64":
		machine, relType = 0xAA64, 0x0002 // IMAGE_REL_ARM64_ADDR32NB
	case "386":
		machine, relType = 0x014C, 0x0007 // IMAGE_REL_I386_DIR32NB
	default:
		return nil, errors.New("неизвестная архитектура " + arch)
	}

	sort.Slice(res, func(i, j int) bool {
		if res[i].typ != res[j].typ {
			return res[i].typ < res[j].typ
		}
		return res[i].id < res[j].id
	})
	var types []uint32
	byType := map[uint32][]int{}
	for i, r := range res {
		if _, ok := byType[r.typ]; !ok {
			types = append(types, r.typ)
		}
		byType[r.typ] = append(byType[r.typ], i)
	}

	const dirSize, entrySize, dataEntrySize = 16, 8, 16
	// Раскладка: корень, каталоги номеров, каталоги языков, записи данных, данные.
	off := dirSize + len(types)*entrySize
	idDirOff := map[uint32]int{}
	for _, t := range types {
		idDirOff[t] = off
		off += dirSize + len(byType[t])*entrySize
	}
	langDirOff := make([]int, len(res))
	for i := range res {
		langDirOff[i] = off
		off += dirSize + entrySize
	}
	dataEntryOff := make([]int, len(res))
	for i := range res {
		dataEntryOff[i] = off
		off += dataEntrySize
	}
	dataOff := make([]int, len(res))
	for i, r := range res {
		off = (off + 7) &^ 7
		dataOff[i] = off
		off += len(r.data)
	}
	section := make([]byte, (off+7)&^7)

	le := binary.LittleEndian
	writeDir := func(at, ids int) {
		le.PutUint16(section[at+14:], uint16(ids))
	}
	writeEntry := func(at int, id uint32, target int, subdir bool) {
		le.PutUint32(section[at:], id)
		v := uint32(target)
		if subdir {
			v |= 0x80000000
		}
		le.PutUint32(section[at+4:], v)
	}

	writeDir(0, len(types))
	for i, t := range types {
		writeEntry(dirSize+i*entrySize, t, idDirOff[t], true)
		writeDir(idDirOff[t], len(byType[t]))
		for j, ri := range byType[t] {
			writeEntry(idDirOff[t]+dirSize+j*entrySize, res[ri].id, langDirOff[ri], true)
		}
	}
	var relocs []int
	for i, r := range res {
		writeDir(langDirOff[i], 1)
		writeEntry(langDirOff[i]+dirSize, langNeutral, dataEntryOff[i], false)
		le.PutUint32(section[dataEntryOff[i]:], uint32(dataOff[i]))
		le.PutUint32(section[dataEntryOff[i]+4:], uint32(len(r.data)))
		relocs = append(relocs, dataEntryOff[i])
		copy(section[dataOff[i]:], r.data)
	}

	const headerSize, sectionHeaderSize, relocSize, symbolSize = 20, 40, 10, 18
	rawOff := headerSize + sectionHeaderSize
	relocOff := rawOff + len(section)
	symOff := relocOff + len(relocs)*relocSize

	buf := new(bytes.Buffer)
	// Заголовок COFF.
	binary.Write(buf, le, machine)
	binary.Write(buf, le, uint16(1))
	binary.Write(buf, le, uint32(0))
	binary.Write(buf, le, uint32(symOff))
	binary.Write(buf, le, uint32(1))
	binary.Write(buf, le, uint16(0))
	binary.Write(buf, le, uint16(0))
	// Заголовок секции.
	buf.WriteString(".rsrc\x00\x00\x00")
	binary.Write(buf, le, uint32(0))
	binary.Write(buf, le, uint32(0))
	binary.Write(buf, le, uint32(len(section)))
	binary.Write(buf, le, uint32(rawOff))
	binary.Write(buf, le, uint32(relocOff))
	binary.Write(buf, le, uint32(0))
	binary.Write(buf, le, uint16(len(relocs)))
	binary.Write(buf, le, uint16(0))
	binary.Write(buf, le, uint32(0x40000040)) // INITIALIZED_DATA | MEM_READ
	buf.Write(section)
	for _, at := range relocs {
		binary.Write(buf, le, uint32(at))
		binary.Write(buf, le, uint32(0))
		binary.Write(buf, le, relType)
	}
	// Символ секции: от него считаются перемещения.
	buf.WriteString(".rsrc\x00\x00\x00")
	binary.Write(buf, le, uint32(0))
	binary.Write(buf, le, int16(1))
	binary.Write(buf, le, uint16(0))
	buf.WriteByte(3) // IMAGE_SYM_CLASS_STATIC
	buf.WriteByte(0)
	// Пустая таблица строк.
	binary.Write(buf, le, uint32(4))
	return buf.Bytes(), nil
}
