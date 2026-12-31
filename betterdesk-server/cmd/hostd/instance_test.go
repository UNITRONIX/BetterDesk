package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/internal/hostops"
)

func managedJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func testHostdTLSPair(t *testing.T, cn string) (certPEM, keyPEM string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{cn},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
}

const managedEnvOriginal = "# managed config\nPUBLIC_SERVER_ID=old.example.com\nSIGNAL_PORT=21116\nSECRET_TOKEN=keep-me\nCUSTOM_FLAG=unchanged\n"

func newManagedDaemon(t *testing.T) (d *daemon, envPath, certPath, keyPath string) {
	t.Helper()
	dir := t.TempDir()
	envPath = filepath.Join(dir, ".env")
	tlsDir := filepath.Join(dir, "ssl")
	if err := os.MkdirAll(tlsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	certPath = filepath.Join(tlsDir, "betterdesk.crt")
	keyPath = filepath.Join(tlsDir, "betterdesk.key")
	if err := os.WriteFile(envPath, []byte(managedEnvOriginal), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{
		ServiceUser: "betterdesk", ServiceUserUID: 996,
		AllowRestart:       []string{"betterdesk-server", "betterdesk-console"},
		AllowStop:          []string{"betterdesk-server"},
		ManagedEnvPaths:    []string{envPath},
		ManagedTLSCertPath: certPath, ManagedTLSKeyPath: keyPath,
		SystemctlPath: "/usr/bin/systemctl",
	}
	return &daemon{cfg: cfg}, envPath, certPath, keyPath
}

func clearManagedConfig(cfg *Config) {
	cfg.ManagedEnvPaths = nil
	cfg.ManagedTLSCertPath = ""
	cfg.ManagedTLSKeyPath = ""
}

func TestManagedActionsGating(t *testing.T) {
	base, _ := newDaemon()
	clearManagedConfig(base.cfg)
	acts := base.daemonActions()
	if len(acts) != 4 {
		t.Fatalf("unconfigured actions = %v, want 4 base actions", acts)
	}
	for _, action := range []string{
		hostops.ActionInstanceCapabilities, hostops.ActionInstanceReadConfig,
		hostops.ActionInstanceWriteConfig, hostops.ActionInstanceRestore, hostops.ActionInstanceWriteTLS,
	} {
		_, code, _ := base.handle(action, json.RawMessage(`{"path":"/etc/passwd"}`))
		if code != hostops.CodeInstanceNotConfigured {
			t.Fatalf("%s on unconfigured daemon = %q, want %q", action, code, hostops.CodeInstanceNotConfigured)
		}
	}

	d, _, _, _ := newManagedDaemon(t)
	advertised := map[string]bool{}
	for _, action := range d.daemonActions() {
		advertised[action] = true
	}
	for _, action := range []string{
		hostops.ActionInstanceCapabilities, hostops.ActionInstanceReadConfig,
		hostops.ActionInstanceWriteConfig, hostops.ActionInstanceRestore, hostops.ActionInstanceWriteTLS,
	} {
		if !advertised[action] {
			t.Fatalf("configured daemon does not advertise %s: %v", action, d.daemonActions())
		}
	}
}

func TestLoadConfigManagedAllowlistValidation(t *testing.T) {
	dir := t.TempDir()
	env := filepath.Join(dir, ".env")
	cert := filepath.Join(dir, "cert.pem")
	key := filepath.Join(dir, "key.pem")
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	validBody := fmt.Sprintf(`{"serviceUser":"betterdesk","serviceUserUid":996,
		"allowRestart":["betterdesk-server"],"managedEnvPaths":[%q],
		"managedTLSCertPath":%q,"managedTLSKeyPath":%q}`, env, cert, key)
	cfg, err := loadConfig(write("valid.json", validBody))
	if err != nil {
		t.Fatalf("valid managed config refused: %v", err)
	}
	if !cfg.managedEnabled() || len(cfg.managedPaths()) != 3 {
		t.Fatalf("managed config not enabled: %+v", cfg)
	}
	// No managed keys keeps the legacy surface valid.
	legacy := write("legacy.json", `{"serviceUser":"betterdesk","serviceUserUid":996,"allowRestart":["betterdesk-server"]}`)
	legacyCfg, err := loadConfig(legacy)
	if err != nil || legacyCfg.managedEnabled() {
		t.Fatalf("legacy config: err=%v enabled=%v", err, legacyCfg != nil && legacyCfg.managedEnabled())
	}
	bad := []struct{ name, body string }{
		{"relative-env", `{"serviceUser":"betterdesk","serviceUserUid":996,"allowRestart":["a"],"managedEnvPaths":["relative/.env"]}`},
		{"unclean-env", fmt.Sprintf(`{"serviceUser":"betterdesk","serviceUserUid":996,"allowRestart":["a"],"managedEnvPaths":[%q]}`, dir+string(filepath.Separator)+"sub"+string(filepath.Separator)+".."+string(filepath.Separator)+".env")},
		{"partial-tls", fmt.Sprintf(`{"serviceUser":"betterdesk","serviceUserUid":996,"allowRestart":["a"],"managedTLSCertPath":%q}`, cert)},
		{"relative-tls", `{"serviceUser":"betterdesk","serviceUserUid":996,"allowRestart":["a"],"managedTLSCertPath":"cert.pem","managedTLSKeyPath":"key.pem"}`},
		{"same-tls", fmt.Sprintf(`{"serviceUser":"betterdesk","serviceUserUid":996,"allowRestart":["a"],"managedTLSCertPath":%q,"managedTLSKeyPath":%q}`, cert, cert)},
		{"overlap-env-tls", fmt.Sprintf(`{"serviceUser":"betterdesk","serviceUserUid":996,"allowRestart":["a"],"managedEnvPaths":[%q],"managedTLSCertPath":%q,"managedTLSKeyPath":%q}`, env, env, key)},
	}
	for _, tc := range bad {
		if _, err := loadConfig(write(tc.name+".json", tc.body)); err == nil {
			t.Fatalf("%s accepted", tc.name)
		}
	}
}

func TestInstanceReadWriteRestoreConfig(t *testing.T) {
	d, envPath, certPath, keyPath := newManagedDaemon(t)

	caps, code, _ := d.instanceCapabilities()
	if code != "" {
		t.Fatalf("capabilities refused: %s", code)
	}
	paths, _ := caps["configPaths"].([]string)
	if len(paths) != 1 || paths[0] != envPath {
		t.Fatalf("capabilities paths = %v", caps["configPaths"])
	}
	if caps["tlsCertPath"] != certPath || caps["tlsKeyPath"] != keyPath {
		t.Fatalf("capabilities TLS paths = %v / %v", caps["tlsCertPath"], caps["tlsKeyPath"])
	}

	read, code, _ := d.instanceReadConfig(managedJSON(t, map[string]any{"path": envPath}))
	if code != "" {
		t.Fatalf("read refused: %s", code)
	}
	values, _ := read["values"].(map[string]string)
	if values["PUBLIC_SERVER_ID"] != "old.example.com" || values["SIGNAL_PORT"] != "21116" {
		t.Fatalf("read values = %v", values)
	}
	if _, exists := values["SECRET_TOKEN"]; exists {
		t.Fatalf("non-schema key leaked: %v", values)
	}

	// Invalid values/keys are refused before any file or backup is written.
	for _, payload := range []map[string]any{
		{"path": envPath, "vars": map[string]string{"SIGNAL_PORT": "70000"}},
		{"path": envPath, "vars": map[string]string{"DATABASE_URL": "postgres://x"}},
		{"path": envPath, "vars": map[string]string{"SSL_CERT_PATH": "/etc/passwd"}},
		{"path": envPath, "vars": map[string]string{"HTTPS_ENABLED": "Y"}},
	} {
		_, code, _ := d.instanceWriteConfig(managedJSON(t, payload))
		if code != hostops.CodeInvalidInstanceValue {
			t.Fatalf("payload %v code = %q, want %q", payload, code, hostops.CodeInvalidInstanceValue)
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(envPath))
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".bak-") || strings.Contains(entry.Name(), ".tmp-") {
			t.Fatalf("refused write left file %s", entry.Name())
		}
	}

	// Path traversal and non-allowlisted paths never reach the file.
	outside := filepath.Join(filepath.Dir(envPath), "outside.env")
	if err := os.WriteFile(outside, []byte("SECRET=keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		outside,
		filepath.Join(filepath.Dir(envPath), "..", filepath.Base(envPath)),
		filepath.Join(envPath, "..", "outside.env"),
		"/etc/passwd",
	} {
		if _, code, _ := d.instanceReadConfig(managedJSON(t, map[string]any{"path": path})); code != hostops.CodeConfigPathNotAllowlisted {
			t.Fatalf("read traversal %q code = %q", path, code)
		}
		if _, code, _ := d.instanceWriteConfig(managedJSON(t, map[string]any{"path": path, "vars": map[string]string{"SIGNAL_PORT": "21117"}})); code != hostops.CodeConfigPathNotAllowlisted {
			t.Fatalf("write traversal %q code = %q", path, code)
		}
	}

	// Valid write: atomic replace with timestamped backup, preserving unrelated lines and mode.
	write, code, reason := d.instanceWriteConfig(managedJSON(t, map[string]any{
		"path": envPath,
		"vars": map[string]string{
			"PUBLIC_SERVER_ID": "new.example.com",
			"SIGNAL_PORT":      "21117",
			"HTTPS_ENABLED":    "true",
		},
	}))
	if code != "" {
		t.Fatalf("write refused: %s %s", code, reason)
	}
	if write["changed"] != true {
		t.Fatalf("write result = %v", write)
	}
	backupPath, _ := write["backupPath"].(string)
	if backupPath == "" || !strings.HasPrefix(filepath.Base(backupPath), ".env.bak-") {
		t.Fatalf("backupPath = %q", backupPath)
	}
	backupData, err := os.ReadFile(backupPath)
	if err != nil || string(backupData) != managedEnvOriginal {
		t.Fatalf("backup content = %q err=%v", backupData, err)
	}
	updated, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(updated)
	for _, want := range []string{
		"# managed config\n",
		"PUBLIC_SERVER_ID=new.example.com\n",
		"SIGNAL_PORT=21117\n",
		"HTTPS_ENABLED=true\n",
		"SECRET_TOKEN=keep-me\n",
		"CUSTOM_FLAG=unchanged\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("updated env missing %q:\n%s", want, text)
		}
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(envPath)
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("mode not preserved: %v", info.Mode().Perm())
		}
	}
	entries, _ = os.ReadDir(filepath.Dir(envPath))
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp-") {
			t.Fatalf("temp file left behind: %s", entry.Name())
		}
	}

	// Rewriting the same values is a no-op without a new backup.
	again, code, _ := d.instanceWriteConfig(managedJSON(t, map[string]any{
		"path": envPath,
		"vars": map[string]string{"PUBLIC_SERVER_ID": "new.example.com", "SIGNAL_PORT": "21117"},
	}))
	if code != "" || again["changed"] != false {
		t.Fatalf("idempotent write = %v code=%s", again, code)
	}

	// Restore by backup path; backups outside the sibling pattern are refused.
	for _, badBackup := range []string{
		outside,
		filepath.Join(filepath.Dir(envPath), "..", filepath.Base(backupPath)),
		filepath.Join(filepath.Dir(envPath), ".env.bak-"),
		backupPath + string(filepath.Separator) + "..",
	} {
		if _, code, _ := d.instanceRestore(managedJSON(t, map[string]any{"target": envPath, "backupPath": badBackup})); code != hostops.CodeBackupNotAllowlisted {
			t.Fatalf("restore backup %q code = %q", badBackup, code)
		}
	}
	restored, code, reason := d.instanceRestore(managedJSON(t, map[string]any{"target": envPath, "backupPath": backupPath}))
	if code != "" {
		t.Fatalf("restore refused: %s %s", code, reason)
	}
	if restored["restoredFrom"] != backupPath {
		t.Fatalf("restore result = %v", restored)
	}
	afterRestore, _ := os.ReadFile(envPath)
	if string(afterRestore) != managedEnvOriginal {
		t.Fatalf("restore content = %q", afterRestore)
	}
	if _, err := os.Stat(backupPath); err != nil {
		t.Fatalf("backup file must stay after restore: %v", err)
	}

	// Remove action deletes the target (used to roll back a created file).
	removeTarget := filepath.Join(filepath.Dir(envPath), "remove-me.env")
	if err := os.WriteFile(removeTarget, []byte("X=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.cfg.ManagedEnvPaths = append(d.cfg.ManagedEnvPaths, removeTarget)
	removed, code, _ := d.instanceRestore(managedJSON(t, map[string]any{"target": removeTarget, "remove": true}))
	if code != "" || removed["removed"] != true {
		t.Fatalf("remove = %v code=%s", removed, code)
	}
	if _, err := os.Stat(removeTarget); !os.IsNotExist(err) {
		t.Fatalf("target still exists after remove: %v", err)
	}
}

func TestInstanceSymlinkRefused(t *testing.T) {
	d, envPath, _, _ := newManagedDaemon(t)
	outside := filepath.Join(filepath.Dir(envPath), "outside.env")
	if err := os.WriteFile(outside, []byte("X=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(filepath.Dir(envPath), "link.env")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable on this host: %v", err)
	}
	d.cfg.ManagedEnvPaths = append(d.cfg.ManagedEnvPaths, link)
	if _, code, _ := d.instanceReadConfig(managedJSON(t, map[string]any{"path": link})); code != hostops.CodePathRefused {
		t.Fatalf("symlink target read code = %q", code)
	}
	if _, code, _ := d.instanceWriteConfig(managedJSON(t, map[string]any{"path": link, "vars": map[string]string{"SIGNAL_PORT": "21117"}})); code != hostops.CodePathRefused {
		t.Fatalf("symlink target write code = %q", code)
	}

	// A symlinked parent directory is refused as well.
	realDir := filepath.Join(filepath.Dir(envPath), "real-parent")
	if err := os.MkdirAll(realDir, 0o750); err != nil {
		t.Fatal(err)
	}
	parentLink := filepath.Join(filepath.Dir(envPath), "link-parent")
	if err := os.Symlink(realDir, parentLink); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	viaLink := filepath.Join(parentLink, ".env")
	if err := os.WriteFile(filepath.Join(realDir, ".env"), []byte("SIGNAL_PORT=21116\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	parentDaemon := &daemon{cfg: &Config{
		ServiceUser: "betterdesk", ServiceUserUID: 996,
		AllowRestart:    []string{"betterdesk-server"},
		ManagedEnvPaths: []string{viaLink},
	}}
	if _, code, _ := parentDaemon.instanceReadConfig(managedJSON(t, map[string]any{"path": viaLink})); code != hostops.CodePathRefused {
		t.Fatalf("symlink parent read code = %q", code)
	}
}

func TestInstanceWriteFailureLeavesOriginal(t *testing.T) {
	d, envPath, _, _ := newManagedDaemon(t)
	original := atomicReplaceWrite
	defer func() { atomicReplaceWrite = original }()
	atomicReplaceWrite = func(target string, data []byte, mode os.FileMode, hasOwner bool, uid, gid int) error {
		if target == envPath {
			return errors.New("injected write failure")
		}
		return original(target, data, mode, hasOwner, uid, gid)
	}
	_, code, reason := d.instanceWriteConfig(managedJSON(t, map[string]any{
		"path": envPath, "vars": map[string]string{"PUBLIC_SERVER_ID": "new.example.com"},
	}))
	if code != hostops.CodeInstanceWriteFailed || !strings.Contains(reason, "injected") {
		t.Fatalf("write failure = %q %q", code, reason)
	}
	content, _ := os.ReadFile(envPath)
	if string(content) != managedEnvOriginal {
		t.Fatalf("original modified despite failed write: %q", content)
	}
	entries, _ := os.ReadDir(filepath.Dir(envPath))
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".bak-") || strings.Contains(entry.Name(), ".tmp-") {
			t.Fatalf("failed write left %s behind", entry.Name())
		}
	}
}

