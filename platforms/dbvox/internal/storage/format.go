package storage

import (
	"bufio"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
)

// Формат файла (little-endian):
//
//	заголовок: "DVOX" | версия u16 | резерв u16
//	кадр:      длина тела u32 | CRC32C тела u32 | тело
//	тело:      номер пакета u64 | число операций u32 | операции
//	операция:  вид u8 | ревизия u64 | длина коллекции u16 | длина ключа u16 | длина значения u32 |
//	           коллекция | ключ | значение (у удаления пусто)
//
// Ревизия — номер пакета, последним записавшего запись; уплотнение её сохраняет (у номера
// коллекции и удаления — 0).
//
// Виды операций: запись, удаление и номер коллекции — последний выданный номер Serial: ключ
// пустой, значение — u64. Номер пишется в том же кадре, что и запись с ним, и только растёт:
// при чтении берётся наибольший.
//
// Кадр — один пакет Update: CRC на весь кадр делает пакет атомарным без маркера «завершён».
//
// Версии формата:
//
//	1 — "VSDB": только запись и удаление;
//	2 — "VSDB": добавлен номер коллекции;
//	3 — "DVOX": у операции ревизия (в 1 и 2 её нет, ревизия записи — номер её пакета).
//
// Читаются все; пишется только Version. Старый файл, открытый на запись, переписывается
// уплотнением в Version.
const (
	magic      = "DVOX"
	oldMagic   = "VSDB"
	Version    = 3
	HeaderSize = 8
	FrameHead  = 8
	bodyHead   = 12
	opHead     = 17
	opHeadOld  = 9 // версии 1 и 2: без ревизии
	// maxFrame — предел кадра: и защита от длины из битого хвоста, и от случайного
	// «записать гигабайт одним пакетом».
	MaxFrame = 256 << 20

	OpPut byte = 1
	OpDel byte = 2
	OpSeq byte = 3

	seqLen = 8
)

var Castagnoli = crc32.MakeTable(crc32.Castagnoli)

var LE = binary.LittleEndian

func Header() []byte {
	b := make([]byte, HeaderSize)
	copy(b, magic)
	LE.PutUint16(b[4:], Version)
	return b
}

// ReadHeader — версия формата по заголовку; 0 — не файл dbVox или версия новее известной.
func ReadHeader(b []byte) int {
	if len(b) != HeaderSize {
		return 0
	}
	v := int(LE.Uint16(b[4:]))
	switch string(b[:4]) {
	case oldMagic:
		if v == 1 || v == 2 {
			return v
		}
	case magic:
		if v == Version {
			return v
		}
	}
	return 0
}

func SeqOp(coll string, n uint64) Op {
	v := make([]byte, seqLen)
	LE.PutUint64(v, n)
	return Op{Kind: OpSeq, Coll: coll, Val: v}
}

type Op struct {
	Kind      byte
	Coll, Key string
	Val       []byte
	Rev       uint64
}

func (o Op) Size() int { return opHead + len(o.Coll) + len(o.Key) + len(o.Val) }

func FrameSize(ops []Op) int {
	n := FrameHead + bodyHead
	for _, o := range ops {
		n += o.Size()
	}
	return n
}

// encodeFrame — кадр пакета; valOff[i] — смещение значения i-й операции от начала кадра.
func EncodeFrame(seq uint64, ops []Op) (frame []byte, valOff []int) {
	b := make([]byte, FrameSize(ops))
	LE.PutUint32(b[0:], uint32(len(b)-FrameHead))
	LE.PutUint64(b[FrameHead:], seq)
	LE.PutUint32(b[FrameHead+8:], uint32(len(ops)))
	p := FrameHead + bodyHead
	valOff = make([]int, len(ops))
	for i, o := range ops {
		b[p] = o.Kind
		LE.PutUint64(b[p+1:], o.Rev)
		LE.PutUint16(b[p+9:], uint16(len(o.Coll)))
		LE.PutUint16(b[p+11:], uint16(len(o.Key)))
		LE.PutUint32(b[p+13:], uint32(len(o.Val)))
		p += opHead
		p += copy(b[p:], o.Coll)
		p += copy(b[p:], o.Key)
		valOff[i] = p
		p += copy(b[p:], o.Val)
	}
	LE.PutUint32(b[4:], crc32.Checksum(b[FrameHead:], Castagnoli))
	return b, valOff
}

// RawOp — операция из прочитанного кадра; ValOff — от начала кадра; Num — значение OpSeq;
// Rev — 0 у файлов версий 1 и 2.
type RawOp struct {
	Kind      byte
	Coll, Key string
	ValOff    int
	ValLen    int
	Size      int
	Num       uint64
	Rev       uint64
}

var (
	ErrBadFrame = errors.New("dbvox: битый кадр")
	ErrLocked   = errors.New("dbvox: база занята другим процессом")
	ErrClosed   = errors.New("dbvox: база закрыта")
	ErrFormat   = errors.New("dbvox: файл не является базой dbVox или версия формата не поддерживается")
	ErrTooLarge = errors.New("dbvox: пакет больше 256 МБ")
	ErrName     = errors.New("dbvox: имя коллекции — 1–65535 байт, ключ — до 65535 байт")
)

// MaxName — предел длины имени коллекции и ключа: длины в кадре — u16.
const MaxName = 1<<16 - 1

