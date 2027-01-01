// Package web is the Go-hosted BetterDesk console: server-rendered layout,
// login and status pages plus the embedded CSS/font/favicon assets they use.
// It replaces the throwaway ui shell while keeping the Node console available
// as a page proxy (PANEL_UI=node) and as rollback (CONSOLE_UI=node).
package web

import (
	"embed"
	"io/fs"
	"mime"
)

// Templates and assets are compiled into the binary. Page islands (the
// existing vanilla JS) are added to assets/ as pages migrate.
//
//go:embed templates/*/*.html assets/css/*.css assets/js/*.js assets/fonts/*.woff2 assets/img/*.png assets/img/*.jpg assets/favicon.svg data/supporters.json
var embeddedFS embed.FS

func templateSources() fs.FS {
	sub, err := fs.Sub(embeddedFS, "templates")
	if err != nil {
		panic("web: templates sub FS: " + err.Error())
	}
	return sub
}

func Assets() fs.FS {
	sub, err := fs.Sub(embeddedFS, "assets")
	if err != nil {
		panic("web: assets sub FS: " + err.Error())
	}
	return sub
}

// Supporters returns the supporter catalogue the Help panel renders. It is the
// same file the Node console serves (web-nodejs/config/supporters.json), copied
// here so the Go console does not depend on the Node tree at runtime.
func Supporters() ([]byte, error) {
	return fs.ReadFile(embeddedFS, "data/supporters.json")
}

func init() {
	_ = mime.AddExtensionType(".woff2", "font/woff2")
	_ = mime.AddExtensionType(".svg", "image/svg+xml")
}
