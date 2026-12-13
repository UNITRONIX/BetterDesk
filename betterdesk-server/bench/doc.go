// Package bench carries the load-measurement harness for the BetterDesk server.
//
// It contains no production code. Benchmarks here start a real API server on a
// loopback port so the numbers include routing, middleware and the database, not
// just a single function call. scripts/perf/report-baseline.ps1 runs them and
// records the results next to the k6 numbers.
package bench