// DecodeBody разбирает тело кадра версии version целиком, прежде чем что-то применять: кадр, который не
// разобрался до конца, не должен попасть в индекс наполовину.
func DecodeBody(body []byte, version int) (uint64, []RawOp, error) {
	head := opHead
	if version < 3 {
		head = opHeadOld
	}
	if len(body) < bodyHead {
		return 0, nil, ErrBadFrame
	}
	seq := LE.Uint64(body)
	n := LE.Uint32(body[8:])
	if uint64(n) > uint64(len(body)/head) {
		return 0, nil, ErrBadFrame
	}
	ops := make([]RawOp, 0, n)
	p := bodyHead
	for range n {
		if len(body)-p < head {
			return 0, nil, ErrBadFrame
		}
		start := p
		kind := body[p]
		var rev uint64
		q := p + 1
		if head == opHead {
			rev = LE.Uint64(body[q:])
			q += 8
		}
		cl := int(LE.Uint16(body[q:]))
		kl := int(LE.Uint16(body[q+2:]))
		vl := int(LE.Uint32(body[q+4:]))
		p += head
		switch {
		case kind != OpPut && kind != OpDel && kind != OpSeq, cl == 0, len(body)-p < cl+kl+vl,
			kind == OpDel && vl != 0, kind == OpSeq && (kl != 0 || vl != seqLen):
			return 0, nil, ErrBadFrame
		}
		o := RawOp{Kind: kind, Rev: rev, Coll: string(body[p : p+cl]), Key: string(body[p+cl : p+cl+kl])}
		p += cl + kl
		if kind == OpSeq {
			o.Num = LE.Uint64(body[p:])
		}
		o.ValOff, o.ValLen = FrameHead+p, vl
		p += vl
		o.Size = p - start
		ops = append(ops, o)
	}
	if p != len(body) {
		return 0, nil, ErrBadFrame
	}
	return seq, ops, nil
}

// Damage — участок файла, пропущенный при чтении: битые кадры посреди файла.
type Damage struct {
	Offset int64 `json:"offset"`
	Bytes  int64 `json:"bytes"`
}

// scanResult — итог чтения файла. End — конец последнего целого кадра (дальше — конец файла
// или оборванный хвост); Damaged — пропущенные участки между целыми кадрами.
type ScanResult struct {
	End     int64
	Damaged []Damage
}

// maxSeqGap — насколько номер следующего целого кадра может обогнать последний прочитанный.
// Номера пакетов идут подряд, так что это предел числа потерянных пакетов в одном участке;
// заодно отсекает случайные байты, похожие на заголовок кадра, ещё до подсчёта CRC.
const maxSeqGap = 1 << 24

// ScanAll читает все кадры файла версии version после заголовка и отдаёт целые в fn. На битом кадре ищет дальше
// следующий целый (resync): порча посреди файла (битый сектор) стоит только испорченных
// пакетов, а не всего, что записано после них. Ошибка — только ввода-вывода.
// size — не меньше HeaderSize.
func ScanAll(r io.ReaderAt, size int64, version int, fn func(frameOff int64, seq uint64, ops []RawOp)) (ScanResult, error) {
	var res ScanResult
	var lastSeq uint64
	off := int64(HeaderSize)
	for {
		end, err := Scan(r, off, size, version, func(frameOff int64, seq uint64, ops []RawOp) {
			lastSeq = seq
			fn(frameOff, seq, ops)
		})
		if err != nil {
			return res, err
		}
		res.End = end
		if end >= size {
			return res, nil
		}
		next, err := resync(r, end, size, lastSeq, version)
		if err != nil || next < 0 {
			return res, err
		}
		res.Damaged = append(res.Damaged, Damage{Offset: end, Bytes: next - end})
		off = next
	}
}

// resync ищет после from первый целый кадр с номером после lastSeq. -1 — таких нет: всё
// после from — оборванный хвост. Внутри значений кадр найтись не может: значения — JSON, а
// в заголовке кадра есть нулевые байты, которых в JSON-тексте не бывает.
func resync(r io.ReaderAt, from, size int64, lastSeq uint64, version int) (int64, error) {
	buf, err := io.ReadAll(io.NewSectionReader(r, from, size-from))
	if err != nil {
		return -1, err
	}
	for i := 1; i+FrameHead+bodyHead <= len(buf); i++ {
		n := int(LE.Uint32(buf[i:]))
		if n < bodyHead || n > MaxFrame-FrameHead || i+FrameHead+n > len(buf) {
			continue
		}
		body := buf[i+FrameHead : i+FrameHead+n]
		if seq := LE.Uint64(body); seq <= lastSeq || seq > lastSeq+maxSeqGap {
			continue
		}
		if crc32.Checksum(body, Castagnoli) != LE.Uint32(buf[i+4:]) {
			continue
		}
		if _, _, err := DecodeBody(body, version); err != nil {
			continue
		}
		return from + int64(i), nil
	}
	return -1, nil
}

// Scan читает кадры версии version с from подряд и отдаёт целые в fn. Возвращает конец последнего целого
// кадра: дальше — конец файла или битый кадр. Ошибка — только ввода-вывода.
func Scan(r io.ReaderAt, from, size int64, version int, fn func(frameOff int64, seq uint64, ops []RawOp)) (int64, error) {
	br := bufio.NewReaderSize(io.NewSectionReader(r, from, size-from), 1<<20)
	off := from
	var head [FrameHead]byte
	var body []byte
	for {
		if _, err := io.ReadFull(br, head[:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return off, nil
			}
			return off, err
		}
		n := int(LE.Uint32(head[:]))
		if n < bodyHead || n > MaxFrame-FrameHead {
			return off, nil
		}
		if cap(body) < n {
			body = make([]byte, n)
		}
		body = body[:n]
		if _, err := io.ReadFull(br, body); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return off, nil
			}
			return off, err
		}
		if crc32.Checksum(body, Castagnoli) != LE.Uint32(head[4:]) {
			return off, nil
		}
		seq, ops, err := DecodeBody(body, version)
		if err != nil {
			return off, nil
		}
		fn(off, seq, ops)
		off += int64(FrameHead + n)
	}
}
