package api

// P10 — Managed-instance Docker adapter and draft secret-exclusion tests.
//
// The Docker adapter never touches hostd or docker.sock: mounted config files
// are read/written in place with a backup, restart/pull flow through an
// optional host-side HTTP channel, and the plan/apply handlers require the
// same role, permission, elevation and audit guarantees as bare metal.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/unitronix/betterdesk-server/hostexec"
)

func dockerTestConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "managed-instance.env")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BETTERDESK_RUNNING_IN_CONTAINER", "true")
	t.Setenv("HOST_UPDATE_MODE", hostexec.ModeHostd)
	t.Setenv("BETTERDESK_DOCKER_MANAGED_CONFIG_PATH", path)
	t.Setenv("BETTERDESK_DOCKER_HOST_CHANNEL_URL", "")
	t.Setenv("BETTERDESK_DOCKER_HOST_CHANNEL_TOKEN", "")
	return path
}

func TestDockerInstanceCapabilitiesConfigAndChannel(t *testing.T) {
	t.Run("no config and no channel", func(t *testing.T) {
		t.Setenv("BETTERDESK_RUNNING_IN_CONTAINER", "true")
		t.Setenv("HOST_UPDATE_MODE", hostexec.ModeHostd)
		t.Setenv("BETTERDESK_DOCKER_MANAGED_CONFIG_PATH", "")
		t.Setenv("BETTERDESK_DOCKER_HOST_CHANNEL_URL", "")
		t.Setenv("BETTERDESK_DOCKER_HOST_CHANNEL_TOKEN", "")
		srv := hostOpsServer(t, newFakeInstanceHost())
		rec := httptest.NewRecorder()
		srv.handlePanelInstanceCapabilities(rec, httptest.NewRequest(http.MethodGet, "/api/panel/instance/capabilities", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		data, _ := decodeBody(t, rec)["data"].(map[string]any)
		if data["environment"] != "docker" || data["restart_supported"] != false {
			t.Fatalf("data = %+v", data)
		}
		ops, _ := data["operations"].(map[string]any)
		reasons, _ := data["reasons"].(map[string]any)
		for _, op := range []string{"read_config", "write_config", "restore"} {
			if ops[op] != false || reasons[op] != "docker_config_not_mounted" {
				t.Fatalf("op %s = %v reason=%v", op, ops[op], reasons[op])
			}
		}
		if ops["write_tls"] != false || reasons["write_tls"] != "docker_environment" {
			t.Fatalf("write_tls = %v reason=%v", ops["write_tls"], reasons["write_tls"])
		}
		for _, op := range []string{"restart", "pull"} {
			if ops[op] != false || reasons[op] != "docker_host_channel_unavailable" {
				t.Fatalf("op %s = %v reason=%v", op, ops[op], reasons[op])
			}
		}
		tls, _ := data["tls"].(map[string]any)
		if tls["supports_pem_upload"] != false {
			t.Fatalf("docker must not advertise PEM upload: %+v", tls)
		}
		docker, _ := data["docker"].(map[string]any)
		if docker["hot_settings"] != true || docker["restart_channel"] != false ||
			docker["compose_command"] != "docker compose pull && docker compose up -d" ||
			docker["restart_command"] != "docker compose up -d --force-recreate" ||
			docker["hot_settings_url"] != "/settings" {
			t.Fatalf("docker block = %+v", docker)
		}
	})

	t.Run("mounted config and host channel", func(t *testing.T) {
		path := dockerTestConfig(t, "PUBLIC_SERVER_ID=old.example.com\nSIGNAL_PORT=21116\nSECRET_TOKEN=hidden\n")
		var mu sync.Mutex
		calls := []string{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			calls = append(calls, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		defer server.Close()
		t.Setenv("BETTERDESK_DOCKER_HOST_CHANNEL_URL", server.URL)
		t.Setenv("BETTERDESK_DOCKER_HOST_CHANNEL_TOKEN", "channel-secret")

		srv := hostOpsServer(t, newFakeInstanceHost())
		rec := httptest.NewRecorder()
		srv.handlePanelInstanceCapabilities(rec, httptest.NewRequest(http.MethodGet, "/api/panel/instance/capabilities", nil))
		data, _ := decodeBody(t, rec)["data"].(map[string]any)
		ops, _ := data["operations"].(map[string]any)
		for _, op := range []string{"read_config", "write_config", "restore", "restart", "pull"} {
			if ops[op] != true {
				t.Fatalf("op %s = %v, want true", op, ops[op])
			}
		}
		if ops["write_tls"] != false {
			t.Fatalf("write_tls = %v", ops["write_tls"])
		}
		if data["restart_supported"] != true {
			t.Fatalf("restart_supported = %v", data["restart_supported"])
		}
		cfg, _ := data["config"].(map[string]any)
		if cfg["path"] != path || cfg["exists"] != true {
			t.Fatalf("config = %+v", cfg)
		}
		values, _ := cfg["values"].(map[string]any)
		if values["PUBLIC_SERVER_ID"] != "old.example.com" || values["SIGNAL_PORT"] != "21116" {
			t.Fatalf("values = %+v", values)
		}
		if _, leaked := values["SECRET_TOKEN"]; leaked {
			t.Fatalf("non-schema secret key leaked into capabilities: %+v", values)
		}
		docker, _ := data["docker"].(map[string]any)
		if docker["restart_channel"] != true || docker["hot_settings"] != true {
			t.Fatalf("docker block = %+v", docker)
		}
		bodyText := rec.Body.String()
		if strings.Contains(bodyText, "channel-secret") || strings.Contains(bodyText, server.URL) {
			t.Fatalf("capabilities leaked host channel credentials/url: %s", bodyText)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(calls) != 0 {
			t.Fatalf("capabilities must not call the host channel: %v", calls)
		}
	})

	t.Run("missing mounted config", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("BETTERDESK_RUNNING_IN_CONTAINER", "true")
		t.Setenv("HOST_UPDATE_MODE", hostexec.ModeHostd)
		t.Setenv("BETTERDESK_DOCKER_MANAGED_CONFIG_PATH", filepath.Join(dir, "absent.env"))
		t.Setenv("BETTERDESK_DOCKER_HOST_CHANNEL_URL", "")
		srv := hostOpsServer(t, newFakeInstanceHost())
		rec := httptest.NewRecorder()
		srv.handlePanelInstanceCapabilities(rec, httptest.NewRequest(http.MethodGet, "/api/panel/instance/capabilities", nil))
		data, _ := decodeBody(t, rec)["data"].(map[string]any)
		ops, _ := data["operations"].(map[string]any)
		reasons, _ := data["reasons"].(map[string]any)
		if ops["write_config"] != false || reasons["write_config"] != "config_missing" {
			t.Fatalf("ops=%v reasons=%v", ops, reasons)
		}
		cfg, _ := data["config"].(map[string]any)
		if cfg["exists"] != false {
			t.Fatalf("missing config should report exists=false: %+v", cfg)
		}
	})
}

func TestDockerInstancePlanApplyWithoutChannel(t *testing.T) {
	configPath := dockerTestConfig(t, "# managed\nPUBLIC_SERVER_ID=old.example.com\nSIGNAL_PORT=21116\nSECRET_TOKEN=keep-me\n")
	srv, database, base := deploymentTestServer(t, 20131)
	createConsoleUser(t, database, "docker-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "docker-admin", "admin-pass-123")

	capsResp, capsBody := deploymentDo(t, client, http.MethodGet, base+"/api/panel/instance/capabilities", "", nil)
	if capsResp.StatusCode != http.StatusOK {
		t.Fatalf("capabilities = %d %v", capsResp.StatusCode, capsBody)
	}
	caps := deploymentData(t, capsBody)
	if caps["environment"] != "docker" {
		t.Fatalf("environment = %v", caps["environment"])
	}

	planResp, planBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/instance/plan", csrf, map[string]any{
		"config": map[string]string{"PUBLIC_SERVER_ID": "new.example.com", "SIGNAL_PORT": "21117"},
	})
	if planResp.StatusCode != http.StatusOK {
		t.Fatalf("plan = %d %v", planResp.StatusCode, planBody)
	}
	plan := deploymentData(t, planBody)
	if plan["environment"] != "docker" || plan["config_path"] != configPath || plan["no_changes"] != false {
		t.Fatalf("plan header = %+v", plan)
	}
	if plan["restart_required"] != true || plan["compose_command"] != "docker compose up -d --force-recreate" {
		t.Fatalf("plan restart guidance = %+v", plan)
	}
	diff, _ := plan["diff"].(map[string]any)
	rows, _ := diff["config"].([]any)
	if len(rows) != 2 {
		t.Fatalf("diff rows = %+v", rows)
	}
	byKey := map[string]map[string]any{}
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		byKey[row["key"].(string)] = row
	}
	if byKey["PUBLIC_SERVER_ID"]["old"] != "old.example.com" || byKey["PUBLIC_SERVER_ID"]["new"] != "new.example.com" {
		t.Fatalf("PUBLIC_SERVER_ID diff = %+v", byKey["PUBLIC_SERVER_ID"])
	}
	if byKey["SIGNAL_PORT"]["new"] != "21117" {
		t.Fatalf("SIGNAL_PORT diff = %+v", byKey["SIGNAL_PORT"])
	}
	warnings, _ := plan["warnings"].([]any)
	codes := map[string]bool{}
	for _, raw := range warnings {
		w, _ := raw.(map[string]any)
		codes[w["code"].(string)] = true
	}
	for _, code := range []string{"public_address_change", "signal_port_change", "restart_required"} {
		if !codes[code] {
			t.Fatalf("plan warnings missing %s: %+v", code, warnings)
		}
	}
	if backup, _ := plan["backup_path"].(string); !strings.HasPrefix(backup, configPath+".bak-") {
		t.Fatalf("planned backup = %q", backup)
	}
	if raw, _ := os.ReadFile(configPath); !strings.Contains(string(raw), "PUBLIC_SERVER_ID=old.example.com") {
		t.Fatalf("plan wrote to config: %s", raw)
	}

	applyPayload := map[string]any{
		"config": map[string]string{"PUBLIC_SERVER_ID": "new.example.com", "SIGNAL_PORT": "21117"},
	}
	notElevated, notElevatedBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/instance/apply", csrf, applyPayload)
	if notElevated.StatusCode != http.StatusForbidden || notElevatedBody["code"] != "reauth_required" {
		t.Fatalf("apply without elevation = %d %v", notElevated.StatusCode, notElevatedBody)
	}
	if raw, _ := os.ReadFile(configPath); !strings.Contains(string(raw), "PUBLIC_SERVER_ID=old.example.com") {
		t.Fatalf("unauthenticated apply wrote to config: %s", raw)
	}
	reauth, _ := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session/reauth", csrf, map[string]string{"password": "admin-pass-123"})
	if reauth.StatusCode != http.StatusOK {
		t.Fatalf("reauth = %d", reauth.StatusCode)
	}
	applyResp, applyBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/instance/apply", csrf, applyPayload)
	if applyResp.StatusCode != http.StatusOK {
		t.Fatalf("apply = %d %v", applyResp.StatusCode, applyBody)
	}
	data := deploymentData(t, applyBody)
	if data["applied"] != true || data["changed"] != true || data["restart_required"] != true {
		t.Fatalf("apply data = %+v", data)
	}
	backupPath, _ := data["backup_path"].(string)
	if backupPath == "" || !strings.HasPrefix(backupPath, configPath+".bak-") {
		t.Fatalf("apply backup_path = %q", backupPath)
	}
	if data["compose_command"] != "docker compose up -d --force-recreate" || data["restart_command"] != "docker compose up -d --force-recreate" {
		t.Fatalf("apply compose guidance = %+v", data)
	}
	raw, _ := os.ReadFile(configPath)
	text := string(raw)
	if !strings.Contains(text, "PUBLIC_SERVER_ID=new.example.com") ||
		!strings.Contains(text, "SIGNAL_PORT=21117") ||
		!strings.Contains(text, "SECRET_TOKEN=keep-me") ||
		!strings.Contains(text, "# managed") {
		t.Fatalf("updated config = %s", text)
	}
	backup, err := os.ReadFile(backupPath)
	if err != nil || !strings.Contains(string(backup), "PUBLIC_SERVER_ID=old.example.com") {
		t.Fatalf("backup content = %q err=%v", backup, err)
	}
	auditDetails := assertInstanceAudit(t, srv, "instance_apply", "ok")
	if auditDetails["environment"] != "docker" || auditDetails["changed_keys"] != "PUBLIC_SERVER_ID,SIGNAL_PORT" ||
		auditDetails["restart_required"] != "true" || auditDetails["host_channel"] != "false" ||
		auditDetails["backup_path"] != backupPath {
		t.Fatalf("ok audit details = %+v", auditDetails)
	}
	for key, value := range auditDetails {
		if strings.Contains(value, "new.example.com") || strings.Contains(value, "21117") || strings.Contains(value, "keep-me") {
			t.Fatalf("audit detail %s leaked config value: %q", key, value)
		}
	}

	noChangeResp, noChangeBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/instance/apply", csrf, applyPayload)
	if noChangeResp.StatusCode != http.StatusOK || deploymentData(t, noChangeBody)["no_changes"] != true {
		t.Fatalf("no-change apply = %d %v", noChangeResp.StatusCode, noChangeBody)
	}

	// Refusals are actionable and never write.
	for _, tc := range []struct {
		name   string
		body   map[string]any
		status int
		code   string
	}{
		{"tls-upload", map[string]any{"tls": map[string]string{"cert_pem": "a", "key_pem": "b"}}, http.StatusConflict, "docker_tls_unavailable"},
		{"services", map[string]any{"services": []string{"betterdesk-server"}}, http.StatusBadRequest, "service_not_allowlisted"},
		{"pull-no-channel", map[string]any{"pull": true}, http.StatusConflict, "docker_host_channel_unavailable"},
		{"bad-port", map[string]any{"config": map[string]string{"SIGNAL_PORT": "70000"}}, http.StatusBadRequest, "invalid_instance_config"},
	} {
		resp, body := deploymentDo(t, client, http.MethodPost, base+"/api/panel/instance/plan", csrf, tc.body)
		if resp.StatusCode != tc.status || body["code"] != tc.code {
			t.Fatalf("%s plan = %d %v, want %d/%s", tc.name, resp.StatusCode, body, tc.status, tc.code)
		}
	}

	// Missing mounted config refuses with the Docker guidance error.
	t.Setenv("BETTERDESK_DOCKER_MANAGED_CONFIG_PATH", "")
	missingResp, missingBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/instance/plan", csrf, map[string]any{
		"config": map[string]string{"PUBLIC_SERVER_ID": "x.example.com"},
	})
	if missingResp.StatusCode != http.StatusConflict || missingBody["code"] != "environment_not_supported" {
		t.Fatalf("no mounted config plan = %d %v", missingResp.StatusCode, missingBody)
	}
}

