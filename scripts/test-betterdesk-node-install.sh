#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
INSTALLER="$REPO_ROOT/betterdesk.sh"
TEST_ROOT="$(mktemp -d)"
FUNCTIONS_FILE="$TEST_ROOT/betterdesk-functions.sh"
FAKE_BIN="$TEST_ROOT/bin"
STATE_DIR="$TEST_ROOT/state"
mkdir -p "$FAKE_BIN" "$STATE_DIR"
trap 'rm -rf "$TEST_ROOT"' EXIT

# Load the production functions without invoking the interactive installer.
# The installer has a direct-execution guard, so sourcing the complete file is
# safer than deleting an assumed final line.
cp "$INSTALLER" "$FUNCTIONS_FILE"

cat > "$FAKE_BIN/curl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

if [ "${BETTERDESK_NODE_TEST_NODESOURCE:-success}" = "fail" ]; then
    exit 22
fi

output=""
while [ "$#" -gt 0 ]; do
    if [ "$1" = "-o" ]; then
        output="$2"
        shift 2
    else
        shift
    fi
done

{
    printf '%s\n' '#!/bin/bash'
    for _ in $(seq 1 1100); do
        printf '%s\n' '# mocked NodeSource setup script'
    done
} > "$output"
EOF

cat > "$FAKE_BIN/apt-get" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

case " $* " in
    *" remove "*)
        touch "$BETTERDESK_NODE_TEST_STATE/libnode-dev.removed"
        ;;
    *" install "*)
        if [ "$BETTERDESK_NODE_TEST_APT" = "fail" ]; then
            exit 42
        fi
        touch "$BETTERDESK_NODE_TEST_STATE/node22"
        ;;
esac
EOF

cat > "$FAKE_BIN/dpkg-query" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

if [ "$BETTERDESK_NODE_TEST_CONFLICT" = "true" ]; then
    printf '%s\n' 'installed'
fi
EOF

cat > "$FAKE_BIN/node" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

# `-p` queries feed the console ABI check (#577); `--version` feeds the
# installer's runtime check. Anything else keeps the historic behaviour.
if [ "${1:-}" = "-p" ]; then
    case "${2:-}" in
        *versions.modules*) printf '%s\n' "${BETTERDESK_NODE_TEST_ABI:-127}" ;;
        *process.arch*)     printf '%s\n' "${BETTERDESK_NODE_TEST_ARCH:-x64}" ;;
        *)                  printf '%s\n' '' ;;
    esac
    exit 0
fi

if [ -f "$BETTERDESK_NODE_TEST_STATE/node22" ] || [ "$BETTERDESK_NODE_TEST_NODE" = "22" ]; then
    printf '%s\n' "${BETTERDESK_NODE_TEST_VERSION:-v22.23.2}"
else
    printf '%s\n' 'v12.22.9'
fi
EOF

cat > "$FAKE_BIN/npm" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

if [ "$BETTERDESK_NODE_TEST_NPM" = "missing" ]; then
    exit 127
fi
printf '%s\n' '10.9.2'
EOF

