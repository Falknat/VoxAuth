package macapp

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

// Подпись кода Apple: в конце __LINKEDIT лежит SuperBlob с CodeDirectory
// (хеши страниц файла и особых слотов), требованиями, entitlements и, у
// подписи сертификатом, CMS. Числа в блобах — big-endian, в самом Mach-O —
// little-endian.

const (
	machoMagic64   = 0xfeedfacf
	cpuARM64       = 0x0100000c
	lcSegment64    = 0x19
	lcCodeSigature = 0x1d

	csMagicSuperBlob    = 0xfade0cc0
	csMagicCodeDir      = 0xfade0c02
	csMagicRequirements = 0xfade0c01
	csMagicEntitlements = 0xfade7171
	csMagicBlobWrapper  = 0xfade0b01

	slotCodeDirectory = 0
	slotInfo          = 1
	slotRequirements  = 2
	slotResources     = 3
	slotEntitlements  = 5
	slotSignature     = 0x10000

	csAdhoc        = 0x2
	csRuntime      = 0x10000
	execSegMainBin = 0x1
	cdVersion      = 0x20400
	cdHeaderSize   = 88
	hashSHA256     = 2
	codePageShift  = 12
	codePageSize   = 1 << codePageShift
	linkeditAlign  = 0x4000
	cmsReserve     = 20000
	signatureAlign = 16
)

// signParams — что входит в подпись исполняемого файла бандла.
type signParams struct {
	identifier    string
	teamID        string
	infoPlist     []byte
	codeResources []byte
	entitlements  []byte // XML; nil — без них
	runtime       bool   // hardened runtime — нужен нотаризации
	// cms подписывает CodeDirectory; nil — подпись ad-hoc.
	cms func(cd []byte) ([]byte, error)
}

type machoLayout struct {
	sigCmd      int // смещение LC_CODE_SIGNATURE в файле
	sigOff      uint32
	sigSize     uint32
	linkeditCmd int
	linkeditOff uint64
	textOff     uint64
	textSize    uint64
}

func parseMachO(bin []byte) (machoLayout, error) {
	var l machoLayout
	le := binary.LittleEndian
	if len(bin) < 32 || le.Uint32(bin) != machoMagic64 {
		return l, errors.New("не Mach-O 64 (универсальные файлы не поддержаны: собирайте GOARCH=arm64)")
	}
	if le.Uint32(bin[4:]) != cpuARM64 {
		return l, errors.New("Mach-O не для arm64")
	}
	ncmds := int(le.Uint32(bin[16:]))
	off := 32
	l.sigCmd, l.linkeditCmd = -1, -1
	for i := 0; i < ncmds; i++ {
		if off+8 > len(bin) {
			return l, errors.New("Mach-O обрезан")
		}
		cmd, size := le.Uint32(bin[off:]), int(le.Uint32(bin[off+4:]))
		if size < 8 || off+size > len(bin) {
			return l, errors.New("Mach-O: неверная команда загрузки")
		}
		switch cmd {
		case lcSegment64:
			name := string(bytes.TrimRight(bin[off+8:off+24], "\x00"))
			switch name {
			case "__TEXT":
				l.textOff, l.textSize = le.Uint64(bin[off+40:]), le.Uint64(bin[off+48:])
			case "__LINKEDIT":
				l.linkeditCmd = off
				l.linkeditOff = le.Uint64(bin[off+40:])
			}
		case lcCodeSigature:
			l.sigCmd = off
			l.sigOff, l.sigSize = le.Uint32(bin[off+8:]), le.Uint32(bin[off+12:])
		}
		off += size
	}
	if l.sigCmd < 0 {
		return l, errors.New("в Mach-O нет места под подпись (LC_CODE_SIGNATURE): соберите обычным go build")
	}
	if l.linkeditCmd < 0 {
		return l, errors.New("в Mach-O нет __LINKEDIT")
	}
	if uint64(l.sigOff) < l.linkeditOff || int(l.sigOff) > len(bin) {
		return l, errors.New("подпись Mach-O не в конце __LINKEDIT")
	}
	return l, nil
}

func blob(magic uint32, payload []byte) []byte {
	b := make([]byte, 8, 8+len(payload))
	binary.BigEndian.PutUint32(b, magic)
	binary.BigEndian.PutUint32(b[4:], uint32(8+len(payload)))
	return append(b, payload...)
}

// emptyRequirements — пустой набор требований: система выводит требование
// к подписи сама (из идентификатора и сертификата).
func emptyRequirements() []byte { return blob(csMagicRequirements, []byte{0, 0, 0, 0}) }

func sha(b []byte) []byte {
	h := sha256.Sum256(b)
	return h[:]
}

