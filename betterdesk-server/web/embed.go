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
//go:embed templates/*/*.html assets/css/*.css assets/css/*/*.css assets/js/*.js assets/js/*/*.js assets/js/*/*/*.js assets/fonts/*.woff2 assets/favicon.svg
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

func init() {
	_ = mime.AddExtensionType(".woff2", "font/woff2")
	_ = mime.AddExtensionType(".svg", "image/svg+xml")
}