chmod +x "$FAKE_BIN"/*

run_case() {
    local apt_mode="$1"
    local node_mode="$2"
    local npm_mode="$3"
    local conflict="$4"
    local nodesource_mode="${5:-success}"
    local output
    local status

    rm -f "$STATE_DIR"/* 2>/dev/null || true
    set +e
    output=$(
        PATH="$FAKE_BIN:$PATH" \
        AUTO_MODE=true \
        BETTERDESK_NODE_TEST_APT="$apt_mode" \
        BETTERDESK_NODE_TEST_NODE="$node_mode" \
        BETTERDESK_NODE_TEST_NPM="$npm_mode" \
        BETTERDESK_NODE_TEST_CONFLICT="$conflict" \
        BETTERDESK_NODE_TEST_NODESOURCE="$nodesource_mode" \
        BETTERDESK_NODE_TEST_STATE="$STATE_DIR" \
        bash -c 'script="$1"; shift; source "$script" --auto; install_nodejs' -- "$FUNCTIONS_FILE" 2>&1
    )
    status=$?
    set -e

    TEST_OUTPUT="$output"
    TEST_STATUS="$status"
}

assert_failed_with() {
    local expected="$1"
    if [ "$TEST_STATUS" -eq 0 ]; then
        printf 'Expected failure, but installer returned success.\n%s\n' "$TEST_OUTPUT" >&2
        exit 1
    fi
    if [[ "$TEST_OUTPUT" != *"$expected"* ]]; then
        printf 'Expected output to contain %q.\n%s\n' "$expected" "$TEST_OUTPUT" >&2
        exit 1
    fi
}

run_case fail 12 missing true
assert_failed_with "Node.js 22 package installation failed."

run_case success 12 available true
if [ "$TEST_STATUS" -ne 0 ] || [ ! -f "$STATE_DIR/libnode-dev.removed" ]; then
    printf 'Expected libnode-dev conflict recovery to succeed.\n%s\n' "$TEST_OUTPUT" >&2
    exit 1
fi

run_case success 22 missing false
assert_failed_with "npm is missing or not executable."

# NodeSource does not support every new distro release; fall back to the
# distribution nodejs/npm packages instead of aborting the install.
run_case success 12 available true fail
if [ "$TEST_STATUS" -ne 0 ] || [ ! -f "$STATE_DIR/node22" ]; then
    printf 'Expected distribution fallback to install Node.js.\n%s\n' "$TEST_OUTPUT" >&2
    exit 1
fi
if [[ "$TEST_OUTPUT" != *"falling back to the distribution"* ]]; then
    printf 'Expected a distribution fallback message.\n%s\n' "$TEST_OUTPUT" >&2
    exit 1
fi

run_case fail 12 missing true fail
assert_failed_with "Node.js 22 package installation failed."

# --- Console ABI stamp / rebuild decision (#577) ----------------------------
# A preserved node_modules tree built for another Node must be detected so the
# update path can run `npm rebuild` instead of a no-op `npm install`.
ABI_TREE="$TEST_ROOT/console"
mkdir -p "$ABI_TREE/node_modules"

run_fn() {
    local fn="$1"
    shift
    local output
    local status
    set +e
    output=$(
        PATH="$FAKE_BIN:$PATH"
        CONSOLE_PATH="$ABI_TREE"
        BETTERDESK_NODE_TEST_STATE="$STATE_DIR"
        BETTERDESK_NODE_TEST_NODE="22"
        export PATH CONSOLE_PATH BETTERDESK_NODE_TEST_STATE BETTERDESK_NODE_TEST_NODE
        source "$FUNCTIONS_FILE" --auto
        "$fn" "$@"
    )
    status=$?
    set -e
    TEST_OUTPUT="$output"
    TEST_STATUS="$status"
}

assert_status() {
    local expected="$1"
    local label="$2"
    if [ "$TEST_STATUS" -ne "$expected" ]; then
        printf 'Expected exit %s for %s, got %s.\n%s\n' \
            "$expected" "$label" "$TEST_STATUS" "$TEST_OUTPUT" >&2
        exit 1
    fi
}

# No stamp at all is stale: the tree predates the stamp or was built elsewhere.
run_fn console_native_abi_current "$ABI_TREE"
assert_status 1 "missing ABI stamp"

# A stamp for the running ABI is accepted.
printf '{"abi":"127","nodeVersion":"v22.23.2","arch":"x64"}\n' > "$ABI_TREE/node_modules/.betterdesk-abi"
run_fn console_native_abi_current "$ABI_TREE"
assert_status 0 "matching ABI stamp"

# A different ABI forces the rebuild branch.
BETTERDESK_NODE_TEST_ABI=999 run_fn console_native_abi_current "$ABI_TREE"
assert_status 1 "stale ABI stamp"

# A different architecture invalidates it too.
BETTERDESK_NODE_TEST_ARCH=arm64 run_fn console_native_abi_current "$ABI_TREE"
assert_status 1 "stale arch stamp"

# Node newer than 22 warns but does not fail the installer.
run_fn warn_on_newer_node_than_22 v24.9.0
assert_status 0 "Node 24 warning"
if [[ "$TEST_OUTPUT" != *"newer than the supported 22 LTS line"* ]]; then
    printf 'Expected a Node 24 warning.\n%s\n' "$TEST_OUTPUT" >&2
    exit 1
fi
run_fn warn_on_newer_node_than_22 v22.23.2
if [[ "$TEST_OUTPUT" == *"newer than the supported 22 LTS line"* ]]; then
    printf 'Node 22 must not warn.\n%s\n' "$TEST_OUTPUT" >&2
    exit 1
fi

printf '%s\n' "Native Node.js installer regression checks passed."
