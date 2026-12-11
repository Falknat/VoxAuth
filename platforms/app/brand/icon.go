// Package brand — иконка vAuth, одна на всё: окно, трей, exe, .app, APK и IPA. Иконки APK и IPA
// build.js делает из неё же при сборке.
package brand

import (
	"bytes"
	_ "embed"
	"image"
	"image/png"
)

//go:embed icon.png
var iconPNG []byte

// Icon — иконка окна и трея.
var Icon = mustDecode(iconPNG)

func mustDecode(b []byte) image.Image {
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		panic("brand: " + err.Error())
	}
	return img
}
