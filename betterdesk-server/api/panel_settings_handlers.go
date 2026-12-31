package api

// Console settings: SMTP delivery and panel security policy, stored in the
// database key-value table so a restart does not lose them. Read-only server
// facts (ports, engine, device ceiling) come from the running process.

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/internal/mail"
	"github.com/unitronix/betterdesk-server/routereg"
)

const (
	serverSettingMailSMTP    = "mail.smtp"
	serverSettingPanelPolicy = "panel.security"
)

type panelSecurityPolicy struct {
	RequireTOTPAdmins bool `json:"require_totp_admins"`
}

type panelMailView struct {
	mail.Config
	HasPassword bool `json:"has_password"`
	Configured  bool `json:"configured"`
}

func (s *Server) getServerSettingsStore() (db.ServerSettingsStore, bool) {
	store, ok := s.db.(db.ServerSettingsStore)
	return store, ok
}

func (s *Server) registerPanelSettingsRoutes(rs *routereg.Set) {
	manage := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermServerConfig, handler)
	}
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/settings", "perm:server.config", manage(s.handlePanelSettingsOverview))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/settings/mail", "perm:server.config", manage(s.handlePanelMailGet))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/panel/settings/mail", "perm:server.config", manage(s.handlePanelMailPut))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/settings/mail/test", "perm:server.config", manage(s.handlePanelMailTest))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/settings/security", "perm:server.config", manage(s.handlePanelSecurityGet))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/panel/settings/security", "perm:server.config", manage(s.handlePanelSecurityPut))
}

func (s *Server) loadMailConfig() (mail.Config, bool, error) {
	cfg := mail.Config{Port: 587, TLSVerify: true}
	store, ok := s.getServerSettingsStore()
	if !ok {
		return cfg, false, nil
	}
	raw, err := store.GetServerSetting(serverSettingMailSMTP)
	if err != nil || strings.TrimSpace(raw) == "" {
		return cfg, false, err
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return mail.Config{Port: 587, TLSVerify: true}, false, nil
	}
	if cfg.Port == 0 {
		cfg.Port = 587
	}
	return cfg, true, nil
}

