# Encrypted configuration at rest

BetterDesk stores runtime configuration and secrets in the primary database
(`db_v2.sqlite3` or PostgreSQL) in the `server_config` and `server_settings`
tables. Encrypted configuration mode seals those values with AES-256-GCM so a
database copy, backup or dump does not expose credentials on its own.

Encryption is opt-in and reversible. Rows written before the mode is enabled
stay plaintext and keep working; reads accept mixed plaintext/ciphertext rows.

## What is sealed

- Every non-empty value in `server_config` (except control keys).
- Every non-empty value in `server_settings` (except control keys).

The control keys `security.config_encryption` (mode) and
`security.config_key_id` (active key) are always plaintext because the server
must read them before a master key is available.

## What is not sealed (v1)

- `.env` — the installer's foundation; it is never rewritten by this feature.
  Keep it protected with filesystem permissions.
- Panel session payloads (`panel_sessions.session_json`), TOTP secrets
  (`users.totp_secret`) and invitation tokens (`org_invitations.token`).
- The Node.js console `settings` table beyond SMTP; `settings.smtp_config`
  stays plaintext in v1 (the Go server's `server_settings` are sealed).
- Values written directly to SQLite by legacy tooling that bypasses the Go
  server (they remain plaintext rows until the next encrypt run).

## Wire format

```
enc:v1:<key-id>:<nonce base64url>:<ciphertext base64url>
```

- Cipher: AES-256-GCM, random 96-bit nonce per write.
- AAD binds the ciphertext to the table and key:
  `betterdesk:server_config:<key>` or `betterdesk:server_settings:<key>`.
  Copying an envelope to another key re-wraps it as opaque text instead of
  accepting it as valid ciphertext for that key.
- `key-id` is the first 8 hex characters of SHA-256(master key).

## Master key

The master key is resolved in this order:

1. `BETTERDESK_MASTER_KEY` (base64, base64url, 64 hex, or raw 32 bytes).
2. `master.key` beside the server key file (`-key-file` directory; on native
   installs `$RUSTDESK_PATH/master.key`).

`master.key` is created with mode 0600 by the first `-encrypt-config` run and
is never regenerated automatically. **Back it up together with the database.**
Without the key, sealed values cannot be recovered.

Related environment variables:

| Variable | Purpose |
| --- | --- |
| `BETTERDESK_MASTER_KEY` | Use this key instead of `master.key` |
| `BETTERDESK_MASTER_KEY_PREVIOUS` | Accept old ciphertext during a rotation |
| `BETTERDESK_MASTER_KEY_NEXT` | New key for `-rotate-config-key` |

Startup fails closed: if the database says the configuration is encrypted
(mode `on` or a key id is recorded) but no usable master key is found, the
server refuses to start instead of serving broken configuration.

## Go server commands

```sh
betterdesk-server -db <path-or-postgres-uri> -key-file <keydir>/id_ed25519 \
  -encrypt-config [-dry-run] [-backup-dir <dir>]

betterdesk-server ... -decrypt-config [-dry-run] [-backup-dir <dir>]

BETTERDESK_MASTER_KEY_NEXT=<new-key> \
  betterdesk-server ... -rotate-config-key [-dry-run] [-backup-dir <dir>]
```

Each command prints one JSON line (action, mode, key id, values rewritten,
backup path, notes). Dry runs never change bytes and never create
`master.key`.

`-backup-dir` snapshots SQLite with `VACUUM INTO` before rewriting; for
PostgreSQL the report says to use `pg_dump`.

Migration markers are recorded in `betterdesk_migrations`:
`config_encryption_v1:<key-id>` and `config_decryption_v1`.

## Installer and manager

All managers run dry-run first, create a backup (database, `.env`,
`master.key` when it already exists), stop services, rewrite, restart and
verify an admin login.

- Native Linux/macOS: `./betterdesk.sh --encrypt-config` /
  `--decrypt-config`, or Repair → Encrypted configuration.
- Windows: `.\betterdesk.ps1 -EncryptConfig` / `-DecryptConfig`, or
  Repair → Encrypted configuration.
- Docker: `./betterdesk-docker.sh --encrypt-config` / `--decrypt-config`, or
  Repair → Encrypted configuration. The manager stops the server container,
  runs a one-shot container from the same image and data volume, and starts
  the server again.

Login verification uses `BETTERDESK_VERIFY_PASSWORD` when set; otherwise the
manager prompts (Enter skips verification).

## Rotation

1. Generate a new key and export it as `BETTERDESK_MASTER_KEY_NEXT`.
2. Run `-rotate-config-key` (dry run first). If the current key comes from
   `BETTERDESK_MASTER_KEY`, update that variable to the new key and restart;
   if it comes from `master.key`, the file is replaced atomically.
3. Keep the old key in `BETTERDESK_MASTER_KEY_PREVIOUS` until the new key is
   confirmed everywhere.
4. Remove the previous-key variable once all rows report the new key id.

`-rotate-config-key` does not rotate `jwt_secret`; rotating that value
separately invalidates existing sessions and must be a conscious migration.

## Rollback

Run `-decrypt-config`. It rewrites all rows as plaintext, sets the mode to
`off`, deletes the key id and records `config_decryption_v1`. Keep
`master.key` afterwards: encrypted backups still need it.

## Troubleshooting

| Symptom | Cause / action |
| --- | --- |
| `configuration is encrypted ... but no usable master key` | Restore `master.key` or set `BETTERDESK_MASTER_KEY`; do not delete rows |
| `configuration was encrypted with key ...` | Load the matching key (set `BETTERDESK_MASTER_KEY_PREVIOUS` or rotate deliberately) |
| Dry run fails with `no master key` on a fresh install | Expected until the real run generates `master.key`; the dry run reports `generated-on-run` |
| Admin login not verified | Check the console admin password and service logs; encryption succeeded if the command printed `ok` |

## PostgreSQL

The same commands work with a `postgres://` DSN. Take the pre-change backup
with `pg_dump`; `-backup-dir` only snapshots SQLite. Keep the DSN in the
service environment, not on a command line.

## Backups

Every database backup taken while encryption is enabled must include
`master.key` (or the exported `BETTERDESK_MASTER_KEY`). The installer keeps a
copy in each `config-encryption_*` backup directory.
