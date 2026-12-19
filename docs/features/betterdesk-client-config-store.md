# BetterDesk Client Config Store (read contract)

How a BetterDesk helpdesk client finds and verifies its connection config
after installation. The server side that produces the payload is documented in
[hybrid-client-builds.md](hybrid-client-builds.md); this file is the contract
the client repository (BetterDesk-Client, Rust/Flutter) implements.

## 1. Payload format

The stored value is the ASCII base64 payload produced by the server's
`GenerateClientConfig`:

```text
base64( [64-byte Ed25519 signature][canonical JSON config] )
```

The canonical JSON is key-sorted with no insignificant whitespace and carries
`schema_version: 1` plus the public connection fields (`server_url`,
`api_url`, optional `relay_url` / `rendezvous_server`, `key_id`,
`server_public_key`, optional `client_release`, `token_epoch`, optional
`update_public_key`, `generated_at`, `incoming_only`).

Verification on read:

1. Split the decoded payload into the first 64 bytes (signature) and the rest
   (canonical JSON).
2. Verify the signature with the server public key pinned in the binary (or
   the `server_public_key` from a previously trusted config, per the existing
   `custom.txt` key-pinning rules).
3. Parse the JSON and honour `schema_version`; reject unknown majors.
4. Treat `token_epoch` as the epoch the config was generated under: tokens
   issued by the server before a later epoch bump are dead, so a stale epoch
   means re-enrollment, not a local error.
5. `incoming_only: true` means the client is helpdesk-incoming only and must
   not be armed as an outgoing agent from this config.

## 2. Platform stores

The installer helper (`setup.ps1` / `setup.sh`, embedded in every package and
shipped standalone under `betterdesk-server/clientbuild/scripts/`) moves the
payload out of the plaintext file into the platform secret store and deletes
the plaintext copy.

### Windows

- Store: registry key `HKCU\Software\BetterDesk\Client\config`
- Value: `config_enc`, type `REG_BINARY`
- Content: DPAPI `ProtectedData.Protect(payloadBytes, $null, CurrentUser)`
  over the UTF-8 bytes of the base64 payload.
- Read: `ProtectedData.Unprotect` in the same user context. Per-user scope:
  another Windows user on the same machine cannot read it.

### Linux

- Store: libsecret / Secret Service item
- Attributes: `service=betterdesk`, `account=config`, label
  "BetterDesk client configuration"
- Read: `secret-tool lookup service betterdesk account config` (or the
  equivalent libsecret call from the client).
- Requirement: `secret-tool` present at install time; the helper exits with
  code 2 (`keyring_unavailable`) when it is missing.

### macOS

- Store: keychain generic password
- Attributes: service (`-s`) `BetterDeskClient`, account (`-a`) the current
  user, label "BetterDesk client configuration"
- Read: `security find-generic-password -s BetterDeskClient -a "$USER" -w`
  (or the Security framework equivalent).

## 3. Fallback when no secret store exists

deb `postinst` and rpm `%post` run the helper best-effort (`|| true`). If the
keyring was unavailable, `config.b64` remains at `/opt/betterdesk/helpdesk/config.b64`
(Linux layout) and the client migrates it into the secret store on first run,
then deletes the plaintext file. The same first-run migration covers Windows
install trees where `setup.ps1` was never executed.

Rules for the migration path:

- Never write the payload anywhere else; the plaintext file is transient.
- Delete the file after a successful store write.
- If neither store nor migration succeeds, fail loudly at startup rather than
  running unconfigured.

## 4. What must never happen

- No plaintext secrets in the config payload — it carries public information
  only; company binding happens through the enrollment download-token link.
- The config file must never sit next to the helpdesk (server) binary; it is
  a client-install artifact.
- The private server key is never distributed; clients verify with the public
  key pinned in the binary.