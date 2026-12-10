package bench

import (
	"io"
	"log"
	"os"
	"testing"
)

// TestMain silences the server's standard logger. Benchmark output is parsed by
// scripts/perf/run-baseline.*, and interleaved "[api] GET ..." lines break the
// result lines the parser reads. Benchmarks report failures through b.Fatalf,
// which is unaffected by the logger.
func TestMain(m *testing.M) {
	log.SetOutput(io.Discard)
	os.Exit(m.Run())
}
