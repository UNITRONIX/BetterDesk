// Package mail sends console email through an operator-configured SMTP relay.
//
// It is deliberately small: plain-text messages, optional STARTTLS or implicit
// TLS, and an explicit certificate-verification switch for self-hosted relays
// with private CAs. Identity flows (password reset, invitations) reuse Send.
package mail

import (
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// Connection security modes accepted by Config.Security. An empty value keeps
// the legacy behaviour derived from Secure (implicit TLS, else opportunistic
// STARTTLS).
const (
	SecurityNone     = "none"
	SecurityStartTLS = "starttls"
	SecurityTLS      = "tls"
)

// Config is the stored SMTP configuration. Password is never returned to the
// browser; the API reports HasPassword instead.
type Config struct {
	Enabled    bool   `json:"enabled"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Password   string `json:"password,omitempty"`
	From       string `json:"from"`
	AlertEmail string `json:"alert_email,omitempty"`
	Secure     bool   `json:"secure"`
	Security   string `json:"security,omitempty"`
	TLSVerify  bool   `json:"tls_verify"`
}

// NormalizeSecurity canonicalizes an explicit security mode; unknown values
// are kept normalized so Validate can reject them instead of silently ignoring.
func NormalizeSecurity(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

// ValidSecurityMode reports whether value is one of the explicit modes.
func ValidSecurityMode(value string) bool {
	switch value {
	case SecurityNone, SecurityStartTLS, SecurityTLS:
		return true
	}
	return false
}

// EffectiveSecurity resolves the connection security actually used by Send.
// Legacy configurations without an explicit mode map Secure=true to TLS and
// everything else to STARTTLS, matching the historic behaviour.
func (c Config) EffectiveSecurity() string {
	mode := NormalizeSecurity(c.Security)
	if ValidSecurityMode(mode) {
		return mode
	}
	if c.Secure {
		return SecurityTLS
	}
	return SecurityStartTLS
}

// Message is one plain-text email.
type Message struct {
	To      []string
	Subject string
	Body    string
}

// Normalize trims fields and applies defaults (587/STARTTLS, verification on).
// An explicit security mode keeps Secure in sync for clients that still read
// the legacy boolean.
func (c Config) Normalize() Config {
	c.Host = strings.TrimSpace(c.Host)
	c.Username = strings.TrimSpace(c.Username)
	c.From = strings.TrimSpace(c.From)
	c.AlertEmail = strings.TrimSpace(c.AlertEmail)
	if c.Port == 0 {
		c.Port = 587
	}
	if mode := NormalizeSecurity(c.Security); mode != "" {
		c.Security = mode
		if ValidSecurityMode(mode) {
			c.Secure = mode == SecurityTLS
		}
	}
	return c
}

// Validate checks the fields needed to deliver a message.
func (c Config) Validate() error {
	c = c.Normalize()
	if c.Security != "" && !ValidSecurityMode(c.Security) {
		return errors.New("SMTP security mode must be none, starttls or tls")
	}
	if c.Host == "" {
		return errors.New("SMTP host is required")
	}
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("SMTP port must be between 1 and 65535")
	}
	if c.From == "" {
		return errors.New("sender address is required")
	}
	if _, err := mail.ParseAddress(c.From); err != nil {
		return errors.New("sender address is not a valid email address")
	}
	if c.Username != "" && c.Password == "" {
		return errors.New("SMTP password is required when a username is set")
	}
	return nil
}

func (c Config) tlsConfig() *tls.Config {
	return &tls.Config{
		ServerName:         c.Host,
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: !c.TLSVerify, // operator opt-out for private CAs
	}
}

func envelopeAddress(value string) (string, error) {
	parsed, err := mail.ParseAddress(strings.TrimSpace(value))
	if err != nil {
		return "", err
	}
	return parsed.Address, nil
}

func sanitizeHeader(value string) string {
	replacer := strings.NewReplacer("\r", " ", "\n", " ")
	return strings.TrimSpace(replacer.Replace(value))
}

// Send delivers one message. It refuses when the configuration is disabled so
// a half-filled form cannot accidentally send mail.
func Send(cfg Config, msg Message) error {
	cfg = cfg.Normalize()
	if !cfg.Enabled {
		return errors.New("SMTP delivery is disabled")
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if len(msg.To) == 0 {
		return errors.New("at least one recipient is required")
	}
	if strings.TrimSpace(msg.Subject) == "" {
		return errors.New("subject is required")
	}

	fromAddr, err := envelopeAddress(cfg.From)
	if err != nil {
		return err
	}
	recipients := make([]string, 0, len(msg.To))
	for _, to := range msg.To {
		addr, err := envelopeAddress(to)
		if err != nil {
			return fmt.Errorf("recipient %q: %w", to, err)
		}
		recipients = append(recipients, addr)
	}

	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	securityMode := cfg.EffectiveSecurity()
	explicitMode := ValidSecurityMode(NormalizeSecurity(cfg.Security))
	var conn net.Conn
	if securityMode == SecurityTLS {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, cfg.tlsConfig())
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("connect to SMTP server: %w", err)
	}

	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("SMTP handshake: %w", err)
	}
	defer client.Close()
	if err := client.Hello("localhost"); err != nil {
		return fmt.Errorf("SMTP hello: %w", err)
	}
	if securityMode == SecurityStartTLS {
		ok, _ := client.Extension("STARTTLS")
		if !ok && explicitMode {
			return errors.New("STARTTLS: server does not support STARTTLS")
		}
		if ok {
			if err := client.StartTLS(cfg.tlsConfig()); err != nil {
				return fmt.Errorf("STARTTLS: %w", err)
			}
		}
	}
	if cfg.Username != "" {
		auth := smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("SMTP authentication: %w", err)
		}
	}
	if err := client.Mail(fromAddr); err != nil {
		return fmt.Errorf("SMTP sender: %w", err)
	}
	for _, recipient := range recipients {
		if err := client.Rcpt(recipient); err != nil {
			return fmt.Errorf("SMTP recipient %s: %w", recipient, err)
		}
	}
	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("SMTP data: %w", err)
	}
	body := strings.ReplaceAll(strings.ReplaceAll(msg.Body, "\r\n", "\n"), "\n", "\r\n")
	headers := []string{
		"From: " + sanitizeHeader(cfg.From),
		// Recipients travel in the SMTP envelope (RCPT TO) only, so
		// request-supplied addresses never reach the header block.
		"To: undisclosed-recipients:;",
		"Subject: " + mime.QEncoding.Encode("utf-8", sanitizeHeader(msg.Subject)),
		"Date: " + time.Now().Format(time.RFC1123Z),
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=utf-8",
	}
	if _, err := writer.Write([]byte(strings.Join(headers, "\r\n") + "\r\n\r\n" + body)); err != nil {
		_ = writer.Close()
		return fmt.Errorf("SMTP write: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("SMTP finish: %w", err)
	}
	return client.Quit()
}