func TestDockerInstanceApplyWithHostChannelAndRollback(t *testing.T) {
	configPath := dockerTestConfig(t, "PUBLIC_SERVER_ID=old.example.com\n")
	var mu sync.Mutex
	calls := []string{}
	failNext := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.URL.Path+" "+r.Header.Get("Authorization"))
		if failNext {
			failNext = false
			http.Error(w, "restart failed", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	t.Setenv("BETTERDESK_DOCKER_HOST_CHANNEL_URL", server.URL)
	t.Setenv("BETTERDESK_DOCKER_HOST_CHANNEL_TOKEN", "token-123")

	_, database, base := deploymentTestServer(t, 20132)
	createConsoleUser(t, database, "docker-channel-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "docker-channel-admin", "admin-pass-123")
	reauth, _ := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session/reauth", csrf, map[string]string{"password": "admin-pass-123"})
	if reauth.StatusCode != http.StatusOK {
		t.Fatalf("reauth = %d", reauth.StatusCode)
	}

	// Restart through the host channel after a config write.
	resp, body := deploymentDo(t, client, http.MethodPost, base+"/api/panel/instance/apply", csrf, map[string]any{
		"config": map[string]string{"PUBLIC_SERVER_ID": "channel.example.com"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("apply = %d %v", resp.StatusCode, body)
	}
	data := deploymentData(t, body)
	if data["applied"] != true || data["restarted"] == nil || data["restart_required"] == true {
		t.Fatalf("channel apply data = %+v", data)
	}
	mu.Lock()
	if len(calls) != 1 || calls[0] != "/restart Bearer token-123" {
		t.Fatalf("channel calls = %v", calls)
	}
	mu.Unlock()
	if raw, _ := os.ReadFile(configPath); !strings.Contains(string(raw), "PUBLIC_SERVER_ID=channel.example.com") {
		t.Fatalf("config after channel apply = %s", raw)
	}

	// Pull through the host channel (no config change required).
	pullResp, pullBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/instance/apply", csrf, map[string]any{
		"pull": true,
	})
	if pullResp.StatusCode != http.StatusOK {
		t.Fatalf("pull apply = %d %v", pullResp.StatusCode, pullBody)
	}
	pullData := deploymentData(t, pullBody)
	if pullData["pulled"] != true || pullData["applied"] != true || pullData["restart_required"] == true {
		t.Fatalf("pull apply data = %+v", pullData)
	}
	mu.Lock()
	if len(calls) != 2 || calls[1] != "/pull Bearer token-123" {
		t.Fatalf("channel calls after pull = %v", calls)
	}
	mu.Unlock()

	// A failing channel restart rolls the config write back.
	mu.Lock()
	failNext = true
	mu.Unlock()
	failResp, failBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/instance/apply", csrf, map[string]any{
		"config": map[string]string{"PUBLIC_SERVER_ID": "rollback.example.com"},
	})
	if failResp.StatusCode != http.StatusBadGateway || failBody["code"] != "instance_apply_failed" {
		t.Fatalf("failed channel apply = %d %v", failResp.StatusCode, failBody)
	}
	failData := deploymentData(t, failBody)
	if failData["rolled_back"] != true || failData["failed_step"] != "restart" {
		t.Fatalf("failed channel data = %+v", failData)
	}
	if raw, _ := os.ReadFile(configPath); !strings.Contains(string(raw), "PUBLIC_SERVER_ID=channel.example.com") || strings.Contains(string(raw), "rollback.example.com") {
		t.Fatalf("config was not rolled back: %s", raw)
	}
}

