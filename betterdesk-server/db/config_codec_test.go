package db

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/crypto/configvault"
)

func testCodec(t *testing.T) *configvault.Codec {
	t.Helper()
	key, err := configvault.NewKey([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	return configvault.NewCodec(key)
}

func assertSealedReport(t *testing.T, d Database, key string) {
	t.Helper()
	raw, err := rawConfigValue(d, key)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw, configvault.ValuePrefix) {
		t.Fatalf("%s is not sealed: %q", key, raw)
	}
}

// rawConfigValue reads a server_config value without the codec.
func rawConfigValue(d Database, key string) (string, error) {
	switch engine := d.(type) {
	case *SQLiteDB:
		return engine.getConfigRawLocked(key)
	case *PostgresDB:
		return engine.getConfigRaw(key)
	}
	return "", errors.New("unknown engine")
}

func TestConfigCodecSQLite(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenSQLite(dir + "/codec.sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}

	// Plaintext rows keep working with no codec installed.
	if err := store.SetConfig("tracker.username", "admin"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetServerSetting("mail.smtp", `{"host":"smtp.example"}`); err != nil {
		t.Fatal(err)
	}

	store.SetConfigCodec(testCodec(t))
	if err := store.SetConfig("tracker.password", "p@ss"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetServerSetting("ldap.bind_password", "bind-secret"); err != nil {
		t.Fatal(err)
	}
	assertSealedReport(t, store, "tracker.password")

	if got, err := store.GetConfig("tracker.password"); err != nil || got != "p@ss" {
		t.Fatalf("GetConfig: %q %v", got, err)
	}
	// Mixed rows: plaintext written before the codec still reads.
	if got, err := store.GetConfig("tracker.username"); err != nil || got != "admin" {
		t.Fatalf("plaintext row: %q %v", got, err)
	}
	if got, err := store.GetServerSetting("ldap.bind_password"); err != nil || got != "bind-secret" {
		t.Fatalf("GetServerSetting: %q %v", got, err)
	}
	all, err := store.ListConfigByPrefix("tracker.")
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	for _, c := range all {
		values[c.Key] = c.Value
	}
	if values["tracker.username"] != "admin" || values["tracker.password"] != "p@ss" {
		t.Fatalf("list must decrypt: %#v", values)
	}
	settings, err := store.ListServerSettings("")
	if err != nil {
		t.Fatal(err)
	}
	if settings["mail.smtp"] != `{"host":"smtp.example"}` || settings["ldap.bind_password"] != "bind-secret" {
		t.Fatalf("settings list must decrypt: %#v", settings)
	}

	// Control keys are never encrypted.
	if err := store.SetServerSetting(ConfigEncryptionSetting, "on"); err != nil {
		t.Fatal(err)
	}
	raw, err := rawServerSetting(store, ConfigEncryptionSetting)
	if err != nil {
		t.Fatal(err)
	}
	if raw != "on" {
		t.Fatalf("control key was encrypted: %q", raw)
	}

	// Compare-and-swap works on plaintext while sealing at rest.
	if err := store.SetConfig("telemetry_seq_peer1", "1"); err != nil {
		t.Fatal(err)
	}
	ok, err := store.CompareAndSwapConfig("telemetry_seq_peer1", "1", "2")
	if err != nil || !ok {
		t.Fatalf("CAS failed: %v %v", ok, err)
	}
	if ok, err := store.CompareAndSwapConfig("telemetry_seq_peer1", "1", "3"); err != nil || ok {
		t.Fatalf("stale CAS must fail: %v %v", ok, err)
	}
	if got, err := store.GetConfig("telemetry_seq_peer1"); err != nil || got != "2" {
		t.Fatalf("CAS value: %q %v", got, err)
	}
	assertSealedReport(t, store, "telemetry_seq_peer1")

	// A sealed row read without a key fails closed instead of leaking ciphertext.
	store.SetConfigCodec(nil)
	if _, err := store.GetConfig("tracker.password"); !errors.Is(err, ErrConfigEncryptedWithoutKey) {
		t.Fatalf("expected ErrConfigEncryptedWithoutKey, got %v", err)
	}
}

func rawServerSetting(store *SQLiteDB, key string) (string, error) {
	var value string
	err := store.db.QueryRow(`SELECT value FROM server_settings WHERE key = ?`, key).Scan(&value)
	return value, err
}

func TestConfigCodecBindsStoreAndKey(t *testing.T) {
	store, err := OpenSQLite(t.TempDir() + "/bind.sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	store.SetConfigCodec(testCodec(t))
	if err := store.SetConfig("bound", "value"); err != nil {
		t.Fatal(err)
	}
	sealed, err := rawConfigValue(store, "bound")
	if err != nil {
		t.Fatal(err)
	}
	// The ciphertext is bound to server_config/bound. Writing that envelope to
	// another key re-wraps it as opaque text instead of accepting it as that
	// key's ciphertext.
	if err := store.SetConfig("elsewhere", sealed); err != nil {
		t.Fatal(err)
	}
	rewrapped, err := rawConfigValue(store, "elsewhere")
	if err != nil {
		t.Fatal(err)
	}
	if rewrapped == sealed || !strings.HasPrefix(rewrapped, configvault.ValuePrefix) {
		t.Fatalf("envelope must be re-wrapped, got %q", rewrapped)
	}
	if got, err := store.GetConfig("elsewhere"); err != nil || got != sealed {
		t.Fatalf("re-wrapped value must read back as the original text: %q %v", got, err)
	}
}

func TestConfigCodecPostgres(t *testing.T) {
	dsn := os.Getenv("BETTERDESK_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("BETTERDESK_TEST_POSTGRES_DSN not set")
	}
	store, err := OpenPostgres(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	store.SetConfigCodec(testCodec(t))
	if err := store.SetConfig("codec_test_key", "secret"); err != nil {
		t.Fatal(err)
	}
	defer store.DeleteConfig("codec_test_key")
	assertSealedReport(t, store, "codec_test_key")
	if got, err := store.GetConfig("codec_test_key"); err != nil || got != "secret" {
		t.Fatalf("GetConfig: %q %v", got, err)
	}
}