func (s *Server) saveMailConfig(cfg mail.Config) error {
	store, ok := s.getServerSettingsStore()
	if !ok {
		return errors.New("settings storage is unavailable on this database engine")
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return store.SetServerSetting(serverSettingMailSMTP, string(raw))
}

func (s *Server) loadPanelSecurityPolicy() panelSecurityPolicy {
	policy := panelSecurityPolicy{}
	store, ok := s.getServerSettingsStore()
	if !ok {
		return policy
	}
	raw, err := store.GetServerSetting(serverSettingPanelPolicy)
	if err != nil || strings.TrimSpace(raw) == "" {
		return policy
	}
	_ = json.Unmarshal([]byte(raw), &policy)
	return policy
}

// totpSetupRequired reports whether the stored policy asks this operator to
// enroll an authenticator before continuing. It is a prompt, not a gate: the
// session is still issued so a mistaken policy cannot lock admins out.
func (s *Server) totpSetupRequired(user *db.User) bool {
	if user == nil || user.TOTPEnabled || !auth.IsSuperAdminRole(user.Role) {
		return false
	}
	return s.loadPanelSecurityPolicy().RequireTOTPAdmins
}

func (s *Server) handlePanelSettingsOverview(w http.ResponseWriter, r *http.Request) {
	engine := "postgres"
	if db.IsSQLite(s.db) {
		engine = "sqlite"
	}
	total, online := 0, 0
	if s.db != nil {
		if t, o, err := s.db.GetPeerCount(); err == nil {
			total, online = t, o
		}
	}
	deviceLimit := 0
	limitScope := "none"
	if engine == "sqlite" {
		deviceLimit = db.SQLiteMaxActiveDevices()
		limitScope = "active_devices"
	}

	ports := map[string]any{}
	host := ""
	if s.cfg != nil {
		host = s.publicHost(r)
		ports = map[string]any{
			"signal": s.cfg.SignalPort, "relay": s.cfg.RelayPort,
			"api": s.cfg.APIPort, "console": s.cfg.ConsoleUIPort,
		}
	}
	consoleUI := "node"
	if s.cfg != nil && strings.EqualFold(strings.TrimSpace(s.cfg.ConsoleUI), "go") {
		consoleUI = "go"
	}

	mailCfg, mailStored, _ := s.loadMailConfig()
	now := time.Now()
	location, _ := now.Zone()

	writeJSON(w, http.StatusOK, map[string]any{
		"server": map[string]any{
			"version": s.version, "host": host, "console_ui": consoleUI,
			"database_engine": engine, "uptime_seconds": int(time.Since(startTime).Seconds()),
			"ports": ports,
		},
		"devices": map[string]any{
			"total": total, "online": online, "offline": total - online,
			"limit": deviceLimit, "limit_scope": limitScope,
		},
		"time": map[string]any{
			"utc": now.UTC().Format(time.RFC3339), "local": now.Format(time.RFC3339),
			"timezone": location, "unix": now.Unix(),
		},
		"mail": map[string]any{
			"configured": mailStored, "enabled": mailCfg.Enabled,
			"host": mailCfg.Host, "from": mailCfg.From,
		},
		"security":    s.loadPanelSecurityPolicy(),
		"settings_ok": func() bool { _, ok := s.getServerSettingsStore(); return ok }(),
	})
}

func (s *Server) handlePanelMailGet(w http.ResponseWriter, _ *http.Request) {
	cfg, stored, err := s.loadMailConfig()
	if err != nil {
		writeInternalError(w, err, "LoadMailConfig")
		return
	}
	view := panelMailView{Config: cfg, HasPassword: cfg.Password != "", Configured: stored}
	view.Security = cfg.EffectiveSecurity()
	view.Password = ""
	writeJSON(w, http.StatusOK, view)
}

type panelMailUpdate struct {
	Enabled    bool   `json:"enabled"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	From       string `json:"from"`
	AlertEmail string `json:"alert_email"`
	Secure     bool   `json:"secure"`
	Security   string `json:"security"`
	TLSVerify  *bool  `json:"tls_verify"`
}

func (s *Server) handlePanelMailPut(w http.ResponseWriter, r *http.Request) {
	var body panelMailUpdate
	if err := decodePanelTicketJSON(w, r, &body, panelOpsMaxBody); err != nil {
		return
	}
	current, _, err := s.loadMailConfig()
	if err != nil {
		writeInternalError(w, err, "LoadMailConfig")
		return
	}
	cfg := mail.Config{
		Enabled: body.Enabled, Host: body.Host, Port: body.Port,
		Username: body.Username, From: body.From, AlertEmail: body.AlertEmail,
		Secure: body.Secure, TLSVerify: current.TLSVerify,
	}
	if mode := mail.NormalizeSecurity(body.Security); mode != "" {
		if !mail.ValidSecurityMode(mode) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "SMTP security mode must be none, starttls or tls"})
			return
		}
		cfg.Security = mode
		cfg.Secure = mode == mail.SecurityTLS
	}
	if body.TLSVerify != nil {
		cfg.TLSVerify = *body.TLSVerify
	}
	// The password is write-only and masked on read. An empty value or the
	// settings-registry mask means "keep the stored secret".
	passwordInput := strings.TrimSpace(body.Password)
	passwordChanged := false
	if passwordInput != "" && !config.IsSensitiveMask(passwordInput) {
		cfg.Password = body.Password
		passwordChanged = body.Password != current.Password
	} else {
		cfg.Password = current.Password
	}
	cfg = cfg.Normalize()
	if cfg.Enabled {
		if err := cfg.Validate(); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	if err := s.saveMailConfig(cfg); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionConfigChanged, s.remoteIP(r), serverSettingMailSMTP, map[string]string{
			"key":              serverSettingMailSMTP,
			"enabled":          strconv.FormatBool(cfg.Enabled),
			"host":             cfg.Host,
			"port":             strconv.Itoa(cfg.Port),
			"security":         cfg.EffectiveSecurity(),
			"tls_verify":       strconv.FormatBool(cfg.TLSVerify),
			"has_password":     strconv.FormatBool(cfg.Password != ""),
			"password_changed": strconv.FormatBool(passwordChanged),
		})
	}
	view := panelMailView{Config: cfg, HasPassword: cfg.Password != "", Configured: true}
	view.Security = cfg.EffectiveSecurity()
	view.Password = ""
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handlePanelMailTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		To string `json:"to"`
	}
	if err := decodePanelTicketJSON(w, r, &body, panelOpsMaxBody); err != nil {
		return
	}
	recipient := strings.TrimSpace(body.To)
	cfg, _, err := s.loadMailConfig()
	if err != nil {
		writeInternalError(w, err, "LoadMailConfig")
		return
	}
	if recipient == "" {
		recipient = strings.TrimSpace(cfg.AlertEmail)
	}
	if recipient == "" {
		recipient = strings.TrimSpace(cfg.From)
	}
	if recipient == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "recipient is required"})
		return
	}
	if !cfg.Enabled {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "enable and save SMTP delivery before sending a test message"})
		return
	}
	err = mail.Send(cfg, mail.Message{
		To:      []string{recipient},
		Subject: "BetterDesk SMTP test",
		Body:    "This message confirms that the BetterDesk console can deliver email through the configured SMTP relay.",
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "to": recipient})
}

func (s *Server) handlePanelSecurityGet(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.loadPanelSecurityPolicy())
}

func (s *Server) handlePanelSecurityPut(w http.ResponseWriter, r *http.Request) {
	var body panelSecurityPolicy
	if err := decodePanelTicketJSON(w, r, &body, panelOpsMaxBody); err != nil {
		return
	}
	store, ok := s.getServerSettingsStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "settings storage is unavailable on this database engine"})
		return
	}
	raw, err := json.Marshal(body)
	if err != nil {
		writeInternalError(w, err, "MarshalPanelPolicy")
		return
	}
	if err := store.SetServerSetting(serverSettingPanelPolicy, string(raw)); err != nil {
		writeInternalError(w, err, "SetPanelPolicy")
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionConfigChanged, s.remoteIP(r), serverSettingPanelPolicy, map[string]string{
			"key":                 serverSettingPanelPolicy,
			"require_totp_admins": strconv.FormatBool(body.RequireTOTPAdmins),
		})
	}
	writeJSON(w, http.StatusOK, body)
}