func jsonMarshalString(v any) (string, error) {
	raw, err := json.Marshal(v)
	return string(raw), err
}

func TestManagedInstanceDraftExcludesPEMSecrets(t *testing.T) {
	_, database, base := deploymentTestServer(t, 20133)
	createConsoleUser(t, database, "mi-draft-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "mi-draft-admin", "admin-pass-123")

	stateResp, stateBody := deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	if stateResp.StatusCode != http.StatusOK {
		t.Fatalf("state = %d %v", stateResp.StatusCode, stateBody)
	}
	wizard := deploymentWizardState(t, deploymentData(t, stateBody), "managed-instance")
	fields, _ := wizard["draft_fields"].([]any)
	secret := map[string]bool{}
	for _, raw := range fields {
		field, _ := raw.(map[string]any)
		if field["secret"] == true {
			secret[field["key"].(string)] = true
		}
	}
	if !secret["tls_cert_pem"] || !secret["tls_key_pem"] {
		t.Fatalf("managed-instance draft schema must mark both PEM fields secret: %+v", secret)
	}

	const certPEM = "-----BEGIN CERTIFICATE-----\ndraft-cert-never-stored\n-----END CERTIFICATE-----"
	const keyPEM = "-----BEGIN PRIVATE KEY-----\ndraft-key-never-stored\n-----END PRIVATE KEY-----"
	saveResp, saveBody := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/managed-instance/draft", csrf, map[string]any{
		"data": map[string]any{
			"environment":         "auto",
			"server_address":      "draft.example.com",
			"signal_port":         21116,
			"tls_enabled":         true,
			"tls_cert_pem":        certPEM,
			"tls_key_pem":         keyPEM,
			"restart_after_apply": true,
			"unknown_key":         "drop-me",
		},
	})
	if saveResp.StatusCode != http.StatusOK {
		t.Fatalf("draft save = %d %v", saveResp.StatusCode, saveBody)
	}
	saveText, _ := jsonMarshalString(saveBody)
	for _, forbidden := range []string{"BEGIN CERTIFICATE", "BEGIN PRIVATE KEY", "draft-cert-never-stored", "draft-key-never-stored"} {
		if strings.Contains(saveText, forbidden) {
			t.Fatalf("draft save leaked %q: %s", forbidden, saveText)
		}
	}
	data := deploymentData(t, saveBody)
	draft, _ := data["draft"].(map[string]any)
	if draft["server_address"] != "draft.example.com" || draft["signal_port"] != float64(21116) || draft["tls_enabled"] != true {
		t.Fatalf("draft data = %+v", draft)
	}
	for _, key := range []string{"tls_cert_pem", "tls_key_pem", "unknown_key"} {
		if _, ok := draft[key]; ok {
			t.Fatalf("draft must not store %s: %+v", key, draft)
		}
	}
	omitted, _ := data["omitted_secrets"].([]any)
	omittedSet := map[string]bool{}
	for _, raw := range omitted {
		omittedSet[raw.(string)] = true
	}
	if !omittedSet["tls_cert_pem"] || !omittedSet["tls_key_pem"] {
		t.Fatalf("omitted_secrets = %v", omitted)
	}

	_, stateBody = deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	wizard = deploymentWizardState(t, deploymentData(t, stateBody), "managed-instance")
	stateText, _ := jsonMarshalString(wizard)
	for _, forbidden := range []string{"BEGIN CERTIFICATE", "BEGIN PRIVATE KEY"} {
		if strings.Contains(stateText, forbidden) {
			t.Fatalf("state leaked PEM material in draft: %s", stateText)
		}
	}
}
