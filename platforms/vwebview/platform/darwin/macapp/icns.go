package macapp

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/draw"
	"image/png"
)

// icns — иконка macOS: заголовок «icns» и картинки PNG под своими типами.
// Каждый тип — свой размер в пикселях (с @2x для Retina).
var icnsTypes = []struct {
	kind string
	size int
}{
	{"icp4", 16}, {"ic11", 32}, {"icp5", 32}, {"ic12", 64}, {"icp6", 64},
	{"ic07", 128}, {"ic13", 256}, {"ic08", 256}, {"ic14", 512}, {"ic09", 512}, {"ic10", 1024},
}

// ICNS собирает .icns из квадратного PNG.
func ICNS(pngData []byte) ([]byte, error) {
	src, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		return nil, fmt.Errorf("иконка: %w", err)
	}
	if b := src.Bounds(); b.Dx() != b.Dy() {
		return nil, fmt.Errorf("иконка %d×%d — нужна квадратная", b.Dx(), b.Dy())
	}
	cache := map[int][]byte{}
	var body bytes.Buffer
	for _, t := range icnsTypes {
		data, ok := cache[t.size]
		if !ok {
			var buf bytes.Buffer
			if err := png.Encode(&buf, resize(src, t.size)); err != nil {
				return nil, err
			}
			data = buf.Bytes()
			cache[t.size] = data
		}
		body.WriteString(t.kind)
		binary.Write(&body, binary.BigEndian, uint32(8+len(data)))
		body.Write(data)
	}
	var out bytes.Buffer
	out.WriteString("icns")
	binary.Write(&out, binary.BigEndian, uint32(8+body.Len()))
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

// resize ужимает картинку усреднением по площади, в предумноженной альфе, и
// растягивает ближайшим соседом, если она меньше нужного.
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
