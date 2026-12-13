#!/usr/bin/env bash
# BetterDesk performance baseline runner (Linux / macOS).
#
# Runs the Go benchmarks against the current working tree and writes a JSON
# record next to the other results, tagged with the commit SHA.
#
#   ./scripts/perf/run-baseline.sh before-a3
#   BENCH_TIME=500x ./scripts/perf/run-baseline.sh after-a3

set -euo pipefail

LABEL="${1:-}"
if [[ -z "$LABEL" ]]; then
    echo "usage: $0 <label>  (e.g. before-a3, after-a3, baseline)" >&2
    exit 2
fi

BENCH_TIME="${BENCH_TIME:-200x}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
SERVER_DIR="$REPO_ROOT/betterdesk-server"
RESULTS_DIR="$SCRIPT_DIR/results"

mkdir -p "$RESULTS_DIR"

SHA="$(git -C "$REPO_ROOT" rev-parse HEAD)"
BRANCH="$(git -C "$REPO_ROOT" rev-parse --abbrev-ref HEAD)"
GO_VERSION="$(cd "$SERVER_DIR" && go version)"

echo "Running Go benchmarks ($BENCH_TIME) for label '$LABEL'..."

BENCH_PATTERN='^Benchmark(ListPeers|PeersListClientGroup|PanelCatalog|PanelSession|Metrics|AuthorizationRegistry)'
RAW="$(cd "$SERVER_DIR" && go test ./bench/ -run '^$' -bench "$BENCH_PATTERN" -benchtime "$BENCH_TIME" -count 3 -benchmem 2>&1)"

OUT_FILE="$RESULTS_DIR/$LABEL.json"

# Median over the three samples per benchmark. awk keeps the script
# dependency-free on hosts with no python/jq.
printf '%s\n' "$RAW" | awk -v label="$LABEL" -v sha="$SHA" -v branch="$BRANCH" \
    -v goversion="$GO_VERSION" -v benchtime="$BENCH_TIME" -v host="$(hostname)" \
    -v cpucount="$(nproc 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null || echo 0)" '
    /^(Benchmark[[:alnum:]_]+)(-[0-9]+)?[ \t]+[0-9]+[ \t]+[0-9.]+ ns\/op/ {
        name = $1
        sub(/-[0-9]+$/, "", name)
        for (i = 2; i <= NF; i++) {
            if ($(i) == "ns/op")  { ns = $(i-1) }
            if ($(i) == "B/op")   { bp = $(i-1) }
            if ($(i) == "allocs/op") { ao = $(i-1) }
        }
        n[name]++
        ns_samples[name, n[name]] = ns
        bp_samples[name, n[name]] = (bp == "" ? -1 : bp)
        ao_samples[name, n[name]] = (ao == "" ? -1 : ao)
        seen[name] = 1
        ns = ""; bp = ""; ao = ""
    }
    function median(arr, count,   i, j, tmp, mid) {
        for (i = 1; i <= count; i++) tmp[i] = arr[i]
        for (i = 1; i <= count; i++)
            for (j = i + 1; j <= count; j++)
                if (tmp[j] + 0 < tmp[i] + 0) { t = tmp[i]; tmp[i] = tmp[j]; tmp[j] = t }
        mid = int(count / 2)
        if (count % 2 == 1) return tmp[mid + 1] + 0
        return (tmp[mid] + tmp[mid + 1]) / 2
    }
    END {
        printf "{\n"
        printf "  \"label\": \"%s\",\n", label
        printf "  \"commit\": \"%s\",\n", sha
        printf "  \"branch\": \"%s\",\n", branch
        printf "  \"go_version\": \"%s\",\n", goversion
        printf "  \"bench_time\": \"%s\",\n", benchtime
        printf "  \"host\": \"%s\",\n", host
        printf "  \"cpu_count\": %d,\n", cpucount
        printf "  \"platforms\": \"go-bench\",\n"
        printf "  \"benchmarks\": {\n"
        first = 1
        for (name in seen) {
            count = n[name]
            nsmed = median(ns_samples, count)
            bpmed = median(bp_samples, count)
            aomed = median(ao_samples, count)
            if (!first) printf ",\n"
            first = 0
            printf "    \"%s\": {\"ns_per_op\": %.1f", name, nsmed
            if (bpmed >= 0) printf ", \"bytes_per_op\": %.1f", bpmed
            if (aomed >= 0) printf ", \"allocs_per_op\": %.1f", aomed
            printf ", \"samples\": %d}", count
        }
        printf "\n  }\n}\n"
    }
' > "$OUT_FILE"

echo "Wrote $OUT_FILE"

echo
echo "Load scenarios need a running server:"
echo "  k6 run -e BASE_URL=http://127.0.0.1:21114 -e API_KEY=<key> scripts/perf/api-load.js"
echo "  k6 run -e BASE_URL=http://127.0.0.1:5000 scripts/perf/static-load.js"

BASELINE_FILE="$SCRIPT_DIR/baseline.json"
if [[ -f "$BASELINE_FILE" && "$LABEL" != "baseline" ]]; then
    echo
    echo "Baseline comparison:"
    node "$SCRIPT_DIR/compare.js" "$BASELINE_FILE" "$OUT_FILE" || true
fi
