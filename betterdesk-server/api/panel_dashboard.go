package api

// Dashboard payload for the Go-hosted console.
//
// The Node console kept these values in /api/stats, /api/server/status and
// /api/dashboard/client-config. The Go console reads them from one endpoint so
// the page needs a single request and no Node-only shims.

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
)

// handlePanelDashboard returns the device totals, server uptime, listening
// ports, public key and RustDesk client fields the dashboard renders.
// GET /api/panel/dashboard
func (s *Server) handlePanelDashboard(w http.ResponseWriter, r *http.Request) {
	total, online, err := s.db.GetPeerCount()
	if err != nil {
		total, online = 0, 0
	}
	banned, err := s.db.GetBannedPeerCount()
	if err != nil {
		banned = 0
	}
	if s.peers != nil {
		stats := s.peers.GetStats(config.DegradedThreshold, config.CriticalThreshold)
		if total == 0 {
			total, banned = stats.Total, stats.Banned
		}
		// The in-memory map sees heartbeats before the status column does, so it
		// is the better "online now" answer; never let it lower the DB totals.
		if stats.Online > online {
			online = stats.Online
		}
		if stats.Banned > banned {
			banned = stats.Banned
		}
	}
	offline := total - online
	if offline < 0 {
		offline = 0
	}

	publicKey := ""
	if s.keyPair != nil {
		publicKey = s.keyPair.PublicKeyBase64()
	}

	host := ""
	var ports map[string]any
	clientConfig := map[string]any{}
	if s.cfg != nil {
		host = s.publicHost(r)
		ports = map[string]any{
			"signal":     s.cfg.SignalPort,
			"nat":        s.cfg.NATTestPort(),
			"ws_signal":  s.cfg.WSSignalPort(),
			"api":        s.cfg.APIPort,
			"relay":      s.cfg.RelayPort,
			"ws_relay":   s.cfg.WSRelayPort(),
			"console":    s.cfg.ConsoleUIPort,
			"client_api": s.cfg.APIPort,
		}
		clientConfig = map[string]any{
			"host":         host,
			"server_id":    host,
			"relay_server": joinHostPort(host, s.cfg.RelayPort),
			"api_url":      s.publicAPIURL(r),
		}
	}

	engine := "postgres"
	deviceLimit := 0
	if db.IsSQLite(s.db) {
		engine = "sqlite"
		deviceLimit = db.SQLiteMaxActiveDevices()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"devices": map[string]any{
			"total":   total,
			"online":  online,
			"offline": offline,
			"banned":  banned,
			"limit":   deviceLimit,
		},
		"database": map[string]any{
			"engine":       engine,
			"device_limit": deviceLimit,
		},
		"server": map[string]any{
			"status":         "ok",
			"uptime_seconds": int(time.Since(startTime).Seconds()),
		},
		"ports":         ports,
		"public_key":    publicKey,
		"client_config": clientConfig,
	})
}

// handlePanelKeys returns the server public key and the RustDesk client
// endpoints shown on the Keys page.
// GET /api/panel/keys
func (s *Server) handlePanelKeys(w http.ResponseWriter, r *http.Request) {
	publicKey := ""
	if s.keyPair != nil {
		publicKey = s.keyPair.PublicKeyBase64()
	}
	clientConfig := map[string]any{}
	if s.cfg != nil {
		host := s.publicHost(r)
		clientConfig = map[string]any{
			"host":         host,
			"server_id":    host,
			"relay_server": joinHostPort(host, s.cfg.RelayPort),
			"api_url":      s.publicAPIURL(r),
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"public_key":    publicKey,
		"client_config": clientConfig,
	})
}

func joinHostPort(host string, port int) string {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return ""
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// handlePanelKeysQR renders the RustDesk "import server config" QR code.
// The payload mirrors the Node console: rustdesk://config/<string> where the
// string is the CLI config (reverse(base64-nopad(JSON))) that
// rustdesk.exe --config also accepts.
// GET /api/panel/keys/qr.png
func (s *Server) handlePanelKeysQR(w http.ResponseWriter, r *http.Request) {
	if s.cfg == nil || s.keyPair == nil || s.keyPair.PublicKeyBase64() == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "server key is unavailable"})
		return
	}
	host := s.publicHost(r)
	payload := struct {
		Host  string `json:"host"`
		Relay string `json:"relay"`
		API   string `json:"api"`
		Key   string `json:"key"`
	}{
		Host:  host,
		Relay: joinHostPort(host, s.cfg.RelayPort),
		API:   s.publicAPIURL(r),
		Key:   s.keyPair.PublicKeyBase64(),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not encode config"})
		return
	}
	encoded := strings.TrimRight(base64.StdEncoding.EncodeToString(raw), "=")
	reversed := make([]byte, len(encoded))
	for i := range encoded {
		reversed[len(encoded)-1-i] = encoded[i]
	}
	png, err := qrcode.Encode("rustdesk://config/"+string(reversed), qrcode.Medium, 256)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not render QR code"})
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(png)
}

func apiURL(host string, port int, https bool) string {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return ""
	}
	scheme := "http"
	if https {
		scheme = "https"
	}
	if (https && port == 443) || (!https && port == 80) {
		return scheme + "://" + host
	}
	return scheme + "://" + net.JoinHostPort(host, strconv.Itoa(port))
}

func requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	raw := r.Header.Get("X-Forwarded-Proto")
	if raw == "" {
		raw = r.Header.Get("X-Forwarded-Protocol")
	}
	return strings.EqualFold(strings.TrimSpace(firstHeaderValue(raw)), "https")
}

// publicAPIURL returns the API base URL advertised to clients. An explicit
// PUBLIC_API_URL (reverse-proxy deployments) wins; otherwise the previous
// request-derived URL keeps the historical :21114 behavior for direct installs.
func (s *Server) publicAPIURL(r *http.Request) string {
	if s == nil || s.cfg == nil {
		return ""
	}
	if public := strings.TrimRight(strings.TrimSpace(s.cfg.PublicAPIURL), "/"); public != "" {
		return public
	}
	return apiURL(s.publicHost(r), s.cfg.APIPort, requestIsHTTPS(r))
}
