package api

// P7 — Email & notifications wizard contract tests.
//
// The wizard reuses existing endpoints only, keeps the SMTP password out of
// the draft table, treats a masked or empty password as "keep the stored
// secret", sends the test message through the existing test endpoint and
// audits every applied change after session re-authentication.

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	internalmail "github.com/unitronix/betterdesk-server/internal/mail"
)

func TestDeploymentEmailWizardUsesExistingEndpoints(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "web", "assets", "js", "email_wizard.js"))
	if err != nil {
		t.Fatalf("read email_wizard.js: %v", err)
	}
	source := string(raw)
	literalRe := regexp.MustCompile(`/api/[A-Za-z0-9_./-]+`)
	found := map[string]bool{}
	for _, literal := range literalRe.FindAllString(source, -1) {
		found[literal] = true
	}
	expected := map[string][]string{
		"/api/panel/deployment/state":                  {"GET"},
		"/api/panel/deployment/wizards/email/draft":    {"PUT", "DELETE"},
		"/api/panel/deployment/wizards/email/complete": {"POST"},
		"/api/panel/session/reauth":                    {"POST"},
		"/api/panel/settings/mail":                     {"GET", "PUT"},
		"/api/panel/settings/mail/test":                {"POST"},
	}
	var foundList []string
	for literal := range found {
		foundList = append(foundList, literal)
	}
	sort.Strings(foundList)
	var expectedList []string
	for literal := range expected {
		expectedList = append(expectedList, literal)
	}
	sort.Strings(expectedList)
	if strings.Join(foundList, "\n") != strings.Join(expectedList, "\n") {
		t.Fatalf("email_wizard.js endpoint literals drifted\nfound:    %v\nexpected: %v", foundList, expectedList)
	}
	// Node-only email endpoints must never be called by the Go wizard.
	for _, forbidden := range []string{"/api/settings/email/smtp", "/api/settings/email/sign-in"} {
		if strings.Contains(source, forbidden) {
			t.Errorf("email_wizard.js must not call Node-only endpoint %s", forbidden)
		}
	}

	entries := buildManifest(t)
	for literal, methods := range expected {
		for _, method := range methods {
			mounted := false
			for _, entry := range entries {
				if entry.Method == method && firstStartPatternMatches(entry.Path, literal) {
					mounted = true
					break
				}
			}
			if !mounted {
				t.Errorf("%s %s is not mounted by the API listener", method, literal)
			}
		}
	}
}

