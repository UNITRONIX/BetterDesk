# Peer map indexes — measured before and after

Date: 2026-12-13, branch `dev`, host AMD Ryzen 9 5950X (16C/32T), Windows, Go 1.26.

This document records a change to the signal server's peer lookups. Everything
below comes from real runs, not estimates. Reproduce commands are at the end.

## The problem

The punch/relay path authorises an *initiator* by its endpoint, not by its peer
ID. `requireAuthorizedInitiator` resolved that with `FindByAddr`, `FindByIP` and
`FindAllByIP`, and each of those scanned the whole peer map, re-parsing every
entry's address on the way:

```go
for _, e := range m.entries {
    if e.UDPAddr != nil && normalizePeerAddr(e.UDPAddr.String()) == want { ... }
    if e.IP != "" && normalizePeerAddr(e.IP) == want { ... }
}
```

One request does that two or three times. The work is O(n) in the fleet size and
all of it runs inside the single UDP read loop in `signal/server.go`, so it
capped session-start throughput as well as latency.

The old code had no measurement above 500 peers: `bench/api_bench_test.go` seeds
`peerCount = 500`, which is below the point where the scan is noticeable.

## What changed

`peer.Map` gained three secondary indexes, all maintained under the existing
`mu`: `byAddr` (canonical `ip:port`), `byIP` (canonical host) and `byWS`
(WebSocket connection). Lookups became hash probes. Everything else about the map
— API, semantics, single-writer behaviour, `sync.Map` usage elsewhere — is
unchanged.

An index only stays correct if nothing mutates an indexed field behind its back,
so the four places that wrote `Entry.IP` / `Entry.WSConn` directly now go through
`SetIP` / `SetWSConn` / `ClearWSConn`. Three of those writes were already data
races (they mutated shared entries without the map lock); routing them through
the map fixed that as well.

`UpdateHeartbeat` reindexes only when the endpoint actually changed
(`e.IP != newIP`), so the steady-state heartbeat path pays nothing for the
indexes.

## Peer map, 10 000 peers

`go test ./peer -run XXX -bench Scale -benchmem -benchtime=2000x`

| Benchmark | Before | After | Change |
|---|---:|---:|---|
| `FindByAddr` | 1 595 206 ns, 34 723 allocs, 529 KB | 372 ns, 10 allocs, 160 B | **~4 300× faster, 3 470× fewer allocations** |
| `CountByIP` | 631 750 ns | 80 ns | **~7 900×** |
| `FindByIP` (hit) | 118 874 ns | 49 ns | **~2 400×** |
| `FindByIP` (miss) | 331 190 ns | 56 ns | **~5 900×** |
| `TouchWSHeartbeat` | 57 286 ns | 23 ns | **~2 500×** |
| `UpdateHeartbeat` (parallel) | 203.2 ns | 163.2 ns | no regression |
| `GetAllSnapshots` | 1 866 457 ns | 1 856 858 ns | unchanged (not touched) |
| `OnlineStates` (10k ids) | 210 662 ns | 265 050 ns | run-to-run noise, not touched |

## Signal request path, end to end

`go test ./signal -run XXX -bench SignalFleet -benchmem -benchtime=1000x`

These drive the real handlers — initiator authorisation, target lookup, relay
selection, signed PK, outbound message — against a real SQLite database seeded
with one row per peer. Each scenario asserts it stayed on the authorised path
(`requireAuthorizedInitiator` returns ok) and that the request was actually
dispatched, so a change cannot "win" by falling into an early rejection.

| Scenario | Before | After | Change |
|---|---:|---:|---|
| `PunchHole`, 1 000 peers | 558 098 ns, 4 118 allocs, 73 KB | 395 216 ns, 580 allocs, 25 KB | **1.4× faster, 7× fewer allocs** |
| `PunchHole`, 5 000 peers | 1 299 107 ns, 18 563 allocs, 288 KB | 435 322 ns, 580 allocs, 25 KB | **3.0× faster, 32× fewer allocs** |
| `RequestRelay`, 5 000 peers | 1 043 342 ns, 17 279 allocs | 237 744 ns, 254 allocs | **4.4× faster** |

The shape matters more than any single number:

```text
PunchHole cost vs fleet size
before:  1 000 peers -> 558 us      5 000 peers -> 1 299 us   (scales with n)
after:   1 000 peers -> 395 us      5 000 peers -> 435 us     (flat)
```

Before, session start got more expensive as the fleet grew. After, it does not.

`RequestRelay` at 1 000 peers stays around 1.4 ms before and after. That path
writes a row per request (`StartPeerConnectionSession`), so it is bound by SQLite
write throughput, not by the map — and those numbers are visibly noisy
(WAL checkpoints). It is reported here as-is rather than presented as a win.

## What dominates now

CPU profile of `PunchHole` at 5 000 peers, 3 000 iterations:

```text
82.85%  runtime.cgocall            <- SQLite (modernc.org/sqlite)
 5.31%  db.(*SQLiteDB).GetPeer
 5.41%  sqlite3 _btreeBeginTrans
 1.96%  db.(*SQLiteDB).StartPeerConnectionSession
 0.47%  relay.(*AuthorizationRegistry).pruneLocked
```

With the O(n) scans gone, ~83% of a session start is database work. The next
worthwhile change is therefore not more map tuning: it is taking the ban check
and target lookups off the per-request database path (an in-memory ban cache
invalidated by the console, with a short TTL). `StartPeerConnectionSession`
writing a row per punch is the other half of that cost.

`relay.(*AuthorizationRegistry).pruneLocked` is visible at 0.47% and is O(n) per
relay authorisation; an expiry heap would remove it, but it is not the
bottleneck at this scale.

## Correctness and audit notes

- No client-facing API, protobuf message or port changed. `docs/CONNECTION_PORTS.md`
  is untouched.
- Index invariant is documented on `Map` and enforced by the setters; the four
  former direct writes are now `SetIP` / `SetWSConn` / `ClearWSConn`.
- `TouchWSHeartbeat` rejects a non-comparable connection value instead of
  scanning. Such a value could never have been compared by the old scan either.
- Verified: `go test ./...` → 40 packages ok, 0 failures; `go test ./peer -race`
  and `go test ./signal -race` both pass.

## Reproduce

```bash
cd betterdesk-server
go test ./peer    -run XXX -bench Scale      -benchmem -benchtime=2000x
go test ./signal  -run XXX -bench SignalFleet -benchmem -benchtime=1000x
go test ./signal  -run XXX -bench 'SignalFleetPunchHole/peers=5000' \
  -benchtime=3000x -cpuprofile cpu.out && go tool pprof -top -nodecount=14 cpu.out
```

For the "before" column, stash only the implementation files and re-run; the
benchmark files are new and untouched by the comparison:

```bash
git stash push -- peer/map.go signal/ws.go signal/server.go signal/handler.go
# run the benchmarks, then
git stash pop
```