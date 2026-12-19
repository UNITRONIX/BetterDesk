package api

import (
	"encoding/base64"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/clientbuild"
	"github.com/unitronix/betterdesk-server/crypto/instancekeys"
	"github.com/unitronix/betterdesk-server/db"
)

// ── RustDesk client compatibility shims ───────────────────────────────
// These endpoints round out the API surface so the RustDesk desktop client
// (which now talks to the Go server on the consolidated client-API port,
// 21121 by default) receives the same responses it previously got from the
// Node.js console. They mirror the shapes in
// web-nodejs/routes/rustdesk-api.routes.js for behavioural parity.

// handleClientSoftware answers the client's software-update probe.
// GET /api/software — public. With nothing published on this server it keeps
// the historical empty object (backward compatibility). Once the operator
// publishes a version it returns the update manifest signed with this
// instance's update key (KindUpdate), the NaCl combined signature, the public
// key and the rendezvous-key attestation bound to the request host — the same
// trust chain handleQuickSupportSign uses for agent profiles.
func (s *Server) handleClientSoftware(w http.ResponseWriter, r *http.Request) {
	info := s.publishedUpdateOrEmpty()
	if info == nil {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	resp := map[string]any{
		"schema_version": 1,
		"version":        info.Version,
		"manifest":       info.Manifest,
		"signature":      info.Signature,
		"public_key":     info.PublicKey,
	}
	if s.keyPair != nil {
		host := requestInstanceHost(r)
		attestation, err := s.signInstanceAttestation(instancekeys.KindUpdate, host, info.PublicKey)
		if err != nil {
			log.Printf("[api] software update attestation failed: %v", err)
		} else {
			resp["attestation"] = base64.StdEncoding.EncodeToString(attestation)
			resp["rendezvous_public_key"] = rendezvousKeyBase64(s)
			resp["instance_host"] = host
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleClientSoftwareDownloadLink answers the client's download-link probe.
// GET /api/software/client-download-link — public. Optional query parameters
// os/arch/format select the published package; an optional company_token
// resolves the absolute customer-panel download URL. The signature covers
// "version\nname\nsha256" with the instance update key so the client can
// verify one link without fetching the whole manifest. Only packages
// published on this server are ever offered (section 10.6).
func (s *Server) handleClientSoftwareDownloadLink(w http.ResponseWriter, r *http.Request) {
	if s.clientBuild == nil || s.instanceKeys == nil {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	info := s.publishedUpdateOrEmpty()
	if info == nil || len(info.Assets) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}

	query := r.URL.Query()
	wantOS := strings.ToLower(strings.TrimSpace(query.Get("os")))
	wantArch := strings.ToLower(strings.TrimSpace(query.Get("arch")))
	wantFormat := strings.ToLower(strings.TrimSpace(query.Get("format")))

	var match *clientbuild.UpdateManifestAsset
	for i := range info.Assets {
		asset := &info.Assets[i]
		if (wantOS != "" && asset.OS != wantOS) ||
			(wantArch != "" && asset.Arch != wantArch) ||
			(wantFormat != "" && asset.Format != wantFormat) {
			continue
		}
		match = asset
		break
	}
	if match == nil {
		if wantOS != "" || wantArch != "" || wantFormat != "" {
			writeJSON(w, http.StatusNotFound, map[string]string{
				"error": "no published package matches the request",
			})
			return
		}
		match = &info.Assets[0]
	}

	set, err := s.instanceKeys.Load()
	if err != nil {
		log.Printf("[api] instance keys unavailable for download link: %v", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "instance keys unavailable"})
		return
	}
	sig, err := set.Update.Sign(clientbuild.PackageSignatureContext(info.Version, match.Name, match.SHA256))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "signing failed"})
		return
	}

	resp := map[string]any{
		"version":   info.Version,
		"name":      match.Name,
		"sha256":    match.SHA256,
		"signature": base64.StdEncoding.EncodeToString(sig),
		"url":       "",
	}
	if token := strings.TrimSpace(query.Get("company_token")); token != "" {
		if store, ok := s.db.(db.CompanyGroupStore); ok {
			if group, err := store.GetCompanyGroupByTokenHash(db.HashCompanyGroupToken(token)); err == nil && group != nil {
				resp["url"] = s.companyDownloadURL(group.Slug, token) + "/file/" + url.PathEscape(match.Name)
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// publishedUpdateOrEmpty returns the currently published update manifest, or
// nil when nothing is published or the manager is not attached. Read errors
// are logged and degrade to the historical empty object.
func (s *Server) publishedUpdateOrEmpty() *clientbuild.UpdateManifestInfo {
	if s.clientBuild == nil {
		return nil
	}
	info, err := s.clientBuild.PublishedUpdate()
	if err != nil {
		log.Printf("[api] published update lookup failed: %v", err)
		return nil
	}
	return info
}

// handleClientUserGroup returns the caller's user-group info in the singular
// {data:{name,guid,groups:[...]}} envelope the Flutter client expects.
// GET /api/user/group — requires authentication (enforced by authMiddleware).
func (s *Server) handleClientUserGroup(w http.ResponseWriter, r *http.Request) {
	if getRoleFromCtx(r) == auth.RolePro {
		writeJSON(w, http.StatusOK, map[string]any{
			"data": map[string]any{"name": "Default", "guid": "default"},
		})
		return
	}
	groups, err := s.db.ListUserGroups()
	if err != nil || len(groups) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"data": map[string]any{"name": "Default", "guid": "default"},
		})
		return
	}
	out := make([]map[string]any, 0, len(groups))
	for _, g := range groups {
		out = append(out, map[string]any{
			"name":    g.Name,
			"guid":    g.GUID,
			"note":    g.Note,
			"team_id": g.TeamID,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"name":   groups[0].Name,
			"guid":   groups[0].GUID,
			"groups": out,
		},
	})
}

// handleClientAuditSummary returns a combined recent-audit snapshot used by the
// RustDesk client's audit view and the panel audit widgets.
// GET /api/audit — requires the audit.view permission.
func (s *Server) handleClientAuditSummary(w http.ResponseWriter, r *http.Request) {
	f := db.AuditFilter{Limit: 50}
	conns, _ := s.db.ListAuditConnections(f)
	files, _ := s.db.ListAuditFiles(f)
	alarms, _ := s.db.ListAuditAlarms(f)
	if conns == nil {
		conns = []*db.AuditConnection{}
	}
	if files == nil {
		files = []*db.AuditFile{}
	}
	if alarms == nil {
		alarms = []*db.AuditAlarm{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"connections": conns,
			"files":       files,
			"alarms":      alarms,
		},
	})
}
