package api

// Server-side wizard registry for the Deployment Center.
//
// The hub, the wizard shell and the state endpoint all render from this one
// table: adding a wizard is one entry here plus its client-side steps. Draft
// payloads are filtered against the same schema before they are stored, so a
// secret field can never reach the draft table even if a browser posts it.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

type deploymentDraftFieldType string

const (
	deploymentFieldString deploymentDraftFieldType = "string"
	deploymentFieldBool   deploymentDraftFieldType = "bool"
	deploymentFieldInt    deploymentDraftFieldType = "int"
	deploymentFieldEnum   deploymentDraftFieldType = "enum"
)

const (
	deploymentDefaultStringMaxLen = 2048
	// maxDeploymentDraftBytes caps the stored, schema-filtered JSON document.
	maxDeploymentDraftBytes = 32 << 10
	// maxDeploymentDraftRequestBytes caps the raw request body before parsing.
	maxDeploymentDraftRequestBytes = 64 << 10
)

// deploymentDraftField is one allow-listed draft key. Secret fields are listed
// so the client keeps them masked and the server can report which ones were
// intentionally dropped; their values are never validated for content and
// never stored.
type deploymentDraftField struct {
	Key       string                   `json:"key"`
	Type      deploymentDraftFieldType `json:"type"`
	Secret    bool                     `json:"secret,omitempty"`
	Enum      []string                 `json:"enum,omitempty"`
	Min       int                      `json:"min,omitempty"`
	Max       int                      `json:"max,omitempty"`
	MaxLength int                      `json:"max_length,omitempty"`
}

// deploymentWizard is one registry entry.
type deploymentWizard struct {
	ID             string
	TitleKey       string
	DescriptionKey string
	Icon           string
	PageLink       string
	Critical       bool
	Order          int
	Version        string
	Fields         []deploymentDraftField
	// Configured is the per-instance detection hook. A nil hook means there is
	// no solid signal, so the wizard reports configured/unknown rather than a
	// false "Not configured" badge.
	Configured func(*Server) bool
}

