package qr

import (
	"image"
	"math"
	"sort"
)

// Поиск QR-кода на картинке: яркость → чёрно-белое (своё на каждые 8×8 пикселей — тени и блики
// камеры), три искателя 1:1:3:1:1, выравнивающий узор у больших версий, перспектива, выборка
// модулей. Подход — как у ZXing, без его эвристик под штрихкоды.

type bitmap struct {
	w, h int
	px   []bool // true — тёмный
}

func (m *bitmap) at(x, y int) bool {
	return x >= 0 && y >= 0 && x < m.w && y < m.h && m.px[y*m.w+x]
}

// maxSide — больше этого картинка уменьшается: камера даёт и 4K, а код в кадре крупный.
const maxSide = 1400

// luminance — яркость пикселей 0…255.
func luminance(img image.Image) (lum []uint8, w, h int) {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	k := 1
	for max(sw, sh)/k > maxSide {
		k++
	}
	w, h = sw/k, sh/k
	lum = make([]uint8, w*h)
	if yc, ok := img.(*image.YCbCr); ok && k == 1 {
		for row := 0; row < h; row++ {
			copy(lum[row*w:(row+1)*w], yc.Y[yc.YOffset(b.Min.X, b.Min.Y+row):])
		}
		return lum, w, h
	}
	for row := 0; row < h; row++ {
		for col := 0; col < w; col++ {
			var sum uint32
			for dy := 0; dy < k; dy++ {
				for dx := 0; dx < k; dx++ {
					r, g, bb, a := img.At(b.Min.X+col*k+dx, b.Min.Y+row*k+dy).RGBA()
					// прозрачное — как белая бумага под ним
					wbg := 0xffff - a
					r, g, bb = r+wbg, g+wbg, bb+wbg
					sum += (299*r + 587*g + 114*bb) / 1000 >> 8
				}
			}
			lum[row*w+col] = uint8(sum / uint32(k*k))
		}
	}
	return lum, w, h
}

// hybrid — порог по блокам 8×8, сглаженный средним 5×5 соседних блоков.
func hybrid(lum []uint8, w, h int) *bitmap {
	const bs = 8
	if w < bs*5 || h < bs*5 {
		return global(lum, w, h)
	}
	bw, bh := (w+bs-1)/bs, (h+bs-1)/bs
	bp := make([]int, bw*bh)
	for by := 0; by < bh; by++ {
		yo := min(by*bs, h-bs)
		for bx := 0; bx < bw; bx++ {
			xo := min(bx*bs, w-bs)
			sum, mn, mx := 0, 255, 0
			for yy := 0; yy < bs; yy++ {
				row := lum[(yo+yy)*w+xo : (yo+yy)*w+xo+bs]
				for _, v := range row {
					sum += int(v)
					mn = min(mn, int(v))
					mx = max(mx, int(v))
				}
			}
			avg := sum / (bs * bs)
			// ровный блок: скорее всего фон — считаем его светлым, если соседи не темнее
			if mx-mn <= 24 {
				avg = mn / 2
				if by > 0 && bx > 0 {
					an := (bp[(by-1)*bw+bx] + 2*bp[by*bw+bx-1] + bp[(by-1)*bw+bx-1]) / 4
					if mn < an {
						avg = an
					}
				}
			}
			bp[by*bw+bx] = avg
		}
	}
	m := &bitmap{w: w, h: h, px: make([]bool, w*h)}
	for by := 0; by < bh; by++ {
		yo := min(by*bs, h-bs)
		top := min(max(by, 2), bh-3)
		for bx := 0; bx < bw; bx++ {
			xo := min(bx*bs, w-bs)
			left := min(max(bx, 2), bw-3)
			sum := 0
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					sum += bp[(top+dy)*bw+left+dx]
				}
			}
			t := sum / 25
			for yy := 0; yy < bs; yy++ {
				for xx := 0; xx < bs; xx++ {
					i := (yo+yy)*w + xo + xx
					m.px[i] = int(lum[i]) <= t
				}
			}
		}
	}
	return m
}

