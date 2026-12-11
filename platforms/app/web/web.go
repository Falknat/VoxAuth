// Package web — собранный фронт (front/ → vite → dist), вшитый в программу. В репозитории в dist
// лежит заглушка index.html: build.js кладёт сюда сборку и после неё возвращает заглушку.
package web

import (
	"embed"
	"io/fs"
)

//go:embed dist
var dist embed.FS

// FS — файлы фронта от корня сайта.
func FS() fs.FS {
	f, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return f
}