func TestDeploymentEmailDraftNeverStoresPassword(t *testing.T) {
	_, database, base := deploymentTestServer(t, 19995)
	user := createConsoleUser(t, database, "email-draft-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "email-draft-admin", "admin-pass-123")

	resp, body := deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("state status = %d body=%v", resp.StatusCode, body)
	}
	wizard := deploymentWizardState(t, deploymentData(t, body), "email")
	fields, _ := wizard["draft_fields"].([]any)
	found := map[string]map[string]any{}
	for _, raw := range fields {
		field, _ := raw.(map[string]any)
		key, _ := field["key"].(string)
		found[key] = field
	}
	for _, key := range []string{
		"smtp_enabled", "smtp_host", "smtp_port", "smtp_security", "smtp_username",
		"smtp_from", "smtp_alert_email", "smtp_tls_verify",
	} {
		if _, ok := found[key]; !ok {
			t.Errorf("email draft schema missing %s", key)
		}
	}
	passwordField, ok := found["smtp_password"]
	if !ok {
		t.Fatal("email draft schema missing smtp_password")
	}
	if passwordField["secret"] != true {
		t.Fatalf("smtp_password must be marked secret: %v", passwordField)
	}
	securityField, ok := found["smtp_security"]
	if !ok {
		t.Fatal("email draft schema missing smtp_security")
	}
	enumValues, _ := securityField["enum"].([]any)
	enumSet := map[string]bool{}
	for _, value := range enumValues {
		enumSet[fmt.Sprint(value)] = true
	}
	for _, mode := range []string{"none", "starttls", "tls"} {
		if !enumSet[mode] {
			t.Errorf("smtp_security enum missing %s: %v", mode, enumValues)
		}
	}

	const secretValue = "smtp-password-never-in-draft"
	saveResp, saveBody := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/email/draft", csrf, map[string]any{
		"data": map[string]any{
			"smtp_enabled":        true,
			"smtp_host":           "smtp.example.test",
			"smtp_port":           587,
			"smtp_security":       "starttls",
			"smtp_username":       "mailer",
			"smtp_password":       secretValue,
			"smtp_from":           "BetterDesk <ops@example.test>",
			"smtp_alert_email":    "alerts@example.test",
			"smtp_tls_verify":     false,
			"sign_in_email_code":  true,
			"backup_smb_password": "other-secret",
		},
	})
	if saveResp.StatusCode != http.StatusOK {
		t.Fatalf("email draft save status = %d body=%v", saveResp.StatusCode, saveBody)
	}
	if strings.Contains(fmt.Sprint(saveBody), secretValue) {
		t.Fatalf("secret leaked in response: %v", saveBody)
	}
	data := deploymentData(t, saveBody)
	draft, _ := data["draft"].(map[string]any)
	if draft["smtp_security"] != "starttls" || draft["smtp_host"] != "smtp.example.test" ||
		draft["smtp_enabled"] != true || draft["smtp_password"] != nil {
		t.Fatalf("filtered email draft = %v", draft)
	}
	for _, key := range []string{"smtp_password", "sign_in_email_code", "backup_smb_password"} {
		if _, leaked := draft[key]; leaked {
			t.Fatalf("draft stored %s: %v", key, draft)
		}
	}
	omitted, _ := data["omitted_secrets"].([]any)
	if len(omitted) != 1 || omitted[0] != "smtp_password" {
		t.Fatalf("omitted_secrets = %v", omitted)
	}
	dropped, _ := data["dropped_fields"].([]any)
	if len(dropped) != 2 {
		t.Fatalf("dropped_fields = %v", dropped)
	}

	store, ok := database.(db.DeploymentStore)
	if !ok {
		t.Fatal("database does not implement DeploymentStore")
	}
	stored, err := store.GetDeploymentWizardDraft(user.ID, "email")
	if err != nil || stored == nil {
		t.Fatalf("stored draft = %+v, %v", stored, err)
	}
	payload := stored.Payload
	for _, forbidden := range []string{secretValue, "other-secret", `"smtp_password"`, `"sign_in_email_code"`, `"backup_smb_password"`} {
		if strings.Contains(payload, forbidden) {
			t.Fatalf("stored draft payload leaked %q: %s", forbidden, payload)
		}
	}

	// Schema validation still rejects bad enum/range values.
	badMode, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/email/draft", csrf, map[string]any{
		"data": map[string]any{"smtp_security": "ssl"},
	})
	if badMode.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad smtp_security status = %d, want 400", badMode.StatusCode)
	}
	badPort, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/email/draft", csrf, map[string]any{
		"data": map[string]any{"smtp_port": 0},
	})
	if badPort.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad smtp_port status = %d, want 400", badPort.StatusCode)
	}
}

