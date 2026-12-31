package api

// Deployment Center backend foundation (plan P1): wizard registry state,
// per-account drafts, per-instance completion, navigation preferences and
// one-time notice acknowledgements. The hub page and the wizard shell arrive
// in later phases; this file owns the API surface they consume.

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/routereg"
	"github.com/unitronix/betterdesk-server/web"
)

func (s *Server) registerDeploymentRoutes(rs *routereg.Set) {
	manage := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermServerConfig, handler)
	}
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/deployment/state", "perm:server.config", manage(s.handleDeploymentState))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/panel/deployment/wizards/{id}/draft", "perm:server.config", manage(s.handleDeploymentDraftSave))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/panel/deployment/wizards/{id}/draft", "perm:server.config", manage(s.handleDeploymentDraftDelete))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/deployment/wizards/{id}/complete", "perm:server.config", manage(s.handleDeploymentWizardComplete))

	// Per-account session/personalization routes: any signed-in console account.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/session/reauth", "none", s.handlePanelSessionReauth)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/panel/nav/prefs", "none", s.handlePanelNavPrefsPut)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/notices/{key}/ack", "none", s.handlePanelNoticeAck)
}

func (s *Server) deploymentStore() (db.DeploymentStore, bool) {
	if s.db == nil {
		return nil, false
	}
	store, ok := s.db.(db.DeploymentStore)
	return store, ok
}

// currentPanelUser resolves the signed-in account row. Per-account routes
// require it; non-user credentials (for example a shared API key) get false.
func (s *Server) currentPanelUser(r *http.Request) (*db.User, bool) {
	username := strings.TrimSpace(getUsernameFromCtx(r))
	if username == "" || s.db == nil {
		return nil, false
	}
	user, err := s.db.GetUser(username)
	if err != nil || user == nil {
		return nil, false
	}
	return user, true
}

type deploymentDraftFieldView struct {
	Key       string                   `json:"key"`
	Type      deploymentDraftFieldType `json:"type"`
	Secret    bool                     `json:"secret,omitempty"`
	Enum      []string                 `json:"enum,omitempty"`
	Min       int                      `json:"min,omitempty"`
	Max       int                      `json:"max,omitempty"`
	MaxLength int                      `json:"max_length,omitempty"`
}

type deploymentWizardStateView struct {
	ID             string                     `json:"id"`
	TitleKey       string                     `json:"title_key"`
	DescriptionKey string                     `json:"description_key"`
	Icon           string                     `json:"icon"`
	PageLink       string                     `json:"page_link"`
	Critical       bool                       `json:"critical"`
	Order          int                        `json:"order"`
	Version        string                     `json:"version"`
	Status         string                     `json:"status"`
	Completed      bool                       `json:"completed"`
	CompletedBy    string                     `json:"completed_by,omitempty"`
	CompletedAt    string                     `json:"completed_at,omitempty"`
	Configured     bool                       `json:"configured"`
	Draft          map[string]any             `json:"draft"`
	DraftUpdatedAt string                     `json:"draft_updated_at,omitempty"`
	DraftFields    []deploymentDraftFieldView `json:"draft_fields"`
	// Snoozed marks the per-account "Skip for now" flag (first-start only).
	Snoozed bool `json:"snoozed,omitempty"`
}

type deploymentNoticeView struct {
	Key          string `json:"key"`
	TitleKey     string `json:"title_key"`
	BodyKey      string `json:"body_key"`
	ActionKey    string `json:"action_key"`
	Acknowledged bool   `json:"acknowledged"`
	Visible      bool   `json:"visible"`
}

type deploymentNavPageView struct {
	Path       string `json:"path"`
	LabelKey   string `json:"label_key"`
	Fallback   string `json:"fallback"`
	Configured bool   `json:"configured"`
	Hidden     bool   `json:"hidden"`
}

