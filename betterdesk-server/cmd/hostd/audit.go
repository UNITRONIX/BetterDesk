package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/unitronix/betterdesk-server/internal/productversion"
)

func hostdVersion() string { return productversion.Product() }

// Audit records one line per request to stderr (journald) and the on-disk
// audit log. Secrets inside payload echoes are redacted the same way the
// broker redacted managed keys.
type Audit struct {
	mu sync.Mutex
	f  *os.File
}

var secretFieldRE = regexp.MustCompile(`(?i)("[^"]*(PASSWORD|PASS|SECRET|TOKEN|API_KEY|PRIVATE_KEY|DATABASE_URL|DB_URL)[^"]*"\s*:\s*)"[^"]*"`)

func openAudit(path string) *Audit {
	a := &Audit{}
	if path == "" {
		return a
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err == nil {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			a.f = f
		}
	}
	return a
}

type auditRecord struct {
	TS           string   `json:"ts"`
	ID           string   `json:"id"`
	PeerUID      int      `json:"peerUid"`
	Action       string   `json:"action"`
	OK           bool     `json:"ok"`
	Code         string   `json:"code,omitempty"`
	Target       string   `json:"target,omitempty"`
	BackupPath   string   `json:"backupPath,omitempty"`
	Keys         []string `json:"keys,omitempty"`
	Service      string   `json:"service,omitempty"`
	HostdVersion string   `json:"hostdVersion"`
}

// summarizeAuditResult copies only safe identity fields from a successful
// action result into the audit record. Values, PEM material and file contents
// never reach the audit log.
func summarizeAuditResult(rec *auditRecord, result map[string]any) {
	if rec == nil || result == nil {
		return
	}
	for _, key := range []string{"path", "target", "certPath"} {
		if s, ok := result[key].(string); ok && s != "" {
			rec.Target = s
			break
		}
	}
	for _, key := range []string{"backupPath", "certBackupPath"} {
		if s, ok := result[key].(string); ok && s != "" {
			rec.BackupPath = s
			break
		}
	}
	if keys, ok := result["keys"].([]string); ok && len(keys) > 0 {
		rec.Keys = append([]string(nil), keys...)
	}
	if service, ok := result["service"].(string); ok {
		rec.Service = service
	}
}

func (a *Audit) log(rec auditRecord) {
	if a == nil {
		return
	}
	rec.TS = time.Now().UTC().Format(time.RFC3339Nano)
	if rec.HostdVersion == "" {
		rec.HostdVersion = hostdVersion()
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	os.Stderr.Write(append(line, '\n'))
	if a.f == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.f.Write(append(line, '\n'))
}

func trimAudit(s string) string {
	s = strings.TrimSpace(secretFieldRE.ReplaceAllString(s, `$1"<redacted>"`))
	if len(s) > 240 {
		s = s[:240]
	}
	return s
}