func TestInstanceWriteTLS(t *testing.T) {
	d, _, certPath, keyPath := newManagedDaemon(t)
	certPEM, keyPEM := testHostdTLSPair(t, "desk.example.com")

	writeReq := func(cert, key, certData, keyData string) (map[string]any, string, string) {
		return d.instanceWriteTLS(managedJSON(t, map[string]any{
			"certPath": cert, "keyPath": key, "certPem": certData, "keyPem": keyData,
		}))
	}
	// Wrong paths are refused before validation of the material.
	if _, code, _ := writeReq("/etc/evil.crt", keyPath, certPEM, keyPEM); code != hostops.CodeConfigPathNotAllowlisted {
		t.Fatalf("foreign cert path code = %q", code)
	}
	if _, code, _ := writeReq(certPath, filepath.Join(filepath.Dir(keyPath), "other.key"), certPEM, keyPEM); code != hostops.CodeConfigPathNotAllowlisted {
		t.Fatalf("foreign key path code = %q", code)
	}
	// Invalid / mismatched PEM never writes files.
	_, otherKey := testHostdTLSPair(t, "desk.example.com")
	for _, pair := range [][2]string{{certPEM, otherKey}, {"garbage", keyPEM}, {certPEM, certPEM}} {
		if _, code, _ := writeReq(certPath, keyPath, pair[0], pair[1]); code != hostops.CodeInvalidTLSMaterial {
			t.Fatalf("invalid PEM code = %q", code)
		}
	}
	for _, path := range []string{certPath, keyPath} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s exists after refused TLS write", path)
		}
	}

	// First write creates both files.
	first, code, reason := writeReq(certPath, keyPath, certPEM, keyPEM)
	if code != "" {
		t.Fatalf("TLS write refused: %s %s", code, reason)
	}
	if first["certCreated"] != true || first["keyCreated"] != true || first["certBackupPath"] != "" {
		t.Fatalf("first TLS result = %v", first)
	}
	gotCert, _ := os.ReadFile(certPath)
	gotKey, _ := os.ReadFile(keyPath)
	if string(gotCert) != certPEM || string(gotKey) != keyPEM {
		t.Fatal("TLS files do not match uploaded PEM")
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(certPath); info.Mode().Perm() != 0o640 {
			t.Fatalf("cert mode = %v, want 0640", info.Mode().Perm())
		}
		if info, _ := os.Stat(keyPath); info.Mode().Perm() != 0o640 {
			t.Fatalf("key mode = %v, want 0640", info.Mode().Perm())
		}
	}

	// Second write replaces both and keeps timestamped backups of the originals.
	newCert, newKey := testHostdTLSPair(t, "desk2.example.com")
	second, code, reason := writeReq(certPath, keyPath, newCert, newKey)
	if code != "" {
		t.Fatalf("second TLS write refused: %s %s", code, reason)
	}
	if second["certCreated"] != false || second["keyCreated"] != false {
		t.Fatalf("second TLS result = %v", second)
	}
	certBackup, _ := second["certBackupPath"].(string)
	keyBackup, _ := second["keyBackupPath"].(string)
	if !strings.HasPrefix(filepath.Base(certBackup), "betterdesk.crt.bak-") || !strings.HasPrefix(filepath.Base(keyBackup), "betterdesk.key.bak-") {
		t.Fatalf("TLS backups = %q / %q", certBackup, keyBackup)
	}
	if data, _ := os.ReadFile(certBackup); string(data) != certPEM {
		t.Fatal("cert backup does not hold previous certificate")
	}
	if data, _ := os.ReadFile(keyBackup); string(data) != keyPEM {
		t.Fatal("key backup does not hold previous key")
	}
	if data, _ := os.ReadFile(certPath); string(data) != newCert {
		t.Fatal("certificate not replaced")
	}
}

