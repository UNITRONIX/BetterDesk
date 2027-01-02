#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
INSTALLER="$REPO_ROOT/betterdesk.sh"
TEST_ROOT="$(mktemp -d)"
FUNCTIONS_FILE="$TEST_ROOT/betterdesk-functions.sh"
FAKE_BIN="$TEST_ROOT/bin"
STATE_DIR="$TEST_ROOT/state"
CONSOLE_DIR="$TEST_ROOT/console"
RUSTDESK_DIR="$TEST_ROOT/rustdesk"
mkdir -p "$FAKE_BIN" "$STATE_DIR" "$CONSOLE_DIR" "$RUSTDESK_DIR"
trap 'rm -rf "$TEST_ROOT"' EXIT

cp "$INSTALLER" "$FUNCTIONS_FILE"

cat > "$FAKE_BIN/node" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

if [ -f "$BETTERDESK_TEST_STATE/no-node" ]; then
    exit 127
fi

case "${1:-}" in
    --version) printf '%s\n' 'v22.23.2'; exit 0 ;;
    -p)
        case "${2:-}" in
            *versions.modules*) printf '%s\n' '127' ;;
            *process.arch*) printf '%s\n' 'x64' ;;
            *) printf '%s\n' '' ;;
        esac
        exit 0
        ;;
esac

case "${1:-}" in
    *write-installer-env-subst.js)
        printf '{}\n' > "$2"
        exit 0
        ;;
    *merge-env.js)
        shift
        target=""
        while [ "$#" -gt 0 ]; do
            case "$1" in
                --target) target="$2"; shift 2 ;;
                *) shift ;;
            esac
        done
        if [ -n "$target" ]; then
            {
                printf 'PORT=5000\n'
                printf 'SESSION_SECRET=restored-session-secret\n'
                printf 'DEFAULT_ADMIN_PASSWORD=restored-admin-password\n'
                printf 'DB_TYPE=%s\n' "${BD_SUBST_DB_TYPE:-sqlite}"
            } > "$target"
        fi
        printf '%s\n' '{"success":true}'
        exit 0
        ;;
esac
exit 0
EOF

cat > "$FAKE_BIN/npm" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

if [ "${1:-}" = "--version" ]; then
    printf '%s\n' '10.9.2'
    exit 0
fi
if [ -f "$BETTERDESK_TEST_STATE/npm-fail" ]; then
    printf '%s\n' 'npm ERR! simulated failure' >&2
    exit 1
fi
mkdir -p "$CONSOLE_PATH/node_modules"
: > "$CONSOLE_PATH/node_modules/.installed"
printf '%s\n' '10.9.2'
EOF

cat > "$FAKE_BIN/systemctl" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$BETTERDESK_TEST_STATE/systemctl.log"
case "${1:-}" in
    is-active) exit 1 ;;
    show) echo "inactive" ;;
esac
exit 0
EOF

cat > "$FAKE_BIN/docker" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "$BETTERDESK_TEST_STATE/docker.log"
case "${1:-}" in
    info) exit 0 ;;
    ps)
        if [ -f "$BETTERDESK_TEST_STATE/docker-conflict" ]; then
            printf '%s\n' 'abc123def456|betterdesk|ghcr.io/unitronix/betterdesk:3.6.4|Exited (255) 2 days ago|'
        fi
        exit 0
        ;;
    inspect)
        if [ "${2:-}" = "-f" ] && [[ "${3:-}" == *RestartPolicy* ]]; then
            printf '%s\n' 'unless-stopped'
        fi
        exit 0
        ;;
    update|stop|rm) exit 0 ;;
esac
exit 0
EOF

cat > "$FAKE_BIN/ss" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF

cat > "$FAKE_BIN/curl" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "${BETTERDESK_TEST_PUBLIC_IP:-203.0.113.10}"
EOF

cat > "$FAKE_BIN/ip" <<'EOF'
#!/usr/bin/env bash
case "$*" in
    *"route get"*) printf '%s\n' '1.1.1.1 via 192.168.33.1 dev eth0 src 192.168.33.16 uid 0' ;;
    *"addr show"*) printf '%s\n' '    inet 192.168.33.16/24 scope global eth0' ;;
esac
exit 0
EOF

