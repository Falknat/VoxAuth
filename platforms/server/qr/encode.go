// Package qr — QR-код на stdlib: кодировщик (байтовый режим, версии 1–40), вывод в PNG и SVG и
// декодер картинок (Decode). Своё, а не библиотека: сервер и программа — только stdlib.
// Алгоритм — по ISO/IEC 18004, раскладка и таблицы — как в эталонной реализации Nayuki.
package qr

import (
	"errors"
	"math"
)

// Level — уровень коррекции ошибок.
type Level int

const (
	L Level = iota // ~7 %
	M              // ~15 %
	Q              // ~25 %
	H              // ~30 %
)

// формат QR кодирует уровни не по порядку
var levelBits = [4]int{1, 0, 3, 2}

// Байты коррекции на блок и число блоков: [уровень][версия], версия 0 не бывает.
var eccPerBlock = [4][41]int{
	{-1, 7, 10, 15, 20, 26, 18, 20, 24, 30, 18, 20, 24, 26, 30, 22, 24, 28, 30, 28, 28, 28, 28, 30, 30, 26, 28, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30},
	{-1, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26, 30, 22, 22, 24, 24, 28, 28, 26, 26, 26, 26, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28},
	{-1, 13, 22, 18, 26, 18, 24, 18, 22, 20, 24, 28, 26, 24, 20, 30, 24, 28, 28, 26, 30, 28, 30, 30, 30, 30, 28, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30},
	{-1, 17, 28, 22, 16, 22, 28, 26, 26, 24, 28, 24, 28, 22, 24, 24, 30, 28, 28, 26, 28, 30, 24, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30},
}

var numBlocks = [4][41]int{
	{-1, 1, 1, 1, 1, 1, 2, 2, 2, 2, 4, 4, 4, 4, 4, 6, 6, 6, 6, 7, 8, 8, 9, 9, 10, 12, 12, 12, 13, 14, 15, 16, 17, 18, 19, 19, 20, 21, 22, 24, 25},
	{-1, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5, 5, 8, 9, 9, 10, 10, 11, 13, 14, 16, 17, 17, 18, 20, 21, 23, 25, 26, 28, 29, 31, 33, 35, 37, 38, 40, 43, 45, 47, 49},
	{-1, 1, 1, 2, 2, 4, 4, 6, 6, 8, 8, 8, 10, 12, 16, 12, 17, 16, 18, 21, 20, 23, 23, 25, 27, 29, 34, 34, 35, 38, 40, 43, 45, 48, 51, 53, 56, 59, 62, 65, 68},
	{-1, 1, 1, 2, 4, 4, 4, 5, 6, 8, 8, 11, 11, 16, 16, 18, 16, 19, 21, 25, 25, 25, 34, 30, 32, 35, 37, 40, 42, 45, 48, 51, 54, 57, 60, 63, 66, 70, 74, 77, 81},
}

// ErrTooLong — данные не помещаются даже в версию 40.
var ErrTooLong = errors.New("qr: слишком много данных")

// Code — готовый QR-код: квадрат Size×Size, true — тёмный модуль.
type Code struct {
	Size    int
	Version int
	modules [][]bool
}

// Dark — тёмный ли модуль (x — столбец, y — строка). За краем — светлый (тихая зона).
func (c *Code) Dark(x, y int) bool {
	return x >= 0 && y >= 0 && x < c.Size && y < c.Size && c.modules[y][x]
}

// Encode кодирует байты в байтовом режиме: наименьшая версия, где данные помещаются с уровнем lvl.
func Encode(data []byte, lvl Level) (*Code, error) {
	ver := 0
	for v := 1; v <= 40; v++ {
		cc := 8
		if v >= 10 {
			cc = 16
		}
		if 4+cc+8*len(data) <= dataCodewords(v, lvl)*8 && len(data) < 1<<cc {
			ver = v
			break
		}
	}
	if ver == 0 {
		return nil, ErrTooLong
	}

	// поток бит: режим 0100, длина, данные, терминатор, выравнивание, заполнители
	var bb bitBuf
	bb.put(0x4, 4)
	if ver >= 10 {
		bb.put(len(data), 16)
	} else {
		bb.put(len(data), 8)
	}
	for _, b := range data {
		bb.put(int(b), 8)
	}
	capBits := dataCodewords(ver, lvl) * 8
	bb.put(0, min(4, capBits-bb.n))
	bb.put(0, (8-bb.n%8)%8)
	for pad := 0xEC; bb.n < capBits; pad ^= 0xEC ^ 0x11 {
		bb.put(pad, 8)
	}

	c := newCode(ver)
	c.drawFunction()
	c.drawCodewords(interleave(bb.bytes, ver, lvl))

	best, bestPen := 0, math.MaxInt
	for m := 0; m < 8; m++ {
		c.applyMask(m)
		c.drawFormat(lvl, m)
		if p := c.penalty(); p < bestPen {
			best, bestPen = m, p
		}
		c.applyMask(m) // XOR — повторное наложение снимает маску
	}
	c.applyMask(best)
	c.drawFormat(lvl, best)
	return &Code{Size: c.size, Version: ver, modules: c.mod}, nil
}