// handleDeploymentState renders the whole Deployment Center state for the
// signed-in account: the registry with per-instance completion and the
// account's own drafts, hidden pages and notice acknowledgements.
// GET /api/panel/deployment/state
func (s *Server) handleDeploymentState(w http.ResponseWriter, r *http.Request) {
	store, ok := s.deploymentStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Deployment Center storage is unavailable on this database engine"})
		return
	}
	completions, err := store.ListDeploymentWizardCompletions()
	if err != nil {
		writeInternalError(w, err, "ListDeploymentWizardCompletions")
		return
	}
	completionByID := make(map[string]*db.DeploymentWizardCompletion, len(completions))
	for _, completion := range completions {
		if completion != nil {
			completionByID[completion.WizardID] = completion
		}
	}

	draftsByID := map[string]*db.DeploymentWizardDraft{}
	hiddenPages := []string{}
	ackedNotices := map[string]bool{}
	user, hasUser := s.currentPanelUser(r)
	if hasUser {
		drafts, err := store.ListDeploymentWizardDrafts(user.ID)
		if err != nil {
			writeInternalError(w, err, "ListDeploymentWizardDrafts")
			return
		}
		for _, draft := range drafts {
			if draft != nil {
				draftsByID[draft.WizardID] = draft
			}
		}
		pages, err := store.ListPanelNavPrefs(user.ID)
		if err != nil {
			writeInternalError(w, err, "ListPanelNavPrefs")
			return
		}
		if pages != nil {
			hiddenPages = pages
		}
		acks, err := store.ListPanelNoticeAcks(user.ID)
		if err != nil {
			writeInternalError(w, err, "ListPanelNoticeAcks")
			return
		}
		for _, key := range acks {
			ackedNotices[key] = true
		}
	}
	firstStartCompleted := completionByID["first-start"] != nil
	firstStartSnoozed := hasUser && ackedNotices[deploymentFirstStartSnoozeKey]

	wizards := make([]deploymentWizardStateView, 0, len(deploymentWizards))
	ordered := append([]deploymentWizard(nil), deploymentWizards...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Order < ordered[j].Order })
	for _, wizard := range ordered {
		view := deploymentWizardStateView{
			ID:             wizard.ID,
			TitleKey:       wizard.TitleKey,
			DescriptionKey: wizard.DescriptionKey,
			Icon:           wizard.Icon,
			PageLink:       wizard.PageLink,
			Critical:       wizard.Critical,
			Order:          wizard.Order,
			Version:        wizard.Version,
			Status:         "not_started",
			// Unknown detection reports configured so no false label appears.
			Configured:  true,
			DraftFields: make([]deploymentDraftFieldView, 0, len(wizard.Fields)),
		}
		for _, field := range wizard.Fields {
			view.DraftFields = append(view.DraftFields, deploymentDraftFieldView{
				Key:       field.Key,
				Type:      field.Type,
				Secret:    field.Secret,
				Enum:      field.Enum,
				Min:       field.Min,
				Max:       field.Max,
				MaxLength: field.MaxLength,
			})
		}
		if completion := completionByID[wizard.ID]; completion != nil {
			view.Completed = true
			view.CompletedBy = completion.CompletedBy
			view.Version = completion.Version
			if !completion.CompletedAt.IsZero() {
				view.CompletedAt = completion.CompletedAt.UTC().Format(time.RFC3339)
			}
			view.Status = "completed"
		}
		if draft := draftsByID[wizard.ID]; draft != nil {
			view.DraftUpdatedAt = draft.UpdatedAt.UTC().Format(time.RFC3339)
			view.Draft = map[string]any{}
			if strings.TrimSpace(draft.Payload) != "" {
				if err := json.Unmarshal([]byte(draft.Payload), &view.Draft); err != nil {
					view.Draft = map[string]any{}
				}
			}
			if view.Status != "completed" {
				view.Status = "draft"
			}
		}
		if wizard.Configured != nil {
			view.Configured = wizard.Configured(s)
		}
		if wizard.ID == "first-start" && firstStartSnoozed && !view.Completed {
			view.Snoozed = true
		}
		wizards = append(wizards, view)
	}

	ackList := make([]string, 0, len(ackedNotices))
	for key := range ackedNotices {
		ackList = append(ackList, key)
	}
	notices := make([]deploymentNoticeView, 0, len(deploymentNotices))
	for _, notice := range deploymentNotices {
		if notice.Internal {
			continue
		}
		notices = append(notices, deploymentNoticeView{
			Key:          notice.Key,
			TitleKey:     notice.TitleKey,
			BodyKey:      notice.BodyKey,
			ActionKey:    notice.ActionKey,
			Acknowledged: ackedNotices[notice.Key],
			Visible:      hasUser && s.deploymentNoticeVisibleFor(user.ID, ackList),
		})
	}

	freshInstance := s.deploymentInstanceIsFresh()
	autoOpen := hasUser && user != nil && auth.IsSuperAdminRole(user.Role) &&
		freshInstance && !firstStartCompleted && !firstStartSnoozed

	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"wizards":      wizards,
			"hidden_pages": hiddenPages,
			"nav_pages":    s.deploymentNavPages(hiddenPages),
			"notices":      notices,
			"first_start": map[string]any{
				"fresh":     freshInstance,
				"completed": firstStartCompleted,
				"snoozed":   firstStartSnoozed,
				"auto_open": autoOpen,
			},
		},
	})
}

