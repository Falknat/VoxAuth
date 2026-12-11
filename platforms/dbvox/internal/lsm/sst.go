package lsm

import (
	"bufio"
	"container/list"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"sort"
	"sync"

	"dbvox/internal/storage"
)

// Сегмент LSM — неизменяемый файл с записями по возрастанию ключа:
//
//	блоки данных | индекс блоков | подвал
//	блок:   записи | точки рестарта (u32…) | число рестартов u32 | CRC32C u32
//	запись: общая длина с предыдущим ключом uvarint | остаток ключа uvarint | длина значения
//	        uvarint | флаг u8 (1 — удаление) | остаток ключа | значение
//	индекс: на блок — длина последнего ключа uvarint | ключ | смещение u64 | длина u32; CRC32C u32
//	подвал: смещение индекса u64 | длина индекса u32 | записей u64 | "DVSTv1\0\0" | CRC32C u32
//
// Общее начало ключей сжимается (ключи метрик длинные и похожие: «агент/метрика/время»),
// каждые sstRestart записей — ключ целиком: по ним блок можно разбирать с середины. Индекс
// блоков держится в памяти целиком (запись на 16 КБ данных), сами блоки читаются с диска,
// проверяются по CRC и разбираются один раз — дальше берутся из blockCache.

const (
	sstBlock    = 16 << 10
	sstRestart  = 16
	sstMagic    = "DVSTv1\x00\x00"
	sstOldMagic = "VSSTv1\x00\x00" // форматы 1 и 2: устройство то же

	sstFooterSz = 8 + 4 + 8 + 8 + 4
)

var errBadSegment = errors.New("dbvox: битый сегмент LSM")

type sstIndex struct {
	last string // последний ключ блока
	off  int64
	n    uint32
}

type sstWriter struct {
	f        *os.File
	w        *bufio.Writer
	off      int64
	block    []byte
	restarts []uint32
	inBlock  int
	prev     []byte
	last     string
	index    []sstIndex
	count    uint64
}

func newSSTWriter(f *os.File) *sstWriter {
	return &sstWriter{f: f, w: bufio.NewWriterSize(f, 1<<20)}
}

// add — запись; ключи строго по возрастанию.
func (s *sstWriter) add(key string, val []byte, del bool) error {
	shared := 0
	if s.inBlock%sstRestart == 0 {
		s.restarts = append(s.restarts, uint32(len(s.block)))
	} else {
		for shared < len(s.prev) && shared < len(key) && s.prev[shared] == key[shared] {
			shared++
		}
	}
	s.block = binary.AppendUvarint(s.block, uint64(shared))
	s.block = binary.AppendUvarint(s.block, uint64(len(key)-shared))
	s.block = binary.AppendUvarint(s.block, uint64(len(val)))
	flag := byte(0)
	if del {
		flag = 1
	}
	s.block = append(s.block, flag)
	s.block = append(s.block, key[shared:]...)
	s.block = append(s.block, val...)
	s.prev = append(s.prev[:0], key...)
	s.last = key
	s.inBlock++
	s.count++
	if len(s.block) >= sstBlock {
		return s.flushBlock()
	}
	return nil
}

func (s *sstWriter) flushBlock() error {
	if s.inBlock == 0 {
		return nil
	}
	for _, r := range s.restarts {
		s.block = binary.LittleEndian.AppendUint32(s.block, r)
	}
	s.block = binary.LittleEndian.AppendUint32(s.block, uint32(len(s.restarts)))
	s.block = binary.LittleEndian.AppendUint32(s.block, crc32.Checksum(s.block, storage.Castagnoli))
	if _, err := s.w.Write(s.block); err != nil {
		return err
	}
	s.index = append(s.index, sstIndex{last: s.last, off: s.off, n: uint32(len(s.block))})
	s.off += int64(len(s.block))
	s.block, s.restarts, s.inBlock = s.block[:0], s.restarts[:0], 0
	return nil
}

