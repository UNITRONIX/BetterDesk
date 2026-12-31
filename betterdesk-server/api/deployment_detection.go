package api

// Deployment Center configuration detection (plan P4).
//
// Detection only reports "not configured" when a solid server-side signal says
// nothing is configured. A feature without such a signal reports configured, so
// the sidebar never carries a false "Not configured" label. Every rule below is
// covered by api/deployment_detection_test.go.

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/web"
)

const deploymentNoticeDeploymentCenterV1 = "deployment_center_v1"

// deploymentFirstStartSnoozeKey is the per-account "Skip for now" flag for the
// first-start wizard. It is stored through the existing notice acknowledgement
// endpoint and never rendered as a notice banner.
const deploymentFirstStartSnoozeKey = "first_start_snooze"

// deploymentNavDetectors maps a sidebar page path to its solid configured
// check. A page absent from this map is treated as configured/unknown.
var deploymentNavDetectors = map[string]func(*Server) bool{
	"/network":    deploymentPageConfiguredNetwork,
	"/dataguard":  deploymentPageConfiguredDataGuard,
	"/automation": deploymentPageConfiguredAutomation,
	"/scaling":    deploymentPageConfiguredScaling,
	"/cdap":       deploymentPageConfiguredCDAP,
}

// deploymentNavPageConfigured reports the configured state for one sidebar
// page; unknown pages default to configured.
func (s *Server) deploymentNavPageConfigured(path string) bool {
	detect, ok := deploymentNavDetectors[path]
	if !ok {
		return true
	}
	if s == nil {
		return true
	}
	return detect(s)
}

// deploymentUnconfiguredPages returns the set of sidebar page paths with a
// solid "nothing configured" signal. Pages without a detector are omitted so
// the sidebar never marks them.
func (s *Server) deploymentUnconfiguredPages() map[string]bool {
	out := map[string]bool{}
	if s == nil {
		return out
	}
	for path, detect := range deploymentNavDetectors {
		if !detect(s) {
			out[path] = true
		}
	}
	return out
}

func deploymentPageConfiguredNetwork(s *Server) bool {
	store, ok := s.getPanelNetworkStore()
	if !ok {
		return true
	}
	targets, err := store.ListPanelNetworkTargets(db.PanelNetworkTargetFilter{})
	if err != nil {
		return true
	}
	return len(targets) > 0
}

func deploymentPageConfiguredDataGuard(s *Server) bool {
	store, ok := s.getPanelDataGuardStore()
	if !ok {
		return true
	}
	policies, err := store.ListPanelDlpPolicies()
	if err != nil {
		return true
	}
	return len(policies) > 0
}

func deploymentPageConfiguredAutomation(s *Server) bool {
	store, ok := s.getPanelAutomationStore()
	if !ok {
		return true
	}
	rules, err := store.ListPanelAlertRules(db.PanelAlertRuleFilter{})
	if err != nil {
		return true
	}
	return len(rules) > 0
}

func deploymentPageConfiguredScaling(s *Server) bool {
	store, ok := s.scalingStore()
	if !ok {
		return true
	}
	relays, err := store.CountScalingRelays()
	if err != nil {
		return true
	}
	if relays > 0 {
		return true
	}
	rules, err := store.CountScalingRules()
	if err != nil {
		return true
	}
	return rules > 0
}

// deploymentPageConfiguredCDAP treats an explicitly disabled gateway as
// unused. An untouched installation keeps the default and reports configured.
func deploymentPageConfiguredCDAP(s *Server) bool {
	if s.db != nil {
		if raw, err := s.db.GetConfig("cdap_enabled"); err == nil {
			value := strings.TrimSpace(strings.ToUpper(raw))
			if value != "" {
				switch value {
				case "N", "NO", "FALSE", "0", "OFF":
					return false
				case "Y", "YES", "TRUE", "1", "ON":
					return true
				}
			}
		}
	}
	if s.cfg != nil && !s.cfg.CDAPEnabled {
		return false
	}
	return true
}

// deploymentMailSMTPConfigured is a solid check: an SMTP configuration is
// stored and names a relay host.
func (s *Server) deploymentMailSMTPConfigured() bool {
	if s == nil || s.db == nil {
		return false
	}
	if _, ok := s.getServerSettingsStore(); !ok {
		return false
	}
	cfg, stored, err := s.loadMailConfig()
	if err != nil || !stored {
		return false
	}
	return strings.TrimSpace(cfg.Host) != ""
}