var deploymentWizards = []deploymentWizard{
	{
		ID:             "first-start",
		TitleKey:       "deployment.wizards.first_start.title",
		DescriptionKey: "deployment.wizards.first_start.description",
		Icon:           "rocket_launch",
		PageLink:       "/settings?tab=auth",
		Critical:       false,
		Order:          10,
		Version:        "1",
		Configured:     deploymentWizardConfiguredFirstStart,
		Fields: []deploymentDraftField{
			{Key: "enrollment_mode", Type: deploymentFieldEnum, Enum: []string{"open", "managed", "locked"}},
			{Key: "connection_mode", Type: deploymentFieldEnum, Enum: []string{"p2p_first", "relay_only"}},
			{Key: "pairing_enabled", Type: deploymentFieldBool},
			{Key: "public_server_id", Type: deploymentFieldString, MaxLength: 255},
			{Key: "public_relay_server", Type: deploymentFieldString, MaxLength: 255},
			{Key: "public_api_url", Type: deploymentFieldString, MaxLength: 255},
			{Key: "require_totp_admins", Type: deploymentFieldBool},
			{Key: "branding_company_name", Type: deploymentFieldString, MaxLength: 256},
			{Key: "branding_accent", Type: deploymentFieldString, MaxLength: 32},
			{Key: "branding_sidebar", Type: deploymentFieldString, MaxLength: 32},
			{Key: "branding_topbar", Type: deploymentFieldString, MaxLength: 32},
			{Key: "branding_background", Type: deploymentFieldString, MaxLength: 32},
			{Key: "branding_footer", Type: deploymentFieldString, MaxLength: 200},
			{Key: "admin_totp_enabled", Type: deploymentFieldBool},
			{Key: "admin_password", Type: deploymentFieldString, Secret: true},
			{Key: "admin_current_password", Type: deploymentFieldString, Secret: true},
		},
	},
	{
		ID:             "security",
		TitleKey:       "deployment.wizards.security.title",
		DescriptionKey: "deployment.wizards.security.description",
		Icon:           "security",
		PageLink:       "/settings?tab=auth",
		Critical:       true,
		Order:          20,
		Version:        "1",
		Configured:     deploymentWizardConfiguredSecurity,
		Fields: []deploymentDraftField{
			{Key: "enrollment_mode", Type: deploymentFieldEnum, Enum: []string{"open", "managed", "locked"}},
			{Key: "enrollment_rich_approve", Type: deploymentFieldBool},
			{Key: "enrollment_tag_picker", Type: deploymentFieldBool},
			{Key: "require_totp_admins", Type: deploymentFieldBool},
			{Key: "client_session_expiry_days", Type: deploymentFieldInt, Min: 1, Max: 365},
			{Key: "client_session_sliding", Type: deploymentFieldBool},
			{Key: "client_session_max_days", Type: deploymentFieldInt, Min: 1, Max: 365},
			// TOTP secrets and one-time codes must never reach the draft table.
			{Key: "totp_code", Type: deploymentFieldString, Secret: true},
			{Key: "totp_secret", Type: deploymentFieldString, Secret: true},
			{Key: "admin_password", Type: deploymentFieldString, Secret: true},
		},
	},
	{
		ID:             "email",
		TitleKey:       "deployment.wizards.email.title",
		DescriptionKey: "deployment.wizards.email.description",
		Icon:           "mail",
		PageLink:       "/settings?tab=email",
		Critical:       true,
		Order:          30,
		Version:        "1",
		Configured:     deploymentWizardConfiguredEmail,
		Fields: []deploymentDraftField{
			{Key: "smtp_enabled", Type: deploymentFieldBool},
			{Key: "smtp_host", Type: deploymentFieldString, MaxLength: 255},
			{Key: "smtp_port", Type: deploymentFieldInt, Min: 1, Max: 65535},
			{Key: "smtp_security", Type: deploymentFieldEnum, Enum: []string{"none", "starttls", "tls"}},
			{Key: "smtp_username", Type: deploymentFieldString, MaxLength: 255},
			{Key: "smtp_password", Type: deploymentFieldString, Secret: true},
			{Key: "smtp_from", Type: deploymentFieldString, MaxLength: 255},
			{Key: "smtp_alert_email", Type: deploymentFieldString, MaxLength: 255},
			{Key: "smtp_tls_verify", Type: deploymentFieldBool},
		},
	},
	{
		ID:             "updates-backup",
		TitleKey:       "deployment.wizards.updates_backup.title",
		DescriptionKey: "deployment.wizards.updates_backup.description",
		Icon:           "backup",
		PageLink:       "/settings?tab=updates",
		Critical:       true,
		Order:          40,
		Version:        "1",
		Configured:     deploymentWizardConfiguredUpdatesBackup,
		Fields: []deploymentDraftField{
			{Key: "update_channel", Type: deploymentFieldEnum, Enum: []string{"stable", "development"}},
			{Key: "backup_schedule_enabled", Type: deploymentFieldBool},
			{Key: "backup_schedule_cron", Type: deploymentFieldString, MaxLength: 64},
			{Key: "backup_retention_days", Type: deploymentFieldInt, Min: 1, Max: 3650},
			{Key: "backup_before_update", Type: deploymentFieldBool},
			{Key: "backup_smb_enabled", Type: deploymentFieldBool},
			{Key: "backup_smb_host", Type: deploymentFieldString, MaxLength: 255},
			{Key: "backup_smb_share", Type: deploymentFieldString, MaxLength: 255},
			{Key: "backup_smb_path", Type: deploymentFieldString, MaxLength: 255},
			{Key: "backup_smb_username", Type: deploymentFieldString, MaxLength: 255},
			{Key: "backup_smb_password", Type: deploymentFieldString, Secret: true},
		},
	},
	{
		ID:             "managed-instance",
		TitleKey:       "deployment.wizards.managed_instance.title",
		DescriptionKey: "deployment.wizards.managed_instance.description",
		Icon:           "dns",
		PageLink:       "/server-management",
		Critical:       true,
		Order:          50,
		Version:        "1",
		Fields: []deploymentDraftField{
			{Key: "environment", Type: deploymentFieldEnum, Enum: []string{"auto", "baremetal", "docker"}},
			{Key: "server_address", Type: deploymentFieldString, MaxLength: 255},
			{Key: "relay_address", Type: deploymentFieldString, MaxLength: 255},
			{Key: "api_url", Type: deploymentFieldString, MaxLength: 512},
			{Key: "panel_public_host", Type: deploymentFieldString, MaxLength: 255},
			{Key: "panel_public_url", Type: deploymentFieldString, MaxLength: 512},
			{Key: "signal_port", Type: deploymentFieldInt, Min: 1, Max: 65535},
			{Key: "relay_port", Type: deploymentFieldInt, Min: 1, Max: 65535},
			{Key: "api_port", Type: deploymentFieldInt, Min: 1, Max: 65535},
			{Key: "console_port", Type: deploymentFieldInt, Min: 1, Max: 65535},
			{Key: "https_port", Type: deploymentFieldInt, Min: 1, Max: 65535},
			{Key: "tls_enabled", Type: deploymentFieldBool},
			{Key: "tls_cert_path", Type: deploymentFieldString, MaxLength: 512},
			{Key: "tls_key_path", Type: deploymentFieldString, MaxLength: 512},
			{Key: "tls_cert_pem", Type: deploymentFieldString, Secret: true, MaxLength: 8192},
			{Key: "tls_key_pem", Type: deploymentFieldString, Secret: true, MaxLength: 8192},
			{Key: "http_redirect_https", Type: deploymentFieldBool},
			{Key: "billing_timezone", Type: deploymentFieldString, MaxLength: 64},
			{Key: "tz", Type: deploymentFieldString, MaxLength: 64},
			{Key: "restart_after_apply", Type: deploymentFieldBool},
			{Key: "pull_image", Type: deploymentFieldBool},
			{Key: "config_profile", Type: deploymentFieldString, MaxLength: 128},
		},
	},
}

