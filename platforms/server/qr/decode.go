package qr

import (
	"errors"
	"image"
	"math/bits"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
)

// ErrNotFound — на картинке нет читаемого QR-кода.
var ErrNotFound = errors.New("qr: код не найден")

var (
	errFormat  = errors.New("qr: формат не читается")
	errVersion = errors.New("qr: версия не совпала со стороной")
	errData    = errors.New("qr: данные испорчены")
)

// formatWords — все 32 слова формата с маской 0x5412; индекс — уровень (биты формата) и маска.
var formatWords = func() (w [32]int) {
	for d := range w {
		rem := d
		for i := 0; i < 10; i++ {
			rem = (rem << 1) ^ ((rem >> 9) * 0x537)
		}
		w[d] = (d<<10 | rem) ^ 0x5412
	}
	return w
}()

func versionWord(v int) int {
	rem := v
	for i := 0; i < 12; i++ {
		rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
	}
	return v<<12 | rem
}

// Decode находит QR-код на картинке и возвращает его содержимое. Кадр камеры, скриншот или
// файл: поворот, перспектива, неровный свет, зеркальный и светлый на тёмном.
func Decode(img image.Image) ([]byte, error) {
	lum, w, h := luminance(img)
	if w < 21 || h < 21 {
		return nil, ErrNotFound
	}
	full := plane{lum, w, h}
	// светлый код на тёмном — инверсия яркости, а не готовой чёрно-белой картинки: ровные
	// блоки бинаризатор считает фоном, и тёмный фон должен стать светлым до него
	inv := sync.OnceValue(full.inverted)
	// размытие 3×3 — для шумного кадра (темно, дешёвая камера): соринка в пиксель рвёт узор
	// искателя, а после размытия тонет в соседях. Первыми — без него: мелкий код оно портит
	blurred := sync.OnceValue(full.blurred)
	blurredInv := sync.OnceValue(func() plane { return inv().blurred() })
	sources := []func() plane{func() plane { return full }, inv, blurred, blurredInv}
	// вдвое меньший кадр камеры: усреднение 2×2 гасит шум и расфокус, у крупного кода модуль
	// становится соразмерен блоку бинаризатора, и проход вчетверо дешевле. Плотный код
	// читается с полного
	if min(w, h) >= 400 {
		half := sync.OnceValue(full.half)
		halfInv := sync.OnceValue(func() plane { return half().inverted() })
		sources = append([]func() plane{half, halfInv}, sources...)
	}
	type pass struct {
		src func() plane
		bin func([]uint8, int, int) *bitmap
	}
	var passes []pass
	for _, bin := range []func([]uint8, int, int) *bitmap{hybrid, global} {
		for _, s := range sources {
			passes = append(passes, pass{s, bin})
		}
	}
	// проходы независимы — на телефоне их делят ядра; первый прочитанный код и есть ответ,
	// остальные дорабатывают начатое и новых не берут
	var (
		next atomic.Int32
		done atomic.Bool
		wg   sync.WaitGroup
	)
	found := make(chan []byte, 1)
	for range min(runtime.NumCPU(), len(passes)) {
		wg.Go(func() {
			for !done.Load() {
				i := int(next.Add(1)) - 1
				if i >= len(passes) {
					return
				}
				p := passes[i]
				s := p.src()
				if data, ok := p.bin(s.lum, s.w, s.h).decode(); ok {
					done.Store(true)
					select {
					case found <- data:
					default:
					}
					return
				}
			}
		})
	}
	go func() {
		wg.Wait()
		close(found)
	}()
	if data, ok := <-found; ok {
		return data, nil
	}
	return nil, ErrNotFound
}

// plane — яркость 0…255 картинки w×h.
type plane struct {
	lum  []uint8
	w, h int
}

func (p plane) inverted() plane {
	out := make([]uint8, len(p.lum))
	for i, v := range p.lum {
		out[i] = 255 - v
	}
	return plane{out, p.w, p.h}
}

func (p plane) blurred() plane { return plane{blur(p.lum, p.w, p.h), p.w, p.h} }