func TestInstanceWriteTLSRollsBackCertificateWhenKeyWriteFails(t *testing.T) {
	d, _, certPath, keyPath := newManagedDaemon(t)
	oldCert, oldKey := testHostdTLSPair(t, "old.example.com")
	if err := os.WriteFile(certPath, []byte(oldCert), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte(oldKey), 0o640); err != nil {
		t.Fatal(err)
	}
	newCert, newKey := testHostdTLSPair(t, "new.example.com")
	original := atomicReplaceWrite
	defer func() { atomicReplaceWrite = original }()
	atomicReplaceWrite = func(target string, data []byte, mode os.FileMode, hasOwner bool, uid, gid int) error {
		if target == keyPath && string(data) == newKey {
			return errors.New("injected key failure")
		}
		return original(target, data, mode, hasOwner, uid, gid)
	}
	_, code, reason := d.instanceWriteTLS(managedJSON(t, map[string]any{
		"certPath": certPath, "keyPath": keyPath, "certPem": newCert, "keyPem": newKey,
	}))
	if code != hostops.CodeInstanceWriteFailed || !strings.Contains(reason, "rolled back") {
		t.Fatalf("TLS rollback result = %q %q", code, reason)
	}
	if data, _ := os.ReadFile(certPath); string(data) != oldCert {
		t.Fatal("certificate was not rolled back after key write failure")
	}
	if data, _ := os.ReadFile(keyPath); string(data) != oldKey {
		t.Fatal("key changed despite failed write")
	}
}

