// Package ui serves the small Go-hosted console shell.
package ui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed index.html assets/*
var embeddedFiles embed.FS

// Handler serves embedded static assets and falls back to index.html for
// extensionless UI routes. API requests are delegated to apiHandler so the UI
// and API can share one browser origin while listening on separate ports.
func Handler(apiHandler http.Handler) http.Handler {
	files, _ := fs.Sub(embeddedFiles, ".")
	static := http.FileServer(http.FS(files))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			if apiHandler != nil {
				apiHandler.ServeHTTP(w, r)
			} else {
				http.NotFound(w, r)
			}
			return
		}

		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" || name == "." {
			name = "index.html"
		}
		if info, err := fs.Stat(files, name); err == nil && !info.IsDir() {
			static.ServeHTTP(w, r)
			return
		}

		// Missing assets and file-like paths should stay 404s; only routes that
		// look like client-side navigation receive the SPA entry point.
		if strings.HasPrefix(name, "assets/") || path.Ext(name) != "" {
			http.NotFound(w, r)
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, files, "index.html")
	})
}