type bitBuf struct {
	bytes []byte
	n     int
}

func (b *bitBuf) put(v, bits int) {
	for i := bits - 1; i >= 0; i-- {
		if b.n%8 == 0 {
			b.bytes = append(b.bytes, 0)
		}
		if (v>>uint(i))&1 != 0 {
			b.bytes[b.n/8] |= 0x80 >> uint(b.n%8)
		}
		b.n++
	}
}

// rawModules — модулей под данные и коррекцию (без служебных узоров) в версии ver.
func rawModules(ver int) int {
	r := (16*ver+128)*ver + 64
	if ver >= 2 {
		na := ver/7 + 2
		r -= (25*na-10)*na - 55
		if ver >= 7 {
			r -= 36
		}
	}
	return r
}

func dataCodewords(ver int, lvl Level) int {
	return rawModules(ver)/8 - eccPerBlock[lvl][ver]*numBlocks[lvl][ver]
}

// interleave делит данные на блоки, добавляет коррекцию и перемежает блоки.
func interleave(data []byte, ver int, lvl Level) []byte {
	nb := numBlocks[lvl][ver]
	ecc := eccPerBlock[lvl][ver]
	raw := rawModules(ver) / 8
	short := nb - raw%nb
	shortLen := raw / nb
	div := rsDivisor(ecc)
	blocks := make([][]byte, nb)
	k := 0
	for i := range blocks {
		n := shortLen - ecc
		if i >= short {
			n++
		}
		dat := append([]byte(nil), data[k:k+n]...)
		k += n
		e := rsRemainder(dat, div)
		if i < short {
			dat = append(dat, 0)
		}
		blocks[i] = append(dat, e...)
	}
	out := make([]byte, 0, raw)
	for i := range blocks[0] {
		for j, b := range blocks {
			if i != shortLen-ecc || j >= short {
				out = append(out, b[i])
			}
		}
	}
	return out
}

type grid struct {
	size int
	mod  [][]bool
	fn   [][]bool // служебные модули: маска и данные их не трогают
	ver  int
}

func newCode(ver int) *grid {
	g := &grid{size: ver*4 + 17, ver: ver}
	g.mod = make([][]bool, g.size)
	g.fn = make([][]bool, g.size)
	for i := range g.mod {
		g.mod[i] = make([]bool, g.size)
		g.fn[i] = make([]bool, g.size)
	}
	return g
}

