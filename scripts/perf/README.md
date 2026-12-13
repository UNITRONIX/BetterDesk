# Performance harness

Everything in this folder produces numbers, not opinions. Two sources of truth
are recorded separately because they answer different questions:

| Source | Answers | Command |
|---|---|---|
| Go benchmarks (`betterdesk-server/bench`) | Is the handler itself slower? | `scripts/perf/run-baseline.ps1 -GoOnly` |
| k6 scenarios (this folder) | Is the deployed panel slower under load? | `k6 run scripts/perf/api-load.js` |

## Why both

The Go benchmarks drive a real API server on loopback, so they include routing,
auth middleware, permission checks and the database. They are precise and
repeatable, which makes them the right tool for comparing two builds of the same
commit range.

k6 measures the deployed shape: Node console plus Go server, or a single Go
process, over the network. It is the only way to see the cost of an extra proxy
hop, a missing `Content-Encoding`, or polling that should be a push.

## Recording a baseline

```powershell
# Windows
.\scripts\perf\run-baseline.ps1 -Label before-a3

# Bash
./scripts/perf/run-baseline.sh before-a3
```

The result lands in `scripts/perf/results/<label>.json` together with the commit
SHA, so a later run can be diffed against it. `baseline.json` is the reference
the plan compares against; every change is reported as a delta to it.

For a load run against a live host:

```bash
k6 run -e BASE_URL=http://127.0.0.1:21114 -e API_KEY=$(cat data/.api_key) scripts/perf/api-load.js
k6 run -e BASE_URL=http://127.0.0.1:5000 scripts/perf/static-load.js
```

## Profiling

Start the server with `PPROF_PORT=6060` (or `--pprof-port 6060`). The listener is
loopback-only and has no authentication, so it must never be exposed:

```bash
go tool pprof -top -seconds 30 http://127.0.0.1:6060/debug/pprof/profile
go tool pprof -top http://127.0.0.1:6060/debug/pprof/heap
```

`/metrics` additionally reports `betterdesk_api_requests_total`,
`betterdesk_alloc_objects_total`, `betterdesk_gc_cycles_total` and
`betterdesk_gc_pause_ns_total`, so allocation cost per request is visible
without a profiler.
