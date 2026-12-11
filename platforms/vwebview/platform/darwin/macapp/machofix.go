package macapp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
)

// То, что компоновщик Apple делает всегда, а компоновщик Go — нет. Без этого
// App Store Connect отклоняет сборку: код на странице заголовка (ITMS-90180),
// нет LC_ENCRYPTION_INFO (ITMS-90125), размеры сегментов не кратны 16 КБ
// (ITMS-90209).

const (
	lcEncryptionInfo64 = 0x2c
	segmentPage        = 0x4000
	mhPIE              = 0x200000

	lcSymtab           = 0x2
	lcUnixThread       = 0x5
	lcDysymtab         = 0xb
	lcCodeSignature    = 0x1d
	lcFunctionStarts   = 0x26
	lcDataInCode       = 0x29
	lcDyldInfo         = 0x22
	lcDyldInfoOnly     = 0x80000022
	lcMain             = 0x80000028
	lcDyldExportsTrie  = 0x80000033
	lcDyldChainedFixup = 0x80000034
)

// moveCodeOffHeaderPage отодвигает всё, что после заголовка, на страницу дальше —
// и в файле, и в памяти. Компоновщик Go кладёт код сразу за командами загрузки
// (0x1000), а App Store шифрует __TEXT целыми страницами со второй: первая —
// заголовок, она остаётся открытой, и код на ней шифрованию не поддаётся.
//
// Сдвиг на 16 КБ сохраняет все относительные ссылки кода (ADRP считает страницы
// по 4 КБ). Абсолютные адреса у PIE перечислены в таблице rebase — их и символы
// сдвигаем на ту же величину.
func moveCodeOffHeaderPage(bin []byte) ([]byte, error) {
	le := binary.LittleEndian
	segs := machoSegments(bin)
	textIdx := -1
	for i, s := range segs {
		if s.name == "__TEXT" {
			textIdx = i
		}
	}
	if textIdx < 0 || segs[textIdx].fileoff != 0 {
		return bin, nil
	}
	text := segs[textIdx]
	first := firstSectionOffset(bin)
	if first == 0 || first >= segmentPage {
		return bin, nil
	}
	if le.Uint32(bin[24:])&mhPIE == 0 {
		return nil, errors.New("Mach-O не PIE: код на странице заголовка не сдвинуть")
	}
	const shift = segmentPage
	firstAddr := text.vmaddr + first
	out := bytes.Clone(bin)

	var rebaseOff, rebaseSize uint32
	var problem error
	eachLoadCommand(out, func(off int, cmd uint32) {
		switch cmd {
		case lcDyldInfo, lcDyldInfoOnly:
			rebaseOff, rebaseSize = le.Uint32(out[off+8:]), le.Uint32(out[off+12:])
			if le.Uint32(out[off+44:]) != 0 {
				problem = errors.New("в Mach-O есть дерево экспорта")
			}
		case lcDyldChainedFixup, lcDyldExportsTrie, lcFunctionStarts, lcDataInCode, lcUnixThread:
			problem = fmt.Errorf("в Mach-O команда 0x%x, сдвиг кода её не поддерживает", cmd)
		}
	})
	if problem != nil {
		return nil, problem
	}
	if rebaseSize == 0 || int(rebaseOff+rebaseSize) > len(out) {
		return nil, errors.New("в Mach-O нет таблицы rebase")
	}
	locs, err := rebaseLocations(out[rebaseOff : rebaseOff+rebaseSize])
	if err != nil {
		return nil, err
	}
	for _, l := range locs {
		if l.seg >= len(segs) || l.seg == textIdx {
			return nil, errors.New("rebase внутри __TEXT: код не сдвинуть")
		}
		s := segs[l.seg]
		if l.off+8 > s.filesize {
			return nil, errors.New("rebase вне файла")
		}
		at := s.fileoff + l.off
		if v := le.Uint64(out[at:]); v >= firstAddr {
			le.PutUint64(out[at:], v+shift)
		}
	}

	addOff := func(at int) {
		if v := le.Uint32(out[at:]); v != 0 {
			le.PutUint32(out[at:], v+shift)
		}
	}
	eachLoadCommand(out, func(off int, cmd uint32) {
		switch cmd {
		case lcSegment64:
			name := string(bytes.TrimRight(out[off+8:off+24], "\x00"))
			if name == "__PAGEZERO" {
				return
			}
			if name == "__TEXT" {
				le.PutUint64(out[off+32:], le.Uint64(out[off+32:])+shift)
				le.PutUint64(out[off+48:], le.Uint64(out[off+48:])+shift)
			} else {
				le.PutUint64(out[off+24:], le.Uint64(out[off+24:])+shift)
				le.PutUint64(out[off+40:], le.Uint64(out[off+40:])+shift)
			}
			for i, n := 0, int(le.Uint32(out[off+64:])); i < n; i++ {
				sect := off + 72 + 80*i
				le.PutUint64(out[sect+32:], le.Uint64(out[sect+32:])+shift)
				addOff(sect + 48)
			}
		case lcSymtab:
			symoff, nsyms := int(le.Uint32(out[off+8:])), int(le.Uint32(out[off+12:]))
			for i := 0; i < nsyms && symoff+16*(i+1) <= len(out); i++ {
				e := symoff + 16*i
				if v := le.Uint64(out[e+8:]); out[e+5] != 0 && v >= firstAddr {
					le.PutUint64(out[e+8:], v+shift)
				}
			}
			addOff(off + 8)
			addOff(off + 16)
		case lcDysymtab:
			for _, f := range []int{32, 40, 48, 56, 64, 72} {
				addOff(off + f)
			}
		case lcDyldInfo, lcDyldInfoOnly:
			for _, f := range []int{8, 16, 24, 32, 40} {
				addOff(off + f)
			}
		case lcMain:
			le.PutUint64(out[off+8:], le.Uint64(out[off+8:])+shift)
		case lcCodeSignature:
			addOff(off + 8)
		}
	})

	moved := make([]byte, 0, len(out)+shift)
	moved = append(moved, out[:first]...)
	moved = append(moved, make([]byte, shift)...)
	return append(moved, out[first:]...), nil
}