// half — среднее по квадратам 2×2.
func (p plane) half() plane {
	w, h := p.w/2, p.h/2
	out := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		r0, r1 := p.lum[2*y*p.w:], p.lum[(2*y+1)*p.w:]
		for x := 0; x < w; x++ {
			out[y*w+x] = uint8((int(r0[2*x]) + int(r0[2*x+1]) + int(r1[2*x]) + int(r1[2*x+1]) + 2) / 4)
		}
	}
	return plane{out, w, h}
}

func blur(lum []uint8, w, h int) []uint8 {
	out := make([]uint8, len(lum))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			sum, n := 0, 0
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					if xx, yy := x+dx, y+dy; xx >= 0 && yy >= 0 && xx < w && yy < h {
						sum += int(lum[yy*w+xx])
						n++
					}
				}
			}
			out[y*w+x] = uint8(sum / n)
		}
	}
	return out
}

func (m *bitmap) decode() ([]byte, bool) {
	found := triples(m.finders())
	// зеркальный кадр (камера эмулятора, фронтальная камера): углы идут против часовой, и
	// чтение с переставленными верх-право / низ-лево даёт настоящую сетку
	for _, mirror := range []bool{false, true} {
		for _, t := range found {
			if mirror {
				t.tr, t.bl = t.bl, t.tr
			}
			ms := m.moduleSize(t)
			if !(ms > 0) {
				continue
			}
			// сторона по расстоянию между искателями может ошибиться на версию-две
			d := dimension(t, ms)
			tried := map[int]bool{}
			for _, dim := range []int{d, d - 4, d + 4, d - 8, d + 8} {
				if data, ok := m.tryDim(t, dim, ms, tried); ok {
					return data, true
				}
			}
		}
	}
	return nil, false
}

func (m *bitmap) tryDim(t triple, dim int, ms float64, tried map[int]bool) ([]byte, bool) {
	if dim < 21 || dim > 177 || tried[dim] {
		return nil, false
	}
	tried[dim] = true
	ver := 0
	try := func(br point, src float64) ([]byte, bool) {
		data, v, err := readGrid(m.sample(t, dim, br, src))
		if ver == 0 {
			ver = v
		}
		return data, err == nil
	}
	d3 := float64(dim) - 3.5
	for _, a := range m.locateAlignment(t, dim, ms) {
		if data, ok := try(a, d3-3); ok {
			return data, true
		}
	}
	// без узора четвёртый угол — как у параллелограмма, а под наклоном он съезжает: перебор
	// ±2 модуля вокруг. Неверную опору отсеет Рид — Соломон
	n := float64(dim - 7)
	ux := point{(t.tr.x - t.tl.x) / n, (t.tr.y - t.tl.y) / n}
	uy := point{(t.bl.x - t.tl.x) / n, (t.bl.y - t.tl.y) / n}
	base := point{t.tr.x - t.tl.x + t.bl.x, t.tr.y - t.tl.y + t.bl.y}
	for _, o := range cornerOffsets {
		br := point{base.x + o[0]*ux.x + o[1]*uy.x, base.y + o[0]*ux.y + o[1]*uy.y}
		if data, ok := try(br, d3); ok {
			return data, true
		}
	}
	if ver != 0 {
		return m.tryDim(t, 17+4*ver, ms, tried)
	}
	return nil, false
}

// cornerOffsets — сдвиги четвёртого угла в модулях, ближние первыми.
var cornerOffsets = func() [][2]float64 {
	var out [][2]float64
	for i := -2; i <= 2; i++ {
		for j := -2; j <= 2; j++ {
			out = append(out, [2]float64{float64(i), float64(j)})
		}
	}
	sort.Slice(out, func(a, b int) bool {
		return out[a][0]*out[a][0]+out[a][1]*out[a][1] < out[b][0]*out[b][0]+out[b][1]*out[b][1]
	})
	return out
}()

