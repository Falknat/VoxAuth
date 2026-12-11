//go:build darwin && arm64 && !vwvios

package core

import (
	"bytes"
	"image"
	"image/png"
	"math"

	"vwebview/engine/domain"
	"vwebview/platform/darwin/objc"
)

// Координаты пакета — от левого верхнего угла главного экрана вниз, как в
// Windows. У AppKit — от левого нижнего вверх. Единицы у обоих — точки
// (логические пиксели).

func primaryScreen() objc.ID {
	screens := objc.Items(objc.Class("NSScreen").Get("screens"))
	if len(screens) == 0 {
		return 0
	}
	return screens[0]
}

// primaryHeight — высота главного экрана: от неё переворачивается ось Y.
func primaryHeight() float64 {
	s := primaryScreen()
	if s == 0 {
		return 0
	}
	return s.Msg("frame").Rect().Size.Height
}

// toRect — прямоугольник AppKit в координатах пакета.
func toRect(r objc.Rect) domain.Rect {
	return domain.Rect{
		X:      round(r.Origin.X),
		Y:      round(primaryHeight() - r.Origin.Y - r.Size.Height),
		Width:  round(r.Size.Width),
		Height: round(r.Size.Height),
	}
}

// fromTopLeft — нижний левый угол AppKit для окна высотой height с верхним
// левым углом (x, y) пакета.
func fromTopLeft(x, y int, height float64) objc.Point {
	return objc.Point{X: float64(x), Y: primaryHeight() - float64(y) - height}
}

func round(v float64) int { return int(math.Round(v)) }

// screenAt — экран, на котором точка AppKit, или 0.
func screenAt(p objc.Point) objc.ID {
	for _, s := range objc.Items(objc.Class("NSScreen").Get("screens")) {
		f := s.Msg("frame").Rect()
		if p.X >= f.Origin.X && p.X < f.Origin.X+f.Size.Width && p.Y >= f.Origin.Y && p.Y < f.Origin.Y+f.Size.Height {
			return s
		}
	}
	return 0
}

// WorkArea — рабочая область главного экрана без строки меню и Dock.
func WorkArea() (r domain.Rect) {
	objc.Main(func() {
		if s := primaryScreen(); s != 0 {
			r = toRect(s.Msg("visibleFrame").Rect())
		}
	})
	return r
}

// nsColor — NSColor в sRGB.
func nsColor(c domain.Color) objc.ID {
	return objc.Class("NSColor").Send("colorWithSRGBRed:green:blue:alpha:",
		float64(c.R)/255, float64(c.G)/255, float64(c.B)/255, float64(c.A)/255)
}

// nsImage — NSImage из картинки Go, через PNG. size — размер в точках, 0 —
// как у картинки.
func nsImage(img image.Image, size float64) objc.ID {
	if img == nil {
		return 0
	}
	var buf bytes.Buffer
	if png.Encode(&buf, img) != nil {
		return 0
	}
	ns := objc.Class("NSImage").Send("alloc").Send("initWithData:", objc.Data(buf.Bytes()))
	if ns == 0 {
		return 0
	}
	if size > 0 {
		ns.Send("setSize:", objc.Size{Width: size, Height: size})
	}
	return ns.Autorelease()
}
