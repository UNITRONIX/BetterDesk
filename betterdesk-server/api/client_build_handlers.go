package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/clientbuild"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/routereg"
)

// ── Hybrid client builds (Next 4.0 package 5) ─────────────────────────
// The server never compiles client binaries. It imports base binaries from
// signed upstream releases, assembles installers that embed the signed
// connection config, publishes update manifests from its own cache and
// manages the server-wide client token epoch. Private key material stays
// inside the process: handlers only return public keys, hashes and signatures.

func (s *Server) registerClientBuildRoutes(rs *routereg.Set) {
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/client-builds", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleClientBuildsList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/client-builds/sync", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handleClientBuildsSync))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/client-builds/packages", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handleClientBuildsPackages))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/client-builds/publish", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handleClientBuildsPublish))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/client-builds/refresh-tokens", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handleClientBuildsRefreshTokens))
}

func (s *Server) requireClientBuildManager(w http.ResponseWriter) (*clientbuild.Manager, bool) {
	if s.clientBuild == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "client build manager not initialized",
		})
		return nil, false
	}
	return s.clientBuild, true
}

func (s *Server) clientBuildStore() db.ClientBuildStore {
	store, _ := s.db.(db.ClientBuildStore)
	return store
}

// handleClientBuildsList reports everything the panel UI needs at once:
// cached base releases, assembled packages, the token epoch state, the
// toolchain probe and the currently published update manifest.
func (s *Server) handleClientBuildsList(w http.ResponseWriter, r *http.Request) {
	mgr, ok := s.requireClientBuildManager(w)
	if !ok {
		return
	}
	store := s.clientBuildStore()
	if store == nil {
		writeInternalError(w, errors.New("client build store unavailable"), "ClientBuildStore")
		return
	}

	baseReleases, err := mgr.ListBaseReleases()
	if err != nil {
		writeInternalError(w, err, "ListBaseReleases")
		return
	}
	packages, err := store.ListClientBuilds(db.ClientBuildFilter{Kind: db.ClientBuildKindPackage})
	if err != nil {
		writeInternalError(w, err, "ListClientBuilds")
		return
	}
	epochInfo, err := store.GetClientTokenEpochInfo()
	if err != nil {
		writeInternalError(w, err, "GetClientTokenEpochInfo")
		return
	}
	published, err := mgr.PublishedUpdate()
	if err != nil {
		writeInternalError(w, err, "PublishedUpdate")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"base_releases":    baseReleases,
		"packages":         packages,
		"token_epoch":      epochInfo,
		"toolchain":        mgr.ToolchainStatus(),
		"sync":             mgr.Status(),
		"published_update": published,
		"download_dir":     s.cfg.HelpdeskClientDownloadDir,
	})
}