// global — один порог на всю картинку (Оцу): запасной путь для ровных синтетических картинок.
func global(lum []uint8, w, h int) *bitmap {
	var hist [256]int
	for _, v := range lum {
		hist[v]++
	}
	total := len(lum)
	var sum float64
	for i, c := range hist {
		sum += float64(i * c)
	}
	var sumB, best float64
	wB, t := 0, 127
	for i, c := range hist {
		wB += c
		if wB == 0 {
			continue
		}
		wF := total - wB
		if wF == 0 {
			break
		}
		sumB += float64(i * c)
		mB, mF := sumB/float64(wB), (sum-sumB)/float64(wF)
		if v := float64(wB) * float64(wF) * (mB - mF) * (mB - mF); v > best {
			best, t = v, i
		}
	}
	m := &bitmap{w: w, h: h, px: make([]bool, w*h)}
	for i, v := range lum {
		m.px[i] = int(v) <= t
	}
	return m
}

type point struct{ x, y float64 }

func dist(a, b point) float64 { return math.Hypot(a.x-b.x, a.y-b.y) }

// finder — кандидат в искатели: центр, размер модуля и сколько раз его нашли.
type finder struct {
	point
	ms    float64
	count int
}

// ratio — пять отрезков похожи на 1:1:3:1:1.
func ratio(c [5]int) bool {
	total := 0
	for _, v := range c {
		if v == 0 {
			return false
		}
		total += v
	}
	if total < 7 {
		return false
	}
	unit := float64(total) / 7
	v := unit / 2
	return math.Abs(unit-float64(c[0])) < v && math.Abs(unit-float64(c[1])) < v &&
		math.Abs(3*unit-float64(c[2])) < 3*v && math.Abs(unit-float64(c[3])) < v && math.Abs(unit-float64(c[4])) < v
}

func centerFromEnd(c [5]int, end int) float64 {
	return float64(end-c[4]-c[3]) - float64(c[2])/2
}

func sum5(c [5]int) int { return c[0] + c[1] + c[2] + c[3] + c[4] }

// crossVertical — проверка по столбцу x через строку y: тот же узор сверху вниз. Центр по y.
func (m *bitmap) crossVertical(x, y, maxCount, total int) (float64, bool) {
	var c [5]int
	i := y
	for i >= 0 && m.at(x, i) {
		c[2]++
		i--
	}
	for i >= 0 && !m.at(x, i) && c[1] <= maxCount {
		c[1]++
		i--
	}
	if i < 0 || c[1] > maxCount {
		return 0, false
	}
	for i >= 0 && m.at(x, i) && c[0] <= maxCount {
		c[0]++
		i--
	}
	if c[0] > maxCount {
		return 0, false
	}
	i = y + 1
	for i < m.h && m.at(x, i) {
		c[2]++
		i++
	}
	for i < m.h && !m.at(x, i) && c[3] <= maxCount {
		c[3]++
		i++
	}
	if i == m.h || c[3] > maxCount {
		return 0, false
	}
	for i < m.h && m.at(x, i) && c[4] <= maxCount {
		c[4]++
		i++
	}
	if c[4] > maxCount {
		return 0, false
	}
	if t := sum5(c); 5*abs(t-total) >= 2*total || !ratio(c) {
		return 0, false
	}
	return centerFromEnd(c, i), true
}

// crossHorizontal — то же по строке y через столбец x. Центр по x и длина узора.
func (m *bitmap) crossHorizontal(x, y, maxCount, total int) (float64, int, bool) {
	var c [5]int
	i := x
	for i >= 0 && m.at(i, y) {
		c[2]++
		i--
	}
	for i >= 0 && !m.at(i, y) && c[1] <= maxCount {
		c[1]++
		i--
	}
	if i < 0 || c[1] > maxCount {
		return 0, 0, false
	}
	for i >= 0 && m.at(i, y) && c[0] <= maxCount {
		c[0]++
		i--
	}
	if c[0] > maxCount {
		return 0, 0, false
	}
	i = x + 1
	for i < m.w && m.at(i, y) {
		c[2]++
		i++
	}
	for i < m.w && !m.at(i, y) && c[3] <= maxCount {
		c[3]++
		i++
	}
	if i == m.w || c[3] > maxCount {
		return 0, 0, false
	}
	for i < m.w && m.at(i, y) && c[4] <= maxCount {
		c[4]++
		i++
	}
	if c[4] > maxCount {
		return 0, 0, false
	}
	t := sum5(c)
	if 5*abs(t-total) >= 2*total || !ratio(c) {
		return 0, 0, false
	}
	return centerFromEnd(c, i), t, true
}

