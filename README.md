# BetterDesk

<div align="center">

<img src="docs/assets/readme/hero-banner.png" alt="BetterDesk — Your own remote desktop server" width="100%">

<br>

![License](https://img.shields.io/badge/license-AGPL--3.0-blue.svg)
![Go](https://img.shields.io/badge/Go-1.25+-00ADD8.svg)
![Node.js](https://img.shields.io/badge/Node.js-22+-339933.svg)
![Version](https://img.shields.io/badge/version-3.6.101-brightgreen.svg)
![RustDesk](https://img.shields.io/badge/RustDesk-compatible-a3e635.svg)

[![Sponsor](https://img.shields.io/badge/GitHub-Sponsor-181717?logo=github&logoColor=white&style=flat)](https://github.com/sponsors/UNITRONIX)
[![Buy Me a Coffee](https://img.shields.io/badge/Buy%20me%20a%20coffee-%23FFDD00?logo=buy-me-a-coffee&logoColor=black&style=flat)](https://buymeacoffee.com/unitronix)
[![Discord](https://img.shields.io/badge/Discord-Join%20us-5865F2?logo=discord&logoColor=white&style=flat)](https://discord.gg/MPp9hyyG97)

</div>

> **Official BetterDesk repository.** This is the original project by [@UNITRONIX](https://github.com/UNITRONIX):
> [`github.com/UNITRONIX/BetterDesk`](https://github.com/UNITRONIX/BetterDesk).
> Prefer this repo, its releases, and GHCR images (`ghcr.io/unitronix/betterdesk`).
> Other similarly named projects are not this product.
>
> **Official websites:** [betterdesk.eu](https://betterdesk.eu) · [betterdesk.pl](https://betterdesk.pl) · [betterdesk.com.pl](https://betterdesk.com.pl)

BetterDesk is a **self-hosted RustDesk-compatible server in Go** (one binary instead of `hbbs` + `hbbr`) **plus a Node.js web console** for devices, users, updates, and browser remote.

Your data stays on **your** server — the project does not run vendor analytics ([PRIVACY.md](PRIVACY.md)).

[Website](https://betterdesk.eu) · [Wiki](https://github.com/UNITRONIX/BetterDesk/wiki) · [Privacy](PRIVACY.md) · [Sponsors](SPONSORS.md) · [Changelog](CHANGELOG.md) · [Discord](https://discord.gg/MPp9hyyG97)

**Jump to:** [Why BetterDesk](#why-betterdesk) · [Quick start](#quick-start) · [Documentation](#documentation) · [Project layout](#project-layout) · [Screenshots](#web-console-preview) · [Contributing](#contributing) · [Support](#support)

---

## Why BetterDesk

### Self-hosted & private

<img src="docs/assets/readme/feature-self-hosted.png" alt="Your data stays on your server" width="100%">

Run the server yourself — no seat licences and no vendor cloud analytics. Your data stays on your infrastructure.

### Web console

<img src="docs/assets/readme/feature-web-console.png" alt="Manage your fleet in the browser" width="100%">

Manage devices, users, policies, and panel updates in the browser on port `:5000`.

### Remote support you control

<img src="docs/assets/readme/feature-remote-support.png" alt="Remote support you control" width="100%">

Web Remote in the browser, stock RustDesk clients, and Support Agents from BetterDesk-Client.

### Deploy in minutes

<img src="docs/assets/readme/feature-easy-deploy.png" alt="Deploy in minutes" width="100%">

Linux/Windows installers or one Docker all-in-one container.

More detail: [Web Console](https://github.com/UNITRONIX/BetterDesk/wiki/Web-Console) · [Web Remote](https://github.com/UNITRONIX/BetterDesk/wiki/Web-Remote) · [Client setup](https://github.com/UNITRONIX/BetterDesk/wiki/Client-Setup).

---

<div align="center">

### Honorary supporter

<a href="https://insolve.pl">
  <img src="docs/assets/insolve-logo.png" alt="INSOLVE — Honorary Supporter" width="200">
</a>

[INSOLVE](https://insolve.pl) — see [SPONSORS.md](SPONSORS.md) for everyone who backs the project.

</div>

---

> **Alpha desktop apps:** Tauri MGMT / Agent clients are not for production. Use the **web console** and a normal **RustDesk** client. Details: [Alpha notice](https://github.com/UNITRONIX/BetterDesk/wiki/Alpha-Software-Notice).

> **AI-assisted development:** BetterDesk is created and maintained with the assistance of artificial intelligence tools.

---

## Quick start

**Requirements:** Linux or Windows. Native builds use the Go version specified in `betterdesk-server/go.mod` and Node.js 22+. Docker is optional.

### Linux — remote installer

Install without manually cloning the repository. The command below downloads the complete script over HTTPS, checks its Bash syntax, then opens the standard installer. Native mode downloads the source automatically; Docker mode uses the official prebuilt image. You can choose installation, repair and configuration through the native manager; Docker also installs the `betterdesk-docker` management script.

**Development channel (`dev`):** the corrected installer is available on this branch; it reaches `main` through the normal stable release process.

```bash
(tmp=$(mktemp) && trap 'rm -f "$tmp"' EXIT && curl --proto '=https' --tlsv1.2 -fsSL --connect-timeout 15 --max-time 120 https://raw.githubusercontent.com/UNITRONIX/BetterDesk/dev/install.sh -o "$tmp" && bash -n "$tmp" && sudo bash "$tmp" --branch dev)
```

The installer pins downloaded components to one GitHub commit. It trusts the selected BetterDesk repository; the syntax check is not a signature verification. Existing Docker configuration is preserved. Unattended operation requires an explicit `--auto` (add `--native` or `--docker` to select the mode).

For stable releases, use `main` in both the download URL and `--branch main`. Do not use the development channel for production unless you accept unreleased changes.

**Security:** the administrator panel binds to loopback by default. Access it locally, through a VPN/reverse proxy restricted to operators, or an SSH tunnel such as `ssh -L 5000:127.0.0.1:5000 user@your-server`. Public client API endpoints need TLS; `--domain HOST --acme-email EMAIL` exposes only `/api` through Traefik, not the administrator panel.

### Linux — manual checkout

```bash
git clone https://github.com/UNITRONIX/BetterDesk.git
cd BetterDesk
sudo ./betterdesk.sh
```

Choose **1** for a new install, or `sudo ./betterdesk.sh --auto`.

### Docker

One container with everything inside (server + relay + web console) — the recommended setup:

```bash
curl -fsSL https://raw.githubusercontent.com/UNITRONIX/BetterDesk/main/docker/compose/docker-compose.quick.single.yml -o docker-compose.yml
docker compose pull && docker compose up -d
docker compose exec betterdesk betterdesk-show-admin-credentials
```

Open **http://127.0.0.1:5000** locally or through the SSH tunnel above (plain HTTP, not HTTPS). Do not publish the administrator panel to the internet.

Full Docker notes (including the legacy two-container layout): [Docker wiki](https://github.com/UNITRONIX/BetterDesk/wiki/Docker).

### Windows

Run `betterdesk.ps1` as Administrator — see the [Installation wiki](https://github.com/UNITRONIX/BetterDesk/wiki/Installation).

---

## Documentation

| Topic | Link |
|-------|------|
| Guides hub | **[GitHub Wiki](https://github.com/UNITRONIX/BetterDesk/wiki)** |
| Repository map | [Project structure](docs/architecture/PROJECT_STRUCTURE.md) |
| Install / Docker / clients | [Installation](https://github.com/UNITRONIX/BetterDesk/wiki/Installation) · [Docker](https://github.com/UNITRONIX/BetterDesk/wiki/Docker) · [Client setup](https://github.com/UNITRONIX/BetterDesk/wiki/Client-Setup) |
| Config, TLS, updates | [Configuration](https://github.com/UNITRONIX/BetterDesk/wiki/Configuration) · [TLS](https://github.com/UNITRONIX/BetterDesk/wiki/TLS-SSL) · [Panel updates](https://github.com/UNITRONIX/BetterDesk/wiki/Panel-Updates) |
| Console & remote | [Web Console](https://github.com/UNITRONIX/BetterDesk/wiki/Web-Console) · [Web Remote](https://github.com/UNITRONIX/BetterDesk/wiki/Web-Remote) · [UX 3.5](https://github.com/UNITRONIX/BetterDesk/wiki/UX-3.5) |
| Ports & production components | [Home — Ports](https://github.com/UNITRONIX/BetterDesk/wiki#ports-short) · [What to run](https://github.com/UNITRONIX/BetterDesk/wiki#what-to-run-in-production) |
| Ops | [Monitoring](https://github.com/UNITRONIX/BetterDesk/wiki/Monitoring) · [Unattended & WoL](https://github.com/UNITRONIX/BetterDesk/wiki/Unattended-and-WoL) · [Troubleshooting](https://github.com/UNITRONIX/BetterDesk/wiki/Troubleshooting) · [FAQ](https://github.com/UNITRONIX/BetterDesk/wiki/FAQ) |
| Privacy / license | [PRIVACY.md](PRIVACY.md) · [Licensing](https://github.com/UNITRONIX/BetterDesk/wiki/Licensing) |
| Developers | [docs/](docs/) · [API](https://github.com/UNITRONIX/BetterDesk/wiki/API-Reference) · [CDAP](https://github.com/UNITRONIX/BetterDesk/wiki/CDAP) · [Contributing](docs/development/CONTRIBUTING.md) |

Wiki source in-repo: [`docs/wiki/`](docs/wiki/) (sync with `scripts/sync-wiki.ps1` / `.sh`).

---

## Project layout

| Path | Role |
|------|------|
| `betterdesk-server/` | Go signal, relay, REST API, CDAP |
| `web-nodejs/` | Admin console (EJS + vanilla JS, 27 locales) |
| `sdks/` / `bridges/` | CDAP SDKs and reference Modbus/SNMP/REST bridges |
| `remote-gateway/` | Guacamole gateway packaging and manifests |
| `docker/` | Images, entrypoints, and prebuilt Compose profiles |
| `docs/` | Guides, architecture, security notes, wiki source |
| `contrib/` | Community packaging (FreeBSD rc.d) |
| repo root | Installers, source-build Compose, `VERSION` |

Full map: [docs/architecture/PROJECT_STRUCTURE.md](docs/architecture/PROJECT_STRUCTURE.md).

---

## Web console preview

Current UX 3.5 dark theme (English, fictional demo devices):

<table>
  <tr>
    <td><img src="screenshots/generated/login-dark.png" alt="BetterDesk web console login" width="100%"></td>
    <td><img src="screenshots/generated/dashboard-dark.png" alt="BetterDesk web console dashboard" width="100%"></td>
  </tr>
  <tr>
    <td align="center">Login</td>
    <td align="center">Dashboard</td>
  </tr>
  <tr>
    <td><img src="screenshots/generated/devices-list-dark.png" alt="BetterDesk devices list" width="100%"></td>
    <td><img src="screenshots/generated/remote-dark.png" alt="BetterDesk remote desktop" width="100%"></td>
  </tr>
  <tr>
    <td align="center">Devices</td>
    <td align="center">Remote Desktop</td>
  </tr>
  <tr>
    <td colspan="2"><img src="screenshots/generated/settings-updates-dark.png" alt="BetterDesk settings updates" width="100%"></td>
  </tr>
  <tr>
    <td colspan="2" align="center">Settings → Updates</td>
  </tr>
</table>

Full tour: [Web Console wiki](https://github.com/UNITRONIX/BetterDesk/wiki/Web-Console).

---

## Contributing

Diagnostics → [issue](https://github.com/UNITRONIX/BetterDesk/issues) → fork / PR. See [docs/development/CONTRIBUTING.md](docs/development/CONTRIBUTING.md).

---

## Credits

### Console redesign — UX 3.6 inspiration

Parts of the current UX 3.5 Devices experience (list-first layout / rail) were inspired by the community redesign from
**[Linus Rath (@rathlinus)](https://github.com/rathlinus)**
([issue #493](https://github.com/UNITRONIX/BetterDesk/issues/493), [PR #495](https://github.com/UNITRONIX/BetterDesk/pull/495)).
The former UX 3.6 beta shell is retired — see [UX 3.5 wiki](https://github.com/UNITRONIX/BetterDesk/wiki/UX-3.5).

Design credit: [docs/development/CONTRIBUTOR-ATTRIBUTIONS.md](docs/development/CONTRIBUTOR-ATTRIBUTIONS.md).

---

## License

[AGPL-3.0](LICENSE). Optional Commercial Grant for eligible sponsors — [docs/COMMERCIAL-GRANT.md](docs/COMMERCIAL-GRANT.md).

---

## Support

- [Discord](https://discord.gg/MPp9hyyG97)
- [GitHub Issues](https://github.com/UNITRONIX/BetterDesk/issues)
- [Discussions](https://github.com/UNITRONIX/BetterDesk/discussions)