// handleClientBuildsSync imports one upstream base release (or the newest
// stable one). GitHub and integrity failures surface as 502; a malformed tag
// is the caller's mistake and answers 400.
func (s *Server) handleClientBuildsSync(w http.ResponseWriter, r *http.Request) {
	mgr, ok := s.requireClientBuildManager(w)
	if !ok {
		return
	}
	var body struct {
		Tag   string `json:"tag"`
		Force bool   `json:"force"`
	}
	if r.ContentLength > 0 {
		json.NewDecoder(r.Body).Decode(&body)
	}

	res, err := mgr.SyncBaseRelease(r.Context(), body.Tag, body.Force)
	if err != nil {
		if errors.Is(err, clientbuild.ErrInvalidTag) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// clientBuildConfigRequest is the optional connection config the panel bakes
// into the packages. Helpdesk clients are incoming-only unless told otherwise.
type clientBuildConfigRequest struct {
	ServerURL        string `json:"server_url"`
	APIURL           string `json:"api_url"`
	RelayURL         string `json:"relay_url"`
	RendezvousServer string `json:"rendezvous_server"`
	ClientRelease    string `json:"client_release"`
	IncomingOnly     *bool  `json:"incoming_only"`
}

// defaultClientBuildConfig derives the config from this server's own public
// URLs when the panel does not send one.
func (s *Server) defaultClientBuildConfig() (clientbuild.ConfigRequest, bool) {
	apiBase := strings.TrimRight(strings.TrimSpace(s.cfg.HelpdeskClientAPIURL), "/")
	if apiBase == "" {
		return clientbuild.ConfigRequest{}, false
	}
	return clientbuild.ConfigRequest{
		ServerURL:    apiBase,
		APIURL:       apiBase,
		IncomingOnly: true,
	}, true
}

// handleClientBuildsPackages assembles installer packages from the cached base
// release. Per-target toolchain problems are reported inside the result, not
// as a request failure.
func (s *Server) handleClientBuildsPackages(w http.ResponseWriter, r *http.Request) {
	mgr, ok := s.requireClientBuildManager(w)
	if !ok {
		return
	}
	var body struct {
		Version string                      `json:"version"`
		Tag     string                      `json:"tag"`
		Targets []clientbuild.PackageTarget `json:"targets"`
		Config  *clientBuildConfigRequest   `json:"config"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	req := clientbuild.PackageRequest{Version: body.Version, Tag: body.Tag, Targets: body.Targets}
	if body.Config != nil {
		incoming := true
		if body.Config.IncomingOnly != nil {
			incoming = *body.Config.IncomingOnly
		}
		req.Config = clientbuild.ConfigRequest{
			ServerURL:        body.Config.ServerURL,
			APIURL:           body.Config.APIURL,
			RelayURL:         body.Config.RelayURL,
			RendezvousServer: body.Config.RendezvousServer,
			ClientRelease:    body.Config.ClientRelease,
			IncomingOnly:     incoming,
		}
	} else if derived, ok := s.defaultClientBuildConfig(); ok {
		req.Config = derived
	} else {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "config is required: set HELPDESK_CLIENT_API_URL or pass config.server_url and config.api_url",
		})
		return
	}

	res, err := mgr.BuildPackages(r.Context(), req)
	if err != nil {
		switch {
		case errors.Is(err, clientbuild.ErrInvalidRequest):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		case errors.Is(err, clientbuild.ErrNoBaseReleases), errors.Is(err, clientbuild.ErrBaseTagNotCached):
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		default:
			writeInternalError(w, err, "BuildPackages")
		}
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleClientBuildsPublish marks one version's cached packages as published
// and writes the instance-signed update manifest clients install from.
func (s *Server) handleClientBuildsPublish(w http.ResponseWriter, r *http.Request) {
	mgr, ok := s.requireClientBuildManager(w)
	if !ok {
		return
	}
	var body struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	info, err := mgr.PublishUpdate(body.Version)
	if err != nil {
		switch {
		case errors.Is(err, clientbuild.ErrInvalidRequest):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		case errors.Is(err, clientbuild.ErrNoPackages):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		case errors.Is(err, clientbuild.ErrInstanceKeys):
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		default:
			writeInternalError(w, err, "PublishUpdate")
		}
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// handleClientBuildsRefreshTokens bumps the server-wide client token epoch,
// revoking every active system-issued device token stamped with an older
// epoch (leaked-token response; a peer ban bumps the same counter).
func (s *Server) handleClientBuildsRefreshTokens(w http.ResponseWriter, r *http.Request) {
	store := s.clientBuildStore()
	if store == nil {
		writeInternalError(w, errors.New("client build store unavailable"), "ClientBuildStore")
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if r.ContentLength > 0 {
		json.NewDecoder(r.Body).Decode(&body)
	}
	reason := strings.TrimSpace(body.Reason)
	if reason == "" {
		reason = "operator_refresh"
	}

	epoch, err := store.BumpClientTokenEpoch("operator_refresh", reason)
	if err != nil {
		writeInternalError(w, err, "BumpClientTokenEpoch")
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionClientTokenRefreshed, s.remoteIP(r), "", map[string]string{
			"epoch":  strconv.FormatInt(epoch, 10),
			"reason": reason,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"epoch":    epoch,
		"reason":   reason,
		"revoked":  true,
	})
}