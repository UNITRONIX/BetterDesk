# Hybrid Client Builds (BetterDesk Next 4.0, package 5)

Server-side assembly of BetterDesk helpdesk client installers. One cached set
of base binaries serves every company: packages differ only in the signed
connection config baked into them, never in the binary itself. Clients
update from this server, and a leaked client token is revoked server-wide by
bumping a token epoch instead of reissuing anything per device.

Everything below lives in the Go server (`betterdesk-server/clientbuild/`) and
is exposed to operators through the admin console page `/client-builds`
(Node console) which proxies `/api/panel/client-builds/*`.

## 1. Base binary source and verification

Base binaries are pulled once per upstream release from the client repository
(`UNITRONIX/BetterDesk-Client` on GitHub). No changes to the client repository
are required; the server consumes artifacts the release pipeline already
publishes.

For a release tag `vMAJOR.MINOR.PATCH` the sync requires three assets:

| Asset | Role |
| --- | --- |
| `stable.json` (or `dev.json`) | Appcast feed: per-artifact SHA256/size, Ed25519-signed |
| `stable.json.sig` | Feed signature: Ed25519 over the literal context `BetterDesk client update metadata v1\n` followed by the exact feed bytes (key ID `2026-ed25519-betterdesk-client`) |
| `betterdesk-desktop-manifest.json` | Desktop manifest: SHA256 of every desktop artifact |

Verification rules:

- The feed signature is checked against a pinned Ed25519 public key before any
  feed content is trusted. Default key: `gH5LBsX5/hCkH7Kt1dn4AUYX2mC0sVJjMIVa3Uq25eU=`.
- Every downloaded asset's SHA256 must match both the feed entry and the
  desktop manifest entry.
- Only stable tags matching `^v\d+\.\d+\.\d+$` are accepted; an empty tag
  request discovers the newest non-draft, non-prerelease `v*` release.
- Network access is restricted: HTTPS only, redirects limited to the GitHub
  host allowlist (`api.github.com`, `github.com`, `objects.githubusercontent.com`,
  `release-assets.githubusercontent.com`, `raw.githubusercontent.com`), max 3
  redirects, 2 GiB per asset, 4 MiB per metadata file, 8 MiB per JSON body.

Environment overrides (mirroring the client repository names so operators
rotate both sides together):

| Variable | Default |
| --- | --- |
| `BETTERDESK_CLIENT_RELEASE_REPO` | `UNITRONIX/BetterDesk-Client` |
| `BETTERDESK_CLIENT_RELEASE_PUBLIC_KEY` | the pinned key above |
| `BETTERDESK_CLIENT_RELEASE_CHANNEL` | `stable` |

**Documented limitation:** `tar.gz` portable assets sit outside the upstream
signed feed patterns; they are covered only by the (unsigned) desktop
manifest SHA256 and are reported with `signed: false`.

## 2. Cache layout and registry

`DataDir` is the directory holding the server key file. Layout:

```text
<DataDir>/clientbuild/
  base/<tag>/            extracted base binaries + .sync.json marker
  packages/<version>/    assembled installers (+ .sha256 sidecars)
  publish/               current pointer + <version>.json signed manifests
```

The `client_builds` table (migration `next_client_builds_v1`, SQLite and
PostgreSQL) is the registry for both stages: `kind` is `base` or `package`,
`status` is `cached`, `published` or `revoked`. A `.sync.json` marker makes a
repeat sync of the same tag a no-op unless `force` is set.

## 3. Connection config contract

`GenerateClientConfig` builds the connection config, canonicalises it
(key-sorted JSON, no insignificant whitespace) and signs it with the server
key. The result is:

```json
{
  "schema_version": 1,
  "key_id": "...",
  "server_public_key": "...",
  "update_public_key": "...",
  "signed": "base64([64-byte Ed25519 signature][canonical JSON])",
  "config": {
    "schema_version": 1,
    "server_url": "...",
    "api_url": "...",
    "relay_url": "...",
    "rendezvous_server": "...",
    "key_id": "...",
    "server_public_key": "...",
    "client_release": "...",
    "token_epoch": 0,
    "update_public_key": "...",
    "generated_at": "...",
    "incoming_only": true
  }
}
```

The signed payload has the same NaCl combined shape clients already accept in
`custom.txt`. The config carries public information only — no secrets, no
company data (company binding happens through the package 4 download-token
link). `token_epoch` stamps the epoch current at generation time so a client
knows which tokens were valid when it enrolled.

When the panel sends no explicit `config`, the server derives it from
`HELPDESK_CLIENT_API_URL` (server URL + API URL, `incoming_only: true`). With
neither set, the packages request answers `400` instead of baking a blank URL.

The client-side read contract (DPAPI / libsecret / macOS keychain) is
documented in [betterdesk-client-config-store.md](betterdesk-client-config-store.md).

## 4. Packaging

Targets are `{os, arch, format}` triples:

| OS | Architectures | Formats |
| --- | --- | --- |
| windows | x86_64, aarch64 | msi, zip |
| linux | x86_64, aarch64 | deb, rpm, arch, portable |
| macos | x86_64, aarch64 | portable |

Every installer is assembled from the cached **portable** base tree of the
same OS/arch (installers and DMGs cannot be unpacked without executing them).
Each package stages `helpdesk/setup.sh` (or `setup.ps1` on Windows) plus
`helpdesk/config.b64` — the signed config payload. The embedded helper moves
the config into the platform secret store and deletes the plaintext copy
(deb `postinst` / rpm `%post` run it best-effort; without a keyring the client
migrates the bundled file on first run).