// finders — все кандидаты в искатели: узор по строке, подтверждённый по столбцу и снова по строке.
func (m *bitmap) finders() []*finder {
	var out []*finder
	add := func(c [5]int, end, y int) {
		total := sum5(c)
		cx := centerFromEnd(c, end)
		maxCount := c[2]*3/2 + 2
		cy, ok := m.crossVertical(int(cx), y, maxCount, total)
		if !ok {
			return
		}
		cx2, ht, ok := m.crossHorizontal(int(cx), int(cy), maxCount, total)
		if !ok {
			return
		}
		ms := float64(ht) / 7
		for _, f := range out {
			if math.Abs(cy-f.y) <= ms && math.Abs(cx2-f.x) <= ms && math.Abs(ms-f.ms) <= max(1, f.ms) {
				n := float64(f.count)
				f.x = (f.x*n + cx2) / (n + 1)
				f.y = (f.y*n + cy) / (n + 1)
				f.ms = (f.ms*n + ms) / (n + 1)
				f.count++
				return
			}
		}
		out = append(out, &finder{point: point{cx2, cy}, ms: ms, count: 1})
	}
	for y := 0; y < m.h; y++ {
		var c [5]int
		cur := 0
		for x := 0; x < m.w; x++ {
			if m.px[y*m.w+x] {
				if cur%2 == 1 {
					cur++
				}
				c[cur]++
				continue
			}
			if cur%2 == 0 {
				if cur == 0 && c[0] == 0 {
					continue
				}
				if cur == 4 {
					if ratio(c) {
						add(c, x, y)
					}
					c = [5]int{c[2], c[3], c[4], 1, 0}
					cur = 3
					continue
				}
				cur++
			}
			c[cur]++
		}
		if cur == 4 && ratio(c) {
			add(c, m.w, y)
		}
	}
	return out
}

// triple — три искателя: угол (верх-лево), верх-право и низ-лево.
type triple struct{ tl, tr, bl *finder }

// triples — тройки кандидатов, похожие на углы квадрата, лучшие первыми.
func triples(fs []*finder) []triple {
	sort.Slice(fs, func(i, j int) bool { return fs[i].count > fs[j].count })
	strong := fs[:0:0]
	for _, f := range fs {
		if f.count >= 2 {
			strong = append(strong, f)
		}
	}
	if len(strong) >= 3 {
		fs = strong
	}
	if len(fs) > 12 {
		fs = fs[:12]
	}
	if len(fs) < 3 {
		return nil
	}
	top := float64(fs[0].count)
	type scored struct {
		t     triple
		score float64
	}
	var list []scored
	for i := 0; i < len(fs); i++ {
		for j := i + 1; j < len(fs); j++ {
			for k := j + 1; k < len(fs); k++ {
				a, b, c := fs[i], fs[j], fs[k]
				lo := min(a.ms, b.ms, c.ms)
				hi := max(a.ms, b.ms, c.ms)
				if hi > lo*2 {
					continue
				}
				// угол — напротив самой длинной стороны
				ab, bc, ac := dist(a.point, b.point), dist(b.point, c.point), dist(a.point, c.point)
				corner, p, q := c, a, b
				hyp, l1, l2 := ab, ac, bc
				if bc >= ab && bc >= ac {
					corner, p, q, hyp, l1, l2 = a, b, c, bc, ab, ac
				} else if ac >= ab && ac >= bc {
					corner, p, q, hyp, l1, l2 = b, a, c, ac, ab, bc
				}
				ms := (a.ms + b.ms + c.ms) / 3
				if min(l1, l2) < 12*ms || max(l1, l2) > 200*ms {
					continue
				}
				legs := math.Abs(l1-l2) / max(l1, l2)
				right := math.Abs(hyp*hyp-(l1*l1+l2*l2)) / (l1*l1 + l2*l2)
				if legs > 0.5 || right > 0.5 {
					continue
				}
				// по часовой: верх-лево → верх-право → низ-лево
				if (q.x-corner.x)*(p.y-corner.y)-(q.y-corner.y)*(p.x-corner.x) < 0 {
					p, q = q, p
				}
				// настоящий искатель находится на многих строках подряд, случайный узор в
				// данных — на нескольких
				weak := 1 - float64(min(a.count, b.count, c.count))/top
				list = append(list, scored{triple{tl: corner, tr: q, bl: p}, legs + right + (hi-lo)/hi + weak})
			}
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].score < list[j].score })
	out := make([]triple, 0, 3)
	for i := 0; i < len(list) && i < 3; i++ {
		out = append(out, list[i].t)
	}
	return out
}

