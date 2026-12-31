#!/usr/bin/env bash
# Dry-run test for the P9 hostd managed-instance allow-list rendering.
# Sources betterdesk.sh in a throwaway subshell, renders hostd.json through
# render_hostd_config_json and checks the narrow allow-list without touching
# users, sockets, systemd units or a real installation.
set -euo pipefail

SCRIPT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

fail() {
    printf 'FAIL: %s\n' "$*" >&2
    exit 1
}

test_hostd_managed_instance_render() (
    set --
    # shellcheck disable=SC1091
    source "$SCRIPT_ROOT/betterdesk.sh"

    local tmp
    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' EXIT
    local env_path="$tmp/console/.env"
    local cert_path="$tmp/rest/ssl/betterdesk.crt"
    local key_path="$tmp/rest/ssl/betterdesk.key"
    local out="$tmp/hostd.json"
    HOSTD_KEY_PATH="/etc/betterdesk/hostd.key"
    render_hostd_config_json "betterdesk" 996 "$env_path" "$cert_path" "$key_path" \
        "/var/log/betterdesk/hostd-audit.log" "/usr/bin/systemctl" \
        "/usr/local/bin/betterdesk-server" "/var/lib/betterdesk/updater-staging" > "$out"

    grep -q '"serviceUser": "betterdesk"' "$out" || fail "serviceUser missing"
    grep -q '"allowRestart": \["betterdesk-server", "betterdesk-console"\]' "$out" || fail "allowRestart missing"
    grep -q '"allowStop": \["betterdesk-server"\]' "$out" || fail "allowStop missing"
    grep -q "\"managedEnvPaths\": \[\"$env_path\"\]" "$out" || fail "managedEnvPaths missing"
    grep -q "\"managedTLSCertPath\": \"$cert_path\"" "$out" || fail "managedTLSCertPath missing"
    grep -q "\"managedTLSKeyPath\": \"$key_path\"" "$out" || fail "managedTLSKeyPath missing"
    if grep -q '\*\|/etc/shadow\|allowStop": \["betterdesk-console' "$out"; then
        fail "hostd allow-list contains wildcard or unrelated service"
    fi

    # Count the allow-list entries: exactly one env file and one TLS pair.
    local env_count cert_count
    env_count=$(grep -c '"managedEnvPaths"' "$out")
    cert_count=$(grep -c '"managedTLSCertPath"' "$out")
    [ "$env_count" -eq 1 ] || fail "expected one managedEnvPaths entry, got $env_count"
    [ "$cert_count" -eq 1 ] || fail "expected one managedTLSCertPath entry, got $cert_count"

    if command -v node >/dev/null 2>&1; then
        # Windows Node cannot read MSYS /tmp paths; convert them for the check.
        local node_out="$out"
        if command -v cygpath >/dev/null 2>&1; then
            node_out=$(cygpath -m "$out")
        fi
        # Exact path equality is asserted above with grep; Node only proves the
        # document parses and carries the expected allow-list shape/values.
        node -e '
            const fs = require("fs");
            const cfg = JSON.parse(fs.readFileSync(process.argv[1], "utf8"));
            const env = cfg.managedEnvPaths;
            if (!Array.isArray(env) || env.length !== 1 || !env[0].endsWith("/console/.env")) process.exit(2);
            if (!cfg.managedTLSCertPath.endsWith("/rest/ssl/betterdesk.crt")) process.exit(3);
            if (!cfg.managedTLSKeyPath.endsWith("/rest/ssl/betterdesk.key")) process.exit(4);
            if (!cfg.allowRestart.includes("betterdesk-server") || !cfg.allowRestart.includes("betterdesk-console")) process.exit(5);
            if (cfg.allowStop.includes("betterdesk-console")) process.exit(6);
        ' "$node_out" || fail "rendered hostd.json failed JSON validation"
    fi

    # The installer keeps the daemon config/key group-readable only and the
    # socket group-scoped; no sudo/root grant is added for the betterdesk user.
    grep -q 'chown root:betterdesk "$HOSTD_CONFIG_PATH"' "$SCRIPT_ROOT/betterdesk.sh" || fail "hostd config ownership is not root:betterdesk"
    grep -q 'chmod 0640 "$HOSTD_CONFIG_PATH"' "$SCRIPT_ROOT/betterdesk.sh" || fail "hostd config mode is not 0640"
    grep -q 'chmod 0640 "$HOSTD_KEY_PATH"' "$SCRIPT_ROOT/betterdesk.sh" || fail "hostd key mode is not 0640"
    grep -q 'SocketMode=0660' "$SCRIPT_ROOT/betterdesk.sh" || fail "hostd socket mode is not 0660"
    if grep -q 'betterdesk ALL=(root) NOPASSWD: /usr/local/bin/betterdesk-hostd' "$SCRIPT_ROOT/betterdesk.sh"; then
        fail "hostd must not be granted through a passwordless sudoers rule"
    fi
)

test_hostd_managed_instance_render
echo "PASS: hostd managed-instance allow-list dry-run"