func TestSummarizeAuditResultHidesSecrets(t *testing.T) {
	rec := auditRecord{Action: hostops.ActionInstanceWriteConfig, OK: true}
	summarizeAuditResult(&rec, map[string]any{
		"path":       "/opt/betterdesk/.env",
		"backupPath": "/opt/betterdesk/.env.bak-1",
		"keys":       []string{"PUBLIC_SERVER_ID"},
		"values":     map[string]string{"PUBLIC_SERVER_ID": "hidden.example.com"},
		"certPem":    "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----",
	})
	if rec.Target != "/opt/betterdesk/.env" || rec.BackupPath != "/opt/betterdesk/.env.bak-1" ||
		len(rec.Keys) != 1 || rec.Keys[0] != "PUBLIC_SERVER_ID" {
		t.Fatalf("audit summary = %+v", rec)
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, forbidden := range []string{"hidden.example.com", "BEGIN CERTIFICATE", "values", "certPem"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("audit record leaked %q: %s", forbidden, text)
		}
	}

	rec = auditRecord{Action: hostops.ActionInstanceCapabilities}
	summarizeAuditResult(&rec, map[string]any{
		"configPaths": []string{"/opt/betterdesk/.env"},
		"services":    []string{"betterdesk-server"},
	})
	if rec.Target != "" || rec.BackupPath != "" || len(rec.Keys) != 0 {
		t.Fatalf("capabilities summary should stay empty: %+v", rec)
	}
}
