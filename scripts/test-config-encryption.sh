#!/usr/bin/env bash
# End-to-end checks for encrypted configuration (crypto/configvault + CLI).
# Uses an isolated SQLite database built by the real server binary.
set -euo pipefail

SCRIPT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

fail() {
    printf 'FAIL: %s\n' "$*" >&2
    exit 1
}

command -v go >/dev/null 2>&1 || fail "go is required"

PYTHON_BIN="${PYTHON_BIN:-}"
if [ -z "$PYTHON_BIN" ]; then
    if command -v python3 >/dev/null 2>&1 && python3 -c 'import sys' >/dev/null 2>&1; then
        PYTHON_BIN=python3
    elif command -v python >/dev/null 2>&1 && python -c 'import sys' >/dev/null 2>&1; then
        PYTHON_BIN=python
    else
        fail "python3 is required"
    fi
fi

temp_dir=$(mktemp -d)
trap 'rm -rf "$temp_dir"' EXIT
bin="$temp_dir/betterdesk-server"
db="$temp_dir/db.sqlite3"
key_file="$temp_dir/id_ed25519"
master_key="$temp_dir/master.key"
backups="$temp_dir/backups"

(cd "$SCRIPT_ROOT/betterdesk-server" && go build -o "$bin" .) \
    || fail "go build betterdesk-server failed"

run_cli() {
    "$bin" -db "$db" -key-file "$key_file" "$@"
}

query() {
    "$PYTHON_BIN" - "$db" "$1" "${2:-}" <<'PY'
import sqlite3, sys
db, query = sys.argv[1], sys.argv[2]
args = sys.argv[3:]
conn = sqlite3.connect(db)
row = conn.execute(query, (args[0],) if args else ()).fetchone()
conn.close()
print("" if row is None or row[0] is None else row[0])
PY
}

snapshot() {
    "$PYTHON_BIN" - "$db" <<'PY'
import hashlib, sqlite3, sys
conn = sqlite3.connect(sys.argv[1])
parts = []
for table in ("server_config", "server_settings"):
    for key, value in conn.execute(f"SELECT key, value FROM {table} ORDER BY key"):
        parts.append(f"{key}={value}")
conn.close()
print(hashlib.sha256("\n".join(parts).encode()).hexdigest())
PY
}

hash_file() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | cut -d' ' -f1
    else
        shasum -a 256 "$1" | cut -d' ' -f1
    fi
}

# The dry run migrates a fresh database, then reports without writing.
dry_out=$(run_cli -encrypt-config -dry-run) || fail "dry run failed: $dry_out"
[[ "$dry_out" == *'"dry_run":true'* ]] || fail "dry-run report: $dry_out"
[ -e "$master_key" ] && fail "dry run created master.key"

"$PYTHON_BIN" - "$db" <<'PY'
import sqlite3, sys
conn = sqlite3.connect(sys.argv[1])
conn.execute("INSERT INTO server_config (key, value) VALUES ('ldap.bind_password', 'bind-pw')")
conn.execute("INSERT INTO server_config (key, value) VALUES ('tracker.username', 'admin')")
conn.execute("INSERT INTO server_settings (key, value) VALUES ('mail.smtp', '{\"host\":\"smtp.example\",\"pass\":\"mail-pw\"}')")
conn.commit()
conn.close()
PY

before=$(snapshot)
run_cli -encrypt-config -dry-run >/dev/null || fail "second dry run failed"
[ "$(snapshot)" = "$before" ] || fail "dry run changed database values"
[ -e "$master_key" ] && fail "dry run created master.key"

enc_out=$(run_cli -encrypt-config -backup-dir "$backups") || fail "encrypt failed: $enc_out"
[[ "$enc_out" == *'"status":"ok"'* ]] || fail "encrypt report: $enc_out"
[[ "$enc_out" == *'"values":3'* ]] || fail "encrypt did not rewrite 3 values: $enc_out"
[ -f "$master_key" ] || fail "master.key was not created"