// signMachO подписывает исполняемый файл заново: старая подпись отрезается,
// заголовок получает новый размер подписи, страницы хешируются.
func signMachO(bin []byte, p signParams) ([]byte, error) {
	l, err := parseMachO(bin)
	if err != nil {
		return nil, err
	}
	codeLimit := int(l.sigOff)

	requirements := emptyRequirements()
	var entitlements []byte
	if p.entitlements != nil {
		entitlements = blob(csMagicEntitlements, p.entitlements)
	}

	special := map[int][]byte{
		slotInfo:         sha(p.infoPlist),
		slotRequirements: sha(requirements),
		slotResources:    sha(p.codeResources),
	}
	nSpecial := slotResources
	if entitlements != nil {
		special[slotEntitlements] = sha(entitlements)
		nSpecial = slotEntitlements
	}
	nCode := (codeLimit + codePageSize - 1) / codePageSize

	ident := append([]byte(p.identifier), 0)
	var team []byte
	if p.teamID != "" {
		team = append([]byte(p.teamID), 0)
	}
	hashOff := cdHeaderSize + len(ident) + len(team) + nSpecial*sha256.Size
	cdSize := hashOff + nCode*sha256.Size

	// Размер подписи нужен до хеширования: он записан в заголовке, а
	// заголовок — в первой странице.
	blobs := []struct {
		slot uint32
		size int
	}{{slotCodeDirectory, cdSize}, {slotRequirements, len(requirements)}}
	if entitlements != nil {
		blobs = append(blobs, struct {
			slot uint32
			size int
		}{slotEntitlements, len(entitlements)})
	}
	sigBlob := 8
	if p.cms != nil {
		sigBlob = 8 + cmsReserve
	}
	blobs = append(blobs, struct {
		slot uint32
		size int
	}{slotSignature, sigBlob})
	total := 12 + 8*len(blobs)
	for _, b := range blobs {
		total += b.size
	}
	sigSize := (total + signatureAlign - 1) / signatureAlign * signatureAlign

	out := make([]byte, codeLimit, codeLimit+sigSize)
	copy(out, bin[:codeLimit])
	le := binary.LittleEndian
	le.PutUint32(out[l.sigCmd+12:], uint32(sigSize))
	linkeditSize := uint64(codeLimit+sigSize) - l.linkeditOff
	le.PutUint64(out[l.linkeditCmd+48:], linkeditSize)
	le.PutUint64(out[l.linkeditCmd+32:], (linkeditSize+linkeditAlign-1)/linkeditAlign*linkeditAlign)

	flags := uint32(csAdhoc)
	if p.cms != nil {
		flags = 0
	}
	if p.runtime {
		flags |= csRuntime
	}

	be := binary.BigEndian
	cd := make([]byte, cdSize)
	be.PutUint32(cd[0:], csMagicCodeDir)
	be.PutUint32(cd[4:], uint32(cdSize))
	be.PutUint32(cd[8:], cdVersion)
	be.PutUint32(cd[12:], flags)
	be.PutUint32(cd[16:], uint32(hashOff))
	be.PutUint32(cd[20:], cdHeaderSize)
	be.PutUint32(cd[24:], uint32(nSpecial))
	be.PutUint32(cd[28:], uint32(nCode))
	be.PutUint32(cd[32:], uint32(codeLimit))
	cd[36] = sha256.Size
	cd[37] = hashSHA256
	cd[38] = 0 // platform
	cd[39] = codePageShift
	// 40 spare2, 44 scatterOffset
	if team != nil {
		be.PutUint32(cd[48:], uint32(cdHeaderSize+len(ident)))
	}
	// 52 spare3, 56 codeLimit64
	be.PutUint64(cd[64:], l.textOff)
	be.PutUint64(cd[72:], l.textSize)
	be.PutUint64(cd[80:], execSegMainBin)
	copy(cd[cdHeaderSize:], ident)
	copy(cd[cdHeaderSize+len(ident):], team)
	for slot, h := range special {
		copy(cd[hashOff-slot*sha256.Size:], h)
	}
	for i := 0; i < nCode; i++ {
		end := (i + 1) * codePageSize
		if end > codeLimit {
			end = codeLimit
		}
		copy(cd[hashOff+i*sha256.Size:], sha(out[i*codePageSize:end]))
	}

	sig := blob(csMagicBlobWrapper, nil)
	if p.cms != nil {
		cms, err := p.cms(cd)
		if err != nil {
			return nil, err
		}
		if len(cms) > cmsReserve {
			return nil, fmt.Errorf("подпись CMS %d байт — больше запаса %d", len(cms), cmsReserve)
		}
		sig = blob(csMagicBlobWrapper, cms)
	}

	contents := [][]byte{cd, requirements}
	if entitlements != nil {
		contents = append(contents, entitlements)
	}
	contents = append(contents, sig)

	super := make([]byte, 12+8*len(blobs))
	be.PutUint32(super[0:], csMagicSuperBlob)
	be.PutUint32(super[8:], uint32(len(blobs)))
	at := len(super)
	for i, b := range blobs {
		be.PutUint32(super[12+8*i:], b.slot)
		be.PutUint32(super[16+8*i:], uint32(at))
		at += len(contents[i])
	}
	for _, c := range contents {
		super = append(super, c...)
	}
	be.PutUint32(super[4:], uint32(len(super)))
	if len(super) > sigSize {
		return nil, errors.New("подпись не уместилась в отведённое место")
	}
	out = append(out, super...)
	out = append(out, make([]byte, sigSize-len(super))...)
	return out, nil
}

// cdHash — хеш CodeDirectory: по нему система узнаёт подпись.
func cdHash(cd []byte) []byte { return sha(cd) }