cat > "$FAKE_BIN/upnpc" <<'EOF'
#!/usr/bin/env bash
if [ -f "$BETTERDESK_TEST_STATE/upnp-all" ]; then
    cat <<'U'
  Desc: BD-SIG-UDP
  Proto: UDP
  To: 192.168.33.16:21116
  Desc: BD-RELAY-TCP
  Proto: TCP
  To: 192.168.33.16:21117
  Desc: BD-RELAY-WS
  Proto: TCP
  To: 192.168.33.16:21119
U
    exit 0
fi
cat <<'U'
  Desc: BD-SIG-UDP
  Proto: UDP
  To: 192.168.33.16:21116
U
EOF

cat > "$FAKE_BIN/sqlite3" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$BETTERDESK_TEST_STATE/sqlite3.log"
printf '%s\n' '0|0|0'
exit 0
EOF

chmod +x "$FAKE_BIN"/*

export PATH="$FAKE_BIN:$PATH"
export CONSOLE_PATH="$CONSOLE_DIR"
export RUSTDESK_PATH="$RUSTDESK_DIR"
export DB_PATH="$RUSTDESK_DIR/db_v2.sqlite3"
export CONSOLE_UNIT_PATH="$TEST_ROOT/betterdesk-console.service"
export SERVER_UNIT_PATH="$TEST_ROOT/betterdesk-server.service"
export SERVER_BINARY_INSTALL_PATH="$TEST_ROOT/betterdesk-server"
export BETTERDESK_TEST_STATE="$STATE_DIR"
export BETTERDESK_TEST_PUBLIC_IP="203.0.113.10"
export GO_API_PORT="21114"
export CLIENT_API_PORT="21121"
export AUTO_MODE="true"

run_fn() {
    local fn="$1"
    shift
    set +e
    TEST_OUTPUT=$(
        source "$FUNCTIONS_FILE" --auto
        # Keep tests hermetic: no real user/db/unit side effects.
        _sync_betterdesk_console_user_permissions() { return 1; }
        enforce_instance_ownership() { return 0; }
        console_probe_native_modules() { return 2; }
        console_rebuild_native_modules() { return 0; }
        console_force_build_better_sqlite3() { return 0; }
        ensure_console_build_tools() { return 0; }
        confirm() { return 0; }
        "$fn" "$@"
    ) 2>&1
    TEST_STATUS=$?
    set -e
}

fail_msg() {
    printf 'FAIL: %s\n%s\n' "$1" "${TEST_OUTPUT:-}" >&2
    exit 1
}

mkdir -p "$CONSOLE_DIR/data"
printf '%s\n' "console" > "$CONSOLE_DIR/server.js"
printf '%s\n' '{"name":"betterdesk-console"}' > "$CONSOLE_DIR/package.json"
printf 'PORT=5000\n' > "$CONSOLE_DIR/.env"
cat > "$CONSOLE_UNIT_PATH" <<'EOF'
[Unit]
Description=BetterDesk Web Console (Node.js)

[Service]
Type=simple
User=root
WorkingDirectory=OLD
ExecStart=/nonexistent/node server.js

[Install]
WantedBy=multi-user.target
EOF

# --- 1. Broken prerequisites (VM state) are reported ------------------------
: > "$STATE_DIR/no-node"
rm -f "$CONSOLE_DIR/.env"
rm -rf "$CONSOLE_DIR/node_modules"
run_fn report_console_runtime_prerequisites
[ "$TEST_STATUS" -ne 0 ] || fail_msg "broken prerequisites must report failure"
for needle in "Node.js 22+ with npm" "Console .env" "node_modules missing" "not executable"; do
    [[ "$TEST_OUTPUT" == *"$needle"* ]] || fail_msg "prerequisites output missing: $needle"
done

# --- 2. Preflight refuses a tree without node_modules -----------------------
rm -f "$STATE_DIR/no-node"
printf 'PORT=5000\n' > "$CONSOLE_DIR/.env"
run_fn ensure_console_runtime preflight
[ "$TEST_STATUS" -ne 0 ] || fail_msg "preflight must fail without node_modules"
[[ "$TEST_OUTPUT" == *"node_modules"* ]] || fail_msg "preflight should name node_modules"

# --- 3. Repair bootstraps .env, node_modules and the dead unit --------------
rm -f "$CONSOLE_DIR/.env"
rm -rf "$CONSOLE_DIR/node_modules"
: > "$STATE_DIR/systemctl.log"
mkdir -p "$CONSOLE_DIR/scripts"
printf '%s\n' '// stub' > "$CONSOLE_DIR/scripts/merge-env.js"
printf '%s\n' '// stub' > "$CONSOLE_DIR/scripts/write-installer-env-subst.js"
run_fn ensure_console_runtime repair
if [ "$TEST_STATUS" -ne 0 ]; then
    fail_msg "ensure_console_runtime repair failed"
fi
[ -f "$CONSOLE_DIR/.env" ] || fail_msg "repair did not restore .env"
[ -f "$CONSOLE_DIR/node_modules/.installed" ] || fail_msg "repair did not install node_modules"
grep -q '^ExecStart=.*node server.js$' "$CONSOLE_UNIT_PATH" || fail_msg "unit ExecStart was not rewritten to the real node binary"
if grep -q '/nonexistent/node' "$CONSOLE_UNIT_PATH"; then
    fail_msg "stale ExecStart survived the repair"
fi
grep -q 'enable betterdesk-console' "$STATE_DIR/systemctl.log" || fail_msg "console service was not enabled"
grep -q 'daemon-reload' "$STATE_DIR/systemctl.log" || fail_msg "systemd was not reloaded after unit rewrite"

# --- 3b. A dead ExecStart hidden in a drop-in is repaired too --------------
# A drop-in `ExecStart=` supersedes the unit file, so rewriting only the main
# unit left the 203/EXEC restart loop alive.
dropin_dir="$CONSOLE_UNIT_PATH.d"
mkdir -p "$dropin_dir"
cat > "$dropin_dir/override.conf" <<'EOF'
[Service]
ExecStart=/nonexistent/node server.js
EOF
: > "$STATE_DIR/systemctl.log"
run_fn ensure_console_service_unit
[ "$TEST_STATUS" -eq 0 ] || fail_msg "ensure_console_service_unit failed on a dead drop-in"
grep -q '^ExecStart=.*node server.js$' "$dropin_dir/override.conf" || fail_msg "drop-in ExecStart was not rewritten to the real node binary"
if grep -q '/nonexistent/node' "$dropin_dir/override.conf"; then
    fail_msg "stale drop-in ExecStart survived the repair"
fi
ls "$dropin_dir"/override.conf.bak.* >/dev/null 2>&1 || fail_msg "drop-in backup was not created"
grep -q 'daemon-reload' "$STATE_DIR/systemctl.log" || fail_msg "systemd was not reloaded after drop-in rewrite"

# A drop-in whose binary exists is left untouched (arguments preserved).
cat > "$dropin_dir/override.conf" <<EOF
[Service]
ExecStart=$(command -v node) server.js --keep
EOF
run_fn ensure_console_service_unit
[ "$TEST_STATUS" -eq 0 ] || fail_msg "ensure_console_service_unit failed on a valid drop-in"
grep -q '^ExecStart=.*node server.js --keep$' "$dropin_dir/override.conf" || fail_msg "valid drop-in ExecStart was modified"

# Validation reports the effective (drop-in) ExecStart as 203/EXEC risk.
cat > "$dropin_dir/override.conf" <<'EOF'
[Service]
ExecStart=/nonexistent/node server.js
EOF
run_fn report_console_runtime_prerequisites
[ "$TEST_STATUS" -ne 0 ] || fail_msg "dead drop-in ExecStart must be reported"
[[ "$TEST_OUTPUT" == *"not executable"* ]] || fail_msg "prerequisites output missing dead drop-in ExecStart"
rm -rf "$dropin_dir"

# --- 3c. Rollback guard: backups with a dead ExecStart are never restored --
bad_backup="$TEST_ROOT/betterdesk-console.service.backup.bad"
printf '%s\n' '[Service]' 'ExecStart=/nonexistent/node server.js' > "$bad_backup"
run_fn unit_execstart_is_executable "$bad_backup"
[ "$TEST_STATUS" -ne 0 ] || fail_msg "dead ExecStart backup must be rejected by the rollback guard"
run_fn unit_execstart_is_executable "$CONSOLE_UNIT_PATH"
[ "$TEST_STATUS" -eq 0 ] || fail_msg "regenerated unit ExecStart must pass the rollback guard"

# --- 4. Docker conflict detection and resolution ----------------------------
: > "$STATE_DIR/docker.log"
: > "$STATE_DIR/docker-conflict"
set +e
DOCKER_CHECK_OUTPUT=$(
    source "$FUNCTIONS_FILE" --auto
    detect_docker_betterdesk_conflicts
    printf 'COUNT=%s\n' "${#DOCKER_CONFLICT_IDS[@]}"
    printf 'DETAIL=%s\n' "${DOCKER_CONFLICT_DETAILS[0]:-}"
)
set -e
[[ "$DOCKER_CHECK_OUTPUT" == *"COUNT=1"* ]] || fail_msg "docker conflict not detected"
[[ "$DOCKER_CHECK_OUTPUT" == *"betterdesk"* ]] || fail_msg "docker detail lacks container name"

run_fn resolve_docker_conflicts auto
[ "$TEST_STATUS" -ne 0 ] || fail_msg "auto mode must refuse to touch containers"
if grep -qE '(update|stop) ' "$STATE_DIR/docker.log"; then
    fail_msg "auto mode must not stop containers"
fi

run_fn resolve_docker_conflicts interactive
[ "$TEST_STATUS" -eq 0 ] || fail_msg "interactive docker cleanup failed"
grep -q 'update --restart=no abc123def456' "$STATE_DIR/docker.log" || fail_msg "restart policy was not cleared"
grep -q 'stop abc123def456' "$STATE_DIR/docker.log" || fail_msg "conflicting container was not stopped"
if grep -q 'rm ' "$STATE_DIR/docker.log"; then
    fail_msg "docker cleanup must never remove containers"
fi
rm -f "$STATE_DIR/docker-conflict"

# --- 5. Relay address validation (NAT + missing port forwards) --------------
cat > "$SERVER_UNIT_PATH" <<'EOF'
[Service]
ExecStart=/usr/local/bin/betterdesk-server -mode all -relay-servers 203.0.113.10 -key-file /opt/betterdesk/id_ed25519 -api-port 21114
EOF
run_fn validate_relay_configuration
[ "$TEST_STATUS" -ne 0 ] || fail_msg "missing UPnP mappings must be reported"
[[ "$TEST_OUTPUT" == *"21117/TCP"* ]] || fail_msg "validation did not report missing 21117/TCP"
[[ "$TEST_OUTPUT" == *"21119/TCP"* ]] || fail_msg "validation did not report missing 21119/TCP"

: > "$STATE_DIR/upnp-all"
run_fn validate_relay_configuration
[ "$TEST_STATUS" -eq 0 ] || fail_msg "complete UPnP mappings should pass"
rm -f "$STATE_DIR/upnp-all"

sed -i 's/-relay-servers 203.0.113.10/-relay-servers 198.51.100.5/' "$SERVER_UNIT_PATH"
run_fn validate_relay_configuration
[ "$TEST_STATUS" -ne 0 ] || fail_msg "foreign relay address must be reported"
[[ "$TEST_OUTPUT" == *"matches neither"* ]] || fail_msg "validation did not flag the foreign relay address"

# --- 6. WAL hygiene warning --------------------------------------------------
mkdir -p "$(dirname "$DB_PATH")"
: > "$DB_PATH"
if command -v truncate >/dev/null 2>&1; then
    truncate -s 17M "$DB_PATH-wal" 2>/dev/null || dd if=/dev/zero of="$DB_PATH-wal" bs=1048576 count=17 status=none
else
    dd if=/dev/zero of="$DB_PATH-wal" bs=1048576 count=17 status=none
fi
run_fn report_state_hygiene
[ "$TEST_STATUS" -ne 0 ] || fail_msg "large WAL file must be reported"
[[ "$TEST_OUTPUT" == *"SQLite WAL file"* ]] || fail_msg "hygiene output missing WAL warning"
rm -f "$DB_PATH-wal"

printf '%s\n' "BetterDesk installer self-heal checks passed."