func TestDeploymentEmailApplyTestMaskingReauthAndAudit(t *testing.T) {
	srv, database, base := deploymentTestServer(t, 19996)
	createConsoleUser(t, database, "email-apply-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "email-apply-admin", "admin-pass-123")

	// Initial defaults come from the existing mail settings endpoint.
	initResp, initBody := deploymentDo(t, client, http.MethodGet, base+"/api/panel/settings/mail", "", nil)
	if initResp.StatusCode != http.StatusOK {
		t.Fatalf("mail get status = %d body=%v", initResp.StatusCode, initBody)
	}
	if initBody["port"] != float64(587) || initBody["tls_verify"] != true || initBody["security"] != "starttls" {
		t.Fatalf("mail defaults = %v", initBody)
	}
	if initBody["has_password"] != false || initBody["configured"] != false {
		t.Fatalf("mail initial flags = %v", initBody)
	}

	// Critical wizard completion is refused before elevation.
	denied, deniedBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/deployment/wizards/email/complete", csrf, nil)
	if denied.StatusCode != http.StatusForbidden || deniedBody["code"] != "reauth_required" {
		t.Fatalf("complete without elevation = %d %v", denied.StatusCode, deniedBody)
	}
	// Re-authentication: wrong password fails, correct password elevates.
	wrong, _ := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session/reauth", csrf, map[string]string{"password": "wrong-password"})
	if wrong.StatusCode == http.StatusOK {
		t.Fatal("reauth accepted a wrong password")
	}
	reauth, reauthBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session/reauth", csrf, map[string]string{"password": "admin-pass-123"})
	if reauth.StatusCode != http.StatusOK || deploymentData(t, reauthBody)["elevated"] != true {
		t.Fatalf("reauth = %d %v", reauth.StatusCode, reauthBody)
	}

	host, port, received := startFakeSMTP(t)
	const secret = "smtp-secret-p7"

	// Apply SMTP settings through the existing panel mail endpoint.
	putResp, putBody := deploymentDo(t, client, http.MethodPut, base+"/api/panel/settings/mail", csrf, map[string]any{
		"enabled":     true,
		"host":        host,
		"port":        port,
		"security":    "none",
		"username":    "mailer",
		"password":    secret,
		"from":        "BetterDesk <noreply@example.test>",
		"alert_email": "ops@example.test",
		"tls_verify":  false,
	})
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("mail put status = %d body=%v", putResp.StatusCode, putBody)
	}
	if putBody["has_password"] != true || putBody["configured"] != true ||
		putBody["security"] != "none" || putBody["secure"] != false {
		t.Fatalf("mail put view = %v", putBody)
	}
	if _, leaked := putBody["password"]; leaked {
		t.Fatalf("password leaked in response: %v", putBody)
	}
	cfg, stored, err := srv.loadMailConfig()
	if err != nil || !stored {
		t.Fatalf("loadMailConfig = %+v stored=%v err=%v", cfg, stored, err)
	}
	if cfg.Password != secret || cfg.Security != internalmail.SecurityNone || cfg.Secure {
		t.Fatalf("stored mail config = %+v", cfg)
	}

	// A masked or empty password keeps the stored secret (registry semantics).
	for _, passwordInput := range []string{config.SensitiveMask, "", "********"} {
		maskResp, maskBody := deploymentDo(t, client, http.MethodPut, base+"/api/panel/settings/mail", csrf, map[string]any{
			"enabled":     true,
			"host":        host,
			"port":        port,
			"security":    "none",
			"username":    "mailer",
			"password":    passwordInput,
			"from":        "BetterDesk <noreply@example.test>",
			"alert_email": "ops@example.test",
			"tls_verify":  false,
		})
		if maskResp.StatusCode != http.StatusOK {
			t.Fatalf("mail put with password %q = %d %v", passwordInput, maskResp.StatusCode, maskBody)
		}
		kept, _, _ := srv.loadMailConfig()
		if kept.Password != secret {
			t.Fatalf("password %q overwrote the stored secret: %+v", passwordInput, kept)
		}
	}
	// The settings-registry view masks mail.smtp and accepts the mask as unchanged.
	regResp, regBody := deploymentDo(t, client, http.MethodGet, base+"/api/settings/mail.smtp", "", nil)
	if regResp.StatusCode != http.StatusOK || regBody["masked"] != true || regBody["value"] != config.SensitiveMask {
		t.Fatalf("mail.smtp registry view = %d %v", regResp.StatusCode, regBody)
	}
	regPut, regPutBody := deploymentDo(t, client, http.MethodPut, base+"/api/settings/mail.smtp", csrf, map[string]any{"value": config.SensitiveMask})
	if regPut.StatusCode != http.StatusOK || regPutBody["unchanged"] != true || regPutBody["status"] != "ok" {
		t.Fatalf("mail.smtp mask write = %d %v", regPut.StatusCode, regPutBody)
	}
	if kept, _, _ := srv.loadMailConfig(); kept.Password != secret {
		t.Fatalf("registry mask write overwrote the stored secret: %+v", kept)
	}

	// Invalid security mode is rejected without touching the stored config.
	badMode, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/settings/mail", csrf, map[string]any{
		"enabled": false, "host": host, "port": port, "security": "ssl",
	})
	if badMode.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid security mode status = %d, want 400", badMode.StatusCode)
	}

	// "Send test email" uses the existing test endpoint and the stored config.
	testResp, testBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/settings/mail/test", csrf, map[string]any{
		"to": "ops@example.test",
	})
	if testResp.StatusCode != http.StatusOK || testBody["success"] != true || testBody["to"] != "ops@example.test" {
		t.Fatalf("mail test = %d %v", testResp.StatusCode, testBody)
	}
	select {
	case message := <-received:
		if !strings.Contains(message, "Subject: BetterDesk SMTP test") ||
			!strings.Contains(message, "configured SMTP relay") {
			t.Fatalf("test message content unexpected: %q", message)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("fake SMTP server received no test message")
	}

	// Complete the wizard after the apply.
	completeResp, completeBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/deployment/wizards/email/complete", csrf, map[string]any{})
	if completeResp.StatusCode != http.StatusOK || deploymentData(t, completeBody)["completed"] != true {
		t.Fatalf("complete = %d %v", completeResp.StatusCode, completeBody)
	}

	// Read back through the same existing endpoint.
	_, readBody := deploymentDo(t, client, http.MethodGet, base+"/api/panel/settings/mail", "", nil)
	if readBody["enabled"] != true || readBody["host"] != host || readBody["port"] != float64(port) ||
		readBody["security"] != "none" || readBody["has_password"] != true || readBody["configured"] != true {
		t.Fatalf("mail readback = %v", readBody)
	}
	if _, leaked := readBody["password"]; leaked {
		t.Fatalf("password leaked in GET: %v", readBody)
	}

	// Audit trail: reauth, mail config changes, wizard completion; never the secret.
	if events := srv.auditLog.RecentByAction(audit.ActionPanelSessionReauth, 5); len(events) == 0 {
		t.Fatal("session reauth was not audited")
	}
	mailAudits := 0
	passwordChangedAudit := false
	for _, event := range srv.auditLog.RecentByAction(audit.ActionConfigChanged, 40) {
		if event.Target == serverSettingMailSMTP || event.Details["key"] == serverSettingMailSMTP {
			mailAudits++
			if event.Details["key"] != serverSettingMailSMTP || event.Details["security"] != "none" {
				t.Errorf("mail config audit details = %+v", event.Details)
			}
			if event.Details["password_changed"] == "true" {
				passwordChangedAudit = true
			}
		}
	}
	if mailAudits == 0 {
		t.Fatal("PUT /api/panel/settings/mail was not audited")
	}
	if !passwordChangedAudit {
		t.Fatal("password change was not recorded in the mail audit")
	}
	completed := srv.auditLog.RecentByAction(audit.ActionDeploymentWizardCompleted, 5)
	if len(completed) == 0 || completed[0].Target != "email" {
		t.Fatalf("email wizard completion audit = %+v", completed)
	}
	for _, event := range srv.auditLog.Recent(200) {
		for key, value := range event.Details {
			if strings.Contains(value, secret) || strings.Contains(value, config.SensitiveMask) {
				t.Fatalf("audit event %s leaked secret material (%s): %+v", event.Action, key, event)
			}
		}
	}
}