// firstSectionOffset — смещение первой секции с данными в файле.
func firstSectionOffset(bin []byte) uint64 {
	le := binary.LittleEndian
	first := uint64(0)
	for _, s := range machoSegments(bin) {
		for i := 0; i < s.sectCount; i++ {
			so := s.off + 72 + 80*i
			if so+80 > len(bin) {
				return 0
			}
			if o := uint64(le.Uint32(bin[so+48:])); o > 0 && (first == 0 || o < first) {
				first = o
			}
		}
	}
	return first
}

type rebaseLoc struct {
	seg int
	off uint64
}

// rebaseLocations разбирает опкоды rebase (LC_DYLD_INFO): где лежат абсолютные указатели.
func rebaseLocations(ops []byte) ([]rebaseLoc, error) {
	var out []rebaseLoc
	seg, off := 0, uint64(0)
	i := 0
	uleb := func() uint64 {
		var v uint64
		for shift := uint(0); i < len(ops); shift += 7 {
			b := ops[i]
			i++
			v |= uint64(b&0x7f) << shift
			if b < 0x80 {
				break
			}
		}
		return v
	}
	add := func(n, skip uint64) {
		for ; n > 0; n-- {
			out = append(out, rebaseLoc{seg, off})
			off += 8 + skip
		}
	}
	for i < len(ops) {
		b := ops[i]
		i++
		imm := uint64(b & 0x0f)
		switch b & 0xf0 {
		case 0x00: // DONE
			return out, nil
		case 0x10: // SET_TYPE_IMM
			if imm != 1 {
				return nil, fmt.Errorf("rebase типа %d", imm)
			}
		case 0x20: // SET_SEGMENT_AND_OFFSET_ULEB
			seg, off = int(imm), uleb()
		case 0x30: // ADD_ADDR_ULEB
			off += uleb()
		case 0x40: // ADD_ADDR_IMM_SCALED
			off += imm * 8
		case 0x50: // DO_REBASE_IMM_TIMES
			add(imm, 0)
		case 0x60: // DO_REBASE_ULEB_TIMES
			add(uleb(), 0)
		case 0x70: // DO_REBASE_ADD_ADDR_ULEB
			skip := uleb()
			add(1, skip)
		case 0x80: // DO_REBASE_ULEB_TIMES_SKIPPING_ULEB
			n := uleb()
			add(n, uleb())
		default:
			return nil, fmt.Errorf("неизвестный опкод rebase 0x%x", b)
		}
	}
	return out, nil
}

type machoSegment struct {
	off               int // команда загрузки
	name              string
	vmaddr, vmsize    uint64
	fileoff, filesize uint64
	sectCount         int
}

// eachLoadCommand обходит команды загрузки тонкого Mach-O arm64.
func eachLoadCommand(bin []byte, fn func(off int, cmd uint32)) {
	le := binary.LittleEndian
	if len(bin) < 32 || le.Uint32(bin) != machoMagic64 {
		return
	}
	off := 32
	for i, n := 0, int(le.Uint32(bin[16:])); i < n; i++ {
		if off+8 > len(bin) {
			return
		}
		size := int(le.Uint32(bin[off+4:]))
		if size < 8 || off+size > len(bin) {
			return
		}
		fn(off, le.Uint32(bin[off:]))
		off += size
	}
}

