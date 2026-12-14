# Quick wins — before and after measurements

Date: 2026-12-10, branch `dev`, version 3.6.36.

This document contains the **measured** numbers for the changes from the "6 changes, each with a number" plan.
Everything below comes from real runs, not from estimates. Methodology and
how to reproduce the measurements: [scripts/perf/README.md](../../scripts/perf/README.md).

## Methodology

| What | How |
|---|---|
| Baseline | clean worktree at commit `8a68b943` (`git worktree add`), the same benchmarks |
| "After" | working tree with these changes |
| Hardware | AMD Ryzen 9 5950X, 32 threads, 32 GB, Windows |
| Repetitions | `-count 3`, reported median |
| Data | `scripts/perf/results/baseline.json`, `scripts/perf/results/after-a1-a4.json` |

Two measurement traps that had to be removed for the numbers to be fair:

1. **Go's `http.Client` adds `Accept-Encoding: gzip` by default.** After
   compression was added, the API benchmarks started measuring the compressor instead of the
   handler path. The harness now forces `Accept-Encoding: identity`, and the compressed
   path has its own benchmark (`BenchmarkListPeersCompressed`).
2. **A dummy `net.Conn` that did not copy** gave a 68 ns result for a 1 MB write, because
   `net.Buffers.WriteTo` had nothing to copy. The benchmark now writes to
   a destination buffer, like a real socket.

## Results

### A2 — compression (the biggest gain at the lowest risk)

Real files from `web-nodejs/public`, gzip level `Fastest`:

| File | Uncompressed | Gzip | Ratio |
|---|---:|---:|---:|
| `protos-static.js` | 1 922 850 B | 219 975 B | **8.7×** |
| `devices.js` | 188 040 B | 43 972 B | **4.3×** |
| `app.js` | 10 562 B | 3 284 B | 3.2× |
| `utils.js` | 14 560 B | 5 248 B | 2.8× |
| `main.css` | 57 096 B | 10 775 B | 5.3× |
| **Total** | **2 193 108 B** | **283 254 B** | **7.7×** |

Before the change **neither** of the two processes compressed anything: `package.json` had no
`compression` package, and Go had no `Content-Encoding`. All that transfer went
raw on every first visit to the panel.

#### Verification on the live host (`betterdesk-test`)

After deployment, measured on the production server:

| Resource | Uncompressed | Gzip | Ratio |
|---|---:|---:|---:|
| `/devices` (HTML) | 283 929 B | **78 650 B** | **3.6×** |
| `/users` (HTML) | 279 780 B | **78 336 B** | **3.6×** |
| `/js/rdclient/generated/protos-static.js` | 1 922 850 B | **212 112 B** | **9.1×** |
| `/js/devices.js` | 188 040 B | 42 479 B | 4.4× |
| `/css/main.css` | 57 096 B | 10 606 B | 5.4× |
| `/api/peers` (JSON) | 48 802 B | **10 115 B** | **4.8×** |

Small responses (`/health`, short JSONs) stay identity — the threshold is 1 KB.

#### What this change taught us — and why it settled on a library

The first version of the middleware was hand-written and **blew up page rendering
in production**: `ERR_HTTP_HEADERS_SENT` from `res.send()`, every logged-in page
failed, although static files worked. Four approaches, each broken in a different way:

1. **a gzip stream from the first `write` above the threshold** — it sent headers before
   `res.send()`, so every route attempting a second send threw an exception
   (that was the production outage);
2. **buffering until `end()`** — express calls `writeHead` from `send()` earlier, so
   `Content-Encoding` could no longer be added and HTML went raw (283 929 B with no
   encoding);
3. **deferring `writeHead`** — it produced a corrupt header block
   (`Parse Error: Expected HTTP/`);
4. **deciding only in `writeHead`** — express 4 does not call it for views, so
   the header announced gzip over an uncompressed body.

Conclusion: the response lifecycle in Node/express has too many implicit paths
to reimplement it in middleware. The layer is now a thin policy over
`compression@1.8.2` (MIT, 48 KB, a package documented by express) — it only
picks the content types and the size threshold.

The cost on the response side depends on the body size: a large response is
compressed in place, without copying into a buffer. A side effect measured and
fixed along the way: the first middleware version kept the body twice, which
raised `/api/panels/catalog` allocations from 18 KB to 75 KB. After the fix it returned to
18 938 B (+0.8 % vs the baseline).

### A3 — N+1 in the device list

`node scripts/perf/device-list-groups.js 500` — 500 devices, 2 groups each:

| Path | Time | SQL queries |
|---|---:|---:|
| one query per device (before) | 43.29 ms | 500 |
| one query per page (after) | 2.05 ms | 3 |

**21× faster, 167× fewer queries.** This is not a microbenchmark: it measures exactly the
loop that was in `routes/devices.routes.js`, against a real SQLite database.

