package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/crypto/configvault"
	"github.com/unitronix/betterdesk-server/db"
)

func seedConfigFixture(t *testing.T, dbPath string) {
	t.Helper()
	store, err := db.OpenSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := store.SetConfig("ldap.bind_password", "bind-pw"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetConfig("tracker.username", "admin"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetServerSetting("mail.smtp", `{"host":"smtp.example","pass":"mail-pw"}`); err != nil {
		t.Fatal(err)
	}
}

func queryRaw(t *testing.T, dbPath, query string, args ...any) string {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var value sql.NullString
	if err := conn.QueryRow(query, args...).Scan(&value); err != nil {
		if err == sql.ErrNoRows {
			return ""
		}
		t.Fatalf("%s: %v", query, err)
	}
	return value.String
}

func countMarker(t *testing.T, dbPath, like string) int {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM betterdesk_migrations WHERE name LIKE ?`, like).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// rawSnapshot hashes every stored config/settings row. SQLite touches the main
// file and WAL on open/close, so byte stability checks compare logical rows.
func rawSnapshot(t *testing.T, dbPath string) string {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var sb strings.Builder
	for _, query := range []string{
		`SELECT key, value FROM server_config ORDER BY key`,
		`SELECT key, value FROM server_settings ORDER BY key`,
	} {
		rows, err := conn.Query(query)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err != nil {
				t.Fatal(err)
			}
			sb.WriteString(k + "=" + v + "\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
	}
	sum := sha256.Sum256([]byte(sb.String()))
	return hex.EncodeToString(sum[:])
}

func TestConfigEncryptionCommandSQLite(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "db.sqlite3")
	keyFile := filepath.Join(dir, "id_ed25519")
	masterKeyPath := filepath.Join(dir, configvault.FileName)
	t.Setenv(configvault.EnvMasterKey, "")
	t.Setenv(configvault.EnvMasterKeyPrevious, "")
	t.Setenv(configvault.EnvMasterKeyNext, "")
	seedConfigFixture(t, dbPath)
	cfg := &config.Config{DBPath: dbPath, KeyFile: keyFile}

	before := rawSnapshot(t, dbPath)
	report, err := encryptConfigDatabase(cfg, configCryptoOptions{Action: configEncryptAction, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if !report.DryRun || report.Values != 3 {
		t.Fatalf("dry-run report: %+v", report)
	}
	if rawSnapshot(t, dbPath) != before {
		t.Fatal("dry run changed database bytes")
	}
	if _, err := os.Stat(masterKeyPath); !os.IsNotExist(err) {
		t.Fatal("dry run must not create master.key")
	}

	report, err = encryptConfigDatabase(cfg, configCryptoOptions{Action: configEncryptAction, BackupDir: filepath.Join(dir, "backups")})
	if err != nil {
		t.Fatal(err)
	}
	if report.Values != 3 || report.Backup == "" {
		t.Fatalf("encrypt report: %+v", report)
	}
	if _, err := os.Stat(masterKeyPath); err != nil {
		t.Fatalf("master.key was not created: %v", err)
	}
	for _, key := range []string{"ldap.bind_password", "tracker.username"} {
		raw := queryRaw(t, dbPath, `SELECT value FROM server_config WHERE key = ?`, key)
		if !strings.HasPrefix(raw, configvault.ValuePrefix) {
			t.Fatalf("%s is not sealed: %q", key, raw)
		}
	}
	rawSmtp := queryRaw(t, dbPath, `SELECT value FROM server_settings WHERE key = 'mail.smtp'`)
	if !strings.HasPrefix(rawSmtp, configvault.ValuePrefix) || strings.Contains(rawSmtp, "mail-pw") {
		t.Fatalf("mail.smtp leaked or stayed plaintext: %q", rawSmtp)
	}
	if got := queryRaw(t, dbPath, `SELECT value FROM server_settings WHERE key = ?`, db.ConfigEncryptionSetting); got != "on" {
		t.Fatalf("mode setting is %q", got)
	}
	keyID := queryRaw(t, dbPath, `SELECT value FROM server_settings WHERE key = ?`, db.ConfigKeyIDSetting)
	if keyID == "" || !strings.Contains(report.KeyID, keyID) {
		t.Fatalf("key id %q does not match report %q", keyID, report.KeyID)
	}
	if countMarker(t, dbPath, "config_encryption_v1:%") != 1 {
		t.Fatal("encryption marker missing")
	}

	// A running server picks the key up and keeps sealing new writes.
	store, err := db.OpenSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := configureConfigEncryption(cfg, store); err != nil {
		t.Fatal(err)
	}
	if got, err := store.GetConfig("ldap.bind_password"); err != nil || got != "bind-pw" {
		t.Fatalf("startup read: %q %v", got, err)
	}
	if err := store.SetConfig("new_secret", "fresh"); err != nil {
		t.Fatal(err)
	}
	store.Close()
	if raw := queryRaw(t, dbPath, `SELECT value FROM server_config WHERE key = 'new_secret'`); !strings.HasPrefix(raw, configvault.ValuePrefix) {
		t.Fatalf("new write is not sealed: %q", raw)
	}

	// Fail closed: mode on without a key must stop the server.
	keyBytes, err := os.ReadFile(masterKeyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(masterKeyPath); err != nil {
		t.Fatal(err)
	}
	store, err = db.OpenSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := configureConfigEncryption(cfg, store); err == nil {
		t.Fatal("startup must reject encrypted mode without a key")
	}
	store.Close()
	if err := os.WriteFile(masterKeyPath, keyBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Dry-run decrypt leaves bytes alone; the real run restores plaintext.
	before = rawSnapshot(t, dbPath)
	if _, err := encryptConfigDatabase(cfg, configCryptoOptions{Action: configDecryptAction, DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if rawSnapshot(t, dbPath) != before {
		t.Fatal("dry-run decrypt changed database bytes")
	}
	report, err = encryptConfigDatabase(cfg, configCryptoOptions{Action: configDecryptAction, BackupDir: filepath.Join(dir, "backups")})
	if err != nil {
		t.Fatal(err)
	}
	if report.Values != 4 {
		t.Fatalf("decrypt report: %+v", report)
	}
	for _, key := range []string{"ldap.bind_password", "tracker.username", "new_secret"} {
		raw := queryRaw(t, dbPath, `SELECT value FROM server_config WHERE key = ?`, key)
		if strings.HasPrefix(raw, configvault.ValuePrefix) {
			t.Fatalf("%s still sealed after decrypt", key)
		}
	}
	if got := queryRaw(t, dbPath, `SELECT value FROM server_config WHERE key = 'ldap.bind_password'`); got != "bind-pw" {
		t.Fatalf("plaintext not restored: %q", got)
	}
	if got := queryRaw(t, dbPath, `SELECT value FROM server_settings WHERE key = ?`, db.ConfigEncryptionSetting); got != "off" {
		t.Fatalf("mode after decrypt is %q", got)
	}
	if got := queryRaw(t, dbPath, `SELECT value FROM server_settings WHERE key = ?`, db.ConfigKeyIDSetting); got != "" {
		t.Fatalf("key id left behind: %q", got)
	}
	if countMarker(t, dbPath, "config_decryption_v1") != 1 {
		t.Fatal("decryption marker missing")
	}

	// Rotation moves rows to a new key and persists it.
	if _, err := encryptConfigDatabase(cfg, configCryptoOptions{Action: configEncryptAction}); err != nil {
		t.Fatal(err)
	}
	oldKey, err := configvault.LoadFile(masterKeyPath)
	if err != nil {
		t.Fatal(err)
	}
	nextKey, err := configvault.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(configvault.EnvMasterKeyNext, nextKey.Encode())
	report, err = encryptConfigDatabase(cfg, configCryptoOptions{Action: configRotateAction, BackupDir: filepath.Join(dir, "backups")})
	if err != nil {
		t.Fatal(err)
	}
	if report.KeyID != oldKey.ID() || report.NewKeyID != nextKey.ID() {
		t.Fatalf("rotate report: %+v", report)
	}
	raw := queryRaw(t, dbPath, `SELECT value FROM server_config WHERE key = 'ldap.bind_password'`)
	if !strings.HasPrefix(raw, configvault.ValuePrefix+nextKey.ID()+":") {
		t.Fatalf("value not sealed with the new key: %q", raw)
	}
	persisted, err := configvault.LoadFile(masterKeyPath)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.ID() != nextKey.ID() {
		t.Fatal("rotated key was not persisted")
	}
	t.Setenv(configvault.EnvMasterKeyPrevious, oldKey.Encode())
	store, err = db.OpenSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := configureConfigEncryption(cfg, store); err != nil {
		t.Fatalf("startup after rotation: %v", err)
	}
	if got, err := store.GetConfig("ldap.bind_password"); err != nil || got != "bind-pw" {
		t.Fatalf("read after rotation: %q %v", got, err)
	}
	store.Close()
}
