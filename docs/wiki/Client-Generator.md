# BetterDesk Agents (Client distribution)

The console page **BetterDesk Agents** (`/agents`; old `/generator` redirects
here) explains how to get **incoming-only** desktop agents. Production
BetterDesk servers (typically Linux) **do not compile** clients on the panel
host — the old in-panel “Client Generator” build UI was removed to avoid
confusion.

Signed installers are built on GitHub in
[BetterDesk-Client](https://github.com/UNITRONIX/BetterDesk-Client)
(Windows x86 / Windows ARM, Linux for typical distributions, macOS). The
console **imports** a verified release, caches it under the instance data
directory, and **serves download links**. End users open a public hub or
portal page — downloading does not trigger a build.

Appearance (logo, colors) is **not** baked into installers. The desktop
client loads branding at runtime from the Console **Client Branding API**.

---

## Preconfigured Windows QuickSupport

### Prepare named packages from the console

In **BetterDesk Agents → Import for this server**, enter the suffix after
`BetterDesk -` and select **Prepare packages**. The suffix is optional
and limited to 30 characters. The console queues one build and returns a
download page for the Windows, Linux and macOS installers and portable
packages. All six OS and architecture pairs use the same name and profile.
The public `/portal` continues to use the
imported release stream. A named build uses the configured client-facing
ID, relay and API endpoints of the instance that requested it.

For an OCI test console, enable the existing embedded provider and have it
run the build in GitHub Actions. Pass these values into the `console` service.

```dotenv
BETTERDESK_CLIENT_GENERATOR_MODE=embedded
AGENT_BUILD_WORKER=on
BETTERDESK_CLIENT_GITHUB_ACTIONS=on
BETTERDESK_CLIENT_REPO=UNITRONIX/BetterDesk-Client
BETTERDESK_CLIENT_REF=feat/repair-agents
```

Set `BETTERDESK_CLIENT_REF` to the branch carrying the matching
`support-build.yml` workflow. Provide `BETTERDESK_GITHUB_TOKEN` to the
console with permission to dispatch the build and read its artifacts.
After the builder synchronizes the configured ref, the matching workflow
supplies all 12 named targets by default. If the branch advances between
synchronization and dispatch, synchronize the builder before retrying.
Remove a previous Windows-only `BETTERDESK_CLIENT_PROVIDER_TARGETS_JSON` or
`BETTERDESK_CLIENT_PROVIDER_TARGETS_FILE` override to use that default.
The profile signing public key in the GitHub repository variable
`BETTERDESK_EMBEDDED_SUPPORT_SIGNING_PUBLIC_KEY` must match this console's
signing key. Keep the signing seed in the console.

Initialize the builder for that instance through the authenticated
Generator admin API. After accepting the build terms, use
`POST /api/generator/module/accept-terms` followed by
`POST /api/generator/module/install`. Requests use the admin session and
CSRF token. With a synchronized client revision, the panel can queue
named package requests without asking operators to use GitHub.

### Build or publish a configured release manually

Build the **BetterDesk embedded Support build** workflow in BetterDesk-Client
with your signed incoming-only server profile. Use the public ID server,
relay, HTTPS client API and rendezvous public key for your instance.

Extract the EXE files from the `betterdesk-support-configured-windows-<generation_id>`
artifact and mount the directory read-only into the console. Set the
console environment variable `BETTERDESK_PORTAL_WINDOWS_QS_DIR` to that
absolute path inside the console container. Share the HTTPS `/portal` URL.

On Windows, the portal displays **Portable EXE** and **Installer EXE** from
that directory. Both use the embedded profile on first launch, including
after a browser renames the downloaded file. Device enrollment procedures
still apply. Store only the EXEs in the download directory and keep
signing keys in the build environment.

For GitHub distribution from your own BetterDesk-Client repository, run
**BetterDesk embedded Support build** with a signed profile, the workflow
commit as `client_commit`, and a tag such as `support-qs-v1.0.0`.
Set `approve-mode=both`, `verification-method=use-both-passwords`,
`allow-quick-support-password=Y` and `allow-logon-screen-password=N` in
`override-settings`. Set the repository
variable `BETTERDESK_EMBEDDED_SUPPORT_SIGNING_PUBLIC_KEY` to the profile's
public signing key. The Actions secret `BETTERDESK_SUPPORT_RELEASE_SIGNING_SEED`
signs the release manifest. Keep both signing seeds out of the repository.

On the console host, remove the test override for
`BETTERDESK_PORTAL_WINDOWS_QS_DIR` and configure:

```dotenv
BETTERDESK_SUPPORT_RELEASE_KIND=configured-windows
BETTERDESK_SUPPORT_RELEASE_REPO=your-organisation/BetterDesk-Client
BETTERDESK_SUPPORT_RELEASE_PUBLIC_KEY=<public key matching the release signing seed>
```

For a private repository, set `BETTERDESK_GITHUB_TOKEN` to a token with read
access to its contents. Recreate the console container with these settings.
**BetterDesk Agents → Import latest release** then imports the verified
`support-qs-v*` release into the instance cache and exposes both EXE variants
in `/portal`.

## Quick start (production — download-only)

1. Log in as **admin**.
2. Open **BetterDesk Agents** (`/agents`).
3. Click **Import latest release** (or download signed packages from
   BetterDesk-Client releases).
4. Share the public download / portal links with end users. On Windows, the
   download is a portable ZIP: extract the **entire archive** and run
   `betterdesk.exe` from the extracted folder. Do not copy the EXE out without
   its DLLs and `data/` directory.
5. On first start, the generic agent shows **Connect BetterDesk Support**. Enter
   the BetterDesk HTTPS address (local IP or public); it downloads the server
   public key and can show a pairing QR (`type: betterdesk-agent-pairing`). If
   the server uses a self-signed certificate, review the warning and choose
   **Accept self-signed certificate** only when you trust that server.
6. In **Główne → Pair agent** an operator with `enrollment.approve` enters the
   short one-time code (10 minutes, single use) and the server address. The QR
   scanner is still reachable from that dialog (**Scan agent QR**) for agents
   that display one.

The outbound HTTPS connection completes enrollment; no inbound port or
password is required on the agent side.

> **Client note:** the pairing form + QR producer lives in BetterDesk-Client.
> The panel scanner and `POST /api/agent-pairing/activate` are ready in this
> repository.

---

## Generic Support Agent releases

The `BetterDesk-Client` repository publishes generic permanent incoming-only
agents through the protected
`.github/workflows/betterdesk-support-generic-release.yml` workflow. The
generic release contains no server URL, organization data or enrollment
secret.

An administrator imports a signed release through the release API (the
**BetterDesk Agents** page calls the same endpoint). BetterDesk verifies the Ed25519
manifest signature, SHA-256 values, target metadata and absence of
`custom.txt`, then stores the verified files below the instance data
directory. Public download links serve the local cache, not GitHub
directly.

Environment:

```text
BETTERDESK_CLIENT_REPO=UNITRONIX/BetterDesk-Client
BETTERDESK_CLIENT_ALLOWED_REPOS=UNITRONIX/BetterDesk-Client
BETTERDESK_CLIENT_GENERATOR_MODE=download
# Optional: base64 Ed25519 public key matching the Actions signing secret
# BETTERDESK_SUPPORT_RELEASE_PUBLIC_KEY=
# dev | stable; defaults to UPDATE_GITHUB_BRANCH
# BETTERDESK_SUPPORT_RELEASE_CHANNEL=
AGENT_BUILD_WORKER=off
```

Import picks the newest non-draft release on the configured tag prefix. Prereleases
are skipped unless the console follows the development channel, so a dev build needs
`BETTERDESK_SUPPORT_RELEASE_CHANNEL=dev` (or `UPDATE_GITHUB_BRANCH=dev`) before
**Import latest release** can see `support-v*-dev.*`. Quick Support assembly is
additionally gated per release: the manifest must report
`quick_support.config_bootstrap`, otherwise the console answers
`release_quick_support_unsupported` and an older release cannot be substituted.

---

## Legacy / maintainer: embedded local builds

Local Flutter/Cargo compilation on the BetterDesk host is **optional and
developer-only**. It is not required for production.

To enable:

```text
BETTERDESK_CLIENT_GENERATOR_MODE=embedded
AGENT_BUILD_WORKER=on
BETTERDESK_CUSTOM_CLIENT_SIGNING_SEED=<base64 32-byte NaCl seed>
```

Then install the host toolchain (menu **B** in `betterdesk.sh`, or
`scripts/install-build-toolchain.sh` / `.ps1`) and sync BetterDesk-Client
source from the Generator module UI.

Builder data (embedded mode only) lives under:

```text
{dataDir}/modules/betterdesk-client-builder/
  state.json
  source/
  requests/
  outputs/
```

Embedded bundles embed a signed server profile at compile time (no
`custom.txt` in the delivered archive). That path still needs a full
platform matrix from a trusted provider for non-host targets.

Windows maintainer hosts:

```powershell
.\scripts\install-build-toolchain.ps1 -Install
.\scripts\install-build-toolchain.ps1 -VerifyOnly
```

---

## Connection defaults (branded / embedded profiles)

Defaults come from `/api/generator/defaults` (`keyService` + `clientConfigHost`):

- Server host / relay host
- HTTPS toggle + API port
- Server public key (`id_ed25519.pub`)

### Service and autostart

The bundle editor exposes two opt-in settings:

- **Install Support Agent service** — creates the platform service.
- **Start Support Agent automatically** — enables service/startup autostart.

Both are disabled by default.

---

## Security notes

- Prefer import + local cache + public links over host toolchain setup.
- Do not expose `agent-builds`, builder requests or Client source trees as
  static web directories.
- The signing seed (embedded mode) is secret and must be readable only by
  the console service.