An ordinary Go benchmark would not show this change — `GET /api/peers` does not call
`getDeviceGroupsForPeer`, because groups are the console's domain. That is why A3 has its own
measurement in Node.

### A4 — buffer pool in the relay

`BenchmarkCopyWithPool` vs `BenchmarkCopyPlain`, 1 MiB of data, 200 iterations:

| | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| `io.Copy` (before) | 20 265 | 32 776 | 2 |
| pool (after) | 14 128 | **196** | **1** |

**30 % faster and 167× fewer bytes per session.** A constant saving: 32 KiB less garbage
per session in every direction.

Frame write (`BenchmarkWriteRawBytesMax`, after removing the full-frame copy):

| Size | ns/op before | ns/op after | B/op before | B/op after |
|---|---:|---:|---:|---:|
| 64 KB | 9 848 | **1 050** | 73 732 | **75** |
| 1 MB | 153 502 | **36 962** | 1 056 783 | **75** |

**9.4× and 4.2× faster, allocations from ~1 MB down to 75 B.** Peer frames go up to 16 MB,
so this is the hottest streaming path.

### B1 — panel session in the database

No performance changes (this is correctness), but the gain is concrete:

- a session **survives a process restart** — until now every deployment and every restart
  logged out all operators;
- accounts with TOTP **can** use the Go console (previously refused);
- the role is read from the database on every request, so a privilege downgrade
  works immediately, not after a restart;
- a limit of 10 sessions per account, logging out deletes the row.

Coverage: 6 tests (`TestBrowserSessionSurvivesRestart`, `...TOTPFlow`,
`...RoleIsRevalidated`, `...CapReplacesOldest`, `...LogoutDeletesRow`,
`...LoginAndCSRF`).

### B2 — live channels without the double hop

State before: every status event went **Go → (`/api/ws/events`) → Node →
browser**, over two WebSockets and an extra JSON cycle.

After: Go serves `/ws/device-status` and `/ws/panel-events` directly, with a one-time
ticket (30 s, single-use, bound to the channel and the user). The payload is
byte-compatible with what Node used to send, so the frontend needs no rewrite.

**The `proxy` mode remains the default.** A direct browser-to-Go connection is
possible only when the API port is reachable from the browser — and in a typical
split deployment it is bound to loopback. That is why `LIVE_WS_MODE=direct` requires
an explicit `BETTERDESK_LIVE_WS_URL`; without it the console keeps relaying, exactly as
before the change. This is a deliberate decision: guessing the address would break device
status in installations we cannot see.

Coverage: 10 Go tests (single-use ticket, channel binding, expiry,
limit, frame translation, end-to-end over a real WebSocket, the
`/api/panel/ws-publish` bridge for events that only the console produces) + 8 configuration
tests in Node.

## Regressions that do not exist

| Benchmark | baseline | after | change |
|---|---:|---:|---:|
| `BenchmarkListPeers` | 3 569 847 ns | 3 510 010 ns | −1.7 % |
| `BenchmarkPeersListClientGroup` | 4 578 157 ns | 3 743 250 ns | −18 % |
| `BenchmarkPanelCatalog` | 1 180 003 ns | 1 171 906 ns | −0.7 % |
| `BenchmarkPanelSession` | 77 489 154 ns | 78 246 186 ns | +1.0 % |
| `BenchmarkMetrics` | 1 238 634 ns | 1 275 518 ns | +3.0 % |

`BenchmarkAuthorizationRegistry` showed 1 920 → 3 068 ns in one run, but
with 2000 iterations both trees give ~17 µs: that is noise from the short run, not a
regression.

`BenchmarkPanelSession` is +1 % with 270 allocations instead of 181, because the browser login
now writes a session row — a cost that buys surviving a restart.

## Found along the way, out of scope

- `relay.AuthorizationRegistry.pruneLocked` iterates **all** tickets on every
  `Authorize`/`Claim`, i.e. O(n²) with many concurrent sessions. The benchmark
  revealed it (17 µs per pair). The fix requires a data-structure change, so it belongs to a
  separate change, not to this one.
- 60 `setInterval` calls in `public/js` — some are still polling where push already
  exists. This requires a per-screen review; it cannot be done safely in one pass.
- `GET /api/users` has no permission gate in Go (`handleUsersWithClientFallback`
  is mounted without `requirePermission`). It restricts pro roles and returns only
  the current user, but the asymmetry versus `POST/PUT/DELETE` is worth an audit.

## Reproduction

```powershell
# baseline from a clean worktree
git worktree add ..\BetterDesk-baseline <commit> --detach
.\scripts\perf\run-baseline.ps1 -Label baseline -GoOnly -ServerDir ..\BetterDesk-baseline\betterdesk-server

# current state
.\scripts\perf\run-baseline.ps1 -Label after -GoOnly
node scripts/perf/compare.js scripts/perf/results/baseline.json scripts/perf/results/after.json

# N+1
node scripts/perf/device-list-groups.js 500
```