func (g *grid) set(x, y int, dark bool) {
	g.mod[y][x] = dark
	g.fn[y][x] = true
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (g *grid) drawFunction() {
	for i := 0; i < g.size; i++ {
		g.set(6, i, i%2 == 0)
		g.set(i, 6, i%2 == 0)
	}
	for _, p := range [][2]int{{3, 3}, {g.size - 4, 3}, {3, g.size - 4}} {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				x, y := p[0]+dx, p[1]+dy
				if x >= 0 && y >= 0 && x < g.size && y < g.size {
					d := max(abs(dx), abs(dy))
					g.set(x, y, d != 2 && d != 4)
				}
			}
		}
	}
	pos := alignPositions(g.ver)
	n := len(pos)
	for i := range pos {
		for j := range pos {
			if (i == 0 && j == 0) || (i == 0 && j == n-1) || (i == n-1 && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					g.set(pos[i]+dx, pos[j]+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	g.drawFormat(M, 0) // место под формат; настоящий — после выбора маски
	if g.ver >= 7 {
		rem := g.ver
		for i := 0; i < 12; i++ {
			rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
		}
		bits := g.ver<<12 | rem
		for i := 0; i < 18; i++ {
			dark := (bits>>uint(i))&1 != 0
			a, b := g.size-11+i%3, i/3
			g.set(a, b, dark)
			g.set(b, a, dark)
		}
	}
}

func alignPositions(ver int) []int {
	if ver == 1 {
		return nil
	}
	n := ver/7 + 2
	step := (ver*8 + n*3 + 5) / (n*4 - 4) * 2
	res := make([]int, n)
	res[0] = 6
	for i, p := n-1, ver*4+10; i >= 1; i, p = i-1, p-step {
		res[i] = p
	}
	return res
}

func (g *grid) drawFormat(lvl Level, mask int) {
	data := levelBits[lvl]<<3 | mask
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := (data<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return (bits>>uint(i))&1 != 0 }
	for i := 0; i <= 5; i++ {
		g.set(8, i, bit(i))
	}
	g.set(8, 7, bit(6))
	g.set(8, 8, bit(7))
	g.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		g.set(14-i, 8, bit(i))
	}
	for i := 0; i < 8; i++ {
		g.set(g.size-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		g.set(8, g.size-15+i, bit(i))
	}
	g.set(8, g.size-8, true)
}

// drawCodewords раскладывает байты змейкой по парам столбцов снизу вверх и обратно.
func (g *grid) drawCodewords(data []byte) {
	i := 0
	for right := g.size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < g.size; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				y := vert
				if (right+1)&2 == 0 {
					y = g.size - 1 - vert
				}
				if !g.fn[y][x] && i < len(data)*8 {
					g.mod[y][x] = (data[i>>3]>>uint(7-i&7))&1 != 0
					i++
				}
			}
		}
	}
}

func (g *grid) applyMask(m int) {
	for y := 0; y < g.size; y++ {
		for x := 0; x < g.size; x++ {
			if g.fn[y][x] {
				continue
			}
			var inv bool
			switch m {
			case 0:
				inv = (x+y)%2 == 0
			case 1:
				inv = y%2 == 0
			case 2:
				inv = x%3 == 0
			case 3:
				inv = (x+y)%3 == 0
			case 4:
				inv = (x/3+y/2)%2 == 0
			case 5:
				inv = x*y%2+x*y%3 == 0
			case 6:
				inv = (x*y%2+x*y%3)%2 == 0
			case 7:
				inv = ((x+y)%2+x*y%3)%2 == 0
			}
			if inv {
				g.mod[y][x] = !g.mod[y][x]
			}
		}
	}
}

// penalty — штраф маски по четырём правилам стандарта; меньше — лучше читается.
func (g *grid) penalty() int {
	n := g.size
	at := func(x, y int, col bool) bool {
		if col {
			return g.mod[x][y]
		}
		return g.mod[y][x]
	}
	p := 0
	finder := []bool{true, false, true, true, true, false, true}
	for _, col := range []bool{false, true} {
		for y := 0; y < n; y++ {
			run := 1
			for x := 1; x <= n; x++ {
				if x < n && at(x, y, col) == at(x-1, y, col) {
					run++
					continue
				}
				if run >= 5 {
					p += 3 + run - 5
				}
				run = 1
			}
			// 1:1:3:1:1 со светлыми четырьмя модулями с одной из сторон
			for x := 0; x+7 <= n; x++ {
				ok := true
				for k, d := range finder {
					if at(x+k, y, col) != d {
						ok = false
						break
					}
				}
				if !ok {
					continue
				}
				light := func(from, to int) bool {
					for k := from; k < to; k++ {
						if k >= 0 && k < n && at(k, y, col) {
							return false
						}
					}
					return true
				}
				if light(x-4, x) || light(x+7, x+11) {
					p += 40
				}
			}
		}
	}
	dark := 0
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if g.mod[y][x] {
				dark++
			}
			if x+1 < n && y+1 < n {
				c := g.mod[y][x]
				if c == g.mod[y][x+1] && c == g.mod[y+1][x] && c == g.mod[y+1][x+1] {
					p += 3
				}
			}
		}
	}
	total := n * n
	k := (abs(dark*20-total*10)+total-1)/total - 1
	return p + k*10
}
