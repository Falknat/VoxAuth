package qr

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
)

// render рисует код в картинку w×h: f переводит пиксель в координаты модуля (с тихой зоной 4).
func render(c *Code, w, h int, f func(x, y float64) (float64, float64)) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			mx, my := f(float64(x)+0.5, float64(y)+0.5)
			v := uint8(235)
			if c.Dark(int(math.Floor(mx))-4, int(math.Floor(my))-4) {
				v = 30
			}
			img.SetGray(x, y, color.Gray{v})
		}
	}
	return img
}

func TestDecode(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	texts := []string{
		"vauth1:short",
		"vauth1:" + strings.Repeat("eyJ2IjoxLCJuIjoi0JzQvtC5INGB0LDQudGCIiwidSI6WyJodHRwczov", 3),
		strings.Repeat("Привязка устройства к проекту. ", 12),
	}
	type warp struct {
		name string
		img  func(c *Code) image.Image
	}
	warps := []warp{
		{"ровно", func(c *Code) image.Image {
			n := (c.Size + 8) * 5
			return render(c, n, n, func(x, y float64) (float64, float64) { return x / 5, y / 5 })
		}},
		{"поворот 30°", func(c *Code) image.Image {
			s := 4.0
			n := int(float64(c.Size+8) * s * 1.5)
			mid := float64(c.Size+8) / 2
			sin, cos := math.Sincos(30 * math.Pi / 180)
			return render(c, n, n, func(x, y float64) (float64, float64) {
				dx, dy := (x-float64(n)/2)/s, (y-float64(n)/2)/s
				return cos*dx + sin*dy + mid, -sin*dx + cos*dy + mid
			})
		}},
		{"вверх ногами", func(c *Code) image.Image {
			n := (c.Size + 8) * 4
			return render(c, n, n, func(x, y float64) (float64, float64) { return float64(c.Size+8) - x/4, float64(c.Size+8) - y/4 })
		}},
		// телефон наклонён к экрану: дальний край кода короче ближнего примерно на десятую
		{"перспектива", func(c *Code) image.Image {
			q := float64(c.Size + 8)
			n := int(q * 6)
			fn := float64(n)
			tf := quadToQuad(
				[8]float64{fn * 0.1, fn * 0.08, fn * 0.92, fn * 0.05, fn * 0.95, fn * 0.95, fn * 0.06, fn * 0.9},
				[8]float64{0, 0, q, 0, q, q, 0, q},
			)
			return render(c, n, n, tf.apply)
		}},
		{"шум и светлый на тёмном", func(c *Code) image.Image {
			n := (c.Size + 8) * 5
			img := render(c, n, n, func(x, y float64) (float64, float64) { return x / 5, y / 5 })
			for i := range img.Pix {
				img.Pix[i] = 255 - img.Pix[i]
				if rng.IntN(100) < 4 {
					img.Pix[i] = uint8(rng.IntN(256))
				}
			}
			return img
		}},
		{"мелко, поворот и JPEG", func(c *Code) image.Image {
			s := 3.0
			n := int(float64(c.Size+8) * s * 1.3)
			mid := float64(c.Size+8) / 2
			sin, cos := math.Sincos(-12 * math.Pi / 180)
			img := render(c, n, n, func(x, y float64) (float64, float64) {
				dx, dy := (x-float64(n)/2)/s, (y-float64(n)/2)/s
				return cos*dx + sin*dy + mid, -sin*dx + cos*dy + mid
			})
			var buf bytes.Buffer
			jpeg.Encode(&buf, img, &jpeg.Options{Quality: 50})
			out, _ := jpeg.Decode(&buf)
			return out
		}},
		{"зеркально", func(c *Code) image.Image {
			n := (c.Size + 8) * 4
			return render(c, n, n, func(x, y float64) (float64, float64) { return y / 4, x / 4 })
		}},
	}
	for _, text := range texts {
		c, err := Encode([]byte(text), M)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range warps {
			got, err := Decode(w.img(c))
			if err != nil || !bytes.Equal(got, []byte(text)) {
				t.Errorf("версия %d, %s: %v %q", c.Version, w.name, err, got)
			}
		}
	}
}

// TestDecodeDamaged — испорченные модули исправляет код Рида — Соломона.
func TestDecodeDamaged(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	text := "vauth1:" + strings.Repeat("x", 120)
	c, _ := Encode([]byte(text), M)
	g := newCode(c.Version)
	g.drawFunction()
	for flipped := 0; flipped < 12; {
		x, y := rng.IntN(c.Size), rng.IntN(c.Size)
		if !g.fn[y][x] {
			c.modules[y][x] = !c.modules[y][x]
			flipped++
		}
	}
	n := (c.Size + 8) * 4
	got, err := Decode(render(c, n, n, func(x, y float64) (float64, float64) { return x / 4, y / 4 }))
	if err != nil || string(got) != text {
		t.Fatalf("%v %q", err, got)
	}
}

func TestDecodeNothing(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 200, 200))
	for i := range img.Pix {
		img.Pix[i] = uint8(i * 7)
	}
	if _, err := Decode(img); err != ErrNotFound {
		t.Fatalf("ждали ErrNotFound: %v", err)
	}
}

func TestRSCorrect(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	for _, ecc := range []int{7, 10, 18, 30} {
		data := make([]byte, 40)
		for i := range data {
			data[i] = byte(rng.IntN(256))
		}
		block := append(append([]byte(nil), data...), rsRemainder(data, rsDivisor(ecc))...)
		for e := 0; e <= ecc/2; e++ {
			broken := append([]byte(nil), block...)
			for _, p := range rng.Perm(len(broken))[:e] {
				broken[p] ^= byte(1 + rng.IntN(255))
			}
			if err := rsCorrect(broken, ecc); err != nil || !bytes.Equal(broken, block) {
				t.Fatalf("ecc %d, ошибок %d: %v", ecc, e, err)
			}
		}
	}
}