// finish дописывает индекс и подвал и сбрасывает файл на диск.
func (s *sstWriter) finish() error {
	if err := s.flushBlock(); err != nil {
		return err
	}
	var idx []byte
	for _, e := range s.index {
		idx = binary.AppendUvarint(idx, uint64(len(e.last)))
		idx = append(idx, e.last...)
		idx = binary.LittleEndian.AppendUint64(idx, uint64(e.off))
		idx = binary.LittleEndian.AppendUint32(idx, e.n)
	}
	idx = binary.LittleEndian.AppendUint32(idx, crc32.Checksum(idx, storage.Castagnoli))
	if _, err := s.w.Write(idx); err != nil {
		return err
	}
	foot := binary.LittleEndian.AppendUint64(nil, uint64(s.off))
	foot = binary.LittleEndian.AppendUint32(foot, uint32(len(idx)))
	foot = binary.LittleEndian.AppendUint64(foot, s.count)
	foot = append(foot, sstMagic...)
	foot = binary.LittleEndian.AppendUint32(foot, crc32.Checksum(foot, storage.Castagnoli))
	if _, err := s.w.Write(foot); err != nil {
		return err
	}
	if err := s.w.Flush(); err != nil {
		return err
	}
	return s.f.Sync()
}

// segment — открытый сегмент.
type segment struct {
	name  string // имя файла в каталоге LSM
	f     *os.File
	size  int64
	count uint64
	index []sstIndex
	cache *blockCache
	old   bool // сигнатура sstOldMagic: при открытии на запись переписывается
}

// blockCache — последние прочитанные блоки сегментов в разобранном виде. Без него каждый
// Get заново читал бы блок с диска, проверял CRC и разбирал все его записи (сотни строк),
// причём в каждом сегменте, пока ключ не найдётся: на каждую запись —
// сотня таких чтений, десятки миллисекунд. Блоки неизменны, поэтому кэш не сбрасывается;
// блоки слитых сегментов просто вытесняются.
type blockCache struct {
	mu   sync.Mutex
	max  int
	size int
	ll   *list.List // свежие спереди
	m    map[blockKey]*list.Element
}

type blockKey struct {
	s *segment
	i int
}

type cached struct {
	key  blockKey
	es   []sstEntry
	size int
}

func newBlockCache(max int) *blockCache {
	return &blockCache{max: max, ll: list.New(), m: map[blockKey]*list.Element{}}
}

func (c *blockCache) get(k blockKey) ([]sstEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.m[k]; ok {
		c.ll.MoveToFront(e)
		return e.Value.(*cached).es, true
	}
	return nil, false
}

func (c *blockCache) put(k blockKey, es []sstEntry, size int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[k]; ok {
		return
	}
	c.m[k] = c.ll.PushFront(&cached{key: k, es: es, size: size})
	c.size += size
	for c.size > c.max && c.ll.Len() > 1 {
		e := c.ll.Back()
		v := e.Value.(*cached)
		c.ll.Remove(e)
		delete(c.m, v.key)
		c.size -= v.size
	}
}

func openSegment(path, name string, cache *blockCache) (*segment, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*segment, error) {
		f.Close()
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	st, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	if st.Size() < sstFooterSz {
		return fail(errBadSegment)
	}
	foot := make([]byte, sstFooterSz)
	if _, err := f.ReadAt(foot, st.Size()-sstFooterSz); err != nil {
		return fail(err)
	}
	mg := string(foot[20:28])
	if crc32.Checksum(foot[:sstFooterSz-4], storage.Castagnoli) != storage.LE.Uint32(foot[sstFooterSz-4:]) || mg != sstMagic && mg != sstOldMagic {
		return fail(errBadSegment)
	}
	idxOff, idxLen, count := int64(storage.LE.Uint64(foot)), int64(storage.LE.Uint32(foot[8:])), storage.LE.Uint64(foot[12:])
	if idxOff+idxLen+sstFooterSz != st.Size() || idxLen < 4 {
		return fail(errBadSegment)
	}
	raw := make([]byte, idxLen)
	if _, err := f.ReadAt(raw, idxOff); err != nil {
		return fail(err)
	}
	if crc32.Checksum(raw[:idxLen-4], storage.Castagnoli) != storage.LE.Uint32(raw[idxLen-4:]) {
		return fail(errBadSegment)
	}
	raw = raw[:idxLen-4]
	var index []sstIndex
	for len(raw) > 0 {
		n, k := binary.Uvarint(raw)
		if k <= 0 || uint64(len(raw)-k) < n+12 {
			return fail(errBadSegment)
		}
		raw = raw[k:]
		e := sstIndex{last: string(raw[:n])}
		raw = raw[n:]
		e.off, e.n = int64(storage.LE.Uint64(raw)), storage.LE.Uint32(raw[8:])
		raw = raw[12:]
		index = append(index, e)
	}
	return &segment{name: name, f: f, size: st.Size(), count: count, index: index, cache: cache, old: mg == sstOldMagic}, nil
}

