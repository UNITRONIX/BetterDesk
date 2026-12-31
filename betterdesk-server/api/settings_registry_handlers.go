package api

// Settings registry endpoints. They expose the config package catalog with
// masked values, and accept writes only for catalog keys stored in the main
// database. The legacy /api/config/{key} route keeps its permissive behavior
// for unknown keys; sensitive values are masked there too (see server.go).

import (
	"net/http"
	"os"
	"strings"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/routereg"
)

func (s *Server) registerSettingsRegistryRoutes(rs *routereg.Set) {
	manage := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermServerConfig, handler)
	}
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/settings/registry", "perm:server.config", manage(s.handleSettingsRegistry))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/settings/{key}", "perm:server.config", manage(s.handleSettingGet))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/settings/{key}", "perm:server.config", manage(s.handleSettingPut))
}

// registrySettingView is one row of the registry listing: the definition plus
// the current value as far as this process can see it.
type registrySettingView struct {
	config.Definition
	Value     string `json:"value,omitempty"`
	Set       bool   `json:"set"`
	Masked    bool   `json:"masked,omitempty"`
	Source    string `json:"source"`
	Settable  bool   `json:"settable"`
	Available bool   `json:"available"`
}

func (s *Server) registrySettingView(def config.Definition) registrySettingView {
	view := registrySettingView{
		Definition: def,
		Settable:   config.SettingSettable(def),
		Available:  true,
		Source:     "default",
	}
	if def.Pattern {
		view.Available = false
		view.Source = "dynamic"
		return view
	}

	switch def.Store {
	case config.StoreServerConfig:
		if s.db == nil {
			view.Available = false
			break
		}
		value, err := s.db.GetConfig(def.Name)
		if err != nil {
			view.Available = false
			break
		}
		view.Set = value != ""
		if view.Set {
			view.Source = "db"
		}
		view.Value = config.MaskSettingValue(def, value)
		view.Masked = def.Sensitive && view.Set
	case config.StoreServerSettings:
		store, ok := s.getServerSettingsStore()
		if !ok {
			view.Available = false
			break
		}
		value, err := store.GetServerSetting(def.Name)
		if err != nil {
			view.Available = false
			break
		}
		view.Set = value != ""
		if view.Set {
			view.Source = "db"
		}
		view.Value = config.MaskSettingValue(def, value)
		view.Masked = def.Sensitive && view.Set
	case config.StoreNodeSettings:
		view.Available = false
		view.Source = "node"
	case config.StoreEnv:
		view.Available = true
		if s.cfg != nil {
			view.Source = s.cfg.EnvVarSource(def.EnvVar)
		}
		if value, ok := os.LookupEnv(def.EnvVar); ok && strings.TrimSpace(value) != "" {
			view.Set = true
			view.Source = "env"
			view.Value = config.MaskSettingValue(def, value)
			view.Masked = def.Sensitive
		}
	}
	if view.Masked {
		view.Value = config.SensitiveMask
	}
	if def.HideValue {
		view.Value = ""
	}
	return view
}

// GET /api/settings/registry
func (s *Server) handleSettingsRegistry(w http.ResponseWriter, _ *http.Request) {
	defs := config.Registry()
	views := make([]registrySettingView, 0, len(defs))
	for _, def := range defs {
		if config.IsProtectedSecret(def.Name) {
			continue
		}
		views = append(views, s.registrySettingView(def))
	}
	_, storageOK := s.getServerSettingsStore()
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":         views,
		"settings_storage": storageOK,
	})
}

// GET /api/settings/{key}
func (s *Server) handleSettingGet(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if config.IsProtectedSecret(key) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "This setting holds private key material and cannot be read through the API",
		})
		return
	}
	def, ok := config.LookupSetting(key)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown setting"})
		return
	}
	writeJSON(w, http.StatusOK, s.registrySettingView(def))
}

// PUT /api/settings/{key}
func (s *Server) handleSettingPut(w http.ResponseWriter, r *http.Request) {
	if !s.ensureWriteGlobalConfig(w) {
		return
	}
	key := r.PathValue("key")
	if config.IsProtectedSecret(key) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "This setting holds private key material and cannot be written through the API",
		})
		return
	}
	def, ok := config.LookupSetting(key)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown setting"})
		return
	}
	if !config.SettingSettable(def) {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "setting is read-only or not stored in the database",
		})
		return
	}

	var body struct {
		Value string `json:"value"`
	}
	if err := decodePanelTicketJSON(w, r, &body, panelOpsMaxBody); err != nil {
		return
	}
	if config.IsSensitiveMask(body.Value) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "ok", "key": key, "unchanged": true,
			"restart_required": def.RestartRequired,
		})
		return
	}
	if key == "update_channel" && s.updaterImageBased() {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":  "docker_image_channel",
			"error": "Docker image deployments cannot switch the update channel from the panel. Set BETTERDESK_IMAGE_TAG=latest (stable) or dev (development) in compose/.env, then run docker compose pull && docker compose up -d.",
		})
		return
	}
	if err := config.ValidateSettingValue(def, body.Value); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	switch def.Store {
	case config.StoreServerConfig:
		if s.db == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
			return
		}
		if err := s.db.SetConfig(key, body.Value); err != nil {
			writeInternalError(w, err, "SetSettingConfig")
			return
		}
	case config.StoreServerSettings:
		store, ok := s.getServerSettingsStore()
		if !ok {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error": "settings storage is unavailable on this database engine",
			})
			return
		}
		if err := store.SetServerSetting(key, body.Value); err != nil {
			writeInternalError(w, err, "SetServerSetting")
			return
		}
	}

	if s.auditLog != nil {
		logValue := body.Value
		if def.Sensitive {
			logValue = "[redacted]"
		} else if def.HideValue {
			logValue = "[blob]"
		}
		s.auditLog.Log(audit.ActionConfigChanged, s.remoteIP(r), getUsernameFromCtx(r),
			map[string]string{"key": key, "value": logValue})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok", "key": key, "restart_required": def.RestartRequired,
	})
}
