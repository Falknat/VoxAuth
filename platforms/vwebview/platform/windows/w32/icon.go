//go:build windows

package w32

import (
	"image"
	"unsafe"
)

// IconFromImage — HICON нужного размера; 0, если картинки нет. Картинка
// ужимается усреднением по площади: для иконок из одного большого PNG это
// заметно чище ближайшего соседа. Освобождает вызывающий: FreeIcon.
func IconFromImage(img image.Image, size int) uintptr {
	if img == nil || size <= 0 {
		return 0
	}
	pixels := resample(img, size)

	bi := BITMAPINFOHEADER{Width: int32(size), Height: -int32(size), Planes: 1, BitCount: 32}
	bi.Size = uint32(unsafe.Sizeof(bi))
	var bits unsafe.Pointer
	color, _, _ := CreateDIBSection.Call(0, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if color == 0 || bits == nil {
		return 0
	}
	copy(unsafe.Slice((*byte)(bits), len(pixels)), pixels)

	mask, _, _ := CreateBitmap.Call(uintptr(size), uintptr(size), 1, 1, 0)
	info := ICONINFO{Icon: 1, Mask: mask, Color: color}
	h, _, _ := CreateIconIndirect.Call(uintptr(unsafe.Pointer(&info)))
	DeleteObject.Call(color)
	DeleteObject.Call(mask)
	return h
}

// FreeIcon освобождает HICON. Ноль пропускает.
func FreeIcon(h uintptr) {
	if h != 0 {
		DestroyIcon.Call(h)
	}
}

// resample — BGRA size×size без предумножения альфы, как ждёт иконка.
func resample(img image.Image, size int) []byte {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	out := make([]byte, size*size*4)
	if sw == 0 || sh == 0 {
		return out
	}
	for y := 0; y < size; y++ {
		y0, y1 := b.Min.Y+y*sh/size, b.Min.Y+(y+1)*sh/size
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < size; x++ {
			x0, x1 := b.Min.X+x*sw/size, b.Min.X+(x+1)*sw/size
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bl, a, n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					cr, cg, cb, ca := img.At(sx, sy).RGBA()
					r, g, bl, a = r+uint64(cr), g+uint64(cg), bl+uint64(cb), a+uint64(ca)
					n++
				}
			}
			i := (y*size + x) * 4
			if a == 0 {
				continue
			}
			// Каналы из RGBA() уже умножены на альфу: делим обратно.
			out[i+0] = byte(bl * 255 / a)
			out[i+1] = byte(g * 255 / a)
			out[i+2] = byte(r * 255 / a)
			out[i+3] = byte(a / n >> 8)
		}
	}
	return out
}
