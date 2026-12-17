package configvault

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func mustKey(t *testing.T, raw string) Key {
	t.Helper()
	k, err := NewKey([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpenRoundTrip(t *testing.T) {
	codec := NewCodec(mustKey(t, "0123456789abcdef0123456789abcdef"))
	sealed, err := codec.Seal("server_config", "smtp.password", "hunter2")
	if err != nil {
		t.Fatal(err)
	}
	if !IsSealed(sealed) {
		t.Fatalf("value is not sealed: %q", sealed)
	}
	if strings.Contains(sealed, "hunter2") {
		t.Fatal("ciphertext leaks plaintext")
	}
	if !strings.HasPrefix(sealed, ValuePrefix+codec.KeyID()+":") {
		t.Fatalf("envelope does not carry the key id: %q", sealed)
	}
	plain, err := codec.Open("server_config", "smtp.password", sealed)
	if err != nil {
		t.Fatal(err)
	}
	if plain != "hunter2" {
		t.Fatalf("got %q", plain)
	}
}

func TestPlaintextPassthrough(t *testing.T) {
	codec := NewCodec(mustKey(t, "0123456789abcdef0123456789abcdef"))
	if out, err := codec.Open("server_config", "k", "plain-value"); err != nil || out != "plain-value" {
		t.Fatalf("open passthrough: %q %v", out, err)
	}
	if out, err := codec.Seal("server_config", "k", ""); err != nil || out != "" {
		t.Fatalf("empty value must stay empty: %q %v", out, err)
	}
}

func TestWritesDisabledKeepsPlaintext(t *testing.T) {
	codec := NewCodec(mustKey(t, "0123456789abcdef0123456789abcdef"))
	codec.EnableWrites(false)
	out, err := codec.Seal("server_settings", "mail.smtp", `{"host":"x"}`)
	if err != nil {
		t.Fatal(err)
	}
	if out != `{"host":"x"}` {
		t.Fatalf("writes disabled but value changed: %q", out)
	}
}

func TestAADBindsStoreAndKey(t *testing.T) {
	codec := NewCodec(mustKey(t, "0123456789abcdef0123456789abcdef"))
	sealed, err := codec.Seal("server_config", "tracker.password", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := codec.Open("server_settings", "tracker.password", sealed); err == nil {
		t.Fatal("ciphertext must not open under another store")
	}
	if _, err := codec.Open("server_config", "other.key", sealed); err == nil {
		t.Fatal("ciphertext must not open under another key")
	}
}

func TestTamperFails(t *testing.T) {
	codec := NewCodec(mustKey(t, "0123456789abcdef0123456789abcdef"))
	sealed, err := codec.Seal("server_config", "k", "secret")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.SplitN(sealed, ":", 5)
	raw, err := base64.RawURLEncoding.DecodeString(parts[4])
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 0x01
	parts[4] = base64.RawURLEncoding.EncodeToString(raw)
	if _, err := codec.Open("server_config", "k", strings.Join(parts, ":")); err == nil {
		t.Fatal("tampered ciphertext must not open")
	}
}

func TestPreviousKeyReads(t *testing.T) {
	oldKey := mustKey(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	newKey := mustKey(t, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	oldCodec := NewCodec(oldKey)
	sealed, err := oldCodec.Seal("server_config", "k", "value")
	if err != nil {
		t.Fatal(err)
	}
	rotated := NewCodec(newKey, oldKey)
	plain, err := rotated.Open("server_config", "k", sealed)
	if err != nil || plain != "value" {
		t.Fatalf("previous key read: %q %v", plain, err)
	}
	if _, err := NewCodec(newKey).Open("server_config", "k", sealed); err == nil {
		t.Fatal("unknown key id must fail")
	}
}

func TestSealIsIdempotent(t *testing.T) {
	codec := NewCodec(mustKey(t, "0123456789abcdef0123456789abcdef"))
	sealed, err := codec.Seal("server_config", "k", "value")
	if err != nil {
		t.Fatal(err)
	}
	again, err := codec.Seal("server_config", "k", sealed)
	if err != nil {
		t.Fatal(err)
	}
	if again != sealed {
		t.Fatal("re-sealing an accepted ciphertext must not re-encrypt")
	}
}

func TestKeyParsing(t *testing.T) {
	raw := []byte("0123456789abcdef0123456789abcdef")
	key, err := NewKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, encoded := range []string{
		base64.StdEncoding.EncodeToString(raw),
		base64.RawStdEncoding.EncodeToString(raw),
		base64.URLEncoding.EncodeToString(raw),
		string(raw),
	} {
		parsed, err := ParseKey(encoded)
		if err != nil {
			t.Fatalf("ParseKey(%q): %v", encoded, err)
		}
		if parsed.ID() != key.ID() {
			t.Fatalf("key id mismatch for %q", encoded)
		}
	}
	if _, err := ParseKey("short"); err == nil {
		t.Fatal("short key accepted")
	}
	if _, err := NewKey(make([]byte, 16)); err == nil {
		t.Fatal("16-byte key accepted")
	}
}

func TestSaveFileCreates0600AndRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keys", FileName)
	key := mustKey(t, "0123456789abcdef0123456789abcdef")
	if err := SaveFile(path, key, false); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("key file mode %04o is too open", info.Mode().Perm())
		}
	}
	if err := SaveFile(path, key, false); err == nil {
		t.Fatal("existing key file was overwritten without permission")
	}
	loaded, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ID() != key.ID() {
		t.Fatal("loaded key id mismatch")
	}
	if err := SaveFile(path, mustKey(t, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"), true); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ID() == key.ID() {
		t.Fatal("overwrite did not replace the key")
	}
}

func TestResolvePrefersEnv(t *testing.T) {
	dir := t.TempDir()
	fileKey := mustKey(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err := SaveFile(filepath.Join(dir, FileName), fileKey, false); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvMasterKey, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	key, source, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	if source != "env" || key.ID() != mustKey(t, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb").ID() {
		t.Fatalf("env key did not win: %s %s", source, key.ID())
	}
}

func TestOpenWithoutCodecFailsForSealed(t *testing.T) {
	codec := NewCodec(mustKey(t, "0123456789abcdef0123456789abcdef"))
	sealed, err := codec.Seal("server_config", "k", "v")
	if err != nil {
		t.Fatal(err)
	}
	var missing *Codec
	if _, err := missing.Open("server_config", "k", sealed); err == nil {
		t.Fatal("sealed value opened without a key")
	}
}