func deploymentWizardConfiguredEmail(s *Server) bool {
	if s == nil || s.db == nil {
		return true
	}
	if _, ok := s.getServerSettingsStore(); !ok {
		return true
	}
	return s.deploymentMailSMTPConfigured()
}

// deploymentSecurityCustomized reports whether the operator changed enrollment
// protection, administrator TOTP policy or client session policy.
func deploymentSecurityCustomized(s *Server) bool {
	if s == nil || s.db == nil {
		return false
	}
	if s.cfg != nil {
		mode := strings.TrimSpace(s.cfg.EnrollmentMode)
		if mode != "" && mode != config.EnrollmentModeOpen {
			return true
		}
	}
	if raw, err := s.db.GetConfig("enrollment_mode"); err == nil {
		mode := strings.TrimSpace(raw)
		if mode != "" && mode != config.EnrollmentModeOpen {
			return true
		}
	}
	if s.loadPanelSecurityPolicy().RequireTOTPAdmins {
		return true
	}
	for _, key := range []string{"client_session_expiry_days", "client_session_sliding", "client_session_max_days"} {
		if raw, err := s.db.GetConfig(key); err == nil && strings.TrimSpace(raw) != "" {
			return true
		}
	}
	for _, key := range []string{"enrollment_rich_approve", "enrollment_tag_picker"} {
		if raw, err := s.db.GetConfig(key); err == nil {
			value := strings.ToLower(strings.TrimSpace(raw))
			if value == "false" || value == "0" || value == "off" || value == "no" {
				return true
			}
		}
	}
	return false
}

func deploymentWizardConfiguredSecurity(s *Server) bool {
	if s == nil || s.db == nil {
		return true
	}
	return deploymentSecurityCustomized(s)
}

// deploymentHasBackups checks the control-plane backup directory used by the
// Go backup endpoints.
func (s *Server) deploymentHasBackups() bool {
	if s == nil {
		return false
	}
	backupDir := filepath.Join(s.controlPlaneDataDir(), "backups")
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, controlPlaneBackupPrefix) ||
			(!strings.HasSuffix(name, controlPlaneBackupSuffix) && !strings.HasSuffix(name, controlPlaneDumpSuffix)) ||
			entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func deploymentUpdatesBackupConfigured(s *Server) bool {
	if s == nil || s.db == nil {
		return false
	}
	if s.deploymentHasBackups() {
		return true
	}
	for _, key := range []string{"update_channel", "backup_schedule_enabled", "backup_retention_days"} {
		if raw, err := s.db.GetConfig(key); err == nil && strings.TrimSpace(raw) != "" {
			return true
		}
	}
	return false
}

func deploymentWizardConfiguredUpdatesBackup(s *Server) bool {
	if s == nil || s.db == nil {
		return true
	}
	return deploymentUpdatesBackupConfigured(s)
}

// deploymentHasCustomBranding reports whether the operator stored any console
// or client branding override. Shipped defaults keep every key empty.
func deploymentHasCustomBranding(s *Server) bool {
	if s == nil || s.db == nil {
		return false
	}
	if store, ok := s.getServerSettingsStore(); ok {
		if raw, err := store.GetServerSetting(consoleBrandingKey); err == nil && strings.TrimSpace(raw) != "" {
			return true
		}
	}
	for _, key := range []string{
		"branding_company_name", "branding_phone", "branding_email", "branding_website",
		"branding_accent_color", "branding_support_contact", "branding_colors", "branding_logo",
	} {
		if raw, err := s.db.GetConfig(key); err == nil && strings.TrimSpace(raw) != "" {
			return true
		}
	}
	return false
}

// deploymentHasWizardState reports whether any deployment wizard was completed
// on this instance. Per-account drafts are work in progress and do not count.
func deploymentHasWizardState(s *Server) bool {
	if s == nil {
		return false
	}
	store, ok := s.deploymentStore()
	if !ok {
		return false
	}
	completions, err := store.ListDeploymentWizardCompletions()
	if err != nil {
		return false
	}
	for _, completion := range completions {
		if completion != nil {
			return true
		}
	}
	return false
}

