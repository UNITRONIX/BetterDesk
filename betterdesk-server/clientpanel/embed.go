package clientpanel

import (
	"embed"
	"html/template"
	"io/fs"
)

// The customer panel is a standalone application: its templates and assets
// live in this package and are never shared with the admin console.
//
//go:embed templates/*.html assets/*
var embeddedFS embed.FS

func templateFS() fs.FS {
	sub, err := fs.Sub(embeddedFS, "templates")
	if err != nil {
		panic("clientpanel: templates sub FS: " + err.Error())
	}
	return sub
}

func assetFS() fs.FS {
	sub, err := fs.Sub(embeddedFS, "assets")
	if err != nil {
		panic("clientpanel: assets sub FS: " + err.Error())
	}
	return sub
}

func parseTemplates() (*template.Template, error) {
	return template.New("clientpanel").Option("missingkey=error").ParseFS(templateFS(), "*.html")
}
