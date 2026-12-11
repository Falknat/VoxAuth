package lsm

// Таблица в памяти для LSM — skiplist: вставка и поиск за O(log n), обход по порядку ключей
// без сортировки. Не потокобезопасна: доступ держит мьютекс LSM.

const (
	slMaxLevel = 20
	slP        = 4 // вероятность уровня 1/4
)

type slNode struct {
	key  string
	val  []byte
	del  bool // удаление (tombstone): при сбросе попадает в сегмент, чтобы перекрыть старые
	next []*slNode
}

type skiplist struct {
	head  slNode
	level int
	rnd   uint64
	n     int
	bytes int // примерный объём: ключи + значения + узел (для порога сброса)
}

func newSkiplist() *skiplist {
	return &skiplist{head: slNode{next: make([]*slNode, slMaxLevel)}, level: 1, rnd: 0x9E3779B97F4A7C15}
}

func (s *skiplist) randLevel() int {
	l := 1
	for l < slMaxLevel {
		// xorshift64: генератор без блокировок и без math/rand
		s.rnd ^= s.rnd << 13
		s.rnd ^= s.rnd >> 7
		s.rnd ^= s.rnd << 17
		if s.rnd%slP != 0 {
			break
		}
		l++
	}
	return l
}

// set — записать (или пометить удалённым) ключ.
func (s *skiplist) set(key string, val []byte, del bool) {
	var prev [slMaxLevel]*slNode
	x := &s.head
	for i := s.level - 1; i >= 0; i-- {
		for x.next[i] != nil && x.next[i].key < key {
			x = x.next[i]
		}
		prev[i] = x
	}
	if n := x.next[0]; n != nil && n.key == key {
		s.bytes += len(val) - len(n.val)
		n.val, n.del = val, del
		return
	}
	l := s.randLevel()
	if l > s.level {
		for i := s.level; i < l; i++ {
			prev[i] = &s.head
		}
		s.level = l
	}
	n := &slNode{key: key, val: val, del: del, next: make([]*slNode, l)}
	for i := 0; i < l; i++ {
		n.next[i] = prev[i].next[i]
		prev[i].next[i] = n
	}
	s.n++
	s.bytes += len(key) + len(val) + 80 + 8*l
}

// seek — первый узел с ключом ≥ key; nil — таких нет.
func (s *skiplist) seek(key string) *slNode {
	x := &s.head
	for i := s.level - 1; i >= 0; i-- {
		for x.next[i] != nil && x.next[i].key < key {
			x = x.next[i]
		}
	}
	return x.next[0]
}

func (s *skiplist) get(key string) *slNode {
	if n := s.seek(key); n != nil && n.key == key {
		return n
	}
	return nil
}