// deploymentInstanceHasHistory reports whether the instance carries prior
// configuration or usage that predates the Deployment Center. Fresh instances
// (one bootstrap admin, no devices, no backups, no SMTP, default branding and
// settings, no completed wizard) return false.
func (s *Server) deploymentInstanceHasHistory() bool {
	if s == nil || s.db == nil {
		return false
	}
	if total, _, err := s.db.GetPeerCount(); err == nil && total > 0 {
		return true
	}
	if users, err := s.db.UserCount(); err == nil && users > 1 {
		return true
	}
	if s.deploymentMailSMTPConfigured() {
		return true
	}
	if s.deploymentHasBackups() {
		return true
	}
	if deploymentHasCustomBranding(s) {
		return true
	}
	if deploymentHasWizardState(s) {
		return true
	}
	if deploymentSecurityCustomized(s) {
		return true
	}
	if deploymentUpdatesBackupConfigured(s) {
		return true
	}
	return false
}

// deploymentInstanceIsFresh pins the fresh-instance rule for the first-start
// auto-open trigger. An instance is fresh when and only when all of these hold:
//
//  1. the first-start wizard has not been completed on this instance;
//  2. no device/peer has ever registered (peer count is zero);
//  3. only the bootstrap account exists (account count is at most one);
//  4. no SMTP relay configuration is stored;
//  5. no control-plane backup file exists;
//  6. no console or client branding override is stored;
//  7. no deployment wizard has been completed on this instance;
//  8. enrollment/security and update/backup settings are untouched defaults.
//
// Per-account drafts, hidden-tab preferences and notice acknowledgements are
// presentation or work-in-progress state and never make an instance non-fresh.
func (s *Server) deploymentInstanceIsFresh() bool {
	if s == nil || s.db == nil {
		return false
	}
	if _, ok := s.deploymentStore(); !ok {
		return false
	}
	if s.deploymentFirstStartCompleted() {
		return false
	}
	return !s.deploymentInstanceHasHistory()
}

func (s *Server) deploymentFirstStartCompleted() bool {
	store, ok := s.deploymentStore()
	if !ok {
		return false
	}
	completion, err := store.GetDeploymentWizardCompletion("first-start")
	return err == nil && completion != nil
}

// deploymentWizardConfiguredFirstStart treats a completed onboarding wizard or
// an already configured instance as done, so existing installations do not get
// a false "not configured" label.
func deploymentWizardConfiguredFirstStart(s *Server) bool {
	if s == nil || s.db == nil {
		return true
	}
	if _, ok := s.deploymentStore(); !ok {
		return true
	}
	return s.deploymentFirstStartCompleted() || s.deploymentInstanceHasHistory()
}

// deploymentNoticeApplies reports whether the versioned upgrade notice belongs
// on this instance: existing installations with history that did not onboard
// through the First start wizard. Fresh instances skip it.
func (s *Server) deploymentNoticeApplies() bool {
	if s == nil || s.db == nil {
		return false
	}
	if !s.deploymentInstanceHasHistory() {
		return false
	}
	if s.deploymentFirstStartCompleted() {
		return false
	}
	return true
}

func (s *Server) deploymentNoticeVisibleFor(userID int64, acks []string) bool {
	for _, key := range acks {
		if key == deploymentNoticeDeploymentCenterV1 {
			return false
		}
	}
	return s.deploymentNoticeApplies()
}

// deploymentNavPages builds the navigation-state rows for the hub: every
// sidebar page with its label, solid configured state and per-account hidden
// flag.
func (s *Server) deploymentNavPages(hidden []string) []deploymentNavPageView {
	hiddenSet := make(map[string]bool, len(hidden))
	for _, page := range hidden {
		hiddenSet[page] = true
	}
	catalog := web.NavPageCatalog()
	out := make([]deploymentNavPageView, 0, len(catalog))
	for _, meta := range catalog {
		out = append(out, deploymentNavPageView{
			Path:       meta.Path,
			LabelKey:   meta.LabelKey,
			Fallback:   meta.Fallback,
			Configured: s.deploymentNavPageConfigured(meta.Path),
			Hidden:     hiddenSet[meta.Path],
		})
	}
	return out
}
