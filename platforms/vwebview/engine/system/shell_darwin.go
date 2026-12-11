//go:build darwin && arm64 && !vwvios

package system

import (
	"errors"
	"path/filepath"

	"vwebview/platform/darwin/objc"
)

var errNotOpened = errors.New("system: система не открыла")

func workspace() objc.ID {
	objc.Framework("AppKit")
	return objc.Class("NSWorkspace").Get("sharedWorkspace")
}

// OpenURL открывает адрес системным обработчиком (браузер, почта).
func OpenURL(target string) (err error) {
	objc.Pool(func() {
		u := objc.URL(target)
		if filepath.IsAbs(target) {
			u = objc.FileURL(target)
		}
		if u == 0 || !workspace().Bool("openURL:", u) {
			err = errNotOpened
		}
	})
	return err
}

// Reveal показывает файл в Finder.
func Reveal(path string) error {
	if path == "" {
		return nil
	}
	objc.Pool(func() {
		workspace().Send("activateFileViewerSelectingURLs:", objc.Array(objc.FileURL(path)))
	})
	return nil
}