func (s *segment) close() error { return s.f.Close() }

type sstEntry struct {
	key string
	val []byte
	del bool
}

// block — записи i-го блока целиком (из кэша или с диска). Срез общий: не менять.
func (s *segment) block(i int) ([]sstEntry, error) {
	k := blockKey{s, i}
	if es, ok := s.cache.get(k); ok {
		return es, nil
	}
	es, err := s.readBlock(i)
	if err != nil {
		return nil, err
	}
	// строки ключей, заголовки записей и сам блок (значения ссылаются в него)
	size := int(s.index[i].n) + len(es)*56
	for _, e := range es {
		size += len(e.key)
	}
	s.cache.put(k, es, size)
	return es, nil
}

func (s *segment) readBlock(i int) ([]sstEntry, error) {
	e := s.index[i]
	b := make([]byte, e.n)
	if _, err := s.f.ReadAt(b, e.off); err != nil {
		return nil, fmt.Errorf("%s: %w", s.name, err)
	}
	if len(b) < 8 || crc32.Checksum(b[:len(b)-4], storage.Castagnoli) != storage.LE.Uint32(b[len(b)-4:]) {
		return nil, fmt.Errorf("%s: блок %d: %w", s.name, i, errBadSegment)
	}
	b = b[:len(b)-4]
	nr := int(storage.LE.Uint32(b[len(b)-4:]))
	end := len(b) - 4 - 4*nr
	if nr <= 0 || end < 0 {
		return nil, fmt.Errorf("%s: блок %d: %w", s.name, i, errBadSegment)
	}
	b = b[:end]
	var out []sstEntry
	var prev []byte
	for len(b) > 0 {
		shared, k1 := binary.Uvarint(b)
		if k1 <= 0 {
			return nil, errBadSegment
		}
		b = b[k1:]
		rest, k2 := binary.Uvarint(b)
		if k2 <= 0 {
			return nil, errBadSegment
		}
		b = b[k2:]
		vl, k3 := binary.Uvarint(b)
		if k3 <= 0 || len(b) < k3+1 {
			return nil, errBadSegment
		}
		b = b[k3:]
		del := b[0] == 1
		b = b[1:]
		if shared > uint64(len(prev)) || uint64(len(b)) < rest+vl {
			return nil, errBadSegment
		}
		key := append(prev[:shared:shared], b[:rest]...)
		b = b[rest:]
		val := b[:vl:vl]
		b = b[vl:]
		out = append(out, sstEntry{key: string(key), val: val, del: del})
		prev = key
	}
	return out, nil
}

// seekBlock — номер первого блока, где могут быть ключи ≥ key; len(index) — таких нет.
func (s *segment) seekBlock(key string) int {
	return sort.Search(len(s.index), func(i int) bool { return s.index[i].last >= key })
}

// get — значение ключа: found=false — ключа в сегменте нет.
func (s *segment) get(key string) (val []byte, del, found bool, err error) {
	i := s.seekBlock(key)
	if i == len(s.index) {
		return nil, false, false, nil
	}
	es, err := s.block(i)
	if err != nil {
		return nil, false, false, err
	}
	j := sort.Search(len(es), func(j int) bool { return es[j].key >= key })
	if j < len(es) && es[j].key == key {
		return es[j].val, es[j].del, true, nil
	}
	return nil, false, false, nil
}

// iter — обход сегмента с ключа start по порядку.
type sstIter struct {
	s     *segment
	blk   int
	es    []sstEntry
	pos   int
	err   error
	valid bool
	raw   bool // читать с диска, не трогая кэш
}

func (s *segment) iter(start string) *sstIter {
	it := &sstIter{s: s, blk: s.seekBlock(start)}
	it.load()
	for it.valid && it.es[it.pos].key < start {
		it.next()
	}
	return it
}

func (it *sstIter) load() {
	it.valid = false
	for it.blk < len(it.s.index) {
		read := it.s.block
		if it.raw {
			read = it.s.readBlock
		}
		es, err := read(it.blk)
		if err != nil {
			it.err = err
			return
		}
		if len(es) > 0 {
			it.es, it.pos, it.valid = es, 0, true
			return
		}
		it.blk++
	}
}

func (it *sstIter) next() {
	it.pos++
	if it.pos >= len(it.es) {
		it.blk++
		it.load()
	}
}

func (it *sstIter) cur() sstEntry { return it.es[it.pos] }