raw_ldap=$(query "SELECT value FROM server_config WHERE key = ?" "ldap.bind_password")
[[ "$raw_ldap" == enc:v1:* ]] || fail "ldap.bind_password is not sealed: $raw_ldap"
[[ "$raw_ldap" == *bind-pw* ]] && fail "ldap.bind_password leaked plaintext"
raw_smtp=$(query "SELECT value FROM server_settings WHERE key = ?" "mail.smtp")
[[ "$raw_smtp" == enc:v1:* ]] || fail "mail.smtp is not sealed: $raw_smtp"
[[ "$raw_smtp" == *mail-pw* ]] && fail "mail.smtp leaked plaintext"

mode=$(query "SELECT value FROM server_settings WHERE key = ?" "security.config_encryption")
[ "$mode" = "on" ] || fail "encryption mode is '$mode', expected on"
key_id=$(query "SELECT value FROM server_settings WHERE key = ?" "security.config_key_id")
[ -n "$key_id" ] || fail "active key id is missing"
[[ "$raw_ldap" == "enc:v1:$key_id:"* ]] || fail "ciphertext does not carry key id $key_id: $raw_ldap"

compgen -G "$backups/config-encryption-*.sqlite3" > /dev/null \
    || fail "no SQLite snapshot was created in the backup directory"

case "$(uname -s)" in
    MINGW*|MSYS*|CYGWIN*) ;;
    *)
        mode_bits=$(stat -c '%a' "$master_key")
        [ "$mode_bits" = "600" ] || fail "master.key mode is $mode_bits, expected 600"
        ;;
esac

# Fail closed: the key is required once the database records encrypted mode.
mv "$master_key" "$master_key.off"
if run_cli -decrypt-config -dry-run >/dev/null 2>&1; then
    fail "decrypt without master.key returned success"
fi
mv "$master_key.off" "$master_key"

before=$(snapshot)
run_cli -decrypt-config -dry-run >/dev/null || fail "dry-run decrypt failed"
[ "$(snapshot)" = "$before" ] || fail "dry-run decrypt changed database values"

dec_out=$(run_cli -decrypt-config -backup-dir "$backups") || fail "decrypt failed: $dec_out"
[[ "$dec_out" == *'"values":3'* ]] || fail "decrypt did not rewrite 3 values: $dec_out"
[ "$(query "SELECT value FROM server_config WHERE key = ?" "ldap.bind_password")" = "bind-pw" ] \
    || fail "plaintext was not restored"
[ "$(query "SELECT value FROM server_settings WHERE key = ?" "security.config_encryption")" = "off" ] \
    || fail "mode after decrypt is not off"
[ -z "$(query "SELECT value FROM server_settings WHERE key = ?" "security.config_key_id")" ] \
    || fail "key id was not cleared after decrypt"

# Rotation moves rows to a new key and persists it.
run_cli -encrypt-config -backup-dir "$backups" >/dev/null || fail "re-encrypt failed"
old_key_id=$(query "SELECT value FROM server_settings WHERE key = ?" "security.config_key_id")
old_master=$(hash_file "$master_key")
next_key=$("$PYTHON_BIN" -c 'import base64, os; print(base64.b64encode(os.urandom(32)).decode())')
rot_out=$(BETTERDESK_MASTER_KEY_NEXT="$next_key" run_cli -rotate-config-key -backup-dir "$backups") \
    || fail "rotate failed: $rot_out"
[[ "$rot_out" == *'"action":"rotate"'* ]] || fail "rotate report: $rot_out"
new_key_id=$(query "SELECT value FROM server_settings WHERE key = ?" "security.config_key_id")
[ -n "$new_key_id" ] || fail "rotated key id is missing"
[ "$new_key_id" != "$old_key_id" ] || fail "key id did not change after rotation"
raw_rotated=$(query "SELECT value FROM server_config WHERE key = ?" "ldap.bind_password")
[[ "$raw_rotated" == "enc:v1:$new_key_id:"* ]] || fail "value not sealed with the new key: $raw_rotated"
[ "$(hash_file "$master_key")" != "$old_master" ] \
    || fail "master.key was not replaced by rotation"

printf 'PASS: config encryption CLI tests\n'