// startFakeSMTP runs a minimal plaintext SMTP server that accepts one message
// without STARTTLS so the "none" security mode and the test endpoint can be
// verified end to end.
func startFakeSMTP(t *testing.T) (string, int, <-chan string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake smtp: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	addr := listener.Addr().(*net.TCPAddr)
	received := make(chan string, 4)

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go handleFakeSMTP(conn, received)
		}
	}()
	return "127.0.0.1", addr.Port, received
}

func handleFakeSMTP(conn net.Conn, received chan<- string) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	write := func(line string) {
		_, _ = conn.Write([]byte(line + "\r\n"))
	}
	write("220 localhost ESMTP")
	var data strings.Builder
	inData := false
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if inData {
			if trimmed == "." {
				inData = false
				select {
				case received <- data.String():
				default:
				}
				data.Reset()
				write("250 OK")
				continue
			}
			data.WriteString(trimmed)
			data.WriteString("\n")
			continue
		}
		upper := strings.ToUpper(trimmed)
		switch {
		case strings.HasPrefix(upper, "EHLO"):
			write("250-localhost")
			write("250-SIZE 10485760")
			write("250 AUTH PLAIN")
		case strings.HasPrefix(upper, "HELO"):
			write("250 localhost")
		case strings.HasPrefix(upper, "AUTH"):
			write("235 2.7.0 Authentication successful")
		case strings.HasPrefix(upper, "MAIL FROM"):
			write("250 OK")
		case strings.HasPrefix(upper, "RCPT TO"):
			write("250 OK")
		case upper == "DATA":
			inData = true
			write("354 End data with <CR><LF>.<CR><LF>")
		case upper == "QUIT":
			write("221 Bye")
			return
		default:
			write("250 OK")
		}
	}
}