// bwbRun — путь по прямой от центра искателя до конца его внешней чёрной рамки (Брезенхэм):
// чёрное → белое → чёрное → белое. Длина в пикселях; не дошли — NaN.
func (m *bitmap) bwbRun(fx, fy, tx, ty int) float64 {
	steep := abs(ty-fy) > abs(tx-fx)
	if steep {
		fx, fy, tx, ty = fy, fx, ty, tx
	}
	dx, dy := abs(tx-fx), abs(ty-fy)
	e := -dx / 2
	xs, ys := 1, 1
	if fx > tx {
		xs = -1
	}
	if fy > ty {
		ys = -1
	}
	state := 0
	for x, y := fx, fy; x != tx+xs; x += xs {
		rx, ry := x, y
		if steep {
			rx, ry = y, x
		}
		if (state == 1) == m.at(rx, ry) {
			if state == 2 {
				return math.Hypot(float64(x-fx), float64(y-fy))
			}
			state++
		}
		e += dy
		if e > 0 {
			if y == ty {
				break
			}
			y += ys
			e -= dx
		}
	}
	if state == 2 {
		return math.Hypot(float64(tx+xs-fx), float64(ty-fy))
	}
	return math.NaN()
}

// bwbBoth — ширина искателя по прямой через центр: в обе стороны, в пикселях (≈ 7 модулей).
func (m *bitmap) bwbBoth(fx, fy, tx, ty int) float64 {
	r := m.bwbRun(fx, fy, tx, ty)
	scale := 1.0
	ox := fx - (tx - fx)
	if ox < 0 {
		scale = float64(fx) / float64(fx-ox)
		ox = 0
	} else if ox >= m.w {
		scale = float64(m.w-1-fx) / float64(ox-fx)
		ox = m.w - 1
	}
	oy := int(float64(fy) - float64(ty-fy)*scale)
	scale = 1
	if oy < 0 {
		scale = float64(fy) / float64(fy-oy)
		oy = 0
	} else if oy >= m.h {
		scale = float64(m.h-1-fy) / float64(oy-fy)
		oy = m.h - 1
	}
	ox = int(float64(fx) + float64(ox-fx)*scale)
	return r + m.bwbRun(fx, fy, ox, oy) - 1
}

// moduleSize — размер модуля по ширине искателей вдоль сторон кода: не зависит от поворота,
// в отличие от горизонтального отрезка, по которому их нашли.
func (m *bitmap) moduleSize(t triple) float64 {
	one := func(a, b *finder) float64 {
		e1 := m.bwbBoth(int(a.x), int(a.y), int(b.x), int(b.y))
		e2 := m.bwbBoth(int(b.x), int(b.y), int(a.x), int(a.y))
		switch {
		case math.IsNaN(e1):
			return e2 / 7
		case math.IsNaN(e2):
			return e1 / 7
		}
		return (e1 + e2) / 14
	}
	a, b := one(t.tl, t.tr), one(t.tl, t.bl)
	switch {
	case math.IsNaN(a) && math.IsNaN(b):
		return (t.tl.ms + t.tr.ms + t.bl.ms) / 3
	case math.IsNaN(a):
		return b
	case math.IsNaN(b):
		return a
	}
	return (a + b) / 2
}

// dimension — сторона кода в модулях по расстоянию между искателями, приведённая к 4k+1.
func dimension(t triple, ms float64) int {
	a := int(math.Round(dist(t.tl.point, t.tr.point) / ms))
	b := int(math.Round(dist(t.tl.point, t.bl.point) / ms))
	d := (a+b)/2 + 7
	switch d % 4 {
	case 0:
		d++
	case 2:
		d--
	case 3:
		d -= 2
	}
	return d
}

