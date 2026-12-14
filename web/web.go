// Package web is the browser app, built by Vite into dist and embedded in
// the Gateway binary. Git tracks only dist/.gitignore, so Go builds and
// tests without Node; until `pnpm build` has run, App is a page saying so.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist unbuilt
var files embed.FS

// App is the built app's files, rooted where the Gateway serves them.
var App = app()

func app() fs.FS {
	dir := "dist"
	if _, err := fs.Stat(files, "dist/index.html"); err != nil {
		dir = "unbuilt"
	}
	sub, _ := fs.Sub(files, dir)
	return sub
}
