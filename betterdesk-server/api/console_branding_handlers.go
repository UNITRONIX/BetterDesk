package api

// Console branding (slim): the Go console's own colours, micro-texts and logo.
//
// Client branding (branding_handlers.go) themes BetterDesk desktop clients.
// This is the smaller set the SSR shell needs, stored as one JSON value in the
// server settings store and consumed by the web package through
// Server.ConsoleBranding, which injects it into every rendered page.
//
// Routes:
//
//	GET /api/panel/settings/branding   read the console branding (base64 omitted)
//	PUT /api/panel/settings/branding   replace colours/texts, set or clear logo

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/web"
)

const (
	consoleBrandingKey          = "console.branding"
	consoleBrandingMaxLogoBytes = 256 * 1024
	consoleBrandingMaxTextRunes = 200
)

type consoleBrandingColors struct {
	Accent     string `json:"accent"`
	Sidebar    string `json:"sidebar"`
	Topbar     string `json:"topbar"`
	Background string `json:"background"`
}

type consoleBrandingTexts struct {
	PoweredBy    string `json:"powered_by"`
	LoginTagline string `json:"login_tagline"`
	LoginFooter  string `json:"login_footer"`
}

type consoleBrandingLogo struct {
	Mime       string `json:"mime,omitempty"`
	DataBase64 string `json:"data_base64,omitempty"`
}

type consoleBrandingConfig struct {
	Revision string                `json:"revision"`
	Colors   consoleBrandingColors `json:"colors"`
	Texts    consoleBrandingTexts  `json:"texts"`
	Logo     *consoleBrandingLogo  `json:"logo,omitempty"`
}

// consoleBrandingSnapshot is the render-side cache of the stored config.
type consoleBrandingSnapshot struct {
	view web.ConsoleBranding
}

// loadConsoleBrandingConfig reads the stored config; any problem degrades to
// the shipped defaults instead of failing a page render.
func (s *Server) loadConsoleBrandingConfig() consoleBrandingConfig {
	cfg := consoleBrandingConfig{Revision: "0"}
	store, ok := s.getServerSettingsStore()
	if !ok {
		return cfg
	}
	raw, err := store.GetServerSetting(consoleBrandingKey)
	if err != nil || raw == "" {
		return cfg
	}
	if json.Unmarshal([]byte(raw), &cfg) != nil {
		return consoleBrandingConfig{Revision: "0"}
	}
	if cfg.Revision == "" {
		cfg.Revision = "0"
	}
	return cfg
}

// refreshConsoleBranding reloads the stored config and replaces the cache.
func (s *Server) refreshConsoleBranding() web.ConsoleBranding {
	cfg := s.loadConsoleBrandingConfig()
	view := web.ConsoleBranding{
		Revision:     cfg.Revision,
		Accent:       cfg.Colors.Accent,
		Sidebar:      cfg.Colors.Sidebar,
		Topbar:       cfg.Colors.Topbar,
		Background:   cfg.Colors.Background,
		PoweredBy:    cfg.Texts.PoweredBy,
		LoginTagline: cfg.Texts.LoginTagline,
		LoginFooter:  cfg.Texts.LoginFooter,
	}
	if cfg.Logo != nil && cfg.Logo.DataBase64 != "" {
		if raw, err := base64.StdEncoding.DecodeString(cfg.Logo.DataBase64); err == nil && len(raw) > 0 {
			view.LogoMime = cfg.Logo.Mime
			view.LogoBytes = raw
		}
	}
	s.consoleBranding.Store(&consoleBrandingSnapshot{view: view})
	return view
}

// ConsoleBranding is the provider the console handler renders with. The logo
// is decoded once per revision, never per page.
func (s *Server) ConsoleBranding() web.ConsoleBranding {
	if snap := s.consoleBranding.Load(); snap != nil {
		return snap.view
	}
	return s.refreshConsoleBranding()
}

// handleGetConsoleBranding returns the stored console branding. The logo is
// reduced to its public URL: the image is served by the console handler and
// resending hundreds of kilobytes of base64 through the settings page buys
// nothing.
// GET /api/panel/settings/branding
func (s *Server) handleGetConsoleBranding(w http.ResponseWriter, r *http.Request) {
	cfg := s.loadConsoleBrandingConfig()
	view := map[string]any{
		"revision": cfg.Revision,
		"colors":   cfg.Colors,
		"texts":    cfg.Texts,
	}
	if cfg.Logo != nil && cfg.Logo.DataBase64 != "" {
		view["logo"] = map[string]string{
			"mime": cfg.Logo.Mime,
			"url":  "/branding/console-logo?v=" + cfg.Revision,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"branding": view})
}