Toolchains, probed and reported in the panel: `wixl` (MSI), `dpkg-deb` (deb),
`rpmbuild` (rpm), `zstd` (arch). A missing toolchain is a per-target failure
(`toolchain_missing`), never a request-level error. `scripts/setup.ps1` and
`scripts/setup.sh` under `clientbuild/` are the operator-facing standalone
copies of the embedded helpers.

Artifact naming: `BetterDesk_Helpdesk_<version>_<os>_<arch>_<format><ext>`
with extensions `.msi`, `.zip`, `.deb`, `.rpm`, `.pkg.tar.zst`, `.tar.gz`.
The MSI carries a fixed upgrade code so rebuilt MSIs upgrade in place. Package
metadata: name `betterdesk-helpdesk`, title "BetterDesk Helpdesk Client",
license AGPL-3.0.

A config fingerprint (SHA256 of the canonical config without `generated_at`,
truncated) keys the package cache, so an unchanged config keeps its packages
across rebuilds.

## 5. Publishing and the client update surface

`PublishUpdate(version)` marks every cached package of that version as
published and writes a signed update manifest signed with the **instance
update key** (the key pair the clients pin for updates). The persisted
`signature` is base64 of `[64-byte signature][canonical manifest]`.

Clients consume the frozen public surface (see `docs/CONNECTION_PORTS.md`;
these paths are part of the client compatibility goldens):

- `GET /api/software` — `{version, manifest, signature, public_key}` once
  something is published, otherwise the historical empty object `{}`.
- `GET /api/software/client-download-link` — `{name, sha256, signature, url}`
  for one package; the signature context is domain-separated
  (`BetterDesk helpdesk package v1\n<version>\n<name>\n<sha256>`), and `url`
  resolves the absolute customer-panel download link via the company token.

Both routes are rate-limited (`brandingLimiter`) and publicly reachable by
design — they carry only signatures and hashes, no secrets.

## 6. Token epoch, bans and refresh

The server-wide client token epoch lives in `client_build_state`:

- `BumpClientTokenEpoch(bumpedBy, reason)` increments the epoch and bulk-revokes
  every active **system-issued** device token stamped with an older epoch.
- Token issuance stamps the current epoch automatically (`CreateDeviceToken`),
  so enrollment-issued tokens survive until the next bump.
- `ValidateToken` refuses a stale system-issued token even if a raced write
  left its status row `active`, so every admission chokepoint (managed
  enrollment, CDAP auth, device self-service, enrollment credentials) rejects
  it by delegation. Operator-issued (admin) tokens are never touched.
- Banning a peer bumps the epoch automatically (`peer_ban:<id>` as the
  bumper, ban reason as the reason).
- `POST /api/panel/client-builds/refresh-tokens` bumps it on demand
  (`operator_refresh`), with an audited reason
  (`audit.ActionClientTokenRefreshed`).

A bumped epoch means already-enrolled clients must re-enroll with a fresh
token; it is the response to a leaked client token or a stolen machine.

## 7. Panel API and console UI

Go API (admin listener, session auth):

| Route | Guard | Purpose |
| --- | --- | --- |
| `GET /api/panel/client-builds` | `device.view` | base releases, packages, token epoch, toolchain status, sync state, published update |
| `POST /api/panel/client-builds/sync` | `device.edit` | import one base release (body: `tag`, `force`) |
| `POST /api/panel/client-builds/packages` | `device.edit` | assemble installers (body: `version`, `tag`, `targets`, `config`) |
| `POST /api/panel/client-builds/publish` | `device.edit` | publish a version (body: `version`) |
| `POST /api/panel/client-builds/refresh-tokens` | `device.edit` | bump the token epoch (body: `reason`) |

Error semantics: `400` invalid tag / request / missing config, `404` no
packages for a version, `409` base release missing or not cached, `502`
GitHub or integrity failure, `503` manager or instance keys unavailable.

The Node console proxies the same paths (`web-nodejs/routes/client-builds.routes.js`,
panel access section `devices`) and renders the management page
`/client-builds` (`web-nodejs/views/client-builds.ejs`): published update,
token epoch, toolchain chips, base releases, package table with per-version
publish, sync bar, build form with target chips, and the refresh-tokens
action with confirmation.

## 8. Security notes

- Private key material (server key, instance keys) never leaves the process:
  no endpoint, log line or package carries it. Packages embed public keys and
  signatures only.
- The connection config contains no secrets; the plaintext `config.b64` exists
  only inside the install staging tree and is relocated into DPAPI/keyring and
  deleted by the setup helper during installation.
- Token plaintext is never returned by these APIs; only the epoch state and
  hashes cross the boundary.

## 9. Known deviations

- `ClassPanel` + `device.view`/`device.edit` guards instead of an admin-grade
  class, matching the company-groups precedent and the route manifest gates.
- Portable `tar.gz` base artifacts are not covered by the signed appcast feed
  (upstream feed patterns exclude them); SHA256 verification against the
  desktop manifest still applies.
- MSI packages do not carry a Windows Installer custom action; the bundled
  `setup.ps1` runs from the install tree (or manually), while deb/rpm run the
  helper from `postinst`/`%post` on a best-effort basis.
- The client-side keyring/DPAPI read path is implemented in the external
  client repository; the contract this server guarantees is documented in
  [betterdesk-client-config-store.md](betterdesk-client-config-store.md).