// deploymentNotice is the server-side catalogue of one-time upgrade notices.
// Notice acknowledgement state is per account; visibility rules live in
// deployment_detection.go.
type deploymentNotice struct {
	Key       string `json:"key"`
	TitleKey  string `json:"title_key"`
	BodyKey   string `json:"body_key"`
	ActionKey string `json:"action_key"`
	// Internal notices are per-account flags acknowledged through the same
	// endpoint but never rendered as banners. The first-start snooze uses one.
	Internal bool `json:"internal,omitempty"`
}

var deploymentNotices = []deploymentNotice{
	{
		Key:       deploymentNoticeDeploymentCenterV1,
		TitleKey:  "deployment.notices.deployment_center_v1.title",
		BodyKey:   "deployment.notices.deployment_center_v1.body",
		ActionKey: "deployment.notices.deployment_center_v1.action",
	},
	{
		Key:      deploymentFirstStartSnoozeKey,
		Internal: true,
	},
}

func lookupDeploymentWizard(id string) (deploymentWizard, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return deploymentWizard{}, false
	}
	for _, wizard := range deploymentWizards {
		if wizard.ID == id {
			return wizard, true
		}
	}
	return deploymentWizard{}, false
}

func lookupDeploymentNotice(key string) (deploymentNotice, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return deploymentNotice{}, false
	}
	for _, notice := range deploymentNotices {
		if notice.Key == key {
			return notice, true
		}
	}
	return deploymentNotice{}, false
}

// deploymentDraftFilter is the result of applying a wizard schema to a draft
// payload: only allow-listed, non-secret keys survive.
type deploymentDraftFilter struct {
	Data           map[string]any
	OmittedSecrets []string
	DroppedFields  []string
}

var (
	errDeploymentDraftInvalid = errors.New("invalid draft field")
	errDeploymentDraftTooBig  = errors.New("draft payload is too large")
)

// filterDeploymentDraft validates and filters a raw draft object against the
// wizard schema. Unknown keys are dropped, secret fields are dropped without
// inspecting their values, and typed/range violations fail the request.
func filterDeploymentDraft(wizard deploymentWizard, raw map[string]json.RawMessage) (*deploymentDraftFilter, error) {
	out := &deploymentDraftFilter{Data: map[string]any{}}
	fields := make(map[string]deploymentDraftField, len(wizard.Fields))
	for _, field := range wizard.Fields {
		fields[field.Key] = field
	}

	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for _, key := range keys {
		field, ok := fields[key]
		if !ok {
			out.DroppedFields = append(out.DroppedFields, key)
			continue
		}
		if field.Secret {
			out.OmittedSecrets = append(out.OmittedSecrets, key)
			continue
		}
		value, keep, err := validateDeploymentDraftField(field, raw[key])
		if err != nil {
			return nil, err
		}
		if keep {
			out.Data[key] = value
		}
	}
	return out, nil
}

func validateDeploymentDraftField(field deploymentDraftField, raw json.RawMessage) (any, bool, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, false, nil
	}
	invalid := func(reason string) (any, bool, error) {
		return nil, false, fmt.Errorf("%w: %s (%s)", errDeploymentDraftInvalid, field.Key, reason)
	}
	switch field.Type {
	case deploymentFieldString, deploymentFieldEnum:
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return invalid("must be a string")
		}
		if field.Type == deploymentFieldEnum {
			allowed := false
			for _, candidate := range field.Enum {
				if value == candidate {
					allowed = true
					break
				}
			}
			if !allowed {
				return invalid("value is not allowed")
			}
			return value, true, nil
		}
		limit := field.MaxLength
		if limit <= 0 {
			limit = deploymentDefaultStringMaxLen
		}
		if len(value) > limit {
			return invalid("value is too long")
		}
		return value, true, nil
	case deploymentFieldBool:
		var value bool
		if err := json.Unmarshal(raw, &value); err != nil {
			return invalid("must be a boolean")
		}
		return value, true, nil
	case deploymentFieldInt:
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var decoded any
		if err := decoder.Decode(&decoded); err != nil {
			return invalid("must be a number")
		}
		number, ok := decoded.(json.Number)
		if !ok {
			return invalid("must be a number")
		}
		value, err := strconv.ParseInt(number.String(), 10, 64)
		if err != nil {
			return invalid("must be an integer")
		}
		if field.Min != 0 && value < int64(field.Min) {
			return invalid("value is below the minimum")
		}
		if field.Max != 0 && value > int64(field.Max) {
			return invalid("value is above the maximum")
		}
		return value, true, nil
	default:
		return invalid("unsupported field type")
	}
}