// readGrid — содержимое по модулям; не вышло — и по зеркальным (код сфотографирован с экрана
// фронтальной камерой или напечатан наоборот). ver — версия из блока версии, если она не
// совпала со стороной: тогда выборку повторяют с ней.
func readGrid(b [][]bool) ([]byte, int, error) {
	data, ver, err := readModules(b)
	if err == nil {
		return data, 0, nil
	}
	n := len(b)
	t := make([][]bool, n)
	for y := range t {
		t[y] = make([]bool, n)
		for x := range t[y] {
			t[y][x] = b[x][y]
		}
	}
	data, tver, terr := readModules(t)
	if terr == nil {
		return data, 0, nil
	}
	if ver == 0 {
		ver = tver
	}
	return nil, ver, err
}

func readModules(b [][]bool) ([]byte, int, error) {
	size := len(b)
	ver := (size - 17) / 4
	if ver >= 7 {
		if v, ok := readVersion(b); ok && v != ver {
			return nil, v, errVersion
		}
	}
	lvl, mask, ok := readFormat(b)
	if !ok {
		return nil, 0, errFormat
	}
	g := newCode(ver)
	g.drawFunction()
	for y := range b {
		copy(g.mod[y], b[y])
	}
	g.applyMask(mask)
	data, err := deinterleave(g.readCodewords(), ver, lvl)
	if err != nil {
		return nil, 0, err
	}
	out, err := segments(data, ver)
	return out, 0, err
}

func readFormat(b [][]bool) (Level, int, bool) {
	at := func(x, y int) int {
		if b[y][x] {
			return 1
		}
		return 0
	}
	size := len(b)
	var a, c int
	for i := 0; i <= 5; i++ {
		a |= at(8, i) << i
	}
	a |= at(8, 7)<<6 | at(8, 8)<<7 | at(7, 8)<<8
	for i := 9; i < 15; i++ {
		a |= at(14-i, 8) << i
	}
	for i := 0; i < 8; i++ {
		c |= at(size-1-i, 8) << i
	}
	for i := 8; i < 15; i++ {
		c |= at(8, size-15+i) << i
	}
	best, bestD := -1, 4
	for d, w := range formatWords {
		for _, v := range []int{a, c} {
			if n := bits.OnesCount(uint(v ^ w)); n < bestD {
				best, bestD = d, n
			}
		}
	}
	if best < 0 {
		return 0, 0, false
	}
	for l, v := range levelBits {
		if v == best>>3 {
			return Level(l), best & 7, true
		}
	}
	return 0, 0, false
}

func readVersion(b [][]bool) (int, bool) {
	size := len(b)
	var a, c int
	for i := 0; i < 18; i++ {
		x, y := size-11+i%3, i/3
		if b[y][x] {
			a |= 1 << i
		}
		if b[x][y] {
			c |= 1 << i
		}
	}
	best, bestD := 0, 4
	for v := 7; v <= 40; v++ {
		w := versionWord(v)
		for _, got := range []int{a, c} {
			if n := bits.OnesCount(uint(got ^ w)); n < bestD {
				best, bestD = v, n
			}
		}
	}
	return best, best != 0
}

// readCodewords — байты в том же порядке змейкой, в каком их раскладывает drawCodewords.
func (g *grid) readCodewords() []byte {
	n := rawModules(g.ver) / 8
	out := make([]byte, n)
	i := 0
	for right := g.size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < g.size; vert++ {
			for j := 0; j < 2; j++ {
				x, y := right-j, vert
				if (right+1)&2 == 0 {
					y = g.size - 1 - vert
				}
				if !g.fn[y][x] && i < n*8 {
					if g.mod[y][x] {
						out[i>>3] |= 0x80 >> uint(i&7)
					}
					i++
				}
			}
		}
	}
	return out
}