// handleDeploymentDraftSave stores a schema-filtered, secret-free draft for the
// signed-in account. PUT /api/panel/deployment/wizards/{id}/draft
func (s *Server) handleDeploymentDraftSave(w http.ResponseWriter, r *http.Request) {
	wizard, ok := lookupDeploymentWizard(r.PathValue("id"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Unknown deployment wizard"})
		return
	}
	store, ok := s.deploymentStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Deployment Center storage is unavailable on this database engine"})
		return
	}
	user, ok := s.currentPanelUser(r)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}

	defer r.Body.Close()
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxDeploymentDraftRequestBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Could not read request body"})
		return
	}
	if len(rawBody) > maxDeploymentDraftRequestBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "Draft payload is too large"})
		return
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &envelope); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	if len(envelope.Data) == 0 || strings.TrimSpace(string(envelope.Data)) == "null" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "data object is required"})
		return
	}
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(envelope.Data, &rawFields); err != nil || rawFields == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "data must be a JSON object"})
		return
	}

	filtered, err := filterDeploymentDraft(wizard, rawFields)
	if err != nil {
		if errors.Is(err, errDeploymentDraftTooBig) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "Draft payload is too large"})
			return
		}
		if errors.Is(err, errDeploymentDraftInvalid) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeInternalError(w, err, "FilterDeploymentDraft")
		return
	}
	payload, err := json.Marshal(filtered.Data)
	if err != nil {
		writeInternalError(w, err, "MarshalDeploymentDraft")
		return
	}
	if len(payload) > maxDeploymentDraftBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "Draft payload is too large"})
		return
	}

	now := time.Now().UTC()
	if err := store.SaveDeploymentWizardDraft(&db.DeploymentWizardDraft{
		UserID:    user.ID,
		WizardID:  wizard.ID,
		Payload:   string(payload),
		UpdatedAt: now,
	}); err != nil {
		writeInternalError(w, err, "SaveDeploymentWizardDraft")
		return
	}

	omitted := filtered.OmittedSecrets
	if omitted == nil {
		omitted = []string{}
	}
	dropped := filtered.DroppedFields
	if dropped == nil {
		dropped = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"wizard_id":       wizard.ID,
			"draft":           filtered.Data,
			"updated_at":      now.Format(time.RFC3339),
			"omitted_secrets": omitted,
			"dropped_fields":  dropped,
		},
	})
}

// handleDeploymentDraftDelete discards the signed-in account's draft.
// DELETE /api/panel/deployment/wizards/{id}/draft
func (s *Server) handleDeploymentDraftDelete(w http.ResponseWriter, r *http.Request) {
	wizard, ok := lookupDeploymentWizard(r.PathValue("id"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Unknown deployment wizard"})
		return
	}
	store, ok := s.deploymentStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Deployment Center storage is unavailable on this database engine"})
		return
	}
	user, ok := s.currentPanelUser(r)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}
	if err := store.DeleteDeploymentWizardDraft(user.ID, wizard.ID); err != nil {
		writeInternalError(w, err, "DeleteDeploymentWizardDraft")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"wizard_id": wizard.ID,
			"deleted":   true,
		},
	})
}

