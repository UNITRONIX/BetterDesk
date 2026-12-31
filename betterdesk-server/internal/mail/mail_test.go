package mail

import (
	"strings"
	"testing"
)

func TestConfigNormalizeDefaults(t *testing.T) {
	cfg := Config{Host: "  smtp.example.com ", From: " noreply@example.com ", Username: " user "}.Normalize()
	if cfg.Host != "smtp.example.com" || cfg.From != "noreply@example.com" || cfg.Username != "user" {
		t.Fatalf("fields not trimmed: %+v", cfg)
	}
	if cfg.Port != 587 {
		t.Fatalf("default port = %d, want 587", cfg.Port)
	}
}

func TestConfigSecurityModes(t *testing.T) {
	// Explicit modes keep the legacy Secure flag in sync.
	tlsCfg := Config{Security: " TLS "}.Normalize()
	if tlsCfg.Security != SecurityTLS || !tlsCfg.Secure {
		t.Fatalf("tls normalize = %+v", tlsCfg)
	}
	startTLSCfg := Config{Security: SecurityStartTLS, Secure: true}.Normalize()
	if startTLSCfg.Security != SecurityStartTLS || startTLSCfg.Secure {
		t.Fatalf("starttls normalize = %+v", startTLSCfg)
	}
	noneCfg := Config{Security: SecurityNone, Secure: true}.Normalize()
	if noneCfg.Security != SecurityNone || noneCfg.Secure {
		t.Fatalf("none normalize = %+v", noneCfg)
	}

	// Legacy configs without an explicit mode derive from Secure.
	if got := (Config{Secure: true}).EffectiveSecurity(); got != SecurityTLS {
		t.Fatalf("legacy secure = %q, want tls", got)
	}
	if got := (Config{}).EffectiveSecurity(); got != SecurityStartTLS {
		t.Fatalf("legacy plain = %q, want starttls", got)
	}
	if got := (Config{Security: SecurityNone}).EffectiveSecurity(); got != SecurityNone {
		t.Fatalf("explicit none = %q", got)
	}
	if err := (Config{Host: "h", Port: 587, From: "a@example.com", Security: "ssl"}).Validate(); err == nil {
		t.Fatal("invalid security mode accepted")
	}
}

func TestConfigValidate(t *testing.T) {
	valid := Config{Host: "smtp.example.com", Port: 587, From: "noreply@example.com"}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	cases := []struct {
		name string
		cfg  Config
		want string
	}{
		{"missing host", Config{Port: 587, From: "a@example.com"}, "SMTP host"},
		{"bad port", Config{Host: "h", Port: 70000, From: "a@example.com"}, "port"},
		{"missing from", Config{Host: "h", Port: 587}, "sender address is required"},
		{"bad from", Config{Host: "h", Port: 587, From: "not-an-email"}, "not a valid email"},
		{"password missing", Config{Host: "h", Port: 587, From: "a@example.com", Username: "u"}, "password is required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestSanitizeHeaderBlocksInjection(t *testing.T) {
	got := sanitizeHeader("Hello\r\nBcc: victim@example.com")
	if strings.ContainsAny(got, "\r\n") {
		t.Fatalf("header still contains CR/LF: %q", got)
	}
	if got != "Hello  Bcc: victim@example.com" {
		t.Fatalf("unexpected sanitized header: %q", got)
	}
}

func TestEnvelopeAddress(t *testing.T) {
	got, err := envelopeAddress("BetterDesk <noreply@example.com>")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got != "noreply@example.com" {
		t.Fatalf("address = %q", got)
	}
}

func TestSendRejectsBeforeDialing(t *testing.T) {
	base := Config{Enabled: true, Host: "smtp.example.com", Port: 587, From: "noreply@example.com"}
	msg := Message{To: []string{"user@example.com"}, Subject: "Hi", Body: "Hello"}

	if err := Send(Config{}, msg); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled config: %v", err)
	}
	if err := Send(base, Message{Subject: "Hi"}); err == nil || !strings.Contains(err.Error(), "recipient") {
		t.Fatalf("missing recipient: %v", err)
	}
	if err := Send(base, Message{To: []string{"user@example.com"}}); err == nil || !strings.Contains(err.Error(), "subject") {
		t.Fatalf("missing subject: %v", err)
	}
	if err := Send(base, Message{To: []string{"not-an-email"}, Subject: "Hi"}); err == nil || !strings.Contains(err.Error(), "recipient") {
		t.Fatalf("invalid recipient: %v", err)
	}
}