// deinterleave — обратное interleave: блоки, исправление ошибок, данные подряд.
func deinterleave(raw []byte, ver int, lvl Level) ([]byte, error) {
	nb := numBlocks[lvl][ver]
	ecc := eccPerBlock[lvl][ver]
	total := rawModules(ver) / 8
	short := nb - total%nb
	shortLen := total / nb
	blocks := make([][]byte, nb)
	for i := range blocks {
		blocks[i] = make([]byte, shortLen+1)
	}
	k := 0
	for i := 0; i <= shortLen; i++ {
		for j := range blocks {
			if i != shortLen-ecc || j >= short {
				blocks[j][i] = raw[k]
				k++
			}
		}
	}
	var out []byte
	for j, blk := range blocks {
		if j < short {
			blk = append(blk[:shortLen-ecc], blk[shortLen-ecc+1:]...)
		}
		if err := rsCorrect(blk, ecc); err != nil {
			return nil, err
		}
		out = append(out, blk[:len(blk)-ecc]...)
	}
	return out, nil
}

type bitReader struct {
	b   []byte
	pos int
}

func (r *bitReader) left() int { return len(r.b)*8 - r.pos }

func (r *bitReader) read(n int) (int, bool) {
	if n > r.left() {
		return 0, false
	}
	v := 0
	for i := 0; i < n; i++ {
		v = v<<1 | int(r.b[r.pos>>3]>>uint(7-r.pos&7))&1
		r.pos++
	}
	return v, true
}

const alnum = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ $%*+-./:"

// segments — разбор потока бит: цифровой, буквенно-цифровой, байтовый режимы и кандзи; ECI и
// служебные режимы пропускаются (кодировку текста знает тот, кто код выпустил).
func segments(data []byte, ver int) ([]byte, error) {
	group := 0
	if ver >= 27 {
		group = 2
	} else if ver >= 10 {
		group = 1
	}
	r := &bitReader{b: data}
	var out []byte
	need := func(n int) (int, error) {
		v, ok := r.read(n)
		if !ok {
			return 0, errData
		}
		return v, nil
	}
	for r.left() >= 4 {
		mode, _ := r.read(4)
		switch mode {
		case 0:
			return out, nil
		case 1:
			n, err := need([3]int{10, 12, 14}[group])
			if err != nil {
				return nil, err
			}
			for n > 0 {
				digits, width := min(n, 3), [4]int{0, 4, 7, 10}[min(n, 3)]
				v, err := need(width)
				if err != nil {
					return nil, err
				}
				s := []byte{byte('0' + v/100%10), byte('0' + v/10%10), byte('0' + v%10)}
				out = append(out, s[3-digits:]...)
				n -= digits
			}
		case 2:
			n, err := need([3]int{9, 11, 13}[group])
			if err != nil {
				return nil, err
			}
			for ; n >= 2; n -= 2 {
				v, err := need(11)
				if err != nil || v/45 >= 45 {
					return nil, errData
				}
				out = append(out, alnum[v/45], alnum[v%45])
			}
			if n == 1 {
				v, err := need(6)
				if err != nil || v >= 45 {
					return nil, errData
				}
				out = append(out, alnum[v])
			}
		case 4:
			n, err := need([3]int{8, 16, 16}[group])
			if err != nil {
				return nil, err
			}
			for ; n > 0; n-- {
				v, err := need(8)
				if err != nil {
					return nil, err
				}
				out = append(out, byte(v))
			}
		case 8:
			n, err := need([3]int{8, 10, 12}[group])
			if err != nil {
				return nil, err
			}
			for ; n > 0; n-- {
				v, err := need(13)
				if err != nil {
					return nil, err
				}
				a := (v/0xC0)<<8 | v%0xC0
				if a < 0x1F00 {
					a += 0x8140
				} else {
					a += 0xC140
				}
				out = append(out, byte(a>>8), byte(a))
			}
		case 7:
			first, err := need(8)
			if err != nil {
				return nil, err
			}
			switch {
			case first&0x80 == 0:
			case first&0xC0 == 0x80:
				_, err = need(8)
			case first&0xE0 == 0xC0:
				_, err = need(16)
			default:
				return nil, errData
			}
			if err != nil {
				return nil, err
			}
		case 3:
			if _, err := need(16); err != nil {
				return nil, err
			}
		case 5:
		case 9:
			if _, err := need(8); err != nil {
				return nil, err
			}
		default:
			return nil, errData
		}
	}
	return out, nil
}