// handleDeploymentWizardComplete marks a wizard completed for this instance.
// Critical wizards additionally require the session elevation from
// POST /api/panel/session/reauth. Completion clears the caller's draft.
// POST /api/panel/deployment/wizards/{id}/complete
func (s *Server) handleDeploymentWizardComplete(w http.ResponseWriter, r *http.Request) {
	wizard, ok := lookupDeploymentWizard(r.PathValue("id"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Unknown deployment wizard"})
		return
	}
	if wizard.Critical && !s.requestElevated(r) {
		writeReauthRequired(w)
		return
	}
	store, ok := s.deploymentStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Deployment Center storage is unavailable on this database engine"})
		return
	}
	now := time.Now().UTC()
	username := strings.TrimSpace(getUsernameFromCtx(r))
	completion := &db.DeploymentWizardCompletion{
		WizardID:    wizard.ID,
		Version:     wizard.Version,
		CompletedBy: username,
		CompletedAt: now,
	}
	if err := store.CompleteDeploymentWizard(completion); err != nil {
		writeInternalError(w, err, "CompleteDeploymentWizard")
		return
	}
	if user, ok := s.currentPanelUser(r); ok {
		_ = store.DeleteDeploymentWizardDraft(user.ID, wizard.ID)
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionDeploymentWizardCompleted, s.remoteIP(r), wizard.ID, map[string]string{
			"user":     username,
			"critical": strconv.FormatBool(wizard.Critical),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"wizard_id":    wizard.ID,
			"completed":    true,
			"version":      wizard.Version,
			"completed_by": username,
			"completed_at": now.Format(time.RFC3339),
		},
	})
}

// knownHiddenPagePath reports whether a sidebar page preference names a page
// the console actually serves. /remote is the permanent Node-owned sidebar
// route, so it is listed alongside the Go page registry.
func knownHiddenPagePath(page string) bool {
	if page == "/remote" {
		return true
	}
	for _, candidate := range web.PanelPagePaths() {
		if candidate == page {
			return true
		}
	}
	return false
}

// handlePanelNavPrefsPut replaces the signed-in account's hidden sidebar pages.
// PUT /api/panel/nav/prefs
func (s *Server) handlePanelNavPrefsPut(w http.ResponseWriter, r *http.Request) {
	store, ok := s.deploymentStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Deployment Center storage is unavailable on this database engine"})
		return
	}
	user, ok := s.currentPanelUser(r)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}
	var body struct {
		HiddenPages *[]string `json:"hidden_pages"`
	}
	if err := decodePanelBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	if body.HiddenPages == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "hidden_pages is required"})
		return
	}
	if len(*body.HiddenPages) > 100 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Too many hidden pages"})
		return
	}
	pages := make([]string, 0, len(*body.HiddenPages))
	seen := make(map[string]bool, len(*body.HiddenPages))
	for _, page := range *body.HiddenPages {
		page = strings.TrimSpace(page)
		if page == "" || len(page) > 128 || !knownHiddenPagePath(page) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Unknown console page: " + page})
			return
		}
		if seen[page] {
			continue
		}
		seen[page] = true
		pages = append(pages, page)
	}
	sort.Strings(pages)
	if err := store.SetPanelNavPrefs(user.ID, pages); err != nil {
		writeInternalError(w, err, "SetPanelNavPrefs")
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionPanelNavPrefsChanged, s.remoteIP(r), user.Username, map[string]string{
			"hidden_count": strconv.Itoa(len(pages)),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"hidden_pages": pages,
		},
	})
}

// handlePanelNoticeAck acknowledges a one-time console notice for the signed-in
// account. POST /api/panel/notices/{key}/ack
func (s *Server) handlePanelNoticeAck(w http.ResponseWriter, r *http.Request) {
	notice, ok := lookupDeploymentNotice(r.PathValue("key"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Unknown notice"})
		return
	}
	store, ok := s.deploymentStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Deployment Center storage is unavailable on this database engine"})
		return
	}
	user, ok := s.currentPanelUser(r)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}
	if err := store.AcknowledgePanelNotice(notice.Key, user.ID, time.Now().UTC()); err != nil {
		writeInternalError(w, err, "AcknowledgePanelNotice")
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionPanelNoticeAcknowledged, s.remoteIP(r), notice.Key, map[string]string{
			"user": user.Username,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"notice_key":   notice.Key,
			"acknowledged": true,
		},
	})
}
