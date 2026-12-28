package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/events"
)

// ---------------------------------------------------------------------------
//  Branding configuration — served to desktop clients (public, no auth)
// ---------------------------------------------------------------------------

const (
	brandingSchemaVersion = 1
	brandingMaxFieldLen   = 256
	brandingMaxWebsiteLen = 512
	brandingMaxLogoBytes  = 512 * 1024
)

// BrandingLogo is an optional image payload for BetterDesk desktop clients.
type BrandingLogo struct {
	Mime       string `json:"mime,omitempty"`
	DataBase64 string `json:"data_base64,omitempty"`
	URL        string `json:"url,omitempty"`
}

// BrandingBetterDeskProfile lists fields BetterDesk clients should apply.
type BrandingBetterDeskProfile struct {
	Apply []string `json:"apply"`
}

// BrandingRustDeskProfile is the heartbeat-safe subset for stock RustDesk.
type BrandingRustDeskProfile struct {
	ConfigOptions map[string]string `json:"config_options,omitempty"`
}

// BrandingProfiles separates BetterDesk-rich and RustDesk-compatible projections.
type BrandingProfiles struct {
	BetterDesk BrandingBetterDeskProfile `json:"betterdesk"`
	RustDesk   BrandingRustDeskProfile   `json:"rustdesk"`
}

// BrandingConfig is the payload returned by GET /api/branding.
// Desktop clients fetch this to apply company theming.
// Legacy fields are preserved for older clients / enrollment payloads.
type BrandingConfig struct {
	SchemaVersion  int               `json:"schema_version"`
	Revision       string            `json:"revision"`
	CompanyName    string            `json:"company_name"`
	Phone          string            `json:"phone,omitempty"`
	Email          string            `json:"email,omitempty"`
	Website        string            `json:"website,omitempty"`
	AccentColor    string            `json:"accent_color"`
	SupportContact string            `json:"support_contact"`
	Logo           *BrandingLogo     `json:"logo,omitempty"`
	Colors         map[string]string `json:"colors,omitempty"`
	Profiles       BrandingProfiles  `json:"profiles"`
	SyncModes      []SyncModeOption  `json:"sync_modes"`
}

// SyncModeOption describes a sync speed tier for enrollment approval UI.
type SyncModeOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

var defaultSyncModes = []SyncModeOption{
	{ID: "silent", Label: "Silent", Description: "Minimal telemetry — CPU/RAM every 60s, no software scan"},
	{ID: "standard", Label: "Standard", Description: "Balanced — 30s telemetry, 5min disk, 6h software"},
	{ID: "turbo", Label: "Turbo", Description: "Aggressive — 10s telemetry, 1min disk, 30min software"},
}

var (
	accentColorRegexp = regexp.MustCompile(`(?i)^#([0-9a-f]{6}|[0-9a-f]{3})$`)
	allowedLogoMimes  = map[string]bool{
		"image/png":  true,
		"image/jpeg": true,
		"image/jpg":  true,
		"image/webp": true,
	}
)

func defaultBetterDeskApply() []string {
	return []string{"company_name", "phone", "email", "website", "logo", "accent_color"}
}

// loadBrandingConfig reads Client Branding from server_config with safe defaults.
func (s *Server) loadBrandingConfig() BrandingConfig {
	cfg := BrandingConfig{
		SchemaVersion:  brandingSchemaVersion,
		Revision:       "0",
		CompanyName:    "BetterDesk",
		AccentColor:    "#4f6ef7",
		SupportContact: "",
		SyncModes:      defaultSyncModes,
		Profiles: BrandingProfiles{
			BetterDesk: BrandingBetterDeskProfile{Apply: defaultBetterDeskApply()},
			RustDesk:   BrandingRustDeskProfile{ConfigOptions: map[string]string{}},
		},
	}

	if s == nil || s.db == nil {
		return cfg
	}

	if v, err := s.db.GetConfig("branding_company_name"); err == nil && v != "" {
		cfg.CompanyName = v
	}
	if v, err := s.db.GetConfig("branding_phone"); err == nil && v != "" {
		cfg.Phone = v
	}
	if v, err := s.db.GetConfig("branding_email"); err == nil && v != "" {
		cfg.Email = v
	}
	if v, err := s.db.GetConfig("branding_website"); err == nil && v != "" {
		cfg.Website = v
	}
	if v, err := s.db.GetConfig("branding_accent_color"); err == nil && v != "" {
		cfg.AccentColor = v
	}
	if v, err := s.db.GetConfig("branding_support_contact"); err == nil && v != "" {
		cfg.SupportContact = v
	}
	if v, err := s.db.GetConfig("branding_colors"); err == nil && v != "" {
		var colors map[string]string
		if json.Unmarshal([]byte(v), &colors) == nil {
			cfg.Colors = colors
		}
	}
	if v, err := s.db.GetConfig("branding_logo"); err == nil && v != "" {
		var logo BrandingLogo
		if json.Unmarshal([]byte(v), &logo) == nil && (logo.DataBase64 != "" || logo.URL != "") {
			cfg.Logo = &logo
		}
	}
	if v, err := s.db.GetConfig("branding_revision"); err == nil && v != "" {
		cfg.Revision = v
	}

	cfg.Profiles.RustDesk.ConfigOptions = rustDeskConfigOptionsFromBranding(cfg)
	return cfg
}

func rustDeskConfigOptionsFromBranding(cfg BrandingConfig) map[string]string {
	out := map[string]string{}
	name := strings.TrimSpace(cfg.CompanyName)
	if name != "" && !strings.EqualFold(name, "BetterDesk") {
		out["display-name"] = name
	}
	return out
}

func brandingRevisionMillis(cfg BrandingConfig) int64 {
	if cfg.Revision == "" || cfg.Revision == "0" {
		return 0
	}
	if ms, err := strconv.ParseInt(cfg.Revision, 10, 64); err == nil {
		return ms
	}
	return 0
}

func stripHTMLLike(s string) string {
	s = strings.ReplaceAll(s, "<", "")
	s = strings.ReplaceAll(s, ">", "")
	return strings.TrimSpace(s)
}

func validateAccentColor(color string) error {
	color = strings.TrimSpace(color)
	if color == "" {
		return nil
	}
	if !accentColorRegexp.MatchString(color) {
		return fmt.Errorf("accent_color must be #RGB or #RRGGBB")
	}
	return nil
}

func validateBrandingLogo(logo *BrandingLogo) error {
	if logo == nil {
		return nil
	}
	logo.Mime = strings.ToLower(strings.TrimSpace(logo.Mime))
	logo.DataBase64 = strings.TrimSpace(logo.DataBase64)
	logo.URL = strings.TrimSpace(logo.URL)

	if logo.DataBase64 == "" && logo.URL == "" {
		return nil
	}
	if logo.DataBase64 != "" {
		if logo.Mime == "" {
			return fmt.Errorf("logo.mime is required with data_base64")
		}
		if !allowedLogoMimes[logo.Mime] {
			return fmt.Errorf("logo.mime must be image/png, image/jpeg, or image/webp")
		}
		raw, err := base64.StdEncoding.DecodeString(logo.DataBase64)
		if err != nil {
			// Accept URL-safe / raw without padding variants used by browsers.
			raw, err = base64.RawStdEncoding.DecodeString(logo.DataBase64)
			if err != nil {
				return fmt.Errorf("logo.data_base64 is invalid")
			}
		}
		if len(raw) == 0 || len(raw) > brandingMaxLogoBytes {
			return fmt.Errorf("logo must be between 1 byte and 512 KiB")
		}
		logo.URL = "" // prefer embedded payload when both present
	}
	if logo.URL != "" {
		lower := strings.ToLower(logo.URL)
		if !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "http://") {
			return fmt.Errorf("logo.url must be http(s)")
		}
		if strings.ContainsAny(logo.URL, "<>\"'") {
			return fmt.Errorf("logo.url contains invalid characters")
		}
		if utf8.RuneCountInString(logo.URL) > brandingMaxWebsiteLen {
			return fmt.Errorf("logo.url is too long")
		}
	}
	return nil
}

func sameDeviceUUID(stored, incoming string) bool {
	return db.SameDeviceUUID(stored, incoming)
}

func clipBrandingField(s string, max int) string {
	s = stripHTMLLike(s)
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max])
}

// handleGetBranding returns the branding configuration.
// Public endpoint — no authentication required.
// GET /api/branding
func (s *Server) handleGetBranding(w http.ResponseWriter, r *http.Request) {
	cfg := s.loadBrandingConfig()
	etag := fmt.Sprintf(`"%s"`, cfg.Revision)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=60")
	if strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(cfg)
}