// handleSaveConsoleBranding replaces the console branding. Colours, texts and
// the revision always apply; the logo is replaced only when a new payload is
// sent and kept when the field is omitted, so the settings form never has to
// round-trip the image.
// PUT /api/panel/settings/branding
func (s *Server) handleSaveConsoleBranding(w http.ResponseWriter, r *http.Request) {
	if !s.ensureWriteGlobalConfig(w) {
		return
	}
	store, ok := s.getServerSettingsStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "the selected database does not support console settings",
		})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, consoleBrandingMaxLogoBytes*2)
	var body struct {
		Colors    *consoleBrandingColors `json:"colors"`
		Texts     *consoleBrandingTexts  `json:"texts"`
		Logo      *consoleBrandingLogo   `json:"logo"`
		ClearLogo bool                   `json:"clear_logo"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}

	cfg := s.loadConsoleBrandingConfig()
	if body.Colors != nil {
		colors := consoleBrandingColors{
			Accent:     strings.TrimSpace(body.Colors.Accent),
			Sidebar:    strings.TrimSpace(body.Colors.Sidebar),
			Topbar:     strings.TrimSpace(body.Colors.Topbar),
			Background: strings.TrimSpace(body.Colors.Background),
		}
		for _, color := range []string{colors.Accent, colors.Sidebar, colors.Topbar, colors.Background} {
			if err := validateAccentColor(color); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "colors must be #RGB or #RRGGBB"})
				return
			}
		}
		cfg.Colors = colors
	}
	if body.Texts != nil {
		cfg.Texts = consoleBrandingTexts{
			PoweredBy:    clipBrandingField(body.Texts.PoweredBy, consoleBrandingMaxTextRunes),
			LoginTagline: clipBrandingField(body.Texts.LoginTagline, consoleBrandingMaxTextRunes),
			LoginFooter:  clipBrandingField(body.Texts.LoginFooter, consoleBrandingMaxTextRunes),
		}
	}
	if body.ClearLogo {
		cfg.Logo = nil
	} else if body.Logo != nil {
		logo := &consoleBrandingLogo{
			Mime:       strings.ToLower(strings.TrimSpace(body.Logo.Mime)),
			DataBase64: strings.TrimSpace(body.Logo.DataBase64),
		}
		if logo.DataBase64 == "" {
			cfg.Logo = nil
		} else {
			if err := validateConsoleBrandingLogo(logo); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			cfg.Logo = logo
		}
	}
	cfg.Revision = strconv.FormatInt(time.Now().UnixMilli(), 10)
	data, err := json.Marshal(cfg)
	if err != nil {
		writeInternalError(w, err, "consoleBrandingMarshal")
		return
	}
	if err := store.SetServerSetting(consoleBrandingKey, string(data)); err != nil {
		writeInternalError(w, err, "SetServerSetting")
		return
	}
	view := s.refreshConsoleBranding()
	if s.auditLog != nil {
		s.auditLog.Log("console_branding_updated", s.remoteIP(r), getUsernameFromCtx(r), map[string]string{
			"revision": view.Revision,
			"logo":     strconv.FormatBool(view.HasLogo()),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":  true,
		"revision": view.Revision,
		"branding": map[string]any{
			"revision": view.Revision,
			"colors":   cfg.Colors,
			"texts":    cfg.Texts,
		},
	})
}

// validateConsoleBrandingLogo applies the console's tighter logo budget:
// embedded raster only, 256 KiB raw, mime in the same allow-list as client
// branding.
func validateConsoleBrandingLogo(logo *consoleBrandingLogo) error {
	if !allowedLogoMimes[logo.Mime] {
		return fmt.Errorf("logo.mime must be image/png, image/jpeg, or image/webp")
	}
	raw, err := base64.StdEncoding.DecodeString(logo.DataBase64)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(logo.DataBase64)
		if err != nil {
			return fmt.Errorf("logo.data_base64 is invalid")
		}
	}
	if len(raw) == 0 || len(raw) > consoleBrandingMaxLogoBytes {
		return fmt.Errorf("logo must be between 1 byte and 256 KiB")
	}
	return nil
}