func machoSegments(bin []byte) []machoSegment {
	le := binary.LittleEndian
	var out []machoSegment
	eachLoadCommand(bin, func(off int, cmd uint32) {
		if cmd != lcSegment64 || off+72 > len(bin) {
			return
		}
		out = append(out, machoSegment{
			off:       off,
			name:      string(bytes.TrimRight(bin[off+8:off+24], "\x00")),
			vmaddr:    le.Uint64(bin[off+24:]),
			vmsize:    le.Uint64(bin[off+32:]),
			fileoff:   le.Uint64(bin[off+40:]),
			filesize:  le.Uint64(bin[off+48:]),
			sectCount: int(le.Uint32(bin[off+64:])),
		})
	})
	return out
}

// addEncryptionInfo вставляет LC_ENCRYPTION_INFO_64 (cryptid 0 — не зашифровано)
// в свободное место после команд загрузки. Диапазон, как у ld64: от страницы
// с первой секцией до конца последней секции __TEXT, по 16 КБ. App Store
// сверяет его с секциями (ITMS-90180) и шифрует сам.
func addEncryptionInfo(bin []byte) bool {
	le := binary.LittleEndian
	has := false
	eachLoadCommand(bin, func(_ int, cmd uint32) { has = has || cmd == lcEncryptionInfo64 })
	if has {
		return false
	}
	var text *machoSegment
	segs := machoSegments(bin)
	for i := range segs {
		if segs[i].name == "__TEXT" {
			text = &segs[i]
		}
	}
	first := firstSectionOffset(bin)
	start := first &^ (segmentPage - 1)
	if text == nil || start == 0 {
		return false
	}
	var last uint64
	for i := 0; i < text.sectCount; i++ {
		so := text.off + 72 + 80*i
		if o := uint64(le.Uint32(bin[so+48:])); o > 0 {
			last = max(last, o+le.Uint64(bin[so+40:]))
		}
	}
	stop := min((last+segmentPage-1)&^(segmentPage-1), text.filesize)
	end := 32 + int(le.Uint32(bin[20:]))
	if stop <= start || uint64(end+24) > first || !allZero(bin[end:end+24]) {
		return false
	}
	le.PutUint32(bin[end:], lcEncryptionInfo64)
	le.PutUint32(bin[end+4:], 24)
	le.PutUint32(bin[end+8:], uint32(start))
	le.PutUint32(bin[end+12:], uint32(stop-start))
	le.PutUint32(bin[end+16:], 0)
	le.PutUint32(bin[end+20:], 0)
	le.PutUint32(bin[16:], le.Uint32(bin[16:])+1)
	le.PutUint32(bin[20:], le.Uint32(bin[20:])+24)
	return true
}

// alignSegments округляет размеры сегментов до 16 КБ, если до следующего
// сегмента есть место, а в файле там нули. __LINKEDIT выравнивает подпись.
func alignSegments(bin []byte) {
	le := binary.LittleEndian
	segs := machoSegments(bin)
	byVM := append([]machoSegment(nil), segs...)
	sort.Slice(byVM, func(i, j int) bool { return byVM[i].vmaddr < byVM[j].vmaddr })
	nextVM := func(s machoSegment) uint64 {
		for _, o := range byVM {
			if o.vmaddr > s.vmaddr {
				return o.vmaddr
			}
		}
		return ^uint64(0)
	}
	nextFile := func(s machoSegment) uint64 {
		n := uint64(len(bin))
		for _, o := range segs {
			if o.filesize > 0 && o.fileoff > s.fileoff && o.fileoff < n {
				n = o.fileoff
			}
		}
		return n
	}
	round := func(v uint64) uint64 { return (v + segmentPage - 1) / segmentPage * segmentPage }
	for _, s := range segs {
		if s.name == "__LINKEDIT" || s.name == "__PAGEZERO" || s.vmsize == 0 {
			continue
		}
		if vm := round(s.vmsize); vm != s.vmsize && s.vmaddr+vm <= nextVM(s) {
			le.PutUint64(bin[s.off+32:], vm)
		}
		if s.filesize == 0 {
			continue
		}
		fs := round(s.filesize)
		if fs == s.filesize || s.fileoff+fs > nextFile(s) || fs > round(s.vmsize) {
			continue
		}
		if allZero(bin[s.fileoff+s.filesize : s.fileoff+fs]) {
			le.PutUint64(bin[s.off+48:], fs)
		}
	}
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}
