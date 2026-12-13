#!/usr/bin/env bash
# Verifies enforce_instance_ownership and the narrow betterdesk-config grant
# against a throwaway tree. Runs as root and never touches a real instance.
set -euo pipefail

if [ "$(id -u)" != "0" ]; then
    echo "SKIP: instance ownership test requires root"
    exit 0
fi

root_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
svc="${BETTERDESK_SVC_USER:-betterdesk}"
base=$(mktemp -d "${TMPDIR:-/tmp}/betterdesk-ownership.XXXXXX")
created_user=0

cleanup() {
    if [ "$created_user" = 1 ]; then
        userdel "$svc" 2>/dev/null || true
    fi
    rm -rf "$base"
}
trap cleanup EXIT

fail() {
    echo "FAIL: $*" >&2
    exit 1
}

if ! id "$svc" &>/dev/null; then
    useradd -r -s /usr/sbin/nologin -M "$svc" || fail "could not create test user $svc"
    created_user=1
fi
group=$(id -gn "$svc")
owner_mode() {
    stat -c '%U:%G %a' "$1" 2>/dev/null
}

# shellcheck source=/dev/null
source "$root_dir/betterdesk.sh"

mkdir -p "$base/console/data" "$base/rust/ssl"
printf 'x\n' > "$base/console/.env"
printf 'x\n' > "$base/console/data/auth.db"
printf 'x\n' > "$base/console/data/.admin_credentials"
for file in .api_key db_v2.sqlite3 db_v2.sqlite3-wal id_ed25519 id_ed25519.pub master.key mesh_agent_server.pem betterdesk-server; do
    printf 'x\n' > "$base/rust/$file"
done
printf 'x\n' > "$base/rust/ssl/betterdesk.key"
printf 'x\n' > "$base/rust/ssl/betterdesk.crt"
chown -R root:root "$base"
chmod 755 "$base/rust/betterdesk-server"

CONSOLE_PATH="$base/console"
RUSTDESK_PATH="$base/rust"
SERVER_BINARY_INSTALL_PATH="$base/rust/betterdesk-server"
HOSTD_BINARY_INSTALL_PATH="$base/missing-hostd"
export CONSOLE_PATH RUSTDESK_PATH SERVER_BINARY_INSTALL_PATH HOSTD_BINARY_INSTALL_PATH
enforce_instance_ownership

[ "$(owner_mode "$base/rust")" = "$svc:$group 750" ] || fail "data dir not owned by $svc (got $(owner_mode "$base/rust"))"
for file in .api_key db_v2.sqlite3 db_v2.sqlite3-wal id_ed25519 master.key mesh_agent_server.pem; do
    [ "$(owner_mode "$base/rust/$file")" = "$svc:$group 600" ] \
        || fail "$file not $svc:$group 600 (got $(owner_mode "$base/rust/$file"))"
done
[ "$(owner_mode "$base/rust/ssl")" = "root:$group 750" ] || fail "TLS dir must stay root-owned"
[ "$(owner_mode "$base/rust/ssl/betterdesk.key")" = "root:$group 640" ] || fail "TLS key must stay root:$group 640"
[ "$(owner_mode "$base/rust/betterdesk-server")" = "root:root 755" ] || fail "server binary must stay root:root 755"
[ "$(owner_mode "$base/console/.env")" = "$svc:$group 600" ] || fail "console .env not $svc:$group 600"
[ "$(owner_mode "$base/console/data/auth.db")" = "$svc:$group 600" ] || fail "auth.db not $svc:$group 600"
[ "$(owner_mode "$base/console/data/.admin_credentials")" = "root:root 600" ] || fail "credential drop must stay root-only"

mkdir -p "$base/bin" "$base/sudoers"
printf '#!/bin/sh\nexit 0\n' > "$base/bin/manager"
chmod 755 "$base/bin/manager"
chown root:root "$base/bin/manager"
ln -s "$base/bin/manager" "$base/betterdesk-config"
BETTERDESK_SUDOERS_DIR="$base/sudoers" install_betterdesk_config_sudoers "$base/betterdesk-config" >/dev/null
grant="$base/sudoers/betterdesk-config"
[ "$(owner_mode "$grant")" = "root:root 440" ] || fail "sudoers grant must be root:root 440"
grep -q "NOPASSWD: $base/betterdesk-config" "$grant" || fail "sudoers grant is missing the command path"
visudo -cf "$grant" >/dev/null 2>&1 || fail "sudoers grant does not parse"

chown "$svc:$group" "$base/bin/manager"
rm -f "$grant"
BETTERDESK_SUDOERS_DIR="$base/sudoers" install_betterdesk_config_sudoers "$base/betterdesk-config" >/dev/null
[ ! -e "$grant" ] || fail "a user-writable target must not receive a passwordless grant"

echo "PASS: instance ownership and betterdesk-config grant"