// alignments — выравнивающие узоры рядом с (ex, ey): светлое кольцо вокруг тёмного модуля внутри
// тёмной рамки. Ищутся в квадрате ±r модулей; ближайшие к ожидаемому месту — первыми. Нужен
// правый нижний, но при сильной перспективе ближе к оценке может оказаться соседний — поэтому
// список, а не один.
func (m *bitmap) alignments(ex, ey, ms float64, r int) []point {
	reach := float64(r) * ms
	x0, x1 := max(0, int(ex-reach)), min(m.w-1, int(ex+reach))
	y0, y1 := max(0, int(ey-reach)), min(m.h-1, int(ey+reach))
	if x1-x0 < int(3*ms) || y1-y0 < int(3*ms) {
		return nil
	}
	near := func(n int) bool { return float64(n) >= ms*0.4 && float64(n) <= ms*1.8 }
	type run struct {
		start, n int
		dark     bool
	}
	runs := func(get func(i int) bool, from, to int) []run {
		var out []run
		for i := from; i <= to; i++ {
			d := get(i)
			if len(out) > 0 && out[len(out)-1].dark == d {
				out[len(out)-1].n++
			} else {
				out = append(out, run{i, 1, d})
			}
		}
		return out
	}
	// центр тёмного отрезка, у которого с обеих сторон — светлое, а за ним — снова тёмное
	centers := func(rs []run) []float64 {
		var out []float64
		for i := 2; i+2 < len(rs); i++ {
			if rs[i].dark && near(rs[i].n) && near(rs[i-1].n) && near(rs[i+1].n) && rs[i-2].dark && rs[i+2].dark {
				out = append(out, float64(rs[i].start)+float64(rs[i].n)/2)
			}
		}
		return out
	}
	type found struct {
		point
		n int
	}
	var list []*found
	for y := y0; y <= y1; y++ {
		for _, cx := range centers(runs(func(i int) bool { return m.at(i, y) }, x0, x1)) {
			col := int(cx)
			lo, hi := max(0, y-int(4*ms)), min(m.h-1, y+int(4*ms))
			for _, cy := range centers(runs(func(i int) bool { return m.at(col, i) }, lo, hi)) {
				if math.Abs(cy-float64(y)) > ms {
					continue
				}
				p := point{cx, cy}
				merged := false
				for _, f := range list {
					if dist(f.point, p) <= ms {
						n := float64(f.n)
						f.x, f.y = (f.x*n+p.x)/(n+1), (f.y*n+p.y)/(n+1)
						f.n++
						merged = true
						break
					}
				}
				if !merged {
					list = append(list, &found{p, 1})
				}
			}
		}
	}
	e := point{ex, ey}
	sort.Slice(list, func(i, j int) bool { return dist(list[i].point, e) < dist(list[j].point, e) })
	out := make([]point, len(list))
	for i, f := range list {
		out[i] = f.point
	}
	return out
}

// persp — проективное преобразование; поля — как у ZXing PerspectiveTransform.
type persp struct{ a11, a21, a31, a12, a22, a32, a13, a23, a33 float64 }

func (t persp) apply(x, y float64) (float64, float64) {
	d := t.a13*x + t.a23*y + t.a33
	return (t.a11*x + t.a21*y + t.a31) / d, (t.a12*x + t.a22*y + t.a32) / d
}

// squareToQuad — единичный квадрат (0,0)(1,0)(1,1)(0,1) в четырёхугольник.
func squareToQuad(x0, y0, x1, y1, x2, y2, x3, y3 float64) persp {
	dx3, dy3 := x0-x1+x2-x3, y0-y1+y2-y3
	if dx3 == 0 && dy3 == 0 {
		return persp{x1 - x0, x2 - x1, x0, y1 - y0, y2 - y1, y0, 0, 0, 1}
	}
	dx1, dx2, dy1, dy2 := x1-x2, x3-x2, y1-y2, y3-y2
	den := dx1*dy2 - dx2*dy1
	a13 := (dx3*dy2 - dx2*dy3) / den
	a23 := (dx1*dy3 - dx3*dy1) / den
	return persp{x1 - x0 + a13*x1, x3 - x0 + a23*x3, x0, y1 - y0 + a13*y1, y3 - y0 + a23*y3, y0, a13, a23, 1}
}

