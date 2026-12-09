# Complete compatibility audit — RustDesk client 1.5.5 ↔ BetterDesk

**Date:** 2026-12-09  
**Scope:** Stock RustDesk desktop/mobile clients **1.5.5** against BetterDesk clean-room Go server + Node panel (not AGPL `rustdesk-server` binaries).  
**Upstream client:** [rustdesk/rustdesk 1.5.5](https://github.com/rustdesk/rustdesk/releases/tag/1.5.5) (published 2026-12-08)  
**Upstream OSS server:** [rustdesk/rustdesk-server 1.1.16](https://github.com/rustdesk/rustdesk-server/releases/tag/1.1.16) (still latest; no newer OSS server for this client bump)  
**Baseline:** [`RUSTDESK_1_5_4_COMPAT_AUDIT.md`](RUSTDESK_1_5_4_COMPAT_AUDIT.md) (1.5.4)  
**Method:** Release notes + PR review for wire/API/security; compare `1.5.4...1.5.5` (~18 commits, **0 `.proto` / `hbb_common` / rendezvous changes**). **No live stock GUI binaries in this pass** (lab remaining — see §6). Tracking: [#574](https://github.com/UNITRONIX/BetterDesk/issues/574).

**Overall verdict: Partial / production-viable with conditions** (same ops baseline as 1.5.4; no new Blocker from 1.5.5)

| Condition | Required |
|-----------|----------|
| Bootstrap | Every peer gets ID / relay (`host:port`) / API / key via deploy string, Network UI, Import, or Support `custom.txt` — **not** heartbeat policy or TestNat `ConfigUpdate` |
| Relay path | Prefer normal PunchHole → PunchHoleSent → RequestRelay; force-relay / AlwaysUseRelay still needs lab confirmation after #504 fix |
| Windows | Upgrade GUI + service together |

---

## 1. Executive risk matrix

| ID | Finding | Severity | Status |
|----|---------|----------|--------|
| R1 | No `.proto` / `hbb_common` / rendezvous drift vs 1.5.4 | **Info** | OK — no schema sync required |
| R2 | Pending-connection reject waits ~1s for the peer after existing `CloseReason` (`#17445`) | **Low** | Client-local TCP/WS drain; no new server fields |
| R3 | Clipboard: macOS file-url ownership check reverted (`#17476`); Windows file-only mode honored (`#17463`) | **Info** | Client-local; lab smoke |
| R4 | Portable service IPC authenticates before sending its token (`#17455`); Linux uinput revoked on logind session change (`#17483`) | **Info** | Host-local; not HBBS |
| R5 | New option keys: hide camera / terminal / TCP-tunnel menus (`#17442`); optional close-other-connections (`#17447`) | **n/a** stock path | White-label / local UI; not strategy allowlist |
| R6 | Locked strategy endpoint keys (1.5.3 `#16696`) | Unchanged | Tests still exclude them |
| R7 | `ConfigUpdate` still ignored on 1.5.x | Unchanged | Deploy-string bootstrap |
| R8 | Relay allowlist / force-relay (`#16858`, BetterDesk #504) | Unchanged since 1.5.3 | Code fixed; lab pending |
| R9 | Idle heartbeat option from 1.5.4 | Unchanged | Still client-local; not in allowlist |
| R10 | OSS `rustdesk-server` 1.1.16 | **OK / no action** | Reconfirmed latest; parity watch only |

---

## 2. Client 1.5.5 — BetterDesk support surface

| Area | Status | Notes |
|------|--------|-------|
| Proto / handshake | **OK** | Zero `.proto` file changes in `1.5.4...1.5.5` |
| Bootstrap / deploy / QR | **OK with docs** | Same 1.5.x rules; no deep-link change |
| RegisterPk / enrollment | **OK (code)** | No enrollment PR in this tag; lab pending |
| PunchHole / RequestRelay | **OK (code)** | No client rendezvous changes |
| `/api/heartbeat` | **OK** | Request shape unchanged |
| `/api/sysinfo` | **OK** | Same as 1.5.4 (no AB password upload) |
| Strategy allowlist | **OK** | Eight feature toggles; locked keys excluded; new hide-* keys not added |
| Session features | **Lab pending** | Clipboard fixes + slightly longer pending-reject drain on TCP/WS |

---

## 3. OSS `rustdesk-server` 1.1.16 — parity note

Still the latest OSS tag (published 2026-07-20). No new OSS server release accompanied client 1.5.5. Highlights already reviewed in the 1.5.3 / 1.5.4 passes remain current.

**BetterDesk product action:** none. Production uses clean-room `betterdesk-server`, not AGPL `hbbs`/`hbbr`. Client 1.5.5 is newer than the last OSS server release; wire coverage remains BetterDesk Go + prior 1.5.x proto sync.

| Wire / behaviour | OSS 1.1.16 | BetterDesk Go |
|------------------|------------|---------------|
| RegisterPk / PunchHole / RequestRelay | Upstream OSS | Implemented + enrollment modes |
| Relay UUID pairing | Upstream | Implemented + charset-safe UUID |
| Force-relay advertise | Peer/server dependent | `relayAdvertisedToTarget` (#504) |
| HTTP Client API (login/AB/heartbeat) | Pro-oriented; OSS limited | Full BetterDesk Client API |
| AGPL binaries in tree | n/a | **Never vendored** |

---

## 4. Support gaps decision (2026-12-09)

| Gap | Decision |
|-----|----------|
| Wire/API Blocker for 1.5.5 | **None** — docs + watch bump only |
| Hide camera / terminal / TCP-tunnel menu keys; close-other-connections | **Out of scope** (custom clients / local UI) |
| Add `api-idle-heartbeat-interval-seconds` to `rustDeskStrategyOptionKeys` | **Defer** — carried from 1.5.4; not required for support |
| Live stock GUI lab | **Pending** — Partial verdict until operator lab |

---

## 5. Operational guidance (1.5.5)

1. Same as 1.5.4: configure peers only via deploy string / Network UI / Import.
2. Keep relay `host:port`; avoid bare host / API port.
3. Optional: set `api-idle-heartbeat-interval-seconds` locally on metered clients (15–300); BetterDesk does not push it via strategy yet.
4. After upgrade, smoke remote + clipboard (post-auth) + files; retest AlwaysUseRelay if used.
5. Windows: upgrade GUI + service together.
6. No BetterDesk server change is required to move stock clients from 1.5.4 to 1.5.5.

---

## 6. Lab checklist (remaining — not executed in this pass)

Use stock RustDesk **1.5.5** binaries against a BetterDesk lab (`dev` image):

1. [ ] Two peers, correct deploy string (`relay` with `:21117`) — remote + file transfer  
2. [ ] Clipboard after accept; Windows file-only clipboard mode if used (`#17463`)  
3. [ ] AlwaysUseRelay / force-relay — confirm no silent RequestRelay drop  
4. [ ] Heartbeat / sysinfo; strategy toggles apply; locked keys never rewrite Network  
5. [ ] Upgrade 1.5.4 → 1.5.5 without server change  
6. [ ] Optional: reject a pending connection and confirm the controller receives the peer close (`#17445`)  

Checklist template: [`rustdesk-compat-checklist.md`](rustdesk-compat-checklist.md).

---

## 7. References

- Summary table: [`docs/RDCLIENT_VS_RUSTDESK_AUDIT.md`](../RDCLIENT_VS_RUSTDESK_AUDIT.md) (§ 1.5.5)  
- Watch manifest: [`config/rustdesk-upstream-watch.json`](../../config/rustdesk-upstream-watch.json)  
- Deploy guide: [`docs/setup/RUSTDESK_CLIENT_DEPLOYMENT.md`](../setup/RUSTDESK_CLIENT_DEPLOYMENT.md)  
- Upstream: [client 1.5.5](https://github.com/rustdesk/rustdesk/releases/tag/1.5.5), [OSS server 1.1.16](https://github.com/rustdesk/rustdesk-server/releases/tag/1.1.16)  
- Notable upstream PRs: [#17445](https://github.com/rustdesk/rustdesk/pull/17445), [#17442](https://github.com/rustdesk/rustdesk/pull/17442), [#17447](https://github.com/rustdesk/rustdesk/pull/17447), [#17463](https://github.com/rustdesk/rustdesk/pull/17463), [#17476](https://github.com/rustdesk/rustdesk/pull/17476)  
- Code anchors: `betterdesk-server/api/client_api_handlers.go`, `api/client_strategy_policy_test.go`, `web-nodejs/routes/rustdesk-api.routes.js`  