// handleSaveBranding saves branding configuration. Admin only.
// POST /api/branding
func (s *Server) handleSaveBranding(w http.ResponseWriter, r *http.Request) {
	if !s.ensureWriteGlobalConfig(w) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, brandingMaxLogoBytes*2)
	var req struct {
		CompanyName    *string           `json:"company_name"`
		Phone          *string           `json:"phone"`
		Email          *string           `json:"email"`
		Website        *string           `json:"website"`
		AccentColor    *string           `json:"accent_color"`
		SupportContact *string           `json:"support_contact"`
		Colors         map[string]string `json:"colors"`
		Logo           *BrandingLogo     `json:"logo"`
		ClearLogo      *bool             `json:"clear_logo"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	if req.AccentColor != nil {
		if err := validateAccentColor(*req.AccentColor); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if req.Logo != nil {
		if err := validateBrandingLogo(req.Logo); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	if req.CompanyName != nil {
		s.db.SetConfig("branding_company_name", clipBrandingField(*req.CompanyName, brandingMaxFieldLen))
	}
	if req.Phone != nil {
		s.db.SetConfig("branding_phone", clipBrandingField(*req.Phone, brandingMaxFieldLen))
	}
	if req.Email != nil {
		s.db.SetConfig("branding_email", clipBrandingField(*req.Email, brandingMaxFieldLen))
	}
	if req.Website != nil {
		s.db.SetConfig("branding_website", clipBrandingField(*req.Website, brandingMaxWebsiteLen))
	}
	if req.AccentColor != nil {
		s.db.SetConfig("branding_accent_color", strings.TrimSpace(*req.AccentColor))
	}
	if req.SupportContact != nil {
		s.db.SetConfig("branding_support_contact", clipBrandingField(*req.SupportContact, brandingMaxFieldLen))
	}
	if req.Colors != nil {
		cleaned := make(map[string]string, len(req.Colors))
		for k, v := range req.Colors {
			k = clipBrandingField(k, 64)
			v = clipBrandingField(v, 64)
			if k == "" {
				continue
			}
			cleaned[k] = v
		}
		if data, err := json.Marshal(cleaned); err == nil {
			s.db.SetConfig("branding_colors", string(data))
		}
	}
	if req.ClearLogo != nil && *req.ClearLogo {
		_ = s.db.DeleteConfig("branding_logo")
	} else if req.Logo != nil {
		if req.Logo.DataBase64 == "" && req.Logo.URL == "" {
			_ = s.db.DeleteConfig("branding_logo")
		} else if data, err := json.Marshal(req.Logo); err == nil {
			s.db.SetConfig("branding_logo", string(data))
		}
	}

	revision := strconv.FormatInt(time.Now().UnixMilli(), 10)
	s.db.SetConfig("branding_revision", revision)

	if s.auditLog != nil {
		s.auditLog.Log("branding_updated", s.remoteIP(r), getUsernameFromCtx(r), nil)
	}

	cfg := s.loadBrandingConfig()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":  true,
		"revision": revision,
		"branding": cfg,
	})
}

// ---------------------------------------------------------------------------
//  Device enrollment — desktop client self-registration
// ---------------------------------------------------------------------------

// EnrollmentRequest is sent by the BetterDesk desktop client on first connect.
type EnrollmentRequest struct {
	DeviceID   string `json:"device_id"`
	UUID       string `json:"uuid"`
	Hostname   string `json:"hostname"`
	Platform   string `json:"platform"`
	Version    string `json:"version"`
	DeviceType string `json:"device_type,omitempty"` // "betterdesk", "rustdesk", "os_agent", etc.
	BundleID   string `json:"bundle_id,omitempty"`
	Tags       string `json:"tags,omitempty"` // comma-separated enrollment metadata
	PublicKey  string `json:"public_key,omitempty"`
	Token      string `json:"token,omitempty"` // Optional enrollment credential, POST body only

	// Instance-bound enrollment sent by generated agents
	// (`betterdesk-instance-enrollment: Y`): the client signs its device_id,
	// the configured API base URL and a fresh timestamp with its install key.
	// A valid proof admits the agent without the manual approval queue.
	InstanceEnrollment bool            `json:"instance_enrollment,omitempty"`
	DevicePublicKey    string          `json:"device_public_key,omitempty"`
	InstanceSignature  string          `json:"signature,omitempty"`
	InstanceTimestamp  json.RawMessage `json:"timestamp,omitempty"`

	// CompanyToken is the per-company download token from the client link. The
	// server resolves it to a company group; it is never trusted as a group name.
	CompanyToken string `json:"company_token,omitempty"`
	// Server-resolved company assignment. Never accepted from the request body.
	CompanyGroupGUID string `json:"-"`
	CompanyGroupSlug string `json:"-"`
}

// EnrollmentResponse is returned to the desktop client.
type EnrollmentResponse struct {
	Status            string          `json:"status"` // approved, pending, rejected
	DeviceID          string          `json:"device_id"`
	DeviceToken       string          `json:"device_token,omitempty"`
	ServerTime        int64           `json:"server_time"`
	SyncMode          string          `json:"sync_mode,omitempty"`    // silent, standard, turbo
	DisplayName       string          `json:"display_name,omitempty"` // Operator-assigned name
	Branding          *BrandingConfig `json:"branding,omitempty"`     // Inline branding
	ServerKey         string          `json:"server_key,omitempty"`   // Ed25519 public key (base64)
	ServerProof       string          `json:"server_proof,omitempty"`
	HeartbeatSec      int             `json:"heartbeat_interval"` // Heartbeat interval
	Message           string          `json:"message,omitempty"`  // Human-readable message
	Error             string          `json:"error,omitempty"`
	SuggestedDeviceID string          `json:"suggested_device_id,omitempty"`
}

// handleDeviceRegister handles desktop client self-registration.
// POST /api/devices/register
//
// In "open" mode: device is immediately approved.
// In "managed" mode: device is placed in pending state until operator approves.
// In "locked" mode: device needs a valid enrollment token.
func (s *Server) handleDeviceRegister(w http.ResponseWriter, r *http.Request) {
	var req EnrollmentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	if req.DeviceID == "" {
		http.Error(w, "device_id is required", http.StatusBadRequest)
		return
	}
	if req.PublicKey != "" {
		if _, err := canonicalizeDevicePublicKey(req.PublicKey); err != nil {
			http.Error(w, "invalid public_key", http.StatusBadRequest)
			return
		}
	}
	instanceBound := false
	if strings.EqualFold(strings.TrimSpace(req.DeviceType), "betterdesk-support") {
		req.DeviceType = "betterdesk-support"
		if req.PublicKey == "" {
			req.PublicKey = strings.TrimSpace(req.DevicePublicKey)
		}
		if strings.TrimSpace(req.UUID) == "" || req.PublicKey == "" ||
			(!req.InstanceEnrollment && s.verifyInstanceEnrollmentDeviceProof(r, req.DeviceID, req.PublicKey) != nil) {
			writeJSON(w, http.StatusForbidden, EnrollmentResponse{
				Status: "rejected", DeviceID: req.DeviceID,
				Message: "Valid BetterDesk Support installation proof is required",
			})
			return
		}
		if !req.InstanceEnrollment {
			// Proof nonce is consumed above; mark the request so later token-issue
			// authorization does not treat the same headers as a replay.
			r = withEnrollmentProofVerified(r, req.DeviceID)
			instanceBound = true
		}
	}
	if isSupportAgentEnrollment(&req) {
		// A Support Agent is a pre-configured passive endpoint. Unlike generic
		// open enrollment, it must prove possession of its installation key
		// before it can reserve a device ID, enter the pending queue, or bind
		// bundle metadata. This prevents a public endpoint from being used to
		// pre-register somebody else's Support Agent identity.
		if strings.TrimSpace(req.UUID) == "" ||
			strings.TrimSpace(req.BundleID) == "" ||
			strings.TrimSpace(req.PublicKey) == "" {
			resp := EnrollmentResponse{
				Status:   "rejected",
				DeviceID: req.DeviceID,
				Message:  "support-agent enrollment requires uuid, bundle_id, and public_key",
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(resp)
			return
		}
		if err := s.verifyEnrollmentDeviceProof(r, req.DeviceID, req.PublicKey); err != nil {
			resp := EnrollmentResponse{
				Status:   "rejected",
				DeviceID: req.DeviceID,
				Message:  "valid support-agent installation proof is required",
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(resp)
			return
		}
		// Proof nonce is consumed above; mark the request so later token-issue
		// authorization does not treat the same headers as a replay.
		r = withEnrollmentProofVerified(r, req.DeviceID)
	}

	clientIP := s.remoteIP(r)
	mode := s.cfg.EnrollmentMode
	if mode == "" {
		mode = "open"
	}

	// Enrollment decisions and lifecycle blocks take precedence over an
	// existing peer row. In particular, reject+ban creates a peer solely to
	// retain audit metadata, so checking it after the existing-peer fast path
	// would incorrectly approve that device and could reissue a credential.
	if banned, _ := s.db.IsPeerBanned(req.DeviceID); banned {
		resp := EnrollmentResponse{
			Status:   "rejected",
			DeviceID: req.DeviceID,
			Message:  "Device is banned",
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(resp)
		return
	}
	if removed, _ := s.db.IsPeerSoftDeleted(req.DeviceID); removed {
		resp := EnrollmentResponse{
			Status:   "rejected",
			DeviceID: req.DeviceID,
			Message:  "Device has been removed",
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(resp)
		return
	}
	if rejected, _ := s.db.GetConfig(rejectedDevicePrefix + req.DeviceID); rejected != "" {
		resp := EnrollmentResponse{
			Status:   "rejected",
			DeviceID: req.DeviceID,
			Message:  "Device enrollment was rejected",
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(resp)
		return
	}

	// Company download link: when present, the token is authoritative. An
	// invalid or revoked token is rejected here and never falls back to the
	// open/managed queue.
	companyToken := companyTokenFromRequest(r, &req)
	if companyToken != "" {
		if !validCompanyDownloadTokenShape(companyToken) {
			s.writeCompanyTokenRejection(w, clientIP, req.DeviceID, "invalid_token_format")
			return
		}
		group, _, err := s.resolveCompanyEnrollmentToken(companyToken)
		if err != nil {
			log.Printf("[API] company token lookup failed: %v", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "company enrollment unavailable"})
			return
		}
		if group == nil {
			s.writeCompanyTokenRejection(w, clientIP, req.DeviceID, "invalid_or_revoked_token")
			return
		}
		req.CompanyGroupGUID = group.GUID
		req.CompanyGroupSlug = group.Slug
	}

	if req.InstanceEnrollment {
		verifiedReq, err := s.verifyInstanceEnrollmentBodyProof(r, &req)
		if err != nil {
			resp := EnrollmentResponse{
				Status:   "rejected",
				DeviceID: req.DeviceID,
				Error:    "invalid_instance_enrollment_proof",
				Message:  "Valid instance enrollment proof is required",
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(resp)
			return
		}
		r = verifiedReq
		instanceBound = true
	}

	// Check if device already exists (re-registration = always approve)
	existing, _ := s.db.GetPeer(req.DeviceID)
	if existing != nil {
		if req.UUID != "" && existing.UUID != "" && !sameDeviceUUID(existing.UUID, req.UUID) {
			resp := EnrollmentResponse{
				Status:            "rejected",
				DeviceID:          req.DeviceID,
				Error:             "identity_conflict",
				Message:           "Device ID is already registered to a different machine",
				SuggestedDeviceID: suggestAlternateDeviceID(req.DeviceID),
				ServerTime:        timeNowUnixMilli(),
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			json.NewEncoder(w).Encode(resp)
			return
		}
		// An already-enrolled device must never be allowed to replace its
		// public key through an unauthenticated re-registration request.
		var boundKeyErr error
		if req.PublicKey != "" {
			incomingCanonical, _ := canonicalizeDevicePublicKey(req.PublicKey)
			if bound, err := s.loadBdMgmtPublicKey(req.DeviceID); err == nil {
				boundCanonical := base64.StdEncoding.EncodeToString(bound)
				if incomingCanonical != boundCanonical {
					// A reinstalled or factory-reset computer keeps its device ID
					// but generates a new key pair. Rather than a dead end, the
					// request is parked as "awaiting key approval": the device
					// stays offline until an operator confirms the rotation on the
					// device page. Nothing is trusted from the new key until then.
					s.recordPendingDeviceKey(req.DeviceID, req.PublicKey, clientIP)
					resp := EnrollmentResponse{
						Status:       "pending",
						DeviceID:     req.DeviceID,
						Error:        "key_approval_required",
						Message:      "A new device key is waiting for operator approval",
						ServerTime:   timeNowUnixMilli(),
						HeartbeatSec: 5,
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusForbidden)
					json.NewEncoder(w).Encode(resp)
					return
				}
			} else {
				boundKeyErr = err
			}
		} else {
			_, boundKeyErr = s.loadBdMgmtPublicKey(req.DeviceID)
		}
		if isSupportAgentEnrollment(&req) {
			bundleID := normalizeEnrollmentBundleID(req.BundleID)
			boundBundleID, _ := s.db.GetConfig(deviceBundleIDPrefix + req.DeviceID)
			boundBundleID = normalizeEnrollmentBundleID(boundBundleID)
			if boundBundleID != "" && boundBundleID != bundleID {
				http.Error(w, "bundle_id does not match enrolled device", http.StatusForbidden)
				return
			}
			if boundBundleID == "" {
				if err := s.db.SetConfig(deviceBundleIDPrefix+req.DeviceID, bundleID); err != nil {
					http.Error(w, "failed to bind support-agent bundle", http.StatusInternalServerError)
					return
				}
			}
		}

		if req.CompanyGroupGUID != "" {
			store, ok := s.db.(db.CompanyGroupStore)
			if !ok {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "company groups unavailable"})
				return
			}
			group, err := store.GetCompanyGroup(req.CompanyGroupGUID)
			if err != nil {
				writeInternalError(w, err, "GetCompanyGroup")
				return
			}
			if group == nil {
				s.writeCompanyTokenRejection(w, clientIP, req.DeviceID, "company_group_missing")
				return
			}
			member, permitted, err := s.checkCompanyOwnership(store, group, req.DeviceID)
			if err != nil {
				writeInternalError(w, err, "GetCompanyGroupForDevice")
				return
			}
			if !permitted {
				s.writeCompanyTokenRejection(w, clientIP, req.DeviceID, "device_in_other_company")
				return
			}
			if !member {
				_, overLimit, err := store.ReserveCompanyGroupDevice(group.GUID, req.DeviceID)
				if err != nil {
					if errors.Is(err, db.ErrCompanyGroupNotFound) {
						s.writeCompanyTokenRejection(w, clientIP, req.DeviceID, "company_group_missing")
						return
					}
					writeInternalError(w, err, "ReserveCompanyGroupDevice")
					return
				}
				if overLimit {
					if err := s.storePendingDevice(&req, clientIP); err != nil {
						s.pendingCompanyConflictResponse(w, req.DeviceID)
						return
					}
					resp := EnrollmentResponse{
						Status:       "pending",
						DeviceID:     req.DeviceID,
						ServerTime:   timeNowUnixMilli(),
						HeartbeatSec: 5,
						Message:      "Waiting for operator approval — company seat limit reached",
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusAccepted)
					json.NewEncoder(w).Encode(resp)
					if s.auditLog != nil {
						s.auditLog.Log("device_pending", clientIP, req.DeviceID, map[string]string{
							"hostname":           req.Hostname,
							"platform":           req.Platform,
							"mode":               "company",
							"method":             "company_token",
							"reason":             "seat_limit",
							"company_group_guid": group.GUID,
							"company_group_slug": group.Slug,
							"seat_limit":         strconv.Itoa(group.SeatLimit),
						})
					}
					s.publishEnrollmentPendingEvent(req.DeviceID, req.Hostname, req.Platform, clientIP)
					return
				}
				if group.OrganizationID != "" {
					s.ensureOrgDevice(group.OrganizationID, req.DeviceID)
				}
				if s.auditLog != nil {
					s.auditLog.Log("company_device_assigned", clientIP, req.DeviceID, map[string]string{
						"hostname":           req.Hostname,
						"platform":           req.Platform,
						"method":             "company_token",
						"company_group_guid": group.GUID,
						"company_group_slug": group.Slug,
					})
				}
			} else if group.OrganizationID != "" {
				s.ensureOrgDevice(group.OrganizationID, req.DeviceID)
			}
		}

		// Device already known — return approved with current config
		syncMode, _ := s.db.GetConfig("device_sync_mode_" + req.DeviceID)
		if syncMode == "" {
			syncMode = "standard"
		}
		displayName, _ := s.db.GetConfig("device_display_name_" + req.DeviceID)

		resp := s.buildEnrollmentResponse("approved", req.DeviceID, syncMode, displayName)
		// Reissuing a token is privileged: require either the existing
		// device-bound credential or a replay-protected proof of possession of
		// the key already bound to this device. A UUID alone is metadata, not a
		// secret, and must never authorize token recovery.
		hasBoundCredential := s.hasEnrollmentCredential(
			req.DeviceID,
			enrollmentTokenCandidates(r, req.Token),
			true,
		)
		authorized := s.authorizeEnrollmentTokenIssue(r, req.DeviceID, req.PublicKey, req.Token, true)
		if authorized {
			// A legacy device can attach a management key only after proving
			// possession of a bound device token. Without that credential,
			// accepting a new key here would let an attacker seize the identity.
			if boundKeyErr != nil && req.PublicKey != "" {
				if err := s.storeBdMgmtPublicKey(req.DeviceID, req.PublicKey); err != nil {
					log.Printf("[API] Failed to bind public key for %s: %v", req.DeviceID, err)
				}
			}
			// A normal authenticated refresh must not rotate/re-emit a usable
			// device token. Only recovery with proof but without an active
			// bound credential gets a replacement.
			if !hasBoundCredential {
				if token, err := s.issueEnrollmentDeviceToken(req.DeviceID); err == nil {
					resp.DeviceToken = token
					log.Printf("[API] Re-issued enrollment device token for %s (len=%d)", req.DeviceID, len(token))
				} else {
					log.Printf("[API] Failed to re-issue enrollment device token for %s: %v", req.DeviceID, err)
				}
			}
		} else {
			resp.Message = "Device identity proof is required to issue a device token"
		}
		s.signInstanceEnrollmentResponse(r, req, &resp)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
		return
	}

	if req.CompanyGroupGUID != "" {
		s.admitNewDeviceByCompanyToken(w, r, &req, clientIP)
		return
	}

	if instanceBound && (mode == "managed" || mode == "locked") {
		// Generated installers carry the server connection configuration and
		// prove their instance-bound install key. They are pre-authorized by the
		// operator who built the package, so they connect immediately instead of
		// waiting in the manual approval queue.
		if err := s.createPeerFromEnrollment(&req, clientIP, true); err != nil {
			if writeSQLiteDeviceLimitError(w, err) {
				return
			}
			log.Printf("[API] Failed to auto-enroll instance-bound %s: %v", req.DeviceID, err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to enroll device"})
			return
		}
		s.db.DeleteConfig(pendingDevicePrefix + req.DeviceID)
		resp := s.buildEnrollmentResponse("approved", req.DeviceID, "standard", "")
		if token, err := s.issueEnrollmentDeviceToken(req.DeviceID); err == nil {
			resp.DeviceToken = token
		} else {
			log.Printf("[API] Failed to issue enrollment device token for instance-bound %s: %v", req.DeviceID, err)
		}
		s.signInstanceEnrollmentResponse(r, req, &resp)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
		if s.auditLog != nil {
			s.auditLog.Log("device_enrolled", clientIP, req.DeviceID, map[string]string{
				"mode": mode, "method": "instance_enrollment", "hostname": req.Hostname,
			})
		}
		return
	}

	switch mode {
	case "open":
		// Auto-approve: create peer immediately
		if err := s.createPeerFromEnrollment(&req, clientIP, true); err != nil {
			if writeSQLiteDeviceLimitError(w, err) {
				return
			}
			http.Error(w, "Failed to enroll device", http.StatusInternalServerError)
			return
		}
		resp := s.buildEnrollmentResponse("approved", req.DeviceID, "standard", "")
		// Open mode admits a new device, but it does not make an unauthenticated
		// request eligible to receive a reusable device credential. The first
		// request can prove possession of its supplied key; a later status poll
		// can use that now-bound key if the first request did not include proof.
		if s.authorizeEnrollmentTokenIssue(r, req.DeviceID, req.PublicKey, req.Token, false) {
			if token, err := s.issueEnrollmentDeviceToken(req.DeviceID); err == nil {
				resp.DeviceToken = token
			} else {
				log.Printf("[API] Failed to auto-issue enrollment device token for %s: %v", req.DeviceID, err)
			}
		} else {
			resp.Message = "Device identity proof is required to issue a device token"
		}
		s.signInstanceEnrollmentResponse(r, req, &resp)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)

		if s.auditLog != nil {
			s.auditLog.Log("device_enrolled", clientIP, req.DeviceID, map[string]string{
				"mode": "open", "hostname": req.Hostname,
			})
		}

	case "managed":
		// Managed mode keeps the operator-approval queue, but a device holding a
		// valid enrollment token must not wait in it: the token *is* the
		// admission decision, issued by that same operator. Before this check a
		// token-bearing device was queued as "pending" and never became online,
		// which made unattended installs (Docker images, MDM scripts) impossible
		// in the most common enrollment mode.
		if token := strings.TrimSpace(req.Token); token != "" {
			ok, deviceToken, err := s.admitByEnrollmentToken(&req, token, clientIP, "managed")
			if writeSQLiteDeviceLimitError(w, err) {
				return
			}
			if ok {
				resp := s.buildEnrollmentResponse("approved", req.DeviceID, "standard", "")
				resp.DeviceToken = deviceToken
				s.signInstanceEnrollmentResponse(r, req, &resp)
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(resp)
				return
			}
			// An invalid token is not silently downgraded to the queue: that
			// answer would look like success ("waiting for approval") while the
			// real problem — a wrong or expired token — stayed invisible.
			resp := EnrollmentResponse{
				Status:     "rejected",
				DeviceID:   req.DeviceID,
				Error:      "enrollment_token_rejected",
				Message:    "The enrollment token is invalid, expired, or already bound to another device",
				ServerTime: timeNowUnixMilli(),
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(resp)
			if s.auditLog != nil {
				s.auditLog.Log(audit.ActionPeerRegistrationRejected, clientIP, req.DeviceID, map[string]string{
					"reason": "enrollment_token_rejected",
					"stage":  "register",
					"mode":   "managed",
				})
			}
			return
		}
		// Each support-agent installation registers without a shared bundle token.
		// Operator approval issues a unique device_token per device.
		if err := s.storePendingDevice(&req, clientIP); err != nil {
			resp := EnrollmentResponse{
				Status:            "rejected",
				DeviceID:          req.DeviceID,
				Error:             "identity_conflict",
				Message:           "Device ID is already pending for a different machine",
				SuggestedDeviceID: suggestAlternateDeviceID(req.DeviceID),
				ServerTime:        timeNowUnixMilli(),
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			json.NewEncoder(w).Encode(resp)
			return
		}
		resp := EnrollmentResponse{
			Status:       "pending",
			DeviceID:     req.DeviceID,
			ServerTime:   timeNowUnixMilli(),
			HeartbeatSec: 5, // Poll faster while pending
			Message:      "Waiting for operator approval",
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(resp)

		if s.auditLog != nil {
			s.auditLog.Log("device_pending", clientIP, req.DeviceID, map[string]string{
				"hostname": req.Hostname, "platform": req.Platform,
			})
		}

		// Emit event for web panel real-time update
		if s.eventBus != nil {
			s.eventBus.Publish(events.Event{
				Type: events.EventEnrollmentPending,
				Data: map[string]string{
					"device_id": req.DeviceID,
					"hostname":  req.Hostname,
					"platform":  req.Platform,
					"ip":        clientIP,
				},
			})
		}

	case "locked":
		// Only allow enrollment with a valid token
		if req.Token != "" {
			ok, deviceToken, err := s.admitByEnrollmentToken(&req, req.Token, clientIP, "locked")
			if writeSQLiteDeviceLimitError(w, err) {
				return
			}
			if ok {
				resp := s.buildEnrollmentResponse("approved", req.DeviceID, "standard", "")
				resp.DeviceToken = deviceToken
				s.signInstanceEnrollmentResponse(r, req, &resp)
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(resp)
				return
			}
		}

		resp := EnrollmentResponse{
			Status:   "rejected",
			DeviceID: req.DeviceID,
			Message:  "Enrollment is locked — a valid token is required",
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(resp)
	}
}

// admitByEnrollmentToken redeems an enrollment token for this device.
//
// Shared by the `managed` and `locked` modes so both apply identical checks:
// the token must exist, be active, be unbound or bound to this exact device, and
// must not be exhausted. A successful redemption creates the peer, binds the
// token, records the use and issues the device credential.
//
// Returns the issued device token, whether admission succeeded, and any
// enrollment failure that needs to be reported distinctly.
func (s *Server) admitByEnrollmentToken(req *EnrollmentRequest, rawToken, clientIP, mode string) (bool, string, error) {
	tok, err := s.db.ValidateToken(hashToken(rawToken))
	if err != nil || tok == nil {
		return false, "", nil
	}
	// A token already bound to a different device cannot admit this one; that
	// is the property that keeps a leaked token from enrolling a second machine.
	if tok.PeerID != "" && tok.PeerID != req.DeviceID {
		return false, "", nil
	}
	if err := s.createPeerFromEnrollment(req, clientIP, true); err != nil {
		log.Printf("[API] Failed to enroll %s by token: %v", req.DeviceID, err)
		return false, "", err
	}
	if tok.Status == db.TokenStatusPending {
		_ = s.db.BindTokenToPeer(tok.TokenHash, req.DeviceID)
	}
	_ = s.db.IncrementTokenUse(tok.TokenHash)
	deviceToken, err := s.issueEnrollmentDeviceToken(req.DeviceID)
	if err != nil {
		// The device is enrolled; without a fresh credential it can still prove
		// itself with the token it already holds.
		log.Printf("[API] Failed to issue device token after token-enroll for %s: %v", req.DeviceID, err)
		deviceToken = rawToken
	}
	if s.auditLog != nil {
		s.auditLog.Log("device_enrolled", clientIP, req.DeviceID, map[string]string{
			"mode": mode, "method": "token", "hostname": req.Hostname,
		})
	}
	return true, deviceToken, nil
}

// handleDeviceRegisterStatus lets the client poll its enrollment status.
// GET /api/devices/register/status?device_id=X
func (s *Server) handleDeviceRegisterStatus(w http.ResponseWriter, r *http.Request) {
	deviceID := r.URL.Query().Get("device_id")
	if deviceID == "" {
		http.Error(w, "device_id query param required", http.StatusBadRequest)
		return
	}

	// A banned, removed, or explicitly rejected device must not use the
	// otherwise-public status endpoint to obtain an approved response or a
	// replacement token.
	if banned, _ := s.db.IsPeerBanned(deviceID); banned {
		resp := EnrollmentResponse{
			Status:   "rejected",
			DeviceID: deviceID,
			Message:  "Device is banned",
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(resp)
		return
	}
	if removed, _ := s.db.IsPeerSoftDeleted(deviceID); removed {
		resp := EnrollmentResponse{
			Status:   "rejected",
			DeviceID: deviceID,
			Message:  "Device has been removed",
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(resp)
		return
	}
	if rejected, _ := s.db.GetConfig(rejectedDevicePrefix + deviceID); rejected != "" {
		resp := EnrollmentResponse{
			Status:   "rejected",
			DeviceID: deviceID,
			Message:  "Device enrollment was rejected",
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(resp)
		return
	}

	// A device waiting for company seat overage approval must keep reporting
	// pending even if it already has a peer row from before the transfer.
	if pendingRaw, _ := s.db.GetConfig(pendingDevicePrefix + deviceID); pendingRaw != "" {
		if meta := parsePendingEnrollmentMeta(pendingRaw); meta.CompanyGroupGUID != "" {
			resp := EnrollmentResponse{
				Status:       "pending",
				DeviceID:     deviceID,
				ServerTime:   timeNowUnixMilli(),
				HeartbeatSec: 5,
				Message:      "Waiting for operator approval",
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(resp)
			return
		}
	}

	// Check if approved (exists in peers table)
	if peer, _ := s.db.GetPeer(deviceID); peer != nil {
		if peer.Banned || peer.Disabled || peer.SoftDeleted {
			resp := EnrollmentResponse{
				Status:     "rejected",
				DeviceID:   deviceID,
				ServerTime: timeNowUnixMilli(),
				Message:    "Device enrollment is no longer active",
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(resp)
			return
		}
		syncMode, _ := s.db.GetConfig("device_sync_mode_" + deviceID)
		if syncMode == "" {
			syncMode = "standard"
		}
		displayName, _ := s.db.GetConfig("device_display_name_" + deviceID)
		resp := s.buildEnrollmentResponse("approved", deviceID, syncMode, displayName)
		// Status polling remains available for enrollment state, but token
		// issuance requires the device-bound credential or a signed proof.
		hasBoundCredential := s.hasEnrollmentCredential(
			deviceID,
			enrollmentTokenCandidates(r, ""),
			true,
		)
		if !hasBoundCredential && s.authorizeEnrollmentTokenIssue(r, deviceID, "", "", true) {
			if token, err := s.issueEnrollmentDeviceToken(deviceID); err == nil {
				resp.DeviceToken = token
			} else {
				log.Printf("[API] Failed to issue enrollment device token on status poll for %s: %v", deviceID, err)
			}
		} else {
			resp.Message = "Device identity proof is required to issue a device token"
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
		return
	}

	// Check if pending
	pending, _ := s.db.GetConfig("pending_device_" + deviceID)
	if pending != "" {
		resp := EnrollmentResponse{
			Status:       "pending",
			DeviceID:     deviceID,
			ServerTime:   timeNowUnixMilli(),
			HeartbeatSec: 5,
			Message:      "Waiting for operator approval",
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
		return
	}

	// Unknown — not registered
	resp := EnrollmentResponse{
		Status:   "unknown",
		DeviceID: deviceID,
		Message:  "Device not found — register first",
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	json.NewEncoder(w).Encode(resp)
}

// ---------------------------------------------------------------------------
//  Enrollment management — operator approval (admin/operator only)
// ---------------------------------------------------------------------------

const (
	enrollmentDecisionPrefix  = "enrollment_decision_"
	rejectedDevicePrefix      = "rejected_device_"
	pendingDevicePrefix       = "pending_device_"
	enrollmentRejectBanReason = "enrollment rejected"
	// pendingDeviceKeyPrefix stores a key rotation request from a device that
	// already has an ID but presents a different public key (reinstall or
	// factory reset). The record is metadata only: the device stays offline
	// and unauthenticated until an operator approves it.
	pendingDeviceKeyPrefix = "pending_device_key_"
)

// pendingDeviceKey is the rotation request kept until an operator decides.
type pendingDeviceKey struct {
	DeviceID  string `json:"device_id"`
	PublicKey string `json:"public_key"`
	IP        string `json:"ip"`
	Requested string `json:"requested_at"`
	Attempts  int    `json:"attempts"`
}

// recordPendingDeviceKey parks a key rotation request. Repeats from the same
// device refresh the request (and count attempts) instead of failing, so a
// client that retries while waiting for approval is not penalised.
func (s *Server) recordPendingDeviceKey(deviceID, publicKey, ip string) {
	if deviceID == "" || publicKey == "" || s.db == nil {
		return
	}
	canonical, err := canonicalizeDevicePublicKey(publicKey)
	if err != nil {
		return
	}
	key := pendingDeviceKeyPrefix + deviceID
	attempts := 1
	requested := timeNowISO()
	if raw, err := s.db.GetConfig(key); err == nil && raw != "" {
		var prior pendingDeviceKey
		if json.Unmarshal([]byte(raw), &prior) == nil {
			attempts = prior.Attempts + 1
			if prior.Requested != "" && prior.PublicKey == canonical {
				requested = prior.Requested
			}
		}
	}
	record := pendingDeviceKey{
		DeviceID:  deviceID,
		PublicKey: canonical,
		IP:        ip,
		Requested: requested,
		Attempts:  attempts,
	}
	data, err := json.Marshal(record)
	if err != nil {
		return
	}
	if err := s.db.SetConfig(key, string(data)); err != nil {
		log.Printf("[API] recordPendingDeviceKey: store failed for %s: %v", deviceID, err)
		return
	}
	if s.auditLog != nil && attempts == 1 {
		s.auditLog.Log("device_key_rotation_requested", ip, deviceID, map[string]string{
			"device_id": deviceID,
		})
	}
}

// loadPendingDeviceKey returns the parked rotation request, if any.
func (s *Server) loadPendingDeviceKey(deviceID string) *pendingDeviceKey {
	if deviceID == "" || s.db == nil {
		return nil
	}
	raw, err := s.db.GetConfig(pendingDeviceKeyPrefix + deviceID)
	if err != nil || raw == "" {
		return nil
	}
	var record pendingDeviceKey
	if json.Unmarshal([]byte(raw), &record) != nil || record.DeviceID == "" {
		return nil
	}
	return &record
}

// handleListPendingDeviceKeys returns devices whose new key waits for approval.
// GET /api/enrollment/pending-keys
func (s *Server) handleListPendingDeviceKeys(w http.ResponseWriter, r *http.Request) {
	configs, err := s.db.ListConfigByPrefix(pendingDeviceKeyPrefix)
	if err != nil {
		http.Error(w, "Failed to list pending device keys", http.StatusInternalServerError)
		return
	}
	devices := make([]pendingDeviceKey, 0, len(configs))
	for _, cfg := range configs {
		var record pendingDeviceKey
		if json.Unmarshal([]byte(cfg.Value), &record) != nil || record.DeviceID == "" {
			continue
		}
		devices = append(devices, record)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"devices": devices,
		"count":   len(devices),
	})
}

// handleGetPendingDeviceKey returns the rotation request for one device.
// GET /api/enrollment/pending-keys/{id}
func (s *Server) handleGetPendingDeviceKey(w http.ResponseWriter, r *http.Request) {
	deviceID := r.PathValue("id")
	record := s.loadPendingDeviceKey(deviceID)
	w.Header().Set("Content-Type", "application/json")
	if record == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{"device_id": deviceID, "pending": false})
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"device_id": deviceID,
		"pending":   true,
		"request":   record,
	})
}

// handleApproveDeviceKey binds the parked key to the device. From here on the
// device can re-register normally with its new identity.
// POST /api/enrollment/pending-keys/{id}/approve
func (s *Server) handleApproveDeviceKey(w http.ResponseWriter, r *http.Request) {
	deviceID := r.PathValue("id")
	if deviceID == "" {
		http.Error(w, "Device ID required", http.StatusBadRequest)
		return
	}
	record := s.loadPendingDeviceKey(deviceID)
	if record == nil {
		http.Error(w, "No pending key for this device", http.StatusNotFound)
		return
	}

	if err := s.storeBdMgmtPublicKey(deviceID, record.PublicKey); err != nil {
		http.Error(w, "Failed to bind the new device key", http.StatusInternalServerError)
		return
	}
	// A new key also means a new telemetry stream; the old sequence is void.
	_ = s.resetSecureDeviceState(deviceID)
	// The device must prove possession of the approved key on its next
	// registration; no device token is issued here.
	_ = s.db.DeleteConfig(pendingDeviceKeyPrefix + deviceID)

	actor := getUsernameFromCtx(r)
	if s.auditLog != nil {
		s.auditLog.Log("device_key_rotated", s.remoteIP(r), actor, map[string]string{
			"device_id": deviceID,
		})
	}
	if s.eventBus != nil {
		s.eventBus.Publish(events.Event{
			Type: "device_key_approved",
			Data: map[string]string{"device_id": deviceID},
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "device_id": deviceID})
}

// handleRejectDeviceKey drops the parked key; the device stays offline until
// it presents the key that is still bound (or is re-enrolled by an operator).
// POST /api/enrollment/pending-keys/{id}/reject
func (s *Server) handleRejectDeviceKey(w http.ResponseWriter, r *http.Request) {
	deviceID := r.PathValue("id")
	if deviceID == "" {
		http.Error(w, "Device ID required", http.StatusBadRequest)
		return
	}
	record := s.loadPendingDeviceKey(deviceID)
	if record == nil {
		http.Error(w, "No pending key for this device", http.StatusNotFound)
		return
	}
	_ = s.db.DeleteConfig(pendingDeviceKeyPrefix + deviceID)

	actor := getUsernameFromCtx(r)
	if s.auditLog != nil {
		s.auditLog.Log("device_key_rotation_rejected", s.remoteIP(r), actor, map[string]string{
			"device_id": deviceID,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "device_id": deviceID})
}

// enrollmentDecision is persisted under enrollment_decision_<id> so Approved /
// Rejected filters can show Go enrollment history (#351).
type enrollmentDecision struct {
	DeviceID   string `json:"device_id"`
	UUID       string `json:"uuid,omitempty"`
	Hostname   string `json:"hostname"`
	Platform   string `json:"platform"`
	Version    string `json:"version"`
	DeviceType string `json:"device_type,omitempty"`
	BundleID   string `json:"bundle_id,omitempty"`
	Tags       string `json:"tags,omitempty"`
	IP         string `json:"ip"`
	Status     string `json:"status"` // approved | rejected
	Banned     bool   `json:"banned"`
	Reason     string `json:"reason,omitempty"`
	DecidedAt  string `json:"decided_at"`
	CreatedAt  string `json:"created_at,omitempty"`
	Actor      string `json:"actor,omitempty"`

	CompanyGroupGUID string `json:"company_group_guid,omitempty"`
	CompanyGroupSlug string `json:"company_group_slug,omitempty"`
}

type pendingEnrollmentMeta struct {
	DeviceID   string `json:"device_id"`
	UUID       string `json:"uuid"`
	Hostname   string `json:"hostname"`
	Platform   string `json:"platform"`
	Version    string `json:"version"`
	DeviceType string `json:"device_type,omitempty"`
	BundleID   string `json:"bundle_id,omitempty"`
	Tags       string `json:"tags,omitempty"`
	PublicKey  string `json:"public_key"`
	IP         string `json:"ip"`
	CreatedAt  string `json:"created_at"`

	CompanyGroupGUID string `json:"company_group_guid,omitempty"`
	CompanyGroupSlug string `json:"company_group_slug,omitempty"`
}

func parsePendingEnrollmentMeta(raw string) pendingEnrollmentMeta {
	var meta pendingEnrollmentMeta
	if raw == "" {
		return meta
	}
	_ = json.Unmarshal([]byte(raw), &meta)
	return meta
}

func (s *Server) storeEnrollmentDecision(d enrollmentDecision) {
	if d.DeviceID == "" {
		return
	}
	data, err := json.Marshal(d)
	if err != nil {
		log.Printf("[API] storeEnrollmentDecision: marshal failed for %s: %v", d.DeviceID, err)
		return
	}
	if err := s.db.SetConfig(enrollmentDecisionPrefix+d.DeviceID, string(data)); err != nil {
		log.Printf("[API] storeEnrollmentDecision: store failed for %s: %v", d.DeviceID, err)
	}
}

func (s *Server) clearEnrollmentRejectionState(deviceID string) {
	if deviceID == "" || s.db == nil {
		return
	}
	_ = s.db.DeleteConfig(rejectedDevicePrefix + deviceID)
	// Keep approved history; only drop rejection decisions so Filters stay accurate.
	if raw, err := s.db.GetConfig(enrollmentDecisionPrefix + deviceID); err == nil && raw != "" {
		var d enrollmentDecision
		if json.Unmarshal([]byte(raw), &d) == nil && d.Status == "rejected" {
			_ = s.db.DeleteConfig(enrollmentDecisionPrefix + deviceID)
		}
	}
}

// removeEnrollmentRejectAuditPeer permanently removes a peer that existed only
// so Reject & Ban could show under Devices → Banned. Leaving the row after
// clear/unban would make checkEnrollmentPermission treat the device as already
// enrolled and bypass managed pending approval (#351).
func (s *Server) removeEnrollmentRejectAuditPeer(deviceID string) error {
	if deviceID == "" || s.db == nil {
		return nil
	}
	if s.peers != nil {
		s.peers.Remove(deviceID)
	}
	_ = s.db.DeleteConfig(bdMgmtPublicKeyConfigPref + deviceID)
	_ = s.db.DeleteConfig(deviceBundleIDPrefix + deviceID)
	if err := s.db.HardDeletePeer(deviceID); err != nil {
		log.Printf("[API] removeEnrollmentRejectAuditPeer: HardDeletePeer %s: %v", deviceID, err)
		return err
	}
	s.forgetSecureDeviceState(deviceID)
	return nil
}

// enrollmentRejectAuditPeer reports whether clearing rejection / unban should
// remove the peers row so the device must re-enter the pending queue.
func enrollmentRejectAuditPeer(peerRow *db.Peer, rejectedRaw, decisionRaw string) bool {
	if peerRow != nil && peerRow.BanReason == enrollmentRejectBanReason {
		return true
	}
	if decisionRaw != "" {
		var d enrollmentDecision
		if json.Unmarshal([]byte(decisionRaw), &d) == nil && d.Status == "rejected" && d.Banned {
			return true
		}
	}
	if rejectedRaw != "" {
		var meta struct {
			Banned bool `json:"banned"`
		}
		if json.Unmarshal([]byte(rejectedRaw), &meta) == nil && meta.Banned {
			return true
		}
	}
	return false
}

// handleListPendingDevices returns all pending enrollment requests.
// GET /api/enrollment/pending
func (s *Server) handleListPendingDevices(w http.ResponseWriter, r *http.Request) {
	// Pending devices are stored as server_config entries: pending_device_<id> = JSON
	// We scan all config keys with this prefix.
	// Note: For production scale, a dedicated table would be better.
	// Using server_config for now since it's available and simple.

	// List all pending_ entries
	pending := s.listPendingDevices()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"devices": pending,
		"count":   len(pending),
	})
}

// handleListEnrollmentHistory returns approved/rejected Go enrollment decisions.
// GET /api/enrollment/history?status=approved|rejected
func (s *Server) handleListEnrollmentHistory(w http.ResponseWriter, r *http.Request) {
	statusFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	if statusFilter != "" && statusFilter != "approved" && statusFilter != "rejected" {
		http.Error(w, "Invalid status (approved, rejected)", http.StatusBadRequest)
		return
	}

	devices := s.listEnrollmentHistory(statusFilter)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"devices": devices,
		"count":   len(devices),
	})
}

func (s *Server) listEnrollmentHistory(statusFilter string) []enrollmentDecision {
	var result []enrollmentDecision
	seen := make(map[string]struct{})
	configs, err := s.db.ListConfigByPrefix(enrollmentDecisionPrefix)
	if err != nil {
		log.Printf("[API] listEnrollmentHistory: %v", err)
	} else {
		for _, cfg := range configs {
			var d enrollmentDecision
			if json.Unmarshal([]byte(cfg.Value), &d) != nil || d.DeviceID == "" {
				continue
			}
			if statusFilter != "" && d.Status != statusFilter {
				continue
			}
			seen[d.DeviceID] = struct{}{}
			result = append(result, d)
		}
	}

	// Legacy builds stored rejected_device_* without enrollment_decision_*.
	// Surface those orphans under Rejected (and All) so operators can Allow re-enroll (#351).
	if statusFilter == "" || statusFilter == "rejected" {
		rejectedConfigs, rerr := s.db.ListConfigByPrefix(rejectedDevicePrefix)
		if rerr != nil {
			log.Printf("[API] listEnrollmentHistory orphans: %v", rerr)
			return result
		}
		for _, cfg := range rejectedConfigs {
			deviceID := strings.TrimPrefix(cfg.Key, rejectedDevicePrefix)
			if deviceID == "" {
				continue
			}
			if _, ok := seen[deviceID]; ok {
				continue
			}
			d := enrollmentDecision{
				DeviceID:  deviceID,
				Status:    "rejected",
				DecidedAt: timeNowISO(),
			}
			var meta pendingEnrollmentMeta
			if json.Unmarshal([]byte(cfg.Value), &meta) == nil {
				if meta.DeviceID != "" {
					d.DeviceID = meta.DeviceID
				}
				d.UUID = meta.UUID
				d.Hostname = meta.Hostname
				d.Platform = meta.Platform
				d.Version = meta.Version
				d.DeviceType = meta.DeviceType
				d.BundleID = meta.BundleID
				d.Tags = meta.Tags
				d.IP = meta.IP
				d.CreatedAt = meta.CreatedAt
				if meta.CreatedAt != "" {
					d.DecidedAt = meta.CreatedAt
				}
			}
			var bannedMeta struct {
				Banned    bool   `json:"banned"`
				Reason    string `json:"reason"`
				DecidedAt string `json:"decided_at"`
			}
			if json.Unmarshal([]byte(cfg.Value), &bannedMeta) == nil {
				d.Banned = bannedMeta.Banned
				d.Reason = bannedMeta.Reason
				if bannedMeta.DecidedAt != "" {
					d.DecidedAt = bannedMeta.DecidedAt
				}
			}
			// Legacy rejects stored {"rejected":true} with no IP — best-effort backfill from peers (#351).
			if d.IP == "" && s.db != nil {
				if peerRow, perr := s.db.GetPeer(d.DeviceID); perr == nil && peerRow != nil && peerRow.IP != "" {
					d.IP = peerRow.IP
					var raw map[string]interface{}
					if json.Unmarshal([]byte(cfg.Value), &raw) != nil || raw == nil {
						raw = map[string]interface{}{"rejected": true}
					}
					raw["ip"] = peerRow.IP
					if enriched, merr := json.Marshal(raw); merr == nil {
						_ = s.db.SetConfig(cfg.Key, string(enriched))
					}
				}
			}
			seen[d.DeviceID] = struct{}{}
			result = append(result, d)
		}
	}
	return result
}

// handleApproveDevice approves a pending enrollment request.
// POST /api/enrollment/approve/{id}
func (s *Server) handleApproveDevice(w http.ResponseWriter, r *http.Request) {
	deviceID := r.PathValue("id")
	if deviceID == "" {
		http.Error(w, "Device ID required", http.StatusBadRequest)
		return
	}

	var req struct {
		DisplayName string `json:"display_name"`
		SyncMode    string `json:"sync_mode"` // silent, standard, turbo
		Tags        string `json:"tags"`      // comma-separated tag list
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	// Validate sync mode
	syncMode := strings.ToLower(req.SyncMode)
	if syncMode == "" {
		syncMode = "standard"
	}
	if syncMode != "silent" && syncMode != "standard" && syncMode != "turbo" {
		http.Error(w, "Invalid sync_mode (silent, standard, turbo)", http.StatusBadRequest)
		return
	}

	// Load pending device data
	pendingJSON, _ := s.db.GetConfig(pendingDevicePrefix + deviceID)
	if pendingJSON == "" {
		http.Error(w, "Device not found in pending list", http.StatusNotFound)
		return
	}

	pending := parsePendingEnrollmentMeta(pendingJSON)
	if pending.DeviceID == "" {
		pending.DeviceID = deviceID
	}

	companyGroupGUID := strings.TrimSpace(pending.CompanyGroupGUID)
	hasCompany := companyGroupGUID != ""
	var companyStore db.CompanyGroupStore
	var companyGroup *db.CompanyGroup
	if hasCompany {
		store, ok := s.db.(db.CompanyGroupStore)
		if !ok {
			http.Error(w, "Company groups unavailable", http.StatusServiceUnavailable)
			return
		}
		companyStore = store
		group, err := store.GetCompanyGroup(companyGroupGUID)
		if err != nil {
			log.Printf("[API] handleApproveDevice: GetCompanyGroup %s: %v", companyGroupGUID, err)
			http.Error(w, "Failed to approve device", http.StatusInternalServerError)
			return
		}
		if group == nil {
			http.Error(w, "Company group not found", http.StatusConflict)
			return
		}
		if other, err := store.GetCompanyGroupForDevice(deviceID); err != nil {
			log.Printf("[API] handleApproveDevice: GetCompanyGroupForDevice %s: %v", deviceID, err)
			http.Error(w, "Failed to approve device", http.StatusInternalServerError)
			return
		} else if other != nil && other.GUID != group.GUID {
			http.Error(w, "Device already belongs to another company", http.StatusConflict)
			return
		}
		companyGroup = group
		if pending.CompanyGroupSlug == "" {
			pending.CompanyGroupSlug = group.Slug
		}
	}

	existingPeer, peerErr := s.db.GetPeer(deviceID)
	if peerErr != nil {
		log.Printf("[API] handleApproveDevice: GetPeer %s: %v", deviceID, peerErr)
	}
	// A device queued for company seat overage may already have a peer row; do
	// not recreate/reset it, only attach the company group membership.
	if !hasCompany || existingPeer == nil {
		enrollment := &EnrollmentRequest{
			DeviceID:   pending.DeviceID,
			UUID:       pending.UUID,
			Hostname:   pending.Hostname,
			Platform:   pending.Platform,
			Version:    pending.Version,
			DeviceType: pending.DeviceType,
			BundleID:   pending.BundleID,
			Tags:       pending.Tags,
			PublicKey:  pending.PublicKey,
		}
		if err := s.createPeerFromEnrollment(enrollment, pending.IP, true); err != nil {
			if writeSQLiteDeviceLimitError(w, err) {
				return
			}
			http.Error(w, "Failed to approve device", http.StatusInternalServerError)
			return
		}
	}

	companyCountBefore := 0
	overLimit := false
	if hasCompany && companyGroup != nil {
		companyCountBefore = companyGroup.DeviceCount
		overLimit = companyGroup.SeatLimit > 0 && companyCountBefore >= companyGroup.SeatLimit
		if err := companyStore.AddCompanyGroupDevice(companyGroup.GUID, deviceID); err != nil {
			if errors.Is(err, db.ErrCompanyGroupNotFound) {
				http.Error(w, "Company group not found", http.StatusConflict)
				return
			}
			log.Printf("[API] handleApproveDevice: AddCompanyGroupDevice %s: %v", deviceID, err)
			http.Error(w, "Failed to approve device", http.StatusInternalServerError)
			return
		}
		if companyGroup.OrganizationID != "" {
			s.ensureOrgDevice(companyGroup.OrganizationID, deviceID)
		}
	}

	// Store sync mode and display name
	s.db.SetConfig("device_sync_mode_"+deviceID, syncMode)
	if req.DisplayName != "" {
		s.db.SetConfig("device_display_name_"+deviceID, req.DisplayName)
		// Persist on the peer so Devices list prefers display_name over hostname.
		s.db.UpdatePeerFields(deviceID, map[string]string{
			"display_name": req.DisplayName,
			"note":         req.DisplayName,
		})
	}

	// Preserve enrollment-provided tags unless the approving operator supplied
	// an explicit replacement.
	tags := normalizeEnrollmentTags(pending.Tags)
	if operatorTags := normalizeEnrollmentTags(req.Tags); operatorTags != "" {
		tags = operatorTags
		s.db.UpdatePeerFields(deviceID, map[string]string{"tags": tags})
	}

	// Remove from pending and clear any prior rejection lock (#351).
	s.db.DeleteConfig(pendingDevicePrefix + deviceID)
	s.db.DeleteConfig(rejectedDevicePrefix + deviceID)

	actor := getUsernameFromCtx(r)
	s.storeEnrollmentDecision(enrollmentDecision{
		DeviceID:         deviceID,
		UUID:             pending.UUID,
		Hostname:         pending.Hostname,
		Platform:         pending.Platform,
		Version:          pending.Version,
		DeviceType:       pending.DeviceType,
		BundleID:         pending.BundleID,
		Tags:             tags,
		IP:               pending.IP,
		Status:           "approved",
		Banned:           false,
		DecidedAt:        timeNowISO(),
		CreatedAt:        pending.CreatedAt,
		Actor:            actor,
		CompanyGroupGUID: companyGroupGUID,
		CompanyGroupSlug: pending.CompanyGroupSlug,
	})

	if s.auditLog != nil {
		auditFields := map[string]string{
			"device_id": deviceID, "sync_mode": syncMode, "display_name": req.DisplayName, "tags": tags,
		}
		if hasCompany && companyGroup != nil {
			auditFields["company_group_guid"] = companyGroup.GUID
			auditFields["company_group_slug"] = companyGroup.Slug
			auditFields["seat_limit"] = strconv.Itoa(companyGroup.SeatLimit)
			auditFields["device_count_before"] = strconv.Itoa(companyCountBefore)
			auditFields["over_limit"] = strconv.FormatBool(overLimit)
		}
		s.auditLog.Log("device_approved", s.remoteIP(r), actor, auditFields)
	}

	// Emit event for real-time push
	if s.eventBus != nil {
		eventData := map[string]string{
			"device_id":    deviceID,
			"sync_mode":    syncMode,
			"display_name": req.DisplayName,
		}
		if hasCompany && companyGroup != nil {
			eventData["company_group_guid"] = companyGroup.GUID
			eventData["company_group_slug"] = companyGroup.Slug
		}
		s.eventBus.Publish(events.Event{
			Type: "device_approved",
			Data: eventData,
		})
	}

	response := map[string]interface{}{
		"success":   true,
		"device_id": deviceID,
		"sync_mode": syncMode,
	}
	if hasCompany && companyGroup != nil {
		response["company_group_guid"] = companyGroup.GUID
		response["company_group_slug"] = companyGroup.Slug
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// handleRejectDevice rejects a pending enrollment request.
// POST /api/enrollment/reject/{id}
func (s *Server) handleRejectDevice(w http.ResponseWriter, r *http.Request) {
	deviceID := r.PathValue("id")
	if deviceID == "" {
		http.Error(w, "Device ID required", http.StatusBadRequest)
		return
	}

	var req struct {
		Ban    bool   `json:"ban"` // also ban the device so it cannot retry
		Reason string `json:"reason"`
	}
	// Body is optional; ignore decode errors (empty body = no ban).
	_ = json.NewDecoder(r.Body).Decode(&req)
	reason := strings.TrimSpace(req.Reason)
	if len(reason) > 500 {
		reason = strings.TrimSpace(string([]rune(reason)[:500]))
	}

	pendingJSON, _ := s.db.GetConfig(pendingDevicePrefix + deviceID)
	pending := parsePendingEnrollmentMeta(pendingJSON)
	if pending.DeviceID == "" {
		pending.DeviceID = deviceID
	}

	// Remove from pending
	s.db.DeleteConfig(pendingDevicePrefix + deviceID)

	// Store rejection marker with metadata (status poll + history UI).
	rejectedPayload, _ := json.Marshal(map[string]interface{}{
		"rejected":           true,
		"device_id":          deviceID,
		"uuid":               pending.UUID,
		"hostname":           pending.Hostname,
		"platform":           pending.Platform,
		"version":            pending.Version,
		"device_type":        pending.DeviceType,
		"bundle_id":          pending.BundleID,
		"tags":               pending.Tags,
		"ip":                 pending.IP,
		"created_at":         pending.CreatedAt,
		"banned":             req.Ban,
		"reason":             reason,
		"decided_at":         timeNowISO(),
		"company_group_guid": pending.CompanyGroupGUID,
		"company_group_slug": pending.CompanyGroupSlug,
	})
	s.db.SetConfig(rejectedDevicePrefix+deviceID, string(rejectedPayload))

	// Optionally ban so Devices → Banned shows the device (#351).
	// Pending enrollments often have no peers row yet — create one first.
	if req.Ban {
		existing, err := s.db.GetPeer(deviceID)
		if err != nil {
			log.Printf("[API] handleRejectDevice: GetPeer %s: %v", deviceID, err)
		}
		if existing == nil {
			if err := s.createPeerFromEnrollment(&EnrollmentRequest{
				DeviceID:   pending.DeviceID,
				UUID:       pending.UUID,
				Hostname:   pending.Hostname,
				Platform:   pending.Platform,
				Version:    pending.Version,
				DeviceType: pending.DeviceType,
				BundleID:   pending.BundleID,
				Tags:       pending.Tags,
				PublicKey:  pending.PublicKey,
			}, pending.IP, false); err != nil {
				log.Printf("[API] handleRejectDevice: failed to create audit peer %s: %v", deviceID, err)
			}
		}
		if err := s.db.BanPeer(deviceID, enrollmentRejectBanReason); err != nil {
			log.Printf("[API] handleRejectDevice: failed to ban %s: %v", deviceID, err)
		} else {
			if s.peers != nil {
				s.peers.Remove(deviceID)
			}
			_ = s.db.UpdatePeerStatus(deviceID, "OFFLINE", "", "admin")
		}
	}

	actor := getUsernameFromCtx(r)
	s.storeEnrollmentDecision(enrollmentDecision{
		DeviceID:         deviceID,
		UUID:             pending.UUID,
		Hostname:         pending.Hostname,
		Platform:         pending.Platform,
		Version:          pending.Version,
		DeviceType:       pending.DeviceType,
		BundleID:         pending.BundleID,
		Tags:             pending.Tags,
		IP:               pending.IP,
		Status:           "rejected",
		Banned:           req.Ban,
		Reason:           reason,
		DecidedAt:        timeNowISO(),
		CreatedAt:        pending.CreatedAt,
		Actor:            actor,
		CompanyGroupGUID: pending.CompanyGroupGUID,
		CompanyGroupSlug: pending.CompanyGroupSlug,
	})

	if s.auditLog != nil {
		auditFields := map[string]string{
			"device_id": deviceID,
			"banned":    strconv.FormatBool(req.Ban),
		}
		if reason != "" {
			auditFields["reason"] = reason
		}
		if pending.CompanyGroupGUID != "" {
			auditFields["company_group_guid"] = pending.CompanyGroupGUID
			auditFields["company_group_slug"] = pending.CompanyGroupSlug
		}
		s.auditLog.Log("device_rejected", s.remoteIP(r), actor, auditFields)
	}

	if s.eventBus != nil {
		eventData := map[string]string{
			"device_id": deviceID,
			"banned":    strconv.FormatBool(req.Ban),
		}
		if reason != "" {
			eventData["reason"] = reason
		}
		s.eventBus.Publish(events.Event{
			Type: "device_rejected",
			Data: eventData,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "banned": req.Ban})
}

// handleClearEnrollmentRejection removes the rejection lock so the device can
// re-enter the pending queue. Enrollment-reject audit peers are hard-deleted
// (not merely unbanned) so managed mode cannot treat them as already enrolled.
// POST /api/enrollment/clear-rejection/{id}
func (s *Server) handleClearEnrollmentRejection(w http.ResponseWriter, r *http.Request) {
	deviceID := r.PathValue("id")
	if deviceID == "" {
		http.Error(w, "Device ID required", http.StatusBadRequest)
		return
	}

	rejected, _ := s.db.GetConfig(rejectedDevicePrefix + deviceID)
	decisionRaw, _ := s.db.GetConfig(enrollmentDecisionPrefix + deviceID)
	if rejected == "" && decisionRaw == "" {
		http.Error(w, "No enrollment rejection found for device", http.StatusNotFound)
		return
	}

	peerRow, _ := s.db.GetPeer(deviceID)
	removeAudit := enrollmentRejectAuditPeer(peerRow, rejected, decisionRaw)

	s.clearEnrollmentRejectionState(deviceID)

	unbanned := false
	peerRemoved := false
	if removeAudit {
		if err := s.removeEnrollmentRejectAuditPeer(deviceID); err != nil {
			log.Printf("[API] handleClearEnrollmentRejection: remove audit peer %s: %v", deviceID, err)
		} else {
			unbanned = true
			peerRemoved = true
		}
	}

	actor := getUsernameFromCtx(r)
	if s.auditLog != nil {
		s.auditLog.Log("enrollment_rejection_cleared", s.remoteIP(r), actor, map[string]string{
			"device_id":    deviceID,
			"unbanned":     strconv.FormatBool(unbanned),
			"peer_removed": strconv.FormatBool(peerRemoved),
		})
	}

	if s.eventBus != nil {
		s.eventBus.Publish(events.Event{
			Type: "enrollment_rejection_cleared",
			Data: map[string]string{
				"device_id":    deviceID,
				"unbanned":     strconv.FormatBool(unbanned),
				"peer_removed": strconv.FormatBool(peerRemoved),
			},
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":      true,
		"device_id":    deviceID,
		"unbanned":     unbanned,
		"peer_removed": peerRemoved,
	})
}

// ---------------------------------------------------------------------------
//  Internal helpers
// ---------------------------------------------------------------------------

func (s *Server) buildEnrollmentResponse(status, deviceID, syncMode, displayName string) EnrollmentResponse {
	resp := EnrollmentResponse{
		Status:       status,
		DeviceID:     deviceID,
		ServerTime:   timeNowUnixMilli(),
		SyncMode:     syncMode,
		DisplayName:  displayName,
		HeartbeatSec: 15,
	}

	// Inline branding (same source as GET /api/branding)
	branding := s.loadBrandingConfig()
	resp.Branding = &branding

	// Server public key
	if s.keyPair != nil {
		resp.ServerKey = s.keyPair.PublicKeyBase64()
	}

	return resp
}

func (s *Server) issueEnrollmentDeviceToken(deviceID string) (string, error) {
	plainToken, err := generateSecureToken(32)
	if err != nil {
		return "", err
	}

	token := &db.DeviceToken{
		Token:     plainToken,
		TokenHash: hashToken(plainToken),
		Name:      "Auto-" + deviceID,
		PeerID:    deviceID,
		Status:    db.TokenStatusActive,
		MaxUses:   0,
		UseCount:  0,
		CreatedBy: "system",
		Note:      "Auto-issued during device enrollment",
	}

	if err := s.db.CreateDeviceToken(token); err != nil {
		return "", err
	}

	return plainToken, nil
}

func (s *Server) createPeerFromEnrollment(req *EnrollmentRequest, clientIP string, resetSecureState bool) error {
	if req == nil || req.DeviceID == "" {
		return fmt.Errorf("device enrollment requires a device ID")
	}
	if resetSecureState {
		state, err := s.db.GetPeerIDState(req.DeviceID)
		if err != nil {
			return fmt.Errorf("check device ID state: %w", err)
		}
		switch state {
		case db.PeerIDMissing:
			if err := db.EnforceSQLiteNewPeerLimit(s.db, req.DeviceID); err != nil {
				return fmt.Errorf("check SQLite active-device limit: %w", err)
			}
			// Only an authorized fresh enrollment may clear an orphaned
			// sequence. Never infer key rotation from a PK mismatch.
			if err := s.resetSecureDeviceState(req.DeviceID); err != nil {
				return err
			}
		case db.PeerIDSoftDeleted:
			return db.ErrPeerIDSoftDeleted
		}
	}

	devType := strings.TrimSpace(req.DeviceType)
	switch strings.ToLower(devType) {
	case "":
		// Do not default to BetterDesk: stock RustDesk can hit enrollment without a
		// product claim. Verified heartbeat envelope promotes device_type later.
		devType = "rustdesk"
	case "betterdesk", "betterdesk-desktop", "betterdesk_desktop",
		"betterdesk-support", "betterdesk_support":
		// Self-reported BetterDesk labels are not durable until a verified envelope.
		// os_agent / mesh_agent / support-agent stay as separate control planes.
		devType = "rustdesk"
	}
	tags := normalizeEnrollmentTags(req.Tags)

	var peerPublicKey []byte
	if req.DeviceType == "betterdesk-support" {
		key, err := canonicalizeDevicePublicKey(req.PublicKey)
		if err != nil {
			return fmt.Errorf("invalid BetterDesk Support public key: %w", err)
		}
		peerPublicKey, err = base64.StdEncoding.DecodeString(key)
		if err != nil {
			return fmt.Errorf("decode BetterDesk Support public key: %w", err)
		}
	}
	if err := s.db.UpsertPeer(&db.Peer{
		ID:         req.DeviceID,
		UUID:       db.NormalizeStoredPeerUUID(req.UUID),
		PK:         peerPublicKey,
		IP:         clientIP,
		Hostname:   req.Hostname,
		OS:         req.Platform,
		Version:    req.Version,
		DeviceType: devType,
		Tags:       tags,
		Status:     "ONLINE",
	}); err != nil {
		return fmt.Errorf("create enrolled peer: %w", err)
	}

	// Update sysinfo fields separately (handles non-empty check)
	if req.Hostname != "" || req.Platform != "" || req.Version != "" {
		s.db.UpdatePeerSysinfo(req.DeviceID, req.Hostname, req.Platform, req.Version)
	}

	// Persist metadata via UpdatePeerFields so both SQLite and PostgreSQL
	// retain it when the peer row already existed.
	fields := map[string]string{"device_type": devType}
	if tags != "" {
		fields["tags"] = tags
	}
	s.db.UpdatePeerFields(req.DeviceID, fields)

	if bundleID := normalizeEnrollmentBundleID(req.BundleID); bundleID != "" {
		if err := s.db.SetConfig(deviceBundleIDPrefix+req.DeviceID, bundleID); err != nil {
			log.Printf("[API] Failed to persist bundle ID for %s: %v", req.DeviceID, err)
		}
	}

	if req.PublicKey != "" {
		if err := s.storeBdMgmtPublicKey(req.DeviceID, req.PublicKey); err != nil {
			log.Printf("[API] Failed to persist enrollment public key for %s: %v", req.DeviceID, err)
		}
	}
	return nil
}

// pendingDeviceInfo is also returned to the approval UI. It intentionally
// mirrors pendingEnrollmentMeta so UUID, device type, tags, bundle ID, and
// public-key binding survive the pending → approved transition.
type pendingDeviceInfo = pendingEnrollmentMeta

const deviceBundleIDPrefix = "device_bundle_id_"

func normalizeEnrollmentBundleID(raw string) string {
	bundleID := strings.TrimSpace(raw)
	if len(bundleID) > 128 {
		return bundleID[:128]
	}
	return bundleID
}

func isSupportAgentEnrollment(req *EnrollmentRequest) bool {
	if req == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(req.DeviceType)) {
	case "os_agent", "support-agent", "support_agent":
		return true
	}
	for _, tag := range strings.FieldsFunc(strings.ToLower(req.Tags), func(r rune) bool {
		return r == ',' || r == ';' || r == '|' || r == ' ' || r == '\t' || r == '\n'
	}) {
		if tag == "support-agent" || tag == "support_agent" {
			return true
		}
	}
	return false
}

// storePendingDevice keeps the first identity submission immutable. Otherwise
// a later unauthenticated retry could replace the public key used to recover a
// token after operator approval. Empty display metadata from an earlier signal
// queue may be enriched when a later HTTP enrollment supplies hostname/os/version.
func (s *Server) storePendingDevice(req *EnrollmentRequest, clientIP string) error {
	if raw, err := s.db.GetConfig(pendingDevicePrefix + req.DeviceID); err == nil && raw != "" {
		existing := parsePendingEnrollmentMeta(raw)
		if existing.DeviceID == "" {
			existing.DeviceID = req.DeviceID
		}
		if existing.UUID != "" && req.UUID != "" && !sameDeviceUUID(existing.UUID, req.UUID) {
			return fmt.Errorf("pending device UUID does not match")
		}
		if existing.PublicKey != "" && req.PublicKey != "" {
			incoming, _ := canonicalizeDevicePublicKey(req.PublicKey)
			stored, err := canonicalizeDevicePublicKey(existing.PublicKey)
			if err != nil || incoming != stored {
				return fmt.Errorf("pending device public key does not match")
			}
		}
		if existing.BundleID != "" && req.BundleID != "" &&
			normalizeEnrollmentBundleID(existing.BundleID) != normalizeEnrollmentBundleID(req.BundleID) {
			return fmt.Errorf("pending device bundle ID does not match")
		}
		if existing.CompanyGroupGUID != "" && req.CompanyGroupGUID != "" &&
			existing.CompanyGroupGUID != req.CompanyGroupGUID {
			return fmt.Errorf("pending device company group does not match")
		}
		changed := false
		if existing.CompanyGroupGUID == "" && req.CompanyGroupGUID != "" {
			existing.CompanyGroupGUID = req.CompanyGroupGUID
			existing.CompanyGroupSlug = req.CompanyGroupSlug
			changed = true
		}
		if existing.CompanyGroupGUID != "" && existing.CompanyGroupGUID == req.CompanyGroupGUID &&
			existing.CompanyGroupSlug == "" && req.CompanyGroupSlug != "" {
			existing.CompanyGroupSlug = req.CompanyGroupSlug
			changed = true
		}
		if existing.Hostname == "" && req.Hostname != "" {
			existing.Hostname = req.Hostname
			changed = true
		}
		if existing.Platform == "" && req.Platform != "" {
			existing.Platform = req.Platform
			changed = true
		}
		if existing.Version == "" && req.Version != "" {
			existing.Version = req.Version
			changed = true
		}
		if (existing.DeviceType == "" || req.DeviceType == "betterdesk-support") &&
			existing.DeviceType != strings.TrimSpace(req.DeviceType) {
			existing.DeviceType = strings.TrimSpace(req.DeviceType)
			changed = true
		}
		if existing.BundleID == "" && normalizeEnrollmentBundleID(req.BundleID) != "" {
			existing.BundleID = normalizeEnrollmentBundleID(req.BundleID)
			changed = true
		}
		if existing.Tags == "" && normalizeEnrollmentTags(req.Tags) != "" {
			existing.Tags = normalizeEnrollmentTags(req.Tags)
			changed = true
		}
		if existing.PublicKey == "" && req.PublicKey != "" {
			existing.PublicKey = req.PublicKey
			changed = true
		}
		if normalized := db.NormalizeStoredPeerUUID(req.UUID); normalized != "" && existing.UUID != normalized &&
			(existing.UUID == "" || sameDeviceUUID(existing.UUID, normalized)) {
			existing.UUID = normalized
			changed = true
		}
		if existing.IP == "" && clientIP != "" {
			existing.IP = clientIP
			changed = true
		}
		if !changed {
			return nil
		}
		data, mErr := json.Marshal(existing)
		if mErr != nil {
			return mErr
		}
		return s.db.SetConfig(pendingDevicePrefix+req.DeviceID, string(data))
	}

	info := pendingDeviceInfo{
		DeviceID:         req.DeviceID,
		UUID:             db.NormalizeStoredPeerUUID(req.UUID),
		Hostname:         req.Hostname,
		Platform:         req.Platform,
		Version:          req.Version,
		DeviceType:       strings.TrimSpace(req.DeviceType),
		BundleID:         normalizeEnrollmentBundleID(req.BundleID),
		Tags:             normalizeEnrollmentTags(req.Tags),
		PublicKey:        req.PublicKey,
		IP:               clientIP,
		CreatedAt:        timeNowISO(),
		CompanyGroupGUID: req.CompanyGroupGUID,
		CompanyGroupSlug: req.CompanyGroupSlug,
	}
	data, err := json.Marshal(info)
	if err != nil {
		return err
	}
	return s.db.SetConfig(pendingDevicePrefix+req.DeviceID, string(data))
}

func (s *Server) listPendingDevices() []pendingDeviceInfo {
	// This is a pragmatic approach using server_config.
	// For a production system with thousands of pending devices,
	// a dedicated table would be more efficient.
	var result []pendingDeviceInfo

	configs, err := s.db.ListConfigByPrefix(pendingDevicePrefix)
	if err != nil {
		log.Printf("[API] listPendingDevices: %v", err)
		return result
	}

	for _, cfg := range configs {
		var info pendingDeviceInfo
		if json.Unmarshal([]byte(cfg.Value), &info) == nil {
			result = append(result, info)
		}
	}
	return result
}

func timeNowUnixMilli() int64 {
	return time.Now().UnixMilli()
}

func timeNowISO() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// normalizeEnrollmentTags cleans a comma-separated tag list: trims whitespace,
// drops empty entries and de-duplicates while preserving order.
func normalizeEnrollmentTags(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	seen := make(map[string]struct{})
	var out []string
	for _, part := range strings.Split(raw, ",") {
		t := strings.TrimSpace(part)
		if t == "" {
			continue
		}
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return strings.Join(out, ",")
}

// handleDeviceSelfAccessPolicy lets an enrolled device publish its local
// access policy. The password itself never leaves the Support Agent: the
// server keeps only a non-verifier marker for UI/audit status.
// POST /api/devices/self/access-policy
func (s *Server) handleDeviceSelfAccessPolicy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceID          string `json:"device_id"`
		DeviceToken       string `json:"device_token"`
		Password          string `json:"password,omitempty"` // rejected legacy field
		PasswordSet       bool   `json:"password_set"`
		UnattendedEnabled bool   `json:"unattended_enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	if body.DeviceID == "" || body.DeviceToken == "" {
		http.Error(w, "device_id and device_token required", http.StatusBadRequest)
		return
	}

	if !s.hasBoundActiveDeviceToken(body.DeviceID, body.DeviceToken) {
		http.Error(w, "invalid device token", http.StatusForbidden)
		return
	}
	if body.Password != "" {
		http.Error(w, "password material must remain on the device", http.StatusBadRequest)
		return
	}

	policy := &db.AccessPolicy{
		PeerID:            body.DeviceID,
		UnattendedEnabled: body.UnattendedEnabled,
		UpdatedBy:         "device:" + body.DeviceID,
	}
	if body.PasswordSet {
		// This marker is intentionally not a password verifier. Relay and CDAP
		// authorization always verify the local secret on the device.
		policy.PasswordHash = "LOCAL_ONLY"
	} else {
		// Clear legacy server-side password hashes after an agent upgrades.
		policy.PasswordHash = "CLEAR"
	}
	if err := s.db.SaveAccessPolicy(policy); err != nil {
		http.Error(w, "failed to save policy", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// suggestAlternateDeviceID returns a collision-safe variant of a peer ID.
func suggestAlternateDeviceID(deviceID string) string {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return ""
	}
	if i := strings.LastIndex(deviceID, "-"); i > 0 {
		suffix := deviceID[i+1:]
		if n, err := strconv.Atoi(suffix); err == nil && n >= 2 {
			return deviceID[:i+1] + strconv.Itoa(n+1)
		}
	}
	return deviceID + "-2"
}