func (t persp) adjoint() persp {
	return persp{
		t.a22*t.a33 - t.a23*t.a32, t.a23*t.a31 - t.a21*t.a33, t.a21*t.a32 - t.a22*t.a31,
		t.a13*t.a32 - t.a12*t.a33, t.a11*t.a33 - t.a13*t.a31, t.a12*t.a31 - t.a11*t.a32,
		t.a12*t.a23 - t.a13*t.a22, t.a13*t.a21 - t.a11*t.a23, t.a11*t.a22 - t.a12*t.a21,
	}
}

func (t persp) times(o persp) persp {
	return persp{
		t.a11*o.a11 + t.a21*o.a12 + t.a31*o.a13, t.a11*o.a21 + t.a21*o.a22 + t.a31*o.a23, t.a11*o.a31 + t.a21*o.a32 + t.a31*o.a33,
		t.a12*o.a11 + t.a22*o.a12 + t.a32*o.a13, t.a12*o.a21 + t.a22*o.a22 + t.a32*o.a23, t.a12*o.a31 + t.a22*o.a32 + t.a32*o.a33,
		t.a13*o.a11 + t.a23*o.a12 + t.a33*o.a13, t.a13*o.a21 + t.a23*o.a22 + t.a33*o.a23, t.a13*o.a31 + t.a23*o.a32 + t.a33*o.a33,
	}
}

// quadToQuad — четырёхугольник src в четырёхугольник dst (по 4 точки: x, y подряд).
func quadToQuad(src, dst [8]float64) persp {
	q := squareToQuad(src[0], src[1], src[2], src[3], src[4], src[5], src[6], src[7]).adjoint()
	return squareToQuad(dst[0], dst[1], dst[2], dst[3], dst[4], dst[5], dst[6], dst[7]).times(q)
}

// sample — модули кода стороной dim: центр модуля → точка картинки. Четвёртая опора — точка br
// картинки, которой в коде соответствует модуль (src, src): выравнивающий узор или угол, где
// стоял бы четвёртый искатель.
func (m *bitmap) sample(t triple, dim int, br point, src float64) [][]bool {
	d3 := float64(dim) - 3.5
	tf := quadToQuad(
		[8]float64{3.5, 3.5, d3, 3.5, src, src, 3.5, d3},
		[8]float64{t.tl.x, t.tl.y, t.tr.x, t.tr.y, br.x, br.y, t.bl.x, t.bl.y},
	)
	// модуль решают пять точек — центр и четыре на четверть модуля от него: одиночная
	// соринка или блик не переворачивает модуль
	offs := [5][2]float64{{0.5, 0.5}, {0.25, 0.25}, {0.75, 0.25}, {0.25, 0.75}, {0.75, 0.75}}
	bits := make([][]bool, dim)
	for y := range bits {
		bits[y] = make([]bool, dim)
		for x := range bits[y] {
			dark := 0
			for _, o := range offs {
				px, py := tf.apply(float64(x)+o[0], float64(y)+o[1])
				if m.at(int(math.Floor(px)), int(math.Floor(py))) {
					dark++
				}
			}
			bits[y][x] = dark >= 3
		}
	}
	return bits
}

// locateAlignment — кандидаты в выравнивающий узор у правого нижнего угла для кода стороной dim:
// сначала из ближнего окна, за ними из дальнего, не больше maxAlign.
func (m *bitmap) locateAlignment(t triple, dim int, ms float64) []point {
	const maxAlign = 8
	if dim < 25 {
		return nil
	}
	brx, bry := t.tr.x-t.tl.x+t.bl.x, t.tr.y-t.tl.y+t.bl.y
	k := 1 - 3/float64(dim-7)
	ex := t.tl.x + k*(brx-t.tl.x)
	ey := t.tl.y + k*(bry-t.tl.y)
	var out []point
	for r := 4; r <= 16 && len(out) < maxAlign; r *= 2 {
	next:
		for _, p := range m.alignments(ex, ey, ms, r) {
			for _, q := range out {
				if dist(p, q) <= ms {
					continue next
				}
			}
			if out = append(out, p); len(out) == maxAlign {
				break
			}
		}
	}
	return out
}
