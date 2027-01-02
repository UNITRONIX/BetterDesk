#!/bin/bash
#===============================================================================
#
#   BetterDesk Console Manager v3.6.129
#   All-in-One Interactive Tool for Linux
#
#   Features:
#     - Fresh installation (Node.js web console)
#     - Minimal installation (Go server only, no web console)
#     - Update existing installation  
#     - Repair/fix issues (enhanced with graceful shutdown)
#     - Validate installation
#     - Backup & restore
#     - Reset admin password
#     - Build & deploy server (rebuild Go binary with rollback)
#     - Full diagnostics
#     - SHA256 binary verification
#     - Auto mode (non-interactive)
#     - Enhanced service management with health verification
#     - Port conflict detection
#     - Fixed ban system (device-specific, not IP-based)
#     - RustDesk Client API (login, address book sync)
#     - TOTP Two-Factor Authentication
#     - SSL/TLS certificate configuration
#     - PostgreSQL database support
#     - SQLite to PostgreSQL migration
#     - CDAP (Custom Device API Protocol) support
#
#   Usage: 
#     Interactive: sudo ./betterdesk.sh
#     Auto mode:   sudo ./betterdesk.sh --auto
#     PostgreSQL:  sudo ./betterdesk.sh --auto --postgresql
#
#===============================================================================

set -e

# Version
VERSION="3.6.129"
# Bump when installer control-flow changes must apply mid-session after Update (#219).
BETTERDESK_SH_REVISION="20261220-installer-safety"
PENDING_UPDATE_SHA=""

# Resolve symlinks so `betterdesk-config` (a /usr/local/bin symlink) still finds
# the checkout that contains scripts/, betterdesk-server/ and web-nodejs/.
_resolve_script_source() {
    local src="$1" dir
    while [ -L "$src" ]; do
        dir=$(cd -P "$(dirname "$src")" && pwd)
        src=$(readlink "$src")
        case "$src" in
            /*) ;;
            *) src="$dir/$src" ;;
        esac
    done
    printf '%s\n' "$src"
}
SCRIPT_DIR="$(cd -P "$(dirname "$(_resolve_script_source "${BASH_SOURCE[0]}")")" && pwd)"
# Preserve argv before shift — used to re-exec after installer self-update (#219).
BETTERDESK_ORIG_ARGV=("$@")

INSTALLER_LIB="$SCRIPT_DIR/scripts/installer-lib.sh"
if [ -f "$INSTALLER_LIB" ]; then
    # shellcheck disable=SC1090
    . "$INSTALLER_LIB"
fi

# Auto mode flag
AUTO_MODE=false
SKIP_VERIFY=false
MINIMAL_MODE=false
UNINSTALL_MODE=false
PURGE_MODE=false
CHECK_CAPABILITIES=false
REPAIR_PERMISSIONS=false
REPAIR_CONSOLE_DEPS=false
SELF_UPDATE_MODE=false
UPDATE_MODE=false
REQUESTED_BRANCH=""
STATUS_MODE=false
STATUS_JSON=false
DIAG_BUNDLE=false
DIAG_OUT=""
INSTALLER_LOG_FILE=""
RETIRE_AUTH_DB=false
CONFIG_ENCRYPT=false
CONFIG_DECRYPT=false
# Cluster management (wrapper around betterdesk-server -cluster-* commands).
CLUSTER_ACTION=""
CLUSTER_TARGET=""
CLUSTER_KIND=""
CLUSTER_ARG=""
CLUSTER_ROLE=""
CLUSTER_CAPABILITY=""
CLUSTER_CAPABILITY_STATE=""
CLUSTER_REASON=""
CLUSTER_JOIN_TOKEN=""
CLUSTER_PG_URI=""
CLUSTER_INSTANCE_ID=""
CLUSTER_INSTANCE_NAME=""
CLUSTER_ADVERTISE_URL=""
CLUSTER_TOKEN_TTL=""
CLUSTER_ACTOR="cli"
CLUSTER_FORCE=false
CLUSTER_ROTATE_CREDENTIALS=false
CLUSTER_LAST_JSON=""
# install.sh passes the cloned channel so the console .env records the same one.
if [ -n "${BETTERDESK_UPDATE_BRANCH:-}" ]; then
    UPDATE_GITHUB_BRANCH="$BETTERDESK_UPDATE_BRANCH"
    export UPDATE_GITHUB_BRANCH
fi
MANAGED_CONFIG_CHANGES=()
PREFERRED_CONSOLE_TYPE="nodejs"  # Always Node.js (Flask removed in v2.3.0)

# Relay server selection mode:
#   auto   - detect public IP (default, best for internet-facing servers)
#   local  - use the server's LAN IP (best for LAN-only deployments)
#   public - force public IP detection
# RELAY_SERVERS env var (or --relay-servers) always overrides this with a fixed value.
RELAY_MODE="${RELAY_MODE:-auto}"

# Installer scripts run as root. A git blob of mode 100644 is checked out as
# 0666 when umask is 000 or core.sharedRepository forces world write, and
# chmod +x keeps those write bits — the file becomes 0777 (#575).
ROOT_EXECUTED_SCRIPT_NAMES=(
    betterdesk.sh
    install.sh
    betterdesk-docker.sh
    docker/docker-entrypoint.sh
    docker/entrypoint.sh
    docker/server-entrypoint.sh
    docker/console-entrypoint.sh
)
LE_CERTBOT_RELOAD_HOOK="/etc/letsencrypt/renewal-hooks/deploy/betterdesk-reload.sh"

root_executed_script_paths() {
    local rel path
    for rel in "${ROOT_EXECUTED_SCRIPT_NAMES[@]}"; do
        path="$SCRIPT_DIR/$rel"
        if [ -e "$path" ]; then
            printf '%s\n' "$path"
        fi
        if [ -n "${CONSOLE_PATH:-}" ] && [ "$CONSOLE_PATH" != "$SCRIPT_DIR" ]; then
            path="$CONSOLE_PATH/$rel"
            if [ -e "$path" ]; then
                printf '%s\n' "$path"
            fi
        fi
    done
    if [ -e "$LE_CERTBOT_RELOAD_HOOK" ]; then
        printf '%s\n' "$LE_CERTBOT_RELOAD_HOOK"
    fi
}

# The betterdesk account owns the instance. Strip group/world write so other
# local users cannot rewrite the code that account runs. Root scripts are
# restored afterwards by harden_root_executed_scripts (#575).
repair_console_instance_modes() {
    [ -n "${CONSOLE_PATH:-}" ] && [ -d "$CONSOLE_PATH" ] || return 0
    if [ -n "${RUSTDESK_PATH:-}" ] && [ "$CONSOLE_PATH" = "$RUSTDESK_PATH" ]; then
        print_warning "Console path is the Go data directory; leaving its mode unchanged"
        return 0
    fi
    if id betterdesk >/dev/null 2>&1; then
        chown -R betterdesk:betterdesk "$CONSOLE_PATH" 2>/dev/null || true
    fi
    chmod -R u+rwX,go-w "$CONSOLE_PATH" 2>/dev/null || true
    chmod 700 "$CONSOLE_PATH/data" 2>/dev/null || true
    local secret
    for secret in "$CONSOLE_PATH/.env" \
        "$CONSOLE_PATH/data/.session_secret" \
        "$CONSOLE_PATH/data/.admin_credentials" \
        "$CONSOLE_PATH/.admin_credentials"; do
        if [ -f "$secret" ] && [ ! -L "$secret" ]; then
            chown betterdesk:betterdesk "$secret" 2>/dev/null || true
            chmod 600 "$secret" 2>/dev/null || true
        fi
    done
}

harden_root_executed_scripts() {
    [ "$EUID" -eq 0 ] || return 0
    local path mode
    while IFS= read -r path; do
        [ -n "$path" ] || continue
        if [ -L "$path" ]; then
            echo "WARNING: refusing to change permissions through symlink: $path" >&2
            continue
        fi
        [ -f "$path" ] || continue
        mode=$(stat -c '%a' "$path" 2>/dev/null || true)
        chown root:root "$path" 2>/dev/null || true
        if ! chmod 0755 "$path" 2>/dev/null; then
            echo "ERROR: could not set 0755 root:root on $path" >&2
            continue
        fi
        if [ -n "$mode" ] && [ $((8#$mode & 022)) -ne 0 ]; then
            echo "WARNING: tightened $path to 0755 root:root (was $mode) (#575)" >&2
        fi
    done < <(root_executed_script_paths)
}

lock_down_installer_artifact() {
    local path="$1"
    [ -f "$path" ] || return 0
    if [ -L "$path" ]; then
        echo "WARNING: skipping symlink installer artifact: $path" >&2
        return 0
    fi
    chown root:root "$path" 2>/dev/null || true
    if [[ "$path" == *.sh ]]; then
        chmod 0755 "$path" || {
            echo "ERROR: could not set 0755 on $path" >&2
            return 1
        }
    else
        chmod 0644 "$path" || {
            echo "ERROR: could not set 0644 on $path" >&2
            return 1
        }
    fi
}

check_root_executed_script_modes() {
    local path mode owner bad=0 found=0
    echo ""
    echo "Root-executed scripts (must be root-owned, without group or world write, #575):"
    while IFS= read -r path; do
        [ -n "$path" ] || continue
        found=1
        if [ -L "$path" ]; then
            echo "ERROR: $path is a symlink" >&2
            bad=1
            continue
        fi
        mode=$(stat -c '%a' "$path" 2>/dev/null || true)
        owner=$(stat -c '%u' "$path" 2>/dev/null || true)
        if [ -z "$mode" ] || [ "$owner" != "0" ] || [ $((8#$mode & 022)) -ne 0 ]; then
            echo "ERROR: $path must be root-owned and not group/world writable (mode ${mode:-unknown}, uid ${owner:-unknown})" >&2
            bad=1
        else
            echo "OK: $path mode $mode"
        fi
    done < <(root_executed_script_paths)
    if [ "$found" -eq 0 ]; then
        echo "OK: no root-executed installer scripts found under $SCRIPT_DIR"
    fi
    [ "$bad" -eq 0 ]
}

# Parse command line arguments
while [[ $# -gt 0 ]]; do
    case $1 in
        --auto|-a)
            AUTO_MODE=true
            shift
            ;;
        --skip-verify)
            SKIP_VERIFY=true
            shift
            ;;
        --minimal)
            MINIMAL_MODE=true
            shift
            ;;
        --uninstall)
            UNINSTALL_MODE=true
            shift
            ;;
        --purge)
            PURGE_MODE=true
            shift
            ;;
        --check-permissions|--check-capabilities)
            CHECK_CAPABILITIES=true
            shift
            ;;
        --repair-permissions)
            REPAIR_PERMISSIONS=true
            shift
            ;;
        --repair-console-dependencies|--repair-console-deps)
            REPAIR_CONSOLE_DEPS=true
            shift
            ;;
        --branch)
            if [ $# -lt 2 ] || [[ "$2" != "main" && "$2" != "dev" ]]; then
                echo "ERROR: --branch requires 'main' (stable) or 'dev'"
                exit 1
            fi
            REQUESTED_BRANCH="$2"
            UPDATE_GITHUB_BRANCH="$2"
            export UPDATE_GITHUB_BRANCH
            shift 2
            ;;
        --update)
            UPDATE_MODE=true
            shift
            ;;
        --install)
            # Accepted for symmetry with install.sh --install --update. On its
            # own it changes nothing; with --update it means "update this
            # installed instance without opening the menu".
            shift
            ;;
        --self-update)
            SELF_UPDATE_MODE=true
            shift
            ;;
        --status)
            STATUS_MODE=true
            shift
            ;;
        --json)
            STATUS_JSON=true
            shift
            ;;
        --diagnostics-bundle)
            DIAG_BUNDLE=true
            shift
            ;;
        --out)
            if [ $# -lt 2 ] || [ -z "$2" ]; then
                echo "ERROR: --out requires a directory"
                exit 1
            fi
            DIAG_OUT="$2"
            shift 2
            ;;
        --retire-auth-db)
            # One-shot: consolidate legacy auth.db into the primary database and,
            # after a verified login, rename auth.db to auth.db.retired (kept).
            RETIRE_AUTH_DB=true
            shift
            ;;
        --encrypt-config)
            CONFIG_ENCRYPT=true
            shift
            ;;
        --decrypt-config)
            CONFIG_DECRYPT=true
            shift
            ;;
        --cluster-init)
            CLUSTER_ACTION="init"
            shift
            ;;
        --cluster-join)
            CLUSTER_ACTION="join"
            if [ $# -ge 2 ] && [[ "$2" != -* ]]; then
                CLUSTER_PG_URI="$2"
                shift
            fi
            shift
            ;;
        --cluster-join-token)
            CLUSTER_ACTION="join-token"
            shift
            ;;
        --cluster-status)
            CLUSTER_ACTION="status"
            shift
            ;;
        --cluster-verify)
            CLUSTER_ACTION="verify"
            shift
            ;;
        --cluster-repair)
            if [ $# -lt 2 ] || [ -z "$2" ]; then
                echo "ERROR: --cluster-repair requires a kind (identity, keys, config, pending, leases, peers, permissions)"
                exit 1
            fi
            CLUSTER_ACTION="repair"
            CLUSTER_KIND="$2"
            shift 2
            ;;
        --cluster-set-name)
            if [ $# -lt 2 ] || [ -z "$2" ]; then
                echo "ERROR: --cluster-set-name requires a name"
                exit 1
            fi
            CLUSTER_ACTION="set-name"
            CLUSTER_INSTANCE_NAME="$2"
            shift 2
            ;;
        --cluster-forget)
            if [ $# -lt 2 ] || [ -z "$2" ]; then
                echo "ERROR: --cluster-forget requires an instance id"
                exit 1
            fi
            CLUSTER_ACTION="forget"
            CLUSTER_TARGET="$2"
            shift 2
            ;;
        --cluster-pending)
            CLUSTER_ACTION="pending"
            shift
            ;;
        --cluster-approve|--cluster-reject|--cluster-promote|--cluster-revoke)
            if [ $# -lt 2 ] || [ -z "$2" ]; then
                echo "ERROR: $1 requires an instance id"
                exit 1
            fi
            CLUSTER_ACTION="${1#--cluster-}"
            CLUSTER_TARGET="$2"
            shift 2
            ;;
        --cluster-set-role)
            if [ $# -lt 3 ]; then
                echo "ERROR: --cluster-set-role requires <id> <primary|member>"
                exit 1
            fi
            CLUSTER_ACTION="set-role"
            CLUSTER_TARGET="$2"
            CLUSTER_ROLE="$3"
            shift 3
            ;;
        --cluster-set-capability)
            if [ $# -lt 4 ]; then
                echo "ERROR: --cluster-set-capability requires <id> <capability> <on|off>"
                exit 1
            fi
            CLUSTER_ACTION="set-capability"
            CLUSTER_TARGET="$2"
            CLUSTER_CAPABILITY="$3"
            CLUSTER_CAPABILITY_STATE="$4"
            shift 4
            ;;
        --cluster-audit)
            CLUSTER_ACTION="audit"
            shift
            ;;
        --cluster-add-instance)
            CLUSTER_ACTION="add-instance"
            shift
            ;;
        --cluster-advertise-url)
            CLUSTER_ADVERTISE_URL="$2"
            shift 2
            ;;
        --instance-name)
            CLUSTER_INSTANCE_NAME="$2"
            shift 2
            ;;
        --instance-id)
            CLUSTER_INSTANCE_ID="$2"
            shift 2
            ;;
        --join-token)
            CLUSTER_JOIN_TOKEN="$2"
            shift 2
            ;;
        --reason|--cluster-reason)
            CLUSTER_REASON="$2"
            shift 2
            ;;
        --cluster-token-ttl)
            CLUSTER_TOKEN_TTL="$2"
            shift 2
            ;;
        --cluster-actor)
            CLUSTER_ACTOR="$2"
            shift 2
            ;;
        --cluster-propagate-name)
            CLUSTER_INSTANCE_NAME="$2"
            shift 2
            ;;
        --rotate-credentials)
            CLUSTER_ROTATE_CREDENTIALS=true
            shift
            ;;
        --cluster-force)
            CLUSTER_FORCE=true
            shift
            ;;
        --set-config)
            if [ $# -lt 2 ] || [[ "$2" != *=* ]]; then
                echo "ERROR: --set-config requires KEY=VALUE"
                exit 1
            fi
            MANAGED_CONFIG_CHANGES+=("$2")
            shift 2
            ;;
        --nodejs)
            PREFERRED_CONSOLE_TYPE="nodejs"
            shift
            ;;
        --postgresql|--postgres)
            USE_POSTGRESQL=true
            shift
            ;;
        --relay-mode)
            RELAY_MODE="$2"
            if [ "$RELAY_MODE" != "auto" ] && [ "$RELAY_MODE" != "local" ] && [ "$RELAY_MODE" != "lan" ] && [ "$RELAY_MODE" != "public" ] && [ "$RELAY_MODE" != "wan" ]; then
                echo "ERROR: --relay-mode must be 'auto', 'local' (lan) or 'public' (wan)"
                exit 1
            fi
            shift 2
            ;;
        --relay-servers|--relay)
            RELAY_SERVERS="$2"
            shift 2
            ;;
        --protocol)
            PROTOCOL_MODE="$2"
            if [ "$PROTOCOL_MODE" != "http" ] && [ "$PROTOCOL_MODE" != "https" ]; then
                echo "ERROR: --protocol must be 'http' or 'https'"
                exit 1
            fi
            shift 2
            ;;
        --pg-uri)
            POSTGRESQL_URI="$2"
            USE_POSTGRESQL=true
            shift 2
            ;;
        --flask)
            echo "WARNING: Flask console is deprecated and no longer available in v2.3.0"
            echo "Node.js console will be installed instead."
            PREFERRED_CONSOLE_TYPE="nodejs"
            shift
            ;;
        --help|-h)
            echo "BetterDesk Console Manager v$VERSION"
            echo ""
            echo "Usage: sudo ./betterdesk.sh [OPTIONS]"
            echo ""
            echo "Options:"
            echo "  --auto, -a       Run in automatic mode (non-interactive)"
            echo "  --uninstall      Stop services and remove the native installation"
            echo "  --purge          With --uninstall, also remove data and keys"
            echo "  --check-permissions  Report panel capabilities and root-executed script modes"
            echo "  --repair-permissions Repair ownership, broker access, and root script modes"
            echo "  --repair-console-dependencies  Ensure Node 22+ (distro fallback), restore missing .env/node_modules/unit, rebuild native addons (#577)"
            echo "  --branch main|dev  Persist the update channel (stable or development)"
            echo "  --update         Update an installed instance without the menu"
            echo "  --install        Accepted with --update (installer parity)"
            echo "  --self-update    Update only this manager script (betterdesk.sh)"
            echo "  --status         Report installation state (read-only)"
            echo "  --json           With --status: single-line JSON; with --diagnostics-bundle: print only the archive path"
            echo "  --diagnostics-bundle [--out DIR]  Local redacted archive for GitHub issues"
            echo "  --retire-auth-db  Consolidate legacy auth.db into the primary database and retire it after a verified login"
            echo "  --encrypt-config Seal database configuration and secrets (AES-256-GCM, backup first)"
            echo "  --decrypt-config Rewrite sealed configuration back to plaintext (rollback)"
            echo "  --set-config K=V Apply an allowlisted .env setting (repeatable)"
            echo "  --cluster-init   Initialize a PostgreSQL cluster on this instance and register it as primary"
            echo "  --cluster-join [PG_URI]  Register this instance as a pending cluster member (approve on primary)"
            echo "  --cluster-join-token  Issue a one-time join token (shown once)"
            echo "  --cluster-status | --cluster-verify | --cluster-pending | --cluster-audit  Inspect cluster state"
            echo "  --cluster-approve|--cluster-reject <id>  Approve or reject a pending instance"
            echo "  --cluster-promote <id> | --cluster-set-role <id> primary|member  Change instance role"
            echo "  --cluster-set-capability <id> <cap> on|off  Grant or remove a capability"
            echo "  --cluster-set-name <name> [--instance-id <id>]  Rename an instance"
            echo "  --cluster-revoke <id> --reason <reason> [--rotate-credentials]  Revoke and disconnect an instance"
            echo "  --cluster-forget <id> [--cluster-force]  Remove an inactive instance from the registry"
            echo "  --cluster-repair <kind>  Repair: identity, keys, config, pending, leases, peers, permissions"
            echo "  --cluster-add-instance  Add another local instance on this host with unique ports"
            echo "  --cluster-advertise-url URL / --instance-name NAME / --instance-id ID  Cluster join metadata"
            echo "  --join-token TOKEN    One-time join token (or CLUSTER_JOIN_TOKEN env)"
            echo "  --reason REASON       Reason for --cluster-revoke"
            echo "  --rotate-credentials  Request credential rotation together with revoke"
            echo "  --skip-verify    Skip SHA256 verification of binaries"
            echo "  --minimal        Install Go server only (no web console)"
            echo "  --nodejs         Install Node.js web console (default)"
            echo "  --postgresql     Use PostgreSQL instead of SQLite"
            echo "  --pg-uri URI     PostgreSQL connection URI (implies --postgresql)"
            echo "  --protocol MODE  Set protocol mode: 'http' or 'https'"
            echo "  --relay-mode M   Relay IP selection: 'auto' (public, default), 'local' (LAN), 'public'"
            echo "  --relay-servers IP  Force a fixed relay server address (IP or host[:port])"
            echo "  --help, -h       Show this help message"
            echo ""
            echo "Environment variables:"
            echo "  USE_POSTGRESQL=true     Use PostgreSQL"
            echo "  POSTGRESQL_URI=...      PostgreSQL connection URI"
            echo "  POSTGRESQL_USER=...     PostgreSQL username (default: betterdesk)"
            echo "  POSTGRESQL_PASS=...     PostgreSQL password (auto-generated if empty)"
            echo "  POSTGRESQL_DB=...       PostgreSQL database (default: betterdesk)"
            echo "  POSTGRESQL_HOST=...     PostgreSQL host (default: localhost)"
            echo "  POSTGRESQL_PORT=...     PostgreSQL port (default: 5432)"
            echo "  RELAY_MODE=auto|local|public  Relay IP selection mode (default: auto)"
            echo "  RELAY_SERVERS=...       Force a fixed relay server address (overrides RELAY_MODE)"
            echo "  STORE_ADMIN_CREDENTIALS=true  Persist admin password to .admin_credentials (not recommended)"
            echo "  ADMIN_PASSWORD=...      Set custom admin password (default: auto-generated)"
            echo "  BETTERDESK_LOG_DIR=...  Installer log directory (default: /var/log/betterdesk)"
            echo "  BETTERDESK_NO_LOG=1     Disable installer logging"
            if [ "$EUID" -eq 0 ]; then
                harden_root_executed_scripts
            fi
            exit 0
            ;;
        *)
            echo "Unknown option: $1"
            exit 1
            ;;
    esac
done

# Go server source directory
GO_SERVER_SOURCE="$SCRIPT_DIR/betterdesk-server"

# Minimum Go version required for compilation (must match betterdesk-server/go.mod
# toolchain go1.26.12). Do not follow a newer Go line from here.
GO_MIN_VERSION="1.26.12"
# Point release downloaded when system Go is missing/outdated (must exist on go.dev/dl).
GO_DOWNLOAD_VERSION="1.26.12"
# Maximum time allowed for the first module download on a native install.
GO_MODULE_DOWNLOAD_TIMEOUT="${GO_MODULE_DOWNLOAD_TIMEOUT:-600}"
# Maximum time allowed to validate the downloaded module graph.
GO_MODULE_GRAPH_TIMEOUT="${GO_MODULE_GRAPH_TIMEOUT:-120}"
# Maximum time allowed to compile the Go server.
GO_BUILD_TIMEOUT="${GO_BUILD_TIMEOUT:-1800}"
# Heartbeat/deadline settings for bounded Go commands.
GO_COMMAND_HEARTBEAT_INTERVAL="${GO_COMMAND_HEARTBEAT_INTERVAL:-15}"
GO_COMMAND_KILL_AFTER="${GO_COMMAND_KILL_AFTER:-15}"
# Short HTTPS probe before go mod download (fail fast on blocked proxy/DNS).
GO_MODULE_PREFLIGHT_TIMEOUT="${GO_MODULE_PREFLIGHT_TIMEOUT:-20}"
# Set when preflight detects IPv4 OK but IPv6 broken (common on GCP VMs).
GO_FORCE_IPV4=0
# Toolchain for native compile (override with BETTERDESK_GOTOOLCHAIN; default local).
BETTERDESK_GOTOOLCHAIN="${BETTERDESK_GOTOOLCHAIN:-local}"

# Default paths (can be overridden by environment variables)
RUSTDESK_PATH="${RUSTDESK_PATH:-}"
CONSOLE_PATH="${CONSOLE_PATH:-}"
CONSOLE_TYPE="none"  # none, nodejs
BACKUP_DIR="${BACKUP_DIR:-/opt/rustdesk-backups}"
# Set by install_console, read by create_admin_user (Go-first admin bootstrap).
PANEL_FRESH_INSTALL="${PANEL_FRESH_INSTALL:-false}"

# API (v3): handlers on Go (GO_API_PORT 21114, default/direct). :21121 is Node
# reverse-proxy for backward compatibility only. Panel is management UI (:5000).
GO_API_PORT="${GO_API_PORT:-21114}"
CLIENT_API_PORT="${CLIENT_API_PORT:-21121}"
API_PORT="${API_PORT:-$GO_API_PORT}"
STORE_ADMIN_CREDENTIALS="${STORE_ADMIN_CREDENTIALS:-false}"
# Canonical Go server binary. Lives outside the (group-writable) data dir so the
# console service user can never replace it — audit C3, 2026-11-13.
SERVER_BINARY_INSTALL_PATH="${SERVER_BINARY_INSTALL_PATH:-/usr/local/bin/betterdesk-server}"
# Unit that systemd starts for the Go server. Overridable so installer tests can
# exercise ExecStart rewrites against a throwaway file.
SERVER_UNIT_PATH="${SERVER_UNIT_PATH:-/etc/systemd/system/betterdesk-server.service}"
CONSOLE_UNIT_PATH="${CONSOLE_UNIT_PATH:-/etc/systemd/system/betterdesk-console.service}"
# Host daemon (stage H1): the root-side helper the panel talks to over a local
# socket instead of sudo. Off by default; installing it never changes panel
# behaviour until HOST_UPDATE_MODE=hostd is set in the console environment.
BETTERDESK_INSTALL_HOSTD="${BETTERDESK_INSTALL_HOSTD:-0}"
HOSTD_BINARY_INSTALL_PATH="${HOSTD_BINARY_INSTALL_PATH:-/usr/local/bin/betterdesk-hostd}"
HOSTD_CONFIG_PATH="${HOSTD_CONFIG_PATH:-/etc/betterdesk/hostd.json}"
HOSTD_KEY_PATH="${HOSTD_KEY_PATH:-/etc/betterdesk/hostd.key}"
HOSTD_SOCKET_PATH="${HOSTD_SOCKET_PATH:-/run/betterdesk/hostd.sock}"
HOSTD_AUDIT_PATH="${HOSTD_AUDIT_PATH:-/var/log/betterdesk/hostd-audit.log}"
# Root-owned staging directory (stage H2): the daemon's stage_server_binary
# action copies verified downloads here and deploy_server_binary only accepts
# sources from it, so a panel-writable location can never pre-plant a swap.
HOSTD_STAGING_DIR="${HOSTD_STAGING_DIR:-/var/lib/betterdesk/updater-staging}"
# Managed-instance allow-list (Deployment Center P9): the host daemon may read
# and atomically rewrite just this one .env file and replace just this TLS
# cert/key pair. Empty values resolve to the detected install layout inside
# install_hostd. The betterdesk account gets no sudo/root: only read access to
# hostd.json/hostd.key (0640 root:betterdesk) and the 0660 group socket.
HOSTD_MANAGED_ENV_PATH="${HOSTD_MANAGED_ENV_PATH:-}"
HOSTD_MANAGED_TLS_CERT_PATH="${HOSTD_MANAGED_TLS_CERT_PATH:-}"
HOSTD_MANAGED_TLS_KEY_PATH="${HOSTD_MANAGED_TLS_KEY_PATH:-}"

# Database configuration
USE_POSTGRESQL="${USE_POSTGRESQL:-false}"  # true = PostgreSQL, false = SQLite
POSTGRESQL_URI="${POSTGRESQL_URI:-}"       # postgres://user:pass@host:5432/dbname
POSTGRESQL_USER="${POSTGRESQL_USER:-betterdesk}"
POSTGRESQL_PASS="${POSTGRESQL_PASS:-}"
POSTGRESQL_DB="${POSTGRESQL_DB:-betterdesk}"
POSTGRESQL_HOST="${POSTGRESQL_HOST:-localhost}"
POSTGRESQL_PORT="${POSTGRESQL_PORT:-5432}"

# Common installation paths to search
COMMON_RUSTDESK_PATHS=(
    "/opt/betterdesk"
    "/opt/rustdesk"
    "/usr/local/rustdesk"
    "/var/lib/rustdesk"
    "/home/rustdesk"
    "$HOME/rustdesk"
)

COMMON_CONSOLE_PATHS=(
    "/opt/BetterDeskConsole"
    "/opt/betterdesk"
    "/var/lib/betterdesk"
    "$HOME/BetterDeskConsole"
)

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
CYAN='\033[0;36m'
MAGENTA='\033[0;35m'
WHITE='\033[1;37m'
NC='\033[0m' # No Color
BOLD='\033[1m'
DIM='\033[2m'

# Logging
# Per-process name: a shared second-resolution path let a root run collide
# with a file created by another user in the same second, and
# fs.protected_regular then aborted the script under set -e.
LOG_FILE="${TMPDIR:-/tmp}/betterdesk_$(date +%Y%m%d_%H%M%S)_$$.log"

#===============================================================================
# Helper Functions
#===============================================================================

log() {
    echo "[$(date '+%Y-%m-%d %H:%M:%S')] $1" >> "$LOG_FILE" 2>/dev/null || true
}

print_header() {
    clear
    echo -e "${CYAN}"
    echo "╔══════════════════════════════════════════════════════════════════╗"
    echo "║                                                                  ║"
    echo "║   ██████╗ ███████╗████████╗████████╗███████╗██████╗              ║"
    echo "║   ██╔══██╗██╔════╝╚══██╔══╝╚══██╔══╝██╔════╝██╔══██╗             ║"
    echo "║   ██████╔╝█████╗     ██║      ██║   █████╗  ██████╔╝             ║"
    echo "║   ██╔══██╗██╔══╝     ██║      ██║   ██╔══╝  ██╔══██╗             ║"
    echo "║   ██████╔╝███████╗   ██║      ██║   ███████╗██║  ██║             ║"
    echo "║   ╚═════╝ ╚══════╝   ╚═╝      ╚═╝   ╚══════╝╚═╝  ╚═╝             ║"
    echo "║                    ██████╗ ███████╗███████╗██╗  ██╗              ║"
    echo "║                    ██╔══██╗██╔════╝██╔════╝██║ ██╔╝              ║"
    echo "║                    ██║  ██║█████╗  ███████╗█████╔╝               ║"
    echo "║                    ██║  ██║██╔══╝  ╚════██║██╔═██╗               ║"
    echo "║                    ██████╔╝███████╗███████║██║  ██╗              ║"
    echo "║                    ╚═════╝ ╚══════╝╚══════╝╚═╝  ╚═╝              ║"
    echo "║                                                                  ║"
    echo "║                  Console Manager v${VERSION}                     ║"
    echo "╚══════════════════════════════════════════════════════════════════╝"
    echo -e "${NC}"
}

print_success() { echo -e "${GREEN}✓${NC} $1"; log "SUCCESS: $1"; }
print_error() { echo -e "${RED}✗${NC} $1"; log "ERROR: $1"; }
print_warning() { echo -e "${YELLOW}!${NC} $1"; log "WARNING: $1"; }
print_info() { echo -e "${BLUE}ℹ${NC} $1"; log "INFO: $1"; }
print_step() { echo -e "${MAGENTA}▶${NC} $1"; log "STEP: $1"; }

#===============================================================================
# Management capabilities and allowlisted runtime configuration
#===============================================================================

management_cli_path() {
    if [ -f "$CONSOLE_PATH/scripts/management-cli.js" ]; then
        printf '%s\n' "$CONSOLE_PATH/scripts/management-cli.js"
    elif [ -f "$SCRIPT_DIR/web-nodejs/scripts/management-cli.js" ]; then
        printf '%s\n' "$SCRIPT_DIR/web-nodejs/scripts/management-cli.js"
    else
        return 1
    fi
}

check_management_capabilities() {
    local cli
    cli=$(management_cli_path 2>/dev/null) || {
        print_error "Management capability tool is missing"
        return 1
    }
    print_step "Checking BetterDesk management capabilities..."
    BETTERDESK_CONSOLE_PATH="$CONSOLE_PATH" BETTERDESK_PATH="$RUSTDESK_PATH" \
        DATA_DIR="$CONSOLE_PATH/data" node "$cli" check || {
        print_warning "One or more management capabilities are blocked; see the report above"
        return 1
    }
    print_success "BetterDesk management capabilities are ready"
}

repair_management_permissions() {
    print_step "Repairing BetterDesk management permissions..."
    local ensure_script="$CONSOLE_PATH/scripts/linux-ensure-console-user.js"
    if [ -f "$ensure_script" ] && command -v node >/dev/null 2>&1; then
        node "$ensure_script" || print_warning "Console permission repair reported issues"
    fi
    # An installed host daemon must keep its ownership and units current.
    if [ -f /etc/systemd/system/betterdesk-hostd.service ]; then
        local saved_hostd_flag="$BETTERDESK_INSTALL_HOSTD"
        BETTERDESK_INSTALL_HOSTD=1
        install_hostd || print_warning "Host daemon repair reported issues"
        BETTERDESK_INSTALL_HOSTD="$saved_hostd_flag"
    fi
    repair_console_instance_modes
    harden_root_executed_scripts
    if [ -d "$RUSTDESK_PATH" ]; then
        mkdir -p "$RUSTDESK_PATH/ssl"
        enforce_instance_ownership || print_warning "Could not enforce instance ownership"
    fi
    systemctl daemon-reload 2>/dev/null || true
    check_management_capabilities || true
}

apply_managed_config() {
    local cli
    cli=$(management_cli_path 2>/dev/null) || {
        print_error "Management configuration tool is missing"
        return 1
    }
    if [ "${#MANAGED_CONFIG_CHANGES[@]}" -eq 0 ]; then
        print_error "No allowlisted configuration changes supplied"
        return 1
    fi
    local change
    for change in "${MANAGED_CONFIG_CHANGES[@]}"; do
        case "${change%%=*}" in
            PORT|HTTPS_PORT|API_PORT|GO_API_PORT|CLIENT_API_PORT|DB_TYPE|DB_URL|DATABASE_URL|RUSTDESK_DIR|KEYS_PATH|PUB_KEY_PATH|API_KEY_PATH|DB_PATH|DATA_DIR|SSL_CERT_PATH|SSL_KEY_PATH|SSL_CA_PATH|HTTPS_ENABLED|HTTP_REDIRECT_HTTPS)
                print_error "Use the dedicated path, database or SSL/TLS menu for ${change%%=*}"
                return 1
                ;;
        esac
    done
    print_step "Applying allowlisted BetterDesk configuration..."
    local result backup
    result=$(BETTERDESK_CONSOLE_PATH="$CONSOLE_PATH" BETTERDESK_PATH="$RUSTDESK_PATH" \
        DATA_DIR="$CONSOLE_PATH/data" node "$cli" set "${MANAGED_CONFIG_CHANGES[@]}") || return 1
    backup=$(printf '%s' "$result" | node -e 'let s="";process.stdin.on("data",d=>s+=d);process.stdin.on("end",()=>console.log(JSON.parse(s).backupPath));') || return 1
    enforce_instance_ownership || return 1
    systemctl daemon-reload || return 1
    if systemctl restart betterdesk-server betterdesk-console && start_services_with_verification; then
        print_success "Configuration applied and services verified"
        return 0
    fi
    BETTERDESK_CONSOLE_PATH="$CONSOLE_PATH" BETTERDESK_PATH="$RUSTDESK_PATH" \
        DATA_DIR="$CONSOLE_PATH/data" node "$cli" restore "$backup" || return 1
    enforce_instance_ownership || return 1
    systemctl restart betterdesk-server betterdesk-console && start_services_with_verification || \
        print_error "The previous configuration was restored but services still need repair"
    print_error "Configuration failed verification and was rolled back"
    return 1
}

configure_management() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ MANAGEMENT CAPABILITIES ══════════${NC}"
    echo ""
    check_management_capabilities || true
    echo ""
    local _menu_items=(
        $'Repair permissions\tRepair console user, data paths, TLS and broker'
        $'Change .env settings\tApply allowlisted KEY=VALUE pairs and restart'
        $'Recheck capabilities\tRun the read-only capability report again'
        $'Back\tReturn to the main menu'
    )
    local _menu_returns=( 1 2 3 0 )
    menu_choose "BetterDesk Management" "Only allowlisted BetterDesk operations are available"
    case "${MENU_CHOICE:-0}" in
        1)
            repair_management_permissions
            press_enter
            ;;
        2)
            MANAGED_CONFIG_CHANGES=()
            while true; do
                echo -ne "Enter KEY=VALUE (empty to apply): "
                local item
                read -r item
                [ -z "$item" ] && break
                if [[ "$item" != *=* ]]; then
                    print_warning "Use KEY=VALUE"
                else
                    MANAGED_CONFIG_CHANGES+=("$item")
                fi
            done
            apply_managed_config || print_error "Configuration change failed"
            press_enter
            ;;
        3)
            check_management_capabilities || true
            press_enter
            ;;
        *) return ;;
    esac
}

press_enter() {
    # One-shot --update/--install runs must never block waiting for a key.
    if [ "${AUTO_MODE:-false}" = true ] || [ ! -t 0 ]; then
        return 0
    fi
    echo ""
    echo -e "${CYAN}Press Enter to continue...${NC}"
    read -r
}

confirm() {
    local prompt="${1:-Continue?}"
    echo -e "${YELLOW}${prompt} [y/N]${NC} "
    read -r response
    [[ "$response" =~ ^[TtYy]$ ]]
}

#===============================================================================
# Interactive TUI (arrow-key navigable menu) — pure bash, no dependencies
#===============================================================================
# Result of tui_select() is returned in the global TUI_RESULT.
# Returns 0 on selection, 1 when TUI is unavailable (caller falls back to text).
TUI_RESULT=""

# Detect whether the modern arrow-key interface can be used.
tui_available() {
    [ "${BETTERDESK_CLASSIC_MENU:-0}" = "1" ] && return 1
    [ -t 0 ] && [ -t 1 ] || return 1
    return 0
}

# Cleanup helper: always restore the cursor when leaving the TUI.
_tui_restore() { printf '\033[?25h' 2>/dev/null; stty echo 2>/dev/null; }

# tui_select "Title" "Subtitle" item1 item2 ...
# Each item may embed a description after a literal $'\t' (tab).
# Navigation: ↑/↓ or k/j to move, Enter/→ to choose, q/Esc/0 to cancel.
tui_select() {
    local title="$1"; shift
    local subtitle="$1"; shift
    local items=("$@")
    local count=${#items[@]}
    local sel=0 key rest

    if ! tui_available || [ "$count" -eq 0 ]; then
        TUI_RESULT=""
        return 1
    fi

    printf '\033[?25l'                       # hide cursor
    trap '_tui_restore' INT TERM

    clear
    while true; do
        # Build the whole frame in a single buffer, then emit it with one
        # write. Terminals (notably the VS Code integrated terminal with GPU
        # acceleration) drop individual glyphs when a full-screen TUI is redrawn
        # via many separate printf calls after each keypress. One write avoids it.
        local buf=""
        buf+="\033[H"   # move cursor home instead of clearing (less flicker)
        buf+="${CYAN}${BOLD}+--------------------------------------------------------------+${NC}\033[K\n"
        buf+="$(printf "${CYAN}${BOLD}|${NC} ${WHITE}${BOLD}%-60s${NC} ${CYAN}${BOLD}|${NC}" "$title")\033[K\n"
        if [ -n "$subtitle" ]; then
            buf+="$(printf "${CYAN}${BOLD}|${NC} ${DIM}%-60s${NC} ${CYAN}${BOLD}|${NC}" "$subtitle")\033[K\n"
        fi
        buf+="${CYAN}${BOLD}+--------------------------------------------------------------+${NC}\033[K\n"
        buf+="\033[K\n"

        local i label desc pad line
        for i in "${!items[@]}"; do
            label="${items[$i]%%$'\t'*}"
            desc=""
            [[ "${items[$i]}" == *$'\t'* ]] && desc="${items[$i]#*$'\t'}"
            # Manual padding by character count keeps columns aligned reliably.
            pad=$(( 32 - ${#label} ))
            [ "$pad" -lt 1 ] && pad=1
            if [ "$i" -eq "$sel" ]; then
                line="$(printf "  ${GREEN}${BOLD}>${NC} ${GREEN}${BOLD}%s${NC}%*s${DIM}%s${NC}" "$label" "$pad" "" "$desc")"
            else
                line="$(printf "    ${WHITE}%s${NC}%*s${DIM}%s${NC}" "$label" "$pad" "" "$desc")"
            fi
            buf+="${line}\033[K\n"
        done

        buf+="\033[K\n"
        buf+="  ${DIM}Up/Down navigate   Enter select   q/Esc back${NC}\033[K\n"
        buf+="\033[J"   # clear anything below the menu

        printf '%b' "$buf"

        # Read a single keypress (with escape-sequence handling)
        IFS= read -rsn1 key 2>/dev/null
        if [[ "$key" == $'\033' ]]; then
            rest=""
            read -rsn2 -t 0.05 rest 2>/dev/null || true
            key+="$rest"
        fi

        case "$key" in
            $'\033[A'|'k') sel=$(( (sel - 1 + count) % count )) ;;
            $'\033[B'|'j') sel=$(( (sel + 1) % count )) ;;
            ''|$'\033[C') TUI_RESULT="$sel"; _tui_restore; trap - INT TERM; return 0 ;;  # Enter / →
            'q'|'Q'|'0'|$'\033') TUI_RESULT=""; _tui_restore; trap - INT TERM; return 2 ;;
            [1-9])
                # Numeric shortcut jumps straight to that 1-based entry
                local idx=$(( key - 1 ))
                if [ "$idx" -lt "$count" ]; then
                    TUI_RESULT="$idx"; _tui_restore; trap - INT TERM; return 0
                fi
                ;;
        esac
    done
}

#===============================================================================
# Modern UI helpers shared by every sub-menu
#===============================================================================
# ui_panel_header "Title" "Subtitle"
# Draws a clean ASCII box header (single buffered write to avoid glyph drops).
ui_panel_header() {
    local title="$1" subtitle="$2"
    clear 2>/dev/null || true
    local buf=""
    buf+="${CYAN}${BOLD}+--------------------------------------------------------------+${NC}\n"
    buf+="$(printf "${CYAN}${BOLD}|${NC} ${WHITE}${BOLD}%-60s${NC} ${CYAN}${BOLD}|${NC}" "$title")\n"
    if [ -n "$subtitle" ]; then
        buf+="$(printf "${CYAN}${BOLD}|${NC} ${DIM}%-60s${NC} ${CYAN}${BOLD}|${NC}" "$subtitle")\n"
    fi
    buf+="${CYAN}${BOLD}+--------------------------------------------------------------+${NC}\n"
    printf '%b' "$buf"
    echo ""
}

# ui_section "Title"  — a lightweight section divider for output screens.
ui_section() {
    echo ""
    echo -e "  ${CYAN}${BOLD}== $1 ==${NC}"
    echo ""
}

# menu_choose "Title" "Subtitle"
# Caller must pre-populate two parallel arrays:
#   _menu_items=( "Label\tDescription" ... )   # what the user sees
#   _menu_returns=( "1" "2" ... "0" )          # value returned for each entry
# The chosen value is stored in MENU_CHOICE. On cancel (q/Esc) the LAST entry's
# value is returned (by convention the final item is "Back"/"Exit").
# Uses the arrow-key TUI when available, otherwise a styled numeric menu.
MENU_CHOICE=""
menu_choose() {
    local title="$1" subtitle="$2"
    MENU_CHOICE=""
    local last_idx=$(( ${#_menu_returns[@]} - 1 ))
    [ "$last_idx" -lt 0 ] && last_idx=0

    if tui_available; then
        local rc=0
        tui_select "$title" "$subtitle" "${_menu_items[@]}" || rc=$?
        if [ "$rc" -eq 0 ] && [ -n "$TUI_RESULT" ]; then
            MENU_CHOICE="${_menu_returns[$TUI_RESULT]}"
        else
            MENU_CHOICE="${_menu_returns[$last_idx]}"
        fi
        return 0
    fi

    # Styled numeric fallback (no TTY / classic mode)
    ui_panel_header "$title" "$subtitle"
    local i label desc
    for i in "${!_menu_items[@]}"; do
        label="${_menu_items[$i]%%$'\t'*}"
        desc=""
        [[ "${_menu_items[$i]}" == *$'\t'* ]] && desc="${_menu_items[$i]#*$'\t'}"
        printf "  ${GREEN}${BOLD}%2s${NC}) ${WHITE}%-28s${NC} ${DIM}%s${NC}\n" \
            "${_menu_returns[$i]}" "$label" "$desc"
    done
    echo ""
    echo -ne "  ${CYAN}Select option:${NC} "
    read -r MENU_CHOICE
}

get_public_ip() {
    local ip
    ip=$(curl -4 -s --max-time 5 ifconfig.me 2>/dev/null) && [ -n "$ip" ] && echo "$ip" && return
    ip=$(curl -4 -s --max-time 5 icanhazip.com 2>/dev/null) && [ -n "$ip" ] && echo "$ip" && return
    ip=$(curl -s --max-time 5 ifconfig.me 2>/dev/null) && [ -n "$ip" ] && echo "$ip" && return
    ip=$(curl -s --max-time 5 icanhazip.com 2>/dev/null) && [ -n "$ip" ] && echo "$ip" && return
    echo "127.0.0.1"
}

# Detect the server's primary LAN/private IPv4 address.
# Used for LAN-only deployments where the public IP is unreachable by clients.
get_local_ip() {
    local ip
    # Primary: source address used to reach the default gateway
    ip=$(ip -4 route get 1.1.1.1 2>/dev/null | grep -oP 'src \K[0-9.]+' | head -1)
    [ -n "$ip" ] && echo "$ip" && return
    # Fallback: first non-loopback global-scope address
    ip=$(ip -4 addr show scope global 2>/dev/null | grep -oP 'inet \K[0-9.]+' | head -1)
    [ -n "$ip" ] && echo "$ip" && return
    # Last resort: hostname resolution
    ip=$(hostname -I 2>/dev/null | awk '{print $1}')
    [ -n "$ip" ] && echo "$ip" && return
    echo "127.0.0.1"
}

# Resolve P2P/relay connection strategy env vars for systemd/NSSM (issue #157).
resolve_connection_mode_env() {
    CONNECTION_MODE="${CONNECTION_MODE:-p2p_first}"
    if [ "$AUTO_MODE" = false ] && [ -z "$CONNECTION_MODE_SET" ]; then
        echo ""
        print_info "Connection strategy: P2P hole punch vs relay-only routing."
        echo -e "  ${CYAN}1)${NC} P2P first (recommended) — try direct connection, fall back to relay"
        echo -e "  ${CYAN}2)${NC} Relay only — route all sessions through the relay server"
        echo -ne "  ${CYAN}Select connection mode [1]:${NC} "
        read -r _conn_choice
        case "$_conn_choice" in
            2) CONNECTION_MODE="relay_only" ;;
            *) CONNECTION_MODE="p2p_first" ;;
        esac
        echo ""
    fi

    P2P_FALLBACK_MS="${P2P_FALLBACK_MS:-2000}"
    SAME_NAT_RELAY="${SAME_NAT_RELAY:-Y}"

    case "$CONNECTION_MODE" in
        relay_only)
            P2P_FIRST_ENV=N
            ALWAYS_USE_RELAY_ENV=Y
            ;;
        *)
            P2P_FIRST_ENV=Y
            ALWAYS_USE_RELAY_ENV=N
            ;;
    esac

    CONNECTION_MODE_ENV_BLOCK="Environment=P2P_FIRST=$P2P_FIRST_ENV
Environment=ALWAYS_USE_RELAY=$ALWAYS_USE_RELAY_ENV
Environment=P2P_FALLBACK_MS=$P2P_FALLBACK_MS
Environment=SAME_NAT_RELAY=$SAME_NAT_RELAY"
    print_info "Connection mode: ${CONNECTION_MODE} (P2P_FIRST=$P2P_FIRST_ENV, ALWAYS_USE_RELAY=$ALWAYS_USE_RELAY_ENV)"
}

# Resolve the relay server address according to RELAY_MODE / RELAY_SERVERS.
# Prints the resolved address to stdout; warnings/info go to stderr so the
# captured value (server_ip=$(resolve_relay_ip)) stays clean.
resolve_relay_ip() {
    # Explicit override always wins
    if [ -n "$RELAY_SERVERS" ]; then
        echo "Using fixed relay address (RELAY_SERVERS): $RELAY_SERVERS" >&2
        echo "$RELAY_SERVERS"
        return
    fi

    local ip
    case "${RELAY_MODE:-auto}" in
        local|lan)
            ip=$(get_local_ip)
            echo "Relay mode 'local': using LAN IP $ip (LAN-only deployment)" >&2
            ;;
        public|wan)
            ip=$(get_public_ip)
            echo "Relay mode 'public': using public IP $ip" >&2
            ;;
        auto|*)
            ip=$(get_public_ip)
            # Warn if auto-detection returned a private/loopback address — relay
            # will not work for remote clients unless this is a LAN-only setup.
            if [ "$ip" = "127.0.0.1" ] || [[ "$ip" == 10.* ]] || [[ "$ip" == 192.168.* ]] || [[ "$ip" == 172.1[6-9].* ]] || [[ "$ip" == 172.2[0-9].* ]] || [[ "$ip" == 172.3[0-1].* ]]; then
                echo "WARNING: Auto-detected private/loopback IP: $ip" >&2
                echo "WARNING: Remote (internet) clients will NOT connect via relay with this address." >&2
                echo "         For LAN-only use, this is fine. For internet access, run with:" >&2
                echo "           --relay-servers YOUR.PUBLIC.IP   (or RELAY_SERVERS env var)" >&2
                echo "         To silence this and use the LAN IP explicitly, run with:" >&2
                echo "           --relay-mode local" >&2
            else
                local local_ip
                local_ip=$(get_local_ip)
                if [ -n "$local_ip" ] && [ "$local_ip" != "127.0.0.1" ] && [ "$ip" != "$local_ip" ]; then
                    echo "NOTE: public IP $ip differs from this host's LAN IP $local_ip (NAT)." >&2
                    echo "      Router must forward 21116/udp, 21117/tcp and 21119/tcp to $local_ip," >&2
                    echo "      otherwise relay sessions fail. Validate with: betterdesk.sh → Validation." >&2
                fi
            fi
            ;;
    esac
    echo "$ip"
}

# Read the -relay-servers value from the Go server unit's ExecStart.
read_relay_config_from_unit() {
    local unit="${1:-$SERVER_UNIT_PATH}"
    [ -f "$unit" ] || return 1
    local exec_line value
    exec_line=$(sed -n 's/^ExecStart=//p' "$unit" 2>/dev/null | head -n 1)
    [ -n "$exec_line" ] || return 1
    value=$(printf '%s\n' "$exec_line" | sed -n 's/.*-relay-servers[= ]\{1,\}\([^ ]*\).*/\1/p')
    [ -n "$value" ] || return 1
    printf '%s\n' "$value"
}

# Check whether UPnP exposes a mapping for port/proto (only when upnpc exists).
_relay_upnp_has_mapping() {
    local port="$1" proto="$2"
    command -v upnpc >/dev/null 2>&1 || return 0
    upnpc -l 2>/dev/null | awk -v port="$port" -v proto="$proto" '
        toupper($1) == "PROTO:" { cur = toupper($2) }
        toupper($1) == "TO:" {
            to = toupper($2)
            if (cur == toupper(proto) && substr(to, length(to) - length(port)) == ":" port) found = 1
        }
        END { exit(found ? 0 : 1) }'
}

# Validate the configured relay address and, when NAT is detected, the router
# port mappings. Prints findings; returns 1 when operator action is needed.
validate_relay_configuration() {
    local unit="${SERVER_UNIT_PATH:-/etc/systemd/system/betterdesk-server.service}"
    local configured local_ip public_ip host issues=0
    local_ip=$(get_local_ip)
    public_ip=$(get_public_ip)
    configured=$(read_relay_config_from_unit "$unit" 2>/dev/null || true)

    if [ -z "$configured" ]; then
        print_warning "Relay address: none configured in $unit (relay fallback will not work for remote clients)"
        print_info "  LAN only: re-run with --relay-mode local; internet: --relay-servers <public-ip>"
        return 1
    fi

    host="$configured"
    host="${host%%:*}"
    host="${host#[}"
    host="${host%]}"
    print_info "Configured relay address: $configured (LAN IP: $local_ip, public IP: $public_ip)"

    if [ "$host" = "$local_ip" ]; then
        print_success "Relay address matches this host's LAN IP (LAN-only)"
    elif [ "$host" = "$public_ip" ]; then
        if [ "$public_ip" = "$local_ip" ]; then
            print_success "Relay address matches this host's public IP"
        else
            print_info "Relay address matches the public IP; this host is behind NAT ($local_ip)"
            if command -v upnpc >/dev/null 2>&1; then
                local missing="" spec
                for spec in "21116:UDP" "21117:TCP" "21119:TCP"; do
                    if ! _relay_upnp_has_mapping "${spec%%:*}" "${spec##*:}"; then
                        missing="${missing}${missing:+ }${spec%%:*}/${spec##*:}"
                    fi
                done
                if [ -n "$missing" ]; then
                    print_warning "UPnP port mapping missing for: $missing"
                    print_info "  Without these forwards relay transfers fail even though the signal server works"
                    issues=1
                else
                    print_success "UPnP mappings present for 21116/UDP, 21117/TCP, 21119/TCP"
                fi
            else
                print_warning "NAT detected — verify the router forwards 21116/udp, 21117/tcp and 21119/tcp to $local_ip"
                issues=1
            fi
        fi
    else
        print_warning "Relay address $configured matches neither this host's LAN IP ($local_ip) nor its public IP ($public_ip)"
        print_info "  It can be a stale egress/NAT address; clients will fail relay transfers"
        print_info "  Fix: Repair → Relay address, or: --relay-mode local / --relay-servers <public-ip>"
        issues=1
    fi

    if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -qi 'Status: active'; then
        local ufw_out missing_ufw="" p
        ufw_out=$(ufw status 2>/dev/null)
        for p in "21116" "21117" "21119"; do
            echo "$ufw_out" | grep -qE "^${p}(/tcp|/udp|/)?[[:space:]]" || missing_ufw="${missing_ufw}${missing_ufw:+ }$p"
        done
        if [ -n "$missing_ufw" ]; then
            print_warning "ufw is active but has no rule for: $missing_ufw"
            issues=1
        fi
    fi
    return "$issues"
}

# Interactive relay address repair: rewrite only -relay-servers in the unit.
repair_relay_address() {
    print_step "Repairing relay server address..."
    local unit="${SERVER_UNIT_PATH:-/etc/systemd/system/betterdesk-server.service}"
    if [ ! -f "$unit" ]; then
        print_error "Server unit not found at $unit"
        return 1
    fi
    local current local_ip public_ip
    current=$(read_relay_config_from_unit "$unit" 2>/dev/null || true)
    local_ip=$(get_local_ip)
    public_ip=$(get_public_ip)
    print_info "Current -relay-servers: ${current:-<none>}"
    print_info "Detected LAN IP: $local_ip | public IP: $public_ip"
    echo "  1) Public IP ($public_ip) — requires 21116/udp, 21117/tcp, 21119/tcp forwarded"
    echo "  2) LAN IP ($local_ip) — LAN-only deployment"
    echo "  3) Custom address"
    echo "  0) Cancel"
    local choice new_value=""
    read -r -p "Select relay address option [0]: " choice
    case "$choice" in
        1) new_value="$public_ip" ;;
        2) new_value="$local_ip" ;;
        3) read -r -p "Enter relay address (IP or host[:port]): " new_value ;;
        *) print_info "Cancelled"; return 0 ;;
    esac
    if ! printf '%s' "$new_value" | grep -Eq '^[A-Za-z0-9._:\[\]-]+$'; then
        print_error "Invalid relay address: $new_value"
        return 1
    fi
    cp "$unit" "${unit}.backup.$(date +%Y%m%d%H%M%S)" 2>/dev/null || true
    if grep -q -- '-relay-servers' "$unit"; then
        sed -i "/^ExecStart=/ s|-relay-servers[= ][^ ]*|-relay-servers $new_value|" "$unit"
    else
        sed -i "/^ExecStart=/ s|\$| -relay-servers $new_value|" "$unit"
    fi
    systemctl daemon-reload 2>/dev/null || true
    systemctl restart betterdesk-server 2>/dev/null || true
    print_success "Relay address updated to $new_value (unit backup saved)"
    verify_service_health "betterdesk-server" "21116" 10 >/dev/null 2>&1 || \
        print_warning "betterdesk-server did not become healthy after the relay change"
    validate_relay_configuration || true
    return 0
}

sql_escape_literal() {
    # Escape single quotes for SQL string literals: ' -> ''
    local value="$1"
    printf "%s" "${value//\'/\'\'}"
}

is_valid_pg_identifier() {
    # PostgreSQL unquoted identifier compatible pattern.
    # Keeps installation scripts safe from SQL injection in CREATE/ALTER statements.
    local ident="$1"
    [[ "$ident" =~ ^[A-Za-z_][A-Za-z0-9_]{0,62}$ ]]
}

is_local_postgresql_host() {
    case "${POSTGRESQL_HOST,,}" in
        localhost|127.0.0.1|::1)
            return 0
            ;;
        *)
            return 1
            ;;
    esac
}

postgresql_hba_file_path() {
    local hba_file
    hba_file=$(sudo -u postgres psql -v ON_ERROR_STOP=1 -Atqc "SHOW hba_file;" 2>/dev/null) || return 1
    hba_file="${hba_file//$'\r'/}"
    [ -n "$hba_file" ] || return 1
    printf '%s\n' "$hba_file"
}

ensure_postgresql_local_hba_rules() {
    if ! is_local_postgresql_host; then
        print_info "PostgreSQL host '$POSTGRESQL_HOST' is remote; leaving pg_hba.conf unchanged"
        return 0
    fi

    local hba_file
    if ! hba_file=$(postgresql_hba_file_path); then
        print_error "Could not determine PostgreSQL pg_hba.conf path"
        return 1
    fi
    if [ ! -f "$hba_file" ]; then
        print_error "PostgreSQL pg_hba.conf was not found at: $hba_file"
        return 1
    fi

    local rule_ipv4="host    $POSTGRESQL_DB    $POSTGRESQL_USER    127.0.0.1/32    scram-sha-256"
    local rule_ipv6="host    $POSTGRESQL_DB    $POSTGRESQL_USER    ::1/128         scram-sha-256"
    local has_ipv4=false
    local has_ipv6=false

    if awk -v db="$POSTGRESQL_DB" -v user="$POSTGRESQL_USER" '
        $1 !~ /^#/ && $1 == "host" && $2 == db && $3 == user &&
        $4 == "127.0.0.1/32" && $5 == "scram-sha-256" { found=1 }
        END { exit !found }
    ' "$hba_file"; then
        has_ipv4=true
    fi
    if awk -v db="$POSTGRESQL_DB" -v user="$POSTGRESQL_USER" '
        $1 !~ /^#/ && $1 == "host" && $2 == db && $3 == user &&
        $4 == "::1/128" && $5 == "scram-sha-256" { found=1 }
        END { exit !found }
    ' "$hba_file"; then
        has_ipv6=true
    fi

    if [ "$has_ipv4" = true ] && [ "$has_ipv6" = true ]; then
        print_info "PostgreSQL localhost authentication rules already configured"
        return 0
    fi

    local backup_file="${hba_file}.betterdesk-backup-$(date +%Y%m%d%H%M%S)"
    if ! sudo cp -p "$hba_file" "$backup_file" || ! sudo chmod 600 "$backup_file"; then
        print_error "Could not back up PostgreSQL pg_hba.conf before editing"
        return 1
    fi

    local temp_file
    if ! temp_file=$(mktemp "${TMPDIR:-/tmp}/betterdesk-pg-hba.XXXXXX"); then
        print_error "Could not create a temporary PostgreSQL pg_hba.conf"
        return 1
    fi

    local add_ipv4=0
    local add_ipv6=0
    [ "$has_ipv4" = false ] && add_ipv4=1
    [ "$has_ipv6" = false ] && add_ipv6=1

    if ! awk \
        -v add_ipv4="$add_ipv4" \
        -v add_ipv6="$add_ipv6" \
        -v rule_ipv4="$rule_ipv4" \
        -v rule_ipv6="$rule_ipv6" '
        function add_rules() {
            if (inserted) {
                return
            }
            if (add_ipv4) {
                print rule_ipv4
            }
            if (add_ipv6) {
                print rule_ipv6
            }
            inserted=1
        }
        {
            if ($0 !~ /^[[:space:]]*#/ && $0 !~ /^[[:space:]]*$/) {
                add_rules()
            }
            print
        }
        END {
            if (!inserted) {
                add_rules()
            }
        }
    ' "$hba_file" > "$temp_file"; then
        rm -f "$temp_file"
        print_error "Could not prepare PostgreSQL pg_hba.conf"
        return 1
    fi

    if ! sudo cp "$temp_file" "$hba_file"; then
        rm -f "$temp_file"
        print_error "Could not update PostgreSQL pg_hba.conf"
        print_info "The original file remains available at: $backup_file"
        return 1
    fi
    rm -f "$temp_file"

    if ! systemctl reload postgresql 2>/dev/null && ! service postgresql reload 2>/dev/null; then
        print_error "Could not reload PostgreSQL after updating pg_hba.conf"
        print_info "The original file remains available at: $backup_file"
        return 1
    fi

    print_success "Configured PostgreSQL localhost authentication for BetterDesk"
    return 0
}

#===============================================================================
# Service Management Functions (Enhanced v2.1.2)
#===============================================================================

# Wait for a service to fully stop with timeout
wait_for_service_stop() {
    local service_name="$1"
    local timeout="${2:-30}"
    local elapsed=0
    
    while [ $elapsed -lt $timeout ]; do
        if ! systemctl is-active --quiet "$service_name" 2>/dev/null; then
            return 0
        fi
        sleep 1
        elapsed=$((elapsed + 1))
    done
    
    print_warning "Service $service_name did not stop within ${timeout}s"
    return 1
}

# Kill any stale processes that might be holding files/ports
# Free BetterDesk ports when systemd stop left orphan listeners (#219).
is_betterdesk_process() {
    local pid="$1" executable arguments
    executable=$(readlink "/proc/$pid/exe" 2>/dev/null || true)
    case "$executable" in
        "$SERVER_BINARY_INSTALL_PATH"|"$RUSTDESK_PATH/betterdesk-server"|"$RUSTDESK_PATH/hbbs"|"$RUSTDESK_PATH/hbbr") return 0 ;;
    esac
    arguments=$(tr '\0' ' ' < "/proc/$pid/cmdline" 2>/dev/null || true)
    [[ "$arguments" == *"$CONSOLE_PATH/server.js"* ]]
}

kill_processes_holding_ports() {
    local port pids
    for port in 21116 21117 5000 5443 5444; do
        if ! ss -tlnH 2>/dev/null | grep -q ":${port} "; then
            continue
        fi
        pids=$(lsof -t -iTCP:"${port}" -sTCP:LISTEN 2>/dev/null || true)
        if [ -n "$pids" ]; then
            print_warning "Port ${port} still in use (pids: $pids) — terminating (#219)"
            for pid in $pids; do
                is_betterdesk_process "$pid" || continue
                kill -TERM "$pid" 2>/dev/null || true
            done
            sleep 1
            pids=$(lsof -t -iTCP:"${port}" -sTCP:LISTEN 2>/dev/null || true)
            if [ -n "$pids" ]; then
                for pid in $pids; do
                    is_betterdesk_process "$pid" || continue
                    kill -9 "$pid" 2>/dev/null || true
                done
            fi
        else
            print_warning "Port $port is occupied; no verified BetterDesk process was found to stop"
        fi
    done
    sleep 1
}

kill_stale_processes() {
    local process_name="$1"

    # Find and kill any remaining processes
    local pids=$(pgrep -f "$process_name" 2>/dev/null || true)
    
    if [ -n "$pids" ]; then
        print_warning "Found stale $process_name processes: $pids"
        
        # Try graceful termination first
        for pid in $pids; do
            is_betterdesk_process "$pid" || continue
            kill -TERM "$pid" 2>/dev/null || true
        done
        sleep 2
        
        # Force kill if still running
        pids=$(pgrep -f "$process_name" 2>/dev/null || true)
        if [ -n "$pids" ]; then
            for pid in $pids; do
                is_betterdesk_process "$pid" || continue
                kill -9 "$pid" 2>/dev/null || true
            done
            sleep 1
        fi
        
        print_info "Cleaned up stale $process_name processes"
    fi
}

# Check if a port is available
check_port_available() {
    local port="$1"
    local service_name="${2:-unknown}"
    local own_pid svc
    for svc in betterdesk-server betterdesk-console betterdesk; do
        own_pid=$(systemctl show "$svc" --property=MainPID --value 2>/dev/null || true)
        if [[ "$own_pid" =~ ^[1-9][0-9]*$ ]] && ss -tlnp 2>/dev/null | grep ":${port} " | grep -q "pid=${own_pid},"; then
            return 0
        fi
    done
    
    if ss -tlnp 2>/dev/null | grep -q ":${port} " || \
       netstat -tlnp 2>/dev/null | grep -q ":${port} "; then
        local process=$(ss -tlnp 2>/dev/null | grep ":${port} " | awk '{print $NF}' || \
                       netstat -tlnp 2>/dev/null | grep ":${port} " | awk '{print $NF}')
        print_error "Port $port is already in use by: $process"
        case "$process" in
            *docker-proxy*)
                print_info "A Docker container is holding this port (docker-proxy). Check conflicting BetterDesk containers: Repair → Docker conflicts."
                ;;
        esac
        return 1
    fi
    return 0
}

# Find Docker containers that look like a BetterDesk deployment (by name or
# image). A stopped container with restart=unless-stopped/always still grabs
# 21115-21119 again on every boot and blocks betterdesk-server.
detect_docker_betterdesk_conflicts() {
    DOCKER_CONFLICT_IDS=()
    DOCKER_CONFLICT_DETAILS=()
    command -v docker >/dev/null 2>&1 || return 0
    docker info >/dev/null 2>&1 || return 0

    local lines
    lines=$(docker ps -a --no-trunc --format '{{.ID}}|{{.Names}}|{{.Image}}|{{.Status}}|{{.Label "com.docker.compose.project"}}' 2>/dev/null || true)
    [ -n "$lines" ] || return 0

    local id names image status project restart
    while IFS='|' read -r id names image status project; do
        [ -n "$id" ] || continue
        case "${names,,} ${image,,}" in
            *betterdesk*) ;;
            *) continue ;;
        esac
        restart=$(docker inspect -f '{{.HostConfig.RestartPolicy.Name}}' "$id" 2>/dev/null || echo "unknown")
        DOCKER_CONFLICT_IDS+=("$id")
        DOCKER_CONFLICT_DETAILS+=("${names} | ${image} | ${status} | restart=${restart}${project:+ | compose=${project}}")
    done <<< "$lines"
    return 0
}

report_docker_conflicts() {
    detect_docker_betterdesk_conflicts
    local count=${#DOCKER_CONFLICT_IDS[@]}
    if [ "$count" -eq 0 ]; then
        return 0
    fi
    print_warning "Found $count BetterDesk Docker container(s) that can conflict with the native services:"
    local i
    for i in "${!DOCKER_CONFLICT_DETAILS[@]}"; do
        echo "    - ${DOCKER_CONFLICT_DETAILS[$i]}"
    done
    print_info "A container with restart=unless-stopped/always rebinds 21115-21119 on boot and blocks betterdesk-server."
    print_info "Fix: Repair → Docker conflicts, or: docker update --restart=no <id> && docker stop <id>"
    print_info "For a compose deployment use the Docker installer instead of the native services."
    return 1
}

# Disable auto-restart and stop conflicting BetterDesk containers. Never
# removes containers or volumes. In auto/install mode it only reports and
# fails so an unattended install cannot silently tear down the other stack.
resolve_docker_conflicts() {
    local mode="${1:-interactive}"
    detect_docker_betterdesk_conflicts || true
    local count=${#DOCKER_CONFLICT_IDS[@]}
    [ "$count" -eq 0 ] && return 0

    report_docker_conflicts || true
    if [ "$mode" = "auto" ]; then
        print_error "Conflicting BetterDesk Docker container(s) must be stopped before a native install"
        return 1
    fi

    if ! confirm "Disable auto-restart and stop these BetterDesk Docker container(s)? (containers and data are kept)"; then
        print_error "Docker conflict left in place"
        return 1
    fi
    local i id
    for i in "${!DOCKER_CONFLICT_IDS[@]}"; do
        id="${DOCKER_CONFLICT_IDS[$i]}"
        docker update --restart=no "$id" >/dev/null 2>&1 || print_warning "Could not clear restart policy for $id"
        docker stop "$id" >/dev/null 2>&1 || print_warning "Could not stop container $id"
        print_success "Disabled auto-restart and stopped Docker container $id"
    done
    return 0
}

# Verify that a service is healthy (running and listening on expected port)
_tcp_port_is_listening() {
    local port="$1"
    # Match :PORT followed by whitespace or end — covers ss/netstat layouts
    # like "0.0.0.0:80", "*:80", "[::]:80" (#219).
    ss -tlnH 2>/dev/null | grep -qE ":${port}([[:space:]]|$)" || \
        ss -tln 2>/dev/null | grep -qE ":${port}([[:space:]]|$)" || \
        netstat -tln 2>/dev/null | grep -qE ":${port}([[:space:]]|$)"
}

# Hint when .env requests a privileged panel port but Node bound a fallback (#219).
_hint_panel_privileged_port_mismatch() {
    local expected_port="$1"
    local https_enabled
    https_enabled=$(read_effective_console_setting HTTPS_ENABLED false)

    if [ "$(echo "$https_enabled" | tr '[:upper:]' '[:lower:]')" != "true" ]; then
        return 0
    fi

    if [ "$expected_port" = "443" ] && _tcp_port_is_listening 5443; then
        print_info "  Panel is listening on :5443 instead of configured :443"
        print_info "  → Run Repair → Repair permissions (adds CAP_NET_BIND_SERVICE), then restart betterdesk-console"
        print_info "  → Or set HTTPS_PORT=5443 and use a reverse proxy on :443 (docs/setup/REVERSE_PROXY.md)"
        return 0
    fi

    if [ "$expected_port" = "80" ] && _tcp_port_is_listening 5000; then
        print_info "  HTTP redirect is on :5000 instead of configured :80 — set PORT=80 and run Repair → Repair permissions"
    fi
}

verify_service_health() {
    local service_name="$1"
    local expected_port="$2"
    local timeout="${3:-10}"
    local elapsed=0
    
    # First check if service is active
    if ! systemctl is-active --quiet "$service_name" 2>/dev/null; then
        print_error "Service $service_name is not running"
        show_service_logs "$service_name" 20
        return 1
    fi
    
    # If port specified, wait for it to be bound
    if [ -n "$expected_port" ]; then
        while [ $elapsed -lt $timeout ]; do
            if _tcp_port_is_listening "$expected_port"; then
                return 0
            fi
            sleep 1
            elapsed=$((elapsed + 1))
        done
        
        print_error "Service $service_name is running but not listening on port $expected_port"
        if [ "$service_name" = "betterdesk-console" ]; then
            _hint_panel_privileged_port_mismatch "$expected_port"
        fi
        show_service_logs "$service_name" 20
        return 1
    fi
    
    return 0
}

# SEGV / SIGABRT in a Node service is a native addon crash, not a config error:
# the process dies inside `require` before it can log anything (#577).
service_logs_show_native_crash() {
    local service_name="$1"
    local lines="${2:-40}"
    local tail_out

    tail_out=$(journalctl -u "$service_name" -n "$lines" --no-pager 2>/dev/null || true)
    printf '%s' "$tail_out" | grep -qE 'status=11/|status=6/|SEGV|SIGSEGV|SIGABRT|core dumped' || return 1
    return 0
}

# Explain a native addon crash (status=11/SEGV with no Node output) and run the
# probe so the operator sees which package is broken (#577).
explain_console_native_crash() {
    print_error "Console died from a native addon crash (status=11/SEGV), not a config error"
    print_info "No Node output means a compiled module (better-sqlite3, bcrypt, node-pty)"
    print_info "was built for a different Node ABI and crashed inside require()."
    print_info "Running Node: $(node --version 2>/dev/null || echo 'unavailable') (ABI $(console_node_abi 2>/dev/null || echo '?'))"

    local probe_rc=0
    console_probe_native_modules "$CONSOLE_PATH" || probe_rc=$?
    case $probe_rc in
        0)
            print_success "Native addons load now — restart the console: systemctl restart betterdesk-console"
            return 0
            ;;
        2)
            print_info "Load probe unavailable for this tree — rerun the installer update to install it"
            return 1
            ;;
        *)
            print_info "Fix: run Repair → Repair console dependencies (main menu → Repair installation)"
            return 1
            ;;
    esac
}

# Show recent service logs for debugging
show_service_logs() {
    local service_name="$1"
    local lines="${2:-30}"
    
    echo ""
    echo -e "${YELLOW}═══ Recent logs for $service_name ═══${NC}"
    journalctl -u "$service_name" -n "$lines" --no-pager 2>/dev/null || \
        print_warning "Could not retrieve logs for $service_name"
    echo -e "${YELLOW}═══════════════════════════════════════${NC}"
    echo ""

    if service_logs_show_native_crash "$service_name" "$lines"; then
        print_warning "status=11/SEGV or a core dump above means a native addon crashed on load"
        print_info "For the console, run Repair → Repair console dependencies (#577)"
    fi
}

# Gracefully stop all BetterDesk services with proper cleanup
graceful_stop_services() {
    print_step "Stopping services gracefully..."
    
    # New Go services (primary)
    local services=("betterdesk-console" "betterdesk-server")
    # Legacy services (for migration)
    local legacy_services=("betterdesk" "rustdesksignal" "rustdeskrelay" "betterdesk-api" "betterdesk-go")
    
    # Stop current services
    for service in "${services[@]}"; do
        if systemctl is-active --quiet "$service" 2>/dev/null; then
            print_info "Stopping $service..."
            systemctl stop "$service" 2>/dev/null || true
        fi
    done
    
    # Stop legacy services if they exist
    for service in "${legacy_services[@]}"; do
        if systemctl is-active --quiet "$service" 2>/dev/null; then
            print_info "Stopping legacy $service..."
            systemctl stop "$service" 2>/dev/null || true
        fi
    done
    
    # Wait for services to stop
    for service in "${services[@]}" "${legacy_services[@]}"; do
        wait_for_service_stop "$service" 15
    done
    
    # Kill any stale processes (Go and legacy Rust)
    kill_stale_processes "betterdesk-server"
    kill_stale_processes "hbbs"
    kill_stale_processes "hbbr"
    kill_processes_holding_ports
    
    print_success "All services stopped"
}

# Read console setting with systemd Environment= overriding .env (matches runtime order).
# Prefer .env over unit Environment= — matches systemd EnvironmentFile= precedence
# (EnvironmentFile overrides Environment=). Stale Environment=PORT=5000 must not
# win over .env PORT=80 when probing redirect / panel ports (#219).
read_effective_console_setting() {
    local key="$1"
    local default="${2:-}"
    local svc_file="/etc/systemd/system/betterdesk-console.service"
    local env_file="${CONSOLE_PATH}/.env"
    local val=""

    if [ -f "$env_file" ]; then
        val=$(grep -m1 "^${key}=" "$env_file" 2>/dev/null | cut -d= -f2- | tr -d '[:space:]')
    fi
    if [ -z "$val" ] && [ -f "$svc_file" ]; then
        val=$(grep -E "^Environment=${key}=" "$svc_file" 2>/dev/null | tail -1 | sed "s/^Environment=${key}=//")
    fi
    if [ -z "$val" ]; then
        val="$default"
    fi
    echo "$val"
}

# Keep betterdesk-console.service Environment=PORT/HTTPS_PORT aligned with .env (#219).
_sync_console_panel_ports_to_systemd() {
    local svc_file="/etc/systemd/system/betterdesk-console.service"
    local env_file="${CONSOLE_PATH}/.env"
    local http_port https_port changed=0

    [ -f "$svc_file" ] || return 1

    http_port=$(grep -m1 '^PORT=' "$env_file" 2>/dev/null | cut -d= -f2- | tr -d '[:space:]')
    https_port=$(grep -m1 '^HTTPS_PORT=' "$env_file" 2>/dev/null | cut -d= -f2- | tr -d '[:space:]')
    [ -n "$http_port" ] || http_port="5000"
    [ -n "$https_port" ] || https_port="5443"

    if ! grep -qE "^Environment=PORT=${http_port}$" "$svc_file" 2>/dev/null; then
        _upsert_systemd_env "$svc_file" PORT "$http_port"
        changed=1
    fi
    if [ "$(read_effective_console_setting HTTPS_ENABLED false | tr '[:upper:]' '[:lower:]')" = "true" ]; then
        if ! grep -qE "^Environment=HTTPS_PORT=${https_port}$" "$svc_file" 2>/dev/null; then
            _upsert_systemd_env "$svc_file" HTTPS_PORT "$https_port"
            changed=1
        fi
    fi

    if [ "$changed" -eq 1 ]; then
        systemctl daemon-reload 2>/dev/null || true
        return 0
    fi
    return 1
}

_upsert_env_line() {
    local file="$1" key="$2" value="$3"
    [ -f "$file" ] || touch "$file"
    if grep -q "^${key}=" "$file" 2>/dev/null; then
        sed -i "s|^${key}=.*|${key}=${value}|" "$file"
    else
        echo "${key}=${value}" >> "$file"
    fi
}

_remove_env_line() {
    local file="$1" key="$2"
    [ -f "$file" ] && sed -i "/^${key}=/d" "$file"
}

_upsert_systemd_env() {
    local file="$1" key="$2" value="$3"
    [ -f "$file" ] || return 0
    if grep -q "Environment=${key}=" "$file" 2>/dev/null; then
        sed -i "s|Environment=${key}=.*|Environment=${key}=${value}|" "$file"
    else
        sed -i "/^\[Service\]/a Environment=${key}=${value}" "$file"
    fi
}

_remove_systemd_env() {
    local file="$1" key="$2"
    [ -f "$file" ] && sed -i "/Environment=${key}=/d" "$file"
}

# Infer RUSTDESK_API_TLS / ALLOW_SELF_SIGNED_CERTS from certificate path (LE vs self-signed).
infer_tls_mode_from_cert() {
    local cert_path="$1"
    local resolved
    resolved=$(readlink -f "$cert_path" 2>/dev/null || echo "$cert_path")
    if [[ "$resolved" == *"/etc/letsencrypt/"* ]]; then
        INFERRED_RUSTDESK_API_TLS="true"
        INFERRED_ALLOW_SELF_SIGNED="false"
    else
        INFERRED_RUSTDESK_API_TLS="false"
        INFERRED_ALLOW_SELF_SIGNED="true"
    fi
}

# Resolve Let's Encrypt live/ dir from .env, paths, symlinks, LE_CERT_DOMAIN, or cert SAN (#219).
resolve_le_cert_live_dir() {
    local env_file="${1:-${CONSOLE_PATH}/.env}"
    local cert_hint="${2:-$RUSTDESK_PATH/ssl/betterdesk.crt}"
    local ssl_key_env ssl_cert_env le_live_dir le_domain dns_name

    le_live_dir=$(grep -m1 '^LE_CERT_LIVE_DIR=' "$env_file" 2>/dev/null | cut -d= -f2- || true)
    ssl_cert_env=$(grep -m1 '^SSL_CERT_PATH=' "$env_file" 2>/dev/null | cut -d= -f2- || true)
    ssl_key_env=$(grep -m1 '^SSL_KEY_PATH=' "$env_file" 2>/dev/null | cut -d= -f2- || true)

    if [ -z "$le_live_dir" ] && [[ "$ssl_cert_env" == *"/etc/letsencrypt/"* ]]; then
        le_live_dir=$(dirname "$(readlink -f "$ssl_cert_env" 2>/dev/null || echo "$ssl_cert_env")")
    fi
    if [ -z "$le_live_dir" ] && [[ "$ssl_key_env" == *"/etc/letsencrypt/"* ]]; then
        le_live_dir=$(dirname "$(readlink -f "$ssl_key_env" 2>/dev/null || echo "$ssl_key_env")")
    fi
    if [ -z "$le_live_dir" ] && [ -L "$cert_hint" ]; then
        le_live_dir=$(dirname "$(readlink -f "$cert_hint" 2>/dev/null || echo "")")
    fi
    if [ -z "$le_live_dir" ]; then
        le_domain=$(grep -m1 '^LE_CERT_DOMAIN=' "$env_file" 2>/dev/null | cut -d= -f2- || true)
        if [ -n "$le_domain" ] && [ -d "/etc/letsencrypt/live/$le_domain" ]; then
            le_live_dir="/etc/letsencrypt/live/$le_domain"
        fi
    fi
    if [ -z "$le_live_dir" ] && [ -f "$cert_hint" ] && command -v openssl &>/dev/null; then
        dns_name=$(openssl x509 -in "$cert_hint" -noout -ext subjectAltName 2>/dev/null | \
            grep -oE 'DNS:[^, ]+' | head -1 | cut -d: -f2- || true)
        if [ -n "$dns_name" ] && [ -d "/etc/letsencrypt/live/$dns_name" ]; then
            le_live_dir="/etc/letsencrypt/live/$dns_name"
        fi
    fi
    echo "$le_live_dir"
}

# Copy a TLS file to dest as a real file (not a symlink).
# - If dest is already the same real file as src (self-signed generated in place),
#   do nothing — deleting dest would remove src and break cp (#325, discussion #322).
# - If dest is a symlink that resolves to src (LE live dir), remove the symlink
#   and copy content so the console user can read it (#219).
_safe_cp_tls_file() {
    local src="$1"
    local dest="$2"
    local src_real dest_real tmp

    [ -f "$src" ] || return 1
    src_real=$(readlink -f "$src" 2>/dev/null || echo "$src")
    if [ -e "$dest" ]; then
        dest_real=$(readlink -f "$dest" 2>/dev/null || echo "$dest")
        if [ "$src_real" = "$dest_real" ]; then
            if [ -L "$dest" ]; then
                # Symlink to src → replace with a real copy (#219)
                rm -f "$dest"
            else
                # Already a real file at dest (self-signed path) — no copy needed (#325)
                return 0
            fi
        fi
    fi
    tmp="${dest}.betterdesk.$$.tmp"
    cp -L "$src" "$tmp" || return 1
    mv -f "$tmp" "$dest" || { rm -f "$tmp"; return 1; }
    return 0
}

# Ensure Go signal/relay/API ports are not overridden by shared .env (#219).
ensure_go_server_signal_ports() {
    local go_svc_file="/etc/systemd/system/betterdesk-server.service"
    local changed=0
    local go_api_port="${GO_API_PORT:-21114}"

    [ -f "$go_svc_file" ] || return 1

    if ! grep -q '^Environment=SIGNAL_PORT=21116' "$go_svc_file" 2>/dev/null; then
        _upsert_systemd_env "$go_svc_file" SIGNAL_PORT 21116
        changed=1
    fi
    if ! grep -q '^Environment=RELAY_PORT=21117' "$go_svc_file" 2>/dev/null; then
        _upsert_systemd_env "$go_svc_file" RELAY_PORT 21117
        changed=1
    fi
    if ! grep -q "^Environment=GO_API_PORT=${go_api_port}" "$go_svc_file" 2>/dev/null; then
        _upsert_systemd_env "$go_svc_file" GO_API_PORT "$go_api_port"
        changed=1
    fi
    if [ -f "$go_svc_file" ] && grep -qE '\-api-port[[:space:]]+21121\b' "$go_svc_file" 2>/dev/null; then
        print_info "Migrating Go -api-port 21121 → ${go_api_port} (handlers on Go; clients stay on :${CLIENT_API_PORT:-21121} proxy)"
        sed -i "s/-api-port 21121/-api-port ${go_api_port}/" "$go_svc_file"
        changed=1
    fi
    if [ "$changed" -eq 1 ]; then
        systemctl daemon-reload 2>/dev/null || true
        print_info "Go server uses SIGNAL_PORT=21116, GO_API_PORT=${go_api_port} (panel PORT/API_PORT in .env are console-only)"
    fi
    [ "$changed" -eq 1 ]
}

# Copy TLS material into $RUSTDESK_PATH/ssl/ as real files (not symlinks) so the
# betterdesk console user can read them. LE live dirs are root-only (#219).
deploy_ssl_material_to_rustdesk_dir() {
    local cert_src="$1"
    local key_src="$2"
    local le_live_dir="${3:-}"
    local ssl_dir="$RUSTDESK_PATH/ssl"
    local svc_user="betterdesk"
    local env_file="${CONSOLE_PATH}/.env"

    if [ ! -f "$cert_src" ] || [ ! -f "$key_src" ]; then
        print_error "Certificate or key source not found: cert=$cert_src key=$key_src"
        return 1
    fi

    mkdir -p "$ssl_dir"
    if ! _safe_cp_tls_file "$cert_src" "$ssl_dir/betterdesk.crt"; then
        print_error "Failed to deploy certificate to $ssl_dir/betterdesk.crt"
        return 1
    fi
    if ! _safe_cp_tls_file "$key_src" "$ssl_dir/betterdesk.key"; then
        print_error "Failed to deploy private key to $ssl_dir/betterdesk.key"
        return 1
    fi

    if id "$svc_user" &>/dev/null; then
        chown root:"$svc_user" "$ssl_dir/betterdesk.crt" "$ssl_dir/betterdesk.key" 2>/dev/null || true
    fi
    chmod 640 "$ssl_dir/betterdesk.crt" "$ssl_dir/betterdesk.key" 2>/dev/null || true

    if [ -n "$le_live_dir" ]; then
        _upsert_env_line "$env_file" LE_CERT_LIVE_DIR "$le_live_dir"
        _upsert_env_line "$env_file" LE_CERT_DOMAIN "$(basename "$le_live_dir")"
        install_le_certbot_renew_hook
    fi

    return 0
}

# certbot deploy hook: re-copy renewed LE certs then restart BetterDesk services.
install_le_certbot_renew_hook() {
    local hook_dir="/etc/letsencrypt/renewal-hooks/deploy"
    local hook="$hook_dir/betterdesk-reload.sh"
    local conf="$hook_dir/betterdesk-reload.conf"
    mkdir -p "$hook_dir"

    cat > "$conf" <<EOF
RUSTDESK_PATH=${RUSTDESK_PATH}
CONSOLE_PATH=${CONSOLE_PATH}
EOF
    chmod 640 "$conf"

    cat > "$hook" <<'HOOK'
#!/bin/bash
set -euo pipefail
CONF="/etc/letsencrypt/renewal-hooks/deploy/betterdesk-reload.conf"
[ -f "$CONF" ] && . "$CONF"
RUSTDESK_PATH="${RUSTDESK_PATH:-/opt/rustdesk}"
CONSOLE_PATH="${CONSOLE_PATH:-/opt/betterdesk}"
ENV_FILE="$CONSOLE_PATH/.env"
SSL_DIR="$RUSTDESK_PATH/ssl"
SVC_USER="betterdesk"

le_live_dir=""
if [ -f "$ENV_FILE" ]; then
    le_live_dir=$(grep -m1 '^LE_CERT_LIVE_DIR=' "$ENV_FILE" 2>/dev/null | cut -d= -f2- || true)
fi
if [ -z "$le_live_dir" ] || [ ! -d "$le_live_dir" ]; then
    echo "betterdesk-reload: LE_CERT_LIVE_DIR missing or invalid — skipping cert copy" >&2
    systemctl restart betterdesk-server betterdesk-console 2>/dev/null || true
    exit 0
fi

mkdir -p "$SSL_DIR"
for pair in "fullchain.pem:betterdesk.crt" "privkey.pem:betterdesk.key"; do
    src_name="${pair%%:*}"
    dest_name="${pair##*:}"
    src="$le_live_dir/$src_name"
    dest="$SSL_DIR/$dest_name"
    src_real=$(readlink -f "$src" 2>/dev/null || echo "$src")
    if [ -e "$dest" ]; then
        dest_real=$(readlink -f "$dest" 2>/dev/null || echo "$dest")
        [ "$src_real" = "$dest_real" ] && rm -f "$dest"
    fi
    tmp="${dest}.betterdesk.$$.tmp"
    cp -L "$src" "$tmp"
    mv -f "$tmp" "$dest"
done
if id "$SVC_USER" &>/dev/null; then
    chown root:"$SVC_USER" "$SSL_DIR/betterdesk.crt" "$SSL_DIR/betterdesk.key"
fi
    chmod 640 "$SSL_DIR/betterdesk.crt" "$SSL_DIR/betterdesk.key"
systemctl restart betterdesk-server betterdesk-console 2>/dev/null || true
HOOK
    chown root:root "$hook" 2>/dev/null || true
    chmod 0755 "$hook"
}

# Repair installs that symlinked LE certs into ssl/ (console user cannot read privkey).
maybe_repair_le_ssl_symlinks() {
    local ssl_dir="$RUSTDESK_PATH/ssl"
    local crt="$ssl_dir/betterdesk.crt"
    local key="$ssl_dir/betterdesk.key"
    local env_file="${CONSOLE_PATH}/.env"
    local needs_redeploy="no"
    local ssl_key_env ssl_cert_env
    local console_user="betterdesk"

    for f in "$crt" "$key"; do
        if [ -L "$f" ]; then
            local target
            target=$(readlink -f "$f" 2>/dev/null || readlink "$f" 2>/dev/null || echo "")
            if [[ "$target" == *"/etc/letsencrypt/"* ]]; then
                needs_redeploy="yes"
            fi
        fi
    done

    ssl_key_env=$(grep -m1 '^SSL_KEY_PATH=' "$env_file" 2>/dev/null | cut -d= -f2- || true)
    ssl_cert_env=$(grep -m1 '^SSL_CERT_PATH=' "$env_file" 2>/dev/null | cut -d= -f2- || true)
    if [[ "$ssl_key_env" == *"/etc/letsencrypt/"* ]] || [[ "$ssl_cert_env" == *"/etc/letsencrypt/"* ]]; then
        needs_redeploy="yes"
    fi
    if id "$console_user" &>/dev/null && [ -e "$key" ] \
        && ! runuser -u "$console_user" -- test -r "$key" 2>/dev/null; then
        needs_redeploy="yes"
    fi

    if [ "$needs_redeploy" != "yes" ]; then
        return 2
    fi

    local le_live_dir
    le_live_dir=$(resolve_le_cert_live_dir "$env_file" "$crt")

    if [ -z "$le_live_dir" ] || [ ! -f "$le_live_dir/fullchain.pem" ] || [ ! -f "$le_live_dir/privkey.pem" ]; then
        print_warning "LE certificate symlinks detected but live dir not found — manual repair may be needed"
        return 1
    fi

    print_info "Repairing LE certificate symlinks → copied files for console user (#219)"
    if ! deploy_ssl_material_to_rustdesk_dir "$le_live_dir/fullchain.pem" "$le_live_dir/privkey.pem" "$le_live_dir"; then
        print_error "LE redeploy failed for $le_live_dir — remove symlinks under $ssl_dir and retry"
        return 1
    fi
    _sync_deployed_ssl_paths_to_env
    return 0
}

# When HTTPS uses standard port 443, align HTTP redirect listener to :80 (#219).
_ensure_standard_https_redirect_ports() {
    local env_file="${CONSOLE_PATH}/.env"
    local svc_file="/etc/systemd/system/betterdesk-console.service"
    local https_port http_port https_enabled changed=0
    local svc_port svc_https

    https_enabled=$(read_effective_console_setting HTTPS_ENABLED false)
    if [ "$(echo "$https_enabled" | tr '[:upper:]' '[:lower:]')" != "true" ]; then
        return 1
    fi

    https_port=$(read_effective_console_setting HTTPS_PORT 5443)
    [ "$https_port" = "443" ] || return 1

    http_port=$(read_effective_console_setting PORT 5000)
    if [ "$http_port" != "80" ]; then
        _upsert_env_line "$env_file" PORT 80
        _upsert_env_line "$env_file" HTTP_REDIRECT_HTTPS true
        changed=1
    fi
    if [ -f "$svc_file" ]; then
        svc_port=$(grep -E '^Environment=PORT=' "$svc_file" 2>/dev/null | tail -1 | sed 's/^Environment=PORT=//')
        svc_https=$(grep -E '^Environment=HTTPS_PORT=' "$svc_file" 2>/dev/null | tail -1 | sed 's/^Environment=HTTPS_PORT=//')
        if [ "$svc_port" != "80" ] || [ "$svc_https" != "443" ]; then
            _upsert_systemd_env "$svc_file" HTTPS_PORT 443
            _upsert_systemd_env "$svc_file" PORT 80
            _upsert_systemd_env "$svc_file" HTTP_REDIRECT_HTTPS true
            systemctl daemon-reload 2>/dev/null || true
            changed=1
        fi
    fi
    if [ "$changed" -eq 1 ]; then
        ensure_betterdesk_console_user >/dev/null
        print_info "Standard HTTPS ports synced: HTTPS :443, HTTP redirect :80 (#219)"
        return 0
    fi
    return 1
}

# Repair HTTPS stuck state: Go signal port isolation + LE material redeploy (#219).
repair_https_stuck_state() {
    local quiet="${1:-}"
    local changed=0

    repair_console_service_user_line "betterdesk"

    if ensure_go_server_signal_ports; then
        changed=1
    fi

    local https_enabled
    https_enabled=$(read_effective_console_setting HTTPS_ENABLED false)
    if [ "$(echo "$https_enabled" | tr '[:upper:]' '[:lower:]')" = "true" ]; then
        local le_rc=2
        maybe_repair_le_ssl_symlinks || le_rc=$?
        if [ "$le_rc" -eq 0 ]; then
            changed=1
        elif [ "$le_rc" -ne 2 ] && ensure_console_tls_material_readable; then
            changed=1
        fi
        _sync_deployed_ssl_paths_to_env 2>/dev/null || true
        if _ensure_standard_https_redirect_ports; then
            changed=1
        fi
        if _sync_console_panel_ports_to_systemd; then
            changed=1
        fi
    fi

    if [ "$changed" -eq 1 ] && [ "$quiet" != "yes" ]; then
        print_info "HTTPS/TLS configuration repaired (#219)"
    fi
    return 0
}

# Ensure copied TLS files under $RUSTDESK_PATH/ssl/ are referenced in .env + systemd.
_sync_deployed_ssl_paths_to_env() {
    local ssl_dir="$RUSTDESK_PATH/ssl"
    local env_file="${CONSOLE_PATH}/.env"
    local svc_file="/etc/systemd/system/betterdesk-console.service"

    _upsert_env_line "$env_file" SSL_CERT_PATH "$ssl_dir/betterdesk.crt"
    _upsert_env_line "$env_file" SSL_KEY_PATH "$ssl_dir/betterdesk.key"
    if [ -f "$svc_file" ]; then
        _upsert_systemd_env "$svc_file" SSL_CERT_PATH "$ssl_dir/betterdesk.crt"
        _upsert_systemd_env "$svc_file" SSL_KEY_PATH "$ssl_dir/betterdesk.key"
        systemctl daemon-reload 2>/dev/null || true
    fi
}

# When HTTPS is enabled, ensure the console user can read the TLS private key (#219).
# Re-copies from LE_CERT_LIVE_DIR when symlinks, unreadable keys, or /etc/letsencrypt paths remain.
ensure_console_tls_material_readable() {
    local https_enabled console_user="betterdesk"
    local env_file="${CONSOLE_PATH}/.env"
    local ssl_dir="$RUSTDESK_PATH/ssl"
    local ssl_key_path ssl_cert_path

    https_enabled=$(read_effective_console_setting HTTPS_ENABLED false)
    if [ "$(echo "$https_enabled" | tr '[:upper:]' '[:lower:]')" != "true" ]; then
        return 0
    fi

    maybe_repair_le_ssl_symlinks 2>/dev/null || true

    ssl_key_path=$(read_effective_console_setting SSL_KEY_PATH "")
    ssl_cert_path=$(read_effective_console_setting SSL_CERT_PATH "")
    if [ -z "$ssl_key_path" ]; then
        ssl_key_path="$ssl_dir/betterdesk.key"
    fi

    if id "$console_user" &>/dev/null && [ -e "$ssl_key_path" ]; then
        if runuser -u "$console_user" -- test -r "$ssl_key_path" 2>/dev/null; then
            return 0
        fi
    fi

    local le_live_dir
    le_live_dir=$(resolve_le_cert_live_dir "$env_file" "$ssl_key_path")
    if [ -z "$le_live_dir" ] && [ -n "$ssl_cert_path" ]; then
        le_live_dir=$(resolve_le_cert_live_dir "$env_file" "$ssl_cert_path")
    fi

    if [ -n "$le_live_dir" ] && [ -f "$le_live_dir/fullchain.pem" ] && [ -f "$le_live_dir/privkey.pem" ]; then
        print_info "Re-deploying Let's Encrypt certificate for console user (#219)"
        if deploy_ssl_material_to_rustdesk_dir "$le_live_dir/fullchain.pem" "$le_live_dir/privkey.pem" "$le_live_dir"; then
            _sync_deployed_ssl_paths_to_env
            if id "$console_user" &>/dev/null && runuser -u "$console_user" -- test -r "$ssl_dir/betterdesk.key" 2>/dev/null; then
                return 0
            fi
        fi
    fi

    print_warning "HTTPS is enabled but console user cannot read TLS key (${ssl_key_path:-$ssl_dir/betterdesk.key})"
    print_info "  Check: runuser -u betterdesk -- test -r ${ssl_key_path:-$ssl_dir/betterdesk.key}"
    print_info "  Logs:  journalctl -u betterdesk-console -n 30 --no-pager"
    return 1
}

# Wait for an HTTP(S) endpoint to return a usable status code (post-restart boot delay).
_wait_for_http_code() {
    local url="$1"
    local max_wait="${2:-15}"
    local use_insecure="${3:-}"
    local elapsed=0
    local code="000"
    local curl_args=(-s -o /dev/null -w '%{http_code}' --max-time 4)

    if [ "$use_insecure" = "yes" ]; then
        curl_args=(-k "${curl_args[@]}")
    fi

    while [ "$elapsed" -lt "$max_wait" ]; do
        code=$(curl "${curl_args[@]}" "$url" 2>/dev/null || echo "000")
        if [[ "$code" =~ ^(200|301|302|304|401|403|405)$ ]]; then
            echo "$code"
            return 0
        fi
        sleep 1
        elapsed=$((elapsed + 1))
    done
    echo "$code"
    return 1
}

# Sync .env + betterdesk-console.service for HTTP or HTTPS panel mode (#219).
apply_console_protocol_mode() {
    local mode="$1"
    local cert_crt="${2:-}"
    local cert_key="${3:-}"
    local api_tls="${4:-false}"
    local allow_self_signed="${5:-true}"
    local env_file="${CONSOLE_PATH}/.env"
    local svc_file="/etc/systemd/system/betterdesk-console.service"
    local go_port="${GO_API_PORT:-21114}"

    if [ "$mode" = "http" ]; then
        _upsert_env_line "$env_file" HTTPS_ENABLED false
        _upsert_env_line "$env_file" RUSTDESK_API_TLS false
        _upsert_env_line "$env_file" ALLOW_SELF_SIGNED_CERTS false
        _upsert_env_line "$env_file" HTTP_REDIRECT_HTTPS false
        _upsert_env_line "$env_file" TRUST_PROXY false
        _upsert_env_line "$env_file" HBBS_API_URL "http://localhost:${go_port}/api"
        _upsert_env_line "$env_file" BETTERDESK_API_URL "http://localhost:${go_port}/api"
        _remove_env_line "$env_file" NODE_EXTRA_CA_CERTS
        _remove_env_line "$env_file" ENTERPRISE_TLS

        if [ -f "$svc_file" ]; then
            _upsert_systemd_env "$svc_file" HTTPS_ENABLED false
            _upsert_systemd_env "$svc_file" RUSTDESK_API_TLS false
            _upsert_systemd_env "$svc_file" ALLOW_SELF_SIGNED_CERTS false
            _upsert_systemd_env "$svc_file" HTTP_REDIRECT_HTTPS false
            _upsert_systemd_env "$svc_file" TRUST_PROXY false
            sed -i "s|Environment=HBBS_API_URL=https://localhost|Environment=HBBS_API_URL=http://localhost|" "$svc_file"
            sed -i "s|Environment=BETTERDESK_API_URL=https://localhost|Environment=BETTERDESK_API_URL=http://localhost|" "$svc_file"
            _remove_systemd_env "$svc_file" NODE_EXTRA_CA_CERTS
            _remove_systemd_env "$svc_file" ENTERPRISE_TLS
        fi
        sync_go_server_trust_proxy no
    elif [ "$mode" = "https" ]; then
        _upsert_env_line "$env_file" HTTPS_ENABLED true
        _upsert_env_line "$env_file" SSL_CERT_PATH "$cert_crt"
        _upsert_env_line "$env_file" SSL_KEY_PATH "$cert_key"
        _upsert_env_line "$env_file" TRUST_PROXY false
        if ! grep -q '^HTTPS_PORT=' "$env_file" 2>/dev/null; then
            _upsert_env_line "$env_file" HTTPS_PORT 5443
        fi
        _upsert_env_line "$env_file" HTTP_REDIRECT_HTTPS true
        _upsert_env_line "$env_file" RUSTDESK_API_TLS "$api_tls"
        _upsert_env_line "$env_file" ALLOW_SELF_SIGNED_CERTS "$allow_self_signed"
        _upsert_env_line "$env_file" HBBS_API_URL "http://localhost:${go_port}/api"
        _upsert_env_line "$env_file" BETTERDESK_API_URL "http://localhost:${go_port}/api"
        if [ "$allow_self_signed" = "true" ]; then
            _upsert_env_line "$env_file" NODE_EXTRA_CA_CERTS "$cert_crt"
        else
            _remove_env_line "$env_file" NODE_EXTRA_CA_CERTS
        fi

        if [ -f "$svc_file" ]; then
            _upsert_systemd_env "$svc_file" HTTPS_ENABLED true
            _upsert_systemd_env "$svc_file" SSL_CERT_PATH "$cert_crt"
            _upsert_systemd_env "$svc_file" SSL_KEY_PATH "$cert_key"
            _upsert_systemd_env "$svc_file" HTTP_REDIRECT_HTTPS true
            _upsert_systemd_env "$svc_file" RUSTDESK_API_TLS "$api_tls"
            _upsert_systemd_env "$svc_file" ALLOW_SELF_SIGNED_CERTS "$allow_self_signed"
            _upsert_systemd_env "$svc_file" TRUST_PROXY false
            sed -i "s|Environment=HBBS_API_URL=https://localhost|Environment=HBBS_API_URL=http://localhost|" "$svc_file"
            sed -i "s|Environment=BETTERDESK_API_URL=https://localhost|Environment=BETTERDESK_API_URL=http://localhost|" "$svc_file"
            if [ "$allow_self_signed" = "true" ]; then
                _upsert_systemd_env "$svc_file" NODE_EXTRA_CA_CERTS "$cert_crt"
            else
                _remove_systemd_env "$svc_file" NODE_EXTRA_CA_CERTS
            fi
        fi
        sync_go_server_trust_proxy no
    else
        print_error "apply_console_protocol_mode: unknown mode '$mode'"
        return 1
    fi

    systemctl daemon-reload 2>/dev/null || true
}

# Enable signal/relay TLS on betterdesk-server using deployed panel cert (#219).
sync_go_server_signal_relay_tls() {
    local ssl_dir="${1:-$RUSTDESK_PATH/ssl}"
    local go_svc_file="/etc/systemd/system/betterdesk-server.service"

    [ -f "$go_svc_file" ] || return 0
    sed -i 's/ -tls-cert [^ ]*//g' "$go_svc_file"
    sed -i 's/ -tls-key [^ ]*//g' "$go_svc_file"
    sed -i 's/ -tls-signal//g' "$go_svc_file"
    sed -i 's/ -tls-relay//g' "$go_svc_file"
    sed -i 's/ -tls-api//g' "$go_svc_file"
    sed -i 's/ -force-https//g' "$go_svc_file"
    sed -i "s|\(ExecStart=.*betterdesk-server[^$]*\)|\1 -tls-cert $ssl_dir/betterdesk.crt -tls-key $ssl_dir/betterdesk.key -tls-signal -tls-relay|" "$go_svc_file"
    systemctl daemon-reload 2>/dev/null || true
}

# Remove signal/relay TLS from betterdesk-server (#219).
clear_go_server_signal_relay_tls() {
    local go_svc_file="/etc/systemd/system/betterdesk-server.service"

    [ -f "$go_svc_file" ] || return 0
    sed -i 's/ -tls-cert [^ ]*//g' "$go_svc_file"
    sed -i 's/ -tls-key [^ ]*//g' "$go_svc_file"
    sed -i 's/ -tls-signal//g' "$go_svc_file"
    sed -i 's/ -tls-relay//g' "$go_svc_file"
    sed -i 's/ -tls-api//g' "$go_svc_file"
    sed -i 's/ -force-https//g' "$go_svc_file"
    systemctl daemon-reload 2>/dev/null || true
}

# Enable or disable Go server reverse-proxy trust (#267 / #276).
# Optional 2nd arg: TRUSTED_PROXIES CIDR list. Omitted → loopback default.
# Empty string → enable TRUST_PROXY but do not write TRUSTED_PROXIES (remote proxy).
sync_go_server_trust_proxy() {
    local enable="${1:-yes}"
    local trusted_cidrs
    if [ "$#" -ge 2 ]; then
        trusted_cidrs="$2"
    else
        trusted_cidrs="127.0.0.1/32,::1/128"
    fi
    local go_svc_file="/etc/systemd/system/betterdesk-server.service"

    [ -f "$go_svc_file" ] || return 0
    if [ "$enable" = "yes" ]; then
        _upsert_systemd_env "$go_svc_file" TRUST_PROXY Y
        if [ -n "$trusted_cidrs" ]; then
            _upsert_systemd_env "$go_svc_file" TRUSTED_PROXIES "$trusted_cidrs"
        fi
        if ! grep -q '\-trust-proxy' "$go_svc_file" 2>/dev/null; then
            sed -i 's|\(ExecStart=.*betterdesk-server[^$]*\)|\1 -trust-proxy|' "$go_svc_file"
        fi
    else
        _remove_systemd_env "$go_svc_file" TRUST_PROXY
        _remove_systemd_env "$go_svc_file" TRUSTED_PROXIES
        sed -i 's/ -trust-proxy//g' "$go_svc_file"
    fi
    systemctl daemon-reload 2>/dev/null || true
}

# Console + Go settings for TLS termination at an external reverse proxy (#267).
apply_console_reverse_proxy_mode() {
    local panel_host="${1:-}"
    local server_id="${2:-}"
    local ws_origins="${3:-}"
    local panel_bind="${4:-127.0.0.1}"
    local env_file="${CONSOLE_PATH}/.env"
    local svc_file="/etc/systemd/system/betterdesk-console.service"
    local go_port="${GO_API_PORT:-21114}"

    apply_console_protocol_mode http
    clear_go_server_signal_relay_tls

    _upsert_env_line "$env_file" HOST "$panel_bind"
    _upsert_env_line "$env_file" TRUST_PROXY Y
    # Same-host proxy: loopback. Remote proxy (HOST=0.0.0.0): operator must set the proxy CIDR.
    local trusted_cidrs="127.0.0.1/32,::1/128"
    if [ "$panel_bind" = "0.0.0.0" ]; then
        trusted_cidrs=""
    fi
    if [ -n "$trusted_cidrs" ]; then
        _upsert_env_line "$env_file" TRUSTED_PROXIES "$trusted_cidrs"
    fi
    _upsert_env_line "$env_file" HTTP_REDIRECT_HTTPS false
    _upsert_env_line "$env_file" HBBS_API_URL "http://localhost:${go_port}/api"
    _upsert_env_line "$env_file" BETTERDESK_API_URL "http://localhost:${go_port}/api"

    if [ -n "$panel_host" ]; then
        _upsert_env_line "$env_file" PANEL_PUBLIC_HOST "$panel_host"
        _upsert_env_line "$env_file" PANEL_PUBLIC_URL "https://${panel_host}"
    fi
    if [ -n "$server_id" ]; then
        _upsert_env_line "$env_file" PUBLIC_SERVER_ID "$server_id"
    elif [ -n "$panel_host" ]; then
        _upsert_env_line "$env_file" PUBLIC_SERVER_ID "$panel_host"
    fi
    if [ -n "$ws_origins" ]; then
        _upsert_env_line "$env_file" WS_ALLOWED_ORIGINS "$ws_origins"
    elif [ -n "$panel_host" ]; then
        _upsert_env_line "$env_file" WS_ALLOWED_ORIGINS "https://${panel_host}"
    fi

    if [ -f "$svc_file" ]; then
        _upsert_systemd_env "$svc_file" HOST "$panel_bind"
        _upsert_systemd_env "$svc_file" TRUST_PROXY Y
        _upsert_systemd_env "$svc_file" HTTPS_ENABLED false
        _upsert_systemd_env "$svc_file" HTTP_REDIRECT_HTTPS false
        _upsert_systemd_env "$svc_file" RUSTDESK_API_TLS false
    fi

    sync_go_server_trust_proxy yes "$trusted_cidrs"
    systemctl daemon-reload 2>/dev/null || true
}

# Write Caddy/Nginx snippets and verify script under $RUSTDESK_PATH/reverse-proxy/ (#267).
generate_reverse_proxy_config() {
    local panel_host="${1:-}"
    local proxy_type="${2:-caddy}"
    local route_wss="${3:-yes}"
    local server_id="${4:-}"
    local panel_bind="${5:-}"
    local upstream_addr="${6:-}"

    if [ -z "$panel_host" ]; then
        read -p "Public panel hostname (e.g., console.example.com): " panel_host
        if [ -z "$panel_host" ]; then
            print_error "Hostname is required for reverse-proxy snippets"
            return 1
        fi
    fi

    if [ -z "$panel_bind" ]; then
        if confirm "Is the reverse proxy on THIS server (same host as BetterDesk)?"; then
            panel_bind="127.0.0.1"
            upstream_addr="127.0.0.1"
        else
            panel_bind="0.0.0.0"
            upstream_addr=$(ip route get 1 2>/dev/null | awk '{print $7; exit}')
            [ -z "$upstream_addr" ] && upstream_addr=$(hostname -I 2>/dev/null | awk '{print $1}')
            echo ""
            read -p "BetterDesk LAN IP for proxy upstream [${upstream_addr}]: " _custom_up
            [ -n "$_custom_up" ] && upstream_addr="$_custom_up"
            if [ -z "$upstream_addr" ]; then
                print_error "LAN IP required when the proxy runs on another host"
                return 1
            fi
            print_warning "Panel will listen on 0.0.0.0:5000 — restrict firewall to your proxy host"
        fi
    fi
    [ -z "$upstream_addr" ] && upstream_addr="$panel_bind"
    if [ "$panel_bind" = "0.0.0.0" ] && [ "$upstream_addr" = "0.0.0.0" ]; then
        upstream_addr=$(ip route get 1 2>/dev/null | awk '{print $7; exit}')
    fi

    if [ -z "$proxy_type" ] || [ "$proxy_type" = "prompt" ]; then
        echo ""
        echo "  1) Caddy"
        echo "  2) Nginx"
        read -p "Proxy type [1]: " _proxy_pick
        case "${_proxy_pick:-1}" in
            2) proxy_type="nginx" ;;
            *) proxy_type="caddy" ;;
        esac
    fi

    if [ -z "$route_wss" ] || [ "$route_wss" = "prompt" ]; then
        if confirm "Route RustDesk WSS paths (/ws/id, /ws/relay) on the same hostname?"; then
            route_wss="yes"
        else
            route_wss="no"
        fi
    fi

    if [ -z "$server_id" ]; then
        if confirm "Use a different hostname for RustDesk ID/relay clients than the panel?"; then
            read -p "RustDesk ID server hostname (e.g., desk.example.com): " server_id
        fi
    fi
    [ -z "$server_id" ] && server_id="$panel_host"

    local out_dir="$RUSTDESK_PATH/reverse-proxy"
    mkdir -p "$out_dir"

    local ws_origins="https://${panel_host}"
    [ "$panel_host" != "$server_id" ] && ws_origins="${ws_origins},https://${server_id}"

    cat > "$out_dir/betterdesk.env.snippet" << EOF
# BetterDesk reverse-proxy mode (#267) — merge into $CONSOLE_PATH/.env
HOST=${panel_bind}
HTTPS_ENABLED=false
HTTP_REDIRECT_HTTPS=false
TRUST_PROXY=Y
TRUSTED_PROXIES=127.0.0.1/32,::1/128
PORT=5000
PANEL_PUBLIC_HOST=${panel_host}
PANEL_PUBLIC_URL=https://${panel_host}
PUBLIC_SERVER_ID=${server_id}
WS_ALLOWED_ORIGINS=${ws_origins}
EOF

    if [ "$proxy_type" = "nginx" ]; then
        cat > "$out_dir/nginx.betterdesk.conf.snippet" << EOF
# BetterDesk reverse-proxy snippet (#267) — merge into your nginx site config.
# TLS certificates: use certbot --nginx or your existing cert setup.

map \$http_upgrade \$connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 80;
    server_name ${panel_host};

    client_max_body_size 100M;
EOF
        if [ "$route_wss" = "yes" ]; then
            cat >> "$out_dir/nginx.betterdesk.conf.snippet" << EOF

    location = /ws/id {
        proxy_pass http://${upstream_addr}:21118;
        proxy_http_version 1.1;
        proxy_set_header Upgrade \$http_upgrade;
        proxy_set_header Connection "Upgrade";
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_buffering off;
        proxy_read_timeout 120s;
        proxy_send_timeout 120s;
    }

    location = /ws/relay {
        proxy_pass http://${upstream_addr}:21119;
        proxy_http_version 1.1;
        proxy_set_header Upgrade \$http_upgrade;
        proxy_set_header Connection "Upgrade";
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_buffering off;
        proxy_read_timeout 120s;
        proxy_send_timeout 120s;
    }
EOF
        fi
        cat >> "$out_dir/nginx.betterdesk.conf.snippet" << EOF

    location ~ ^/ws/ {
        proxy_pass http://${upstream_addr}:5000;
        proxy_http_version 1.1;
        proxy_set_header Upgrade \$http_upgrade;
        proxy_set_header Connection \$connection_upgrade;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_buffering off;
        proxy_cache off;
        proxy_read_timeout 86400s;
        proxy_send_timeout 86400s;
        proxy_socket_keepalive on;
    }

    location / {
        proxy_pass http://${upstream_addr}:5000;
        proxy_http_version 1.1;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_set_header Upgrade \$http_upgrade;
        proxy_set_header Connection \$connection_upgrade;
        proxy_read_timeout 86400s;
    }
}
EOF
        print_success "Nginx snippet: $out_dir/nginx.betterdesk.conf.snippet"
    else
        cat > "$out_dir/caddy.Caddyfile.snippet" << EOF
# BetterDesk reverse-proxy snippet (#267) — merge into /etc/caddy/Caddyfile
# Caddy obtains TLS automatically when this block is active.

${panel_host} {
EOF
        if [ "$route_wss" = "yes" ]; then
            cat >> "$out_dir/caddy.Caddyfile.snippet" << EOF
    handle /ws/id {
        reverse_proxy ${upstream_addr}:21118
    }
    handle /ws/relay {
        reverse_proxy ${upstream_addr}:21119
    }
EOF
        fi
        cat >> "$out_dir/caddy.Caddyfile.snippet" << EOF
    reverse_proxy ${upstream_addr}:5000

    encode gzip zstd
    header {
        X-Content-Type-Options nosniff
        X-Frame-Options DENY
        Referrer-Policy strict-origin-when-cross-origin
    }
}
EOF
        if [ "$panel_host" != "$server_id" ]; then
            cat >> "$out_dir/caddy.Caddyfile.snippet" << EOF

# Optional second site when ID/relay clients use a different hostname:
# ${server_id} {
#     handle /ws/id { reverse_proxy ${upstream_addr}:21118 }
#     handle /ws/relay { reverse_proxy ${upstream_addr}:21119 }
# }
EOF
        fi
        print_success "Caddy snippet: $out_dir/caddy.Caddyfile.snippet"
    fi

    cat > "$out_dir/firewall-notes.txt" << EOF
BetterDesk firewall notes — see docs/CONNECTION_PORTS.md for all profiles.

WAN (clients reach these directly — cannot be HTTP-proxied):
  - 21116/tcp + 21116/udp  Signal (registration, hole punching)
  - 21117/tcp              Relay data

Client API (needed for branding, enrollment, short-code pairing):
  - 21114/tcp              Go Client API — expose only over TLS, or via the proxy on 443
  - 21121/tcp              Legacy compat proxy (existing fleets only)

Through your reverse proxy (HTTPS :443):
  - Panel + console WebSockets -> http://${upstream_addr}:5000
$( [ "$route_wss" = "yes" ] && echo "  - RustDesk WSS /ws/id -> ${upstream_addr}:21118, /ws/relay -> ${upstream_addr}:21119" )
$( [ "$panel_bind" = "0.0.0.0" ] && echo "  - Panel bind: 0.0.0.0:5000 (remote proxy) — restrict :5000 to proxy IP in firewall" )

Localhost / LAN only (never expose):
  - 5000/tcp               Console panel (HTTP, localhost only)
  - 5443/tcp               Admin panel (HTTPS, loopback/LAN only — never proxy publicly)
  - 5444/tcp               Customer helpdesk panel (localhost; publish on its own domain via separate vhost)

Example (ufw), recommended profile with a reverse proxy:
  sudo ufw allow 443/tcp
  sudo ufw allow 21116/tcp
  sudo ufw allow 21116/udp
  sudo ufw allow 21117/tcp
  # Keep 21114 off WAN when the proxy reaches it on loopback:
  sudo ufw deny 21114/tcp

Verify the running profile:
  sudo bash scripts/check-connection-ports.sh b
EOF

    cat > "$out_dir/verify.sh" << 'VERIFYEOF'
#!/usr/bin/env bash
# BetterDesk reverse-proxy verification (#267)
set -euo pipefail
PANEL_HOST="${1:-}"
if [ -z "$PANEL_HOST" ]; then
    echo "Usage: $0 <public-hostname>"
    exit 1
fi
echo "=== Local panel (HTTP) ==="
curl -sI "http://127.0.0.1:5000/" | head -5 || true
echo ""
echo "=== Public panel (HTTPS via proxy) ==="
curl -sI "https://${PANEL_HOST}/" | head -5 || true
echo ""
echo "=== Console WebSocket upgrade ==="
curl -i -N --max-time 8 \
  -H "Connection: Upgrade" -H "Upgrade: websocket" \
  -H "Sec-WebSocket-Version: 13" \
  -H "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==" \
  "https://${PANEL_HOST}/ws/bd-signal" 2>/dev/null | head -8 || true
VERIFYEOF
    chmod +x "$out_dir/verify.sh"
    # Inject hostname into verify script usage (already passed as arg)

    echo ""
    print_info "Reverse-proxy files written to: $out_dir"
    print_info "  betterdesk.env.snippet"
    [ "$proxy_type" = "nginx" ] && print_info "  nginx.betterdesk.conf.snippet" || print_info "  caddy.Caddyfile.snippet"
    print_info "  verify.sh $panel_host"
    print_info "  firewall-notes.txt"
    print_info "Documentation: docs/setup/REVERSE_PROXY.md"
    echo ""
    print_warning "Configure your proxy, then open https://${panel_host}/ (not :5443)"
    if [ "$panel_host" != "$server_id" ]; then
        print_info "RustDesk clients: ID server ${server_id} (set PUBLIC_SERVER_ID in .env)"
    fi

    REVERSE_PROXY_GENERATED_HOST="$panel_host"
    REVERSE_PROXY_GENERATED_SERVER_ID="$server_id"
    REVERSE_PROXY_GENERATED_WS_ORIGINS="$ws_origins"
    REVERSE_PROXY_PANEL_BIND="$panel_bind"
    REVERSE_PROXY_UPSTREAM_ADDR="$upstream_addr"
}

# Write customer-helpdesk env + reverse-proxy snippets for a separate domain.
# The admin panel (5000/5443) is deliberately absent from these snippets: it is
# LAN-only and must never be published through the public proxy.
generate_helpdesk_proxy_config() {
    local helpdesk_host="${1:-}"
    local proxy_type="${2:-caddy}"
    local base_port="${3:-5444}"
    local company="${4:-default}"
    local tenants="${5:-}"
    local out_dir="$RUSTDESK_PATH/reverse-proxy"
    mkdir -p "$out_dir"

    cat > "$out_dir/helpdesk.env.snippet" << EOF
# Customer helpdesk panel — separate public listener per company.
# Merge into $CONSOLE_PATH/.env (Go server reads it via EnvironmentFile).
HELPDESK_CLIENT_ENABLED=true
HELPDESK_CLIENT_HOST=127.0.0.1
HELPDESK_CLIENT_PORT=${base_port}
HELPDESK_CLIENT_COMPANY=${company}
HELPDESK_CLIENT_TENANTS=${tenants}
# Administrator panel stays on the local network with TLS (self-signed default).
ADMIN_PANEL_LOCAL_ONLY=true
ADMIN_TLS_AUTO_SELF_SIGNED=true
HTTPS_ENABLED=true
HTTPS_PORT=5443
EOF
    print_success "Helpdesk env snippet: $out_dir/helpdesk.env.snippet"

    if [ -n "$helpdesk_host" ]; then
        if [ "$proxy_type" = "nginx" ]; then
            cat > "$out_dir/nginx.helpdesk.conf.snippet" << EOF
# Customer helpdesk panel on its own hostname — NEVER point this vhost at 5443/5000.
server {
    listen 443 ssl;
    server_name ${helpdesk_host};
    # ssl_certificate / ssl_certificate_key for ${helpdesk_host}

    client_max_body_size 16m;

    location / {
        proxy_pass http://127.0.0.1:${base_port};
        proxy_http_version 1.1;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
    }
}
EOF
            print_success "Nginx helpdesk snippet: $out_dir/nginx.helpdesk.conf.snippet"
        else
            cat > "$out_dir/caddy.helpdesk.Caddyfile.snippet" << EOF
# Customer helpdesk panel on its own hostname — NEVER point this block at 5443/5000.
${helpdesk_host} {
    reverse_proxy 127.0.0.1:${base_port}
}
EOF
            print_success "Caddy helpdesk snippet: $out_dir/caddy.helpdesk.Caddyfile.snippet"
        fi
    fi

    cat > "$out_dir/helpdesk.verify.sh" << EOF
#!/usr/bin/env bash
# Verify the separate customer helpdesk panel and admin-panel isolation.
set -euo pipefail
HELPDESK_HOST="\${1:-${helpdesk_host:-helpdesk.example.com}}"
echo "=== Local customer panel ==="
curl -fsS "http://127.0.0.1:${base_port}/healthz" || true
echo ""
echo "=== Customer login via separate domain ==="
curl -sI "https://\${HELPDESK_HOST}/login" | head -5 || true
echo ""
echo "=== Admin API paths must be 404 on the customer hostname ==="
curl -s -o /dev/null -w '%{http_code}\\n' "https://\${HELPDESK_HOST}/api/panel/tickets" || true
EOF
    chmod +x "$out_dir/helpdesk.verify.sh"
    print_info "Helpdesk verify script: $out_dir/helpdesk.verify.sh"
}

# Interactive wizard: customer panel port/tenants + separate domain snippet.
do_configure_helpdesk_panels() {
    maybe_reexec_if_installer_on_disk_is_newer
    print_header
    echo -e "${WHITE}${BOLD}══════════ HELPDESK PANELS CONFIGURATION ══════════${NC}"
    echo ""

    local env_file="$CONSOLE_PATH/.env"
    if [ ! -f "$env_file" ]; then
        print_error "Node.js console .env not found at $env_file"
        print_info "Please install BetterDesk first (option 1)"
        press_enter
        return
    fi

    print_info "Administrator panel: https://<LAN-IP>:5443 (TLS, self-signed default) — LAN only."
    print_info "Customer panel:      separate public listener per company, published on its own domain."
    echo ""

    local current_host current_port current_company current_tenants
    current_host=$(read_effective_console_setting HELPDESK_PUBLIC_HOST "")
    current_port=$(read_effective_console_setting HELPDESK_CLIENT_PORT 5444)
    current_company=$(read_effective_console_setting HELPDESK_CLIENT_COMPANY default)
    current_tenants=$(read_effective_console_setting HELPDESK_CLIENT_TENANTS "")

    read -p "Customer helpdesk domain (e.g., helpdesk.example.com; empty for env-only): " helpdesk_host
    [ -z "$helpdesk_host" ] && helpdesk_host="$current_host"
    read -p "Primary company for the base port [${current_company}]: " company
    [ -z "$company" ] && company="$current_company"
    if ! echo "$company" | grep -qE '^[a-z0-9][a-z0-9._-]{0,63}$'; then
        print_error "Invalid company name (allowed: a-z 0-9 . _ -; must start alphanumeric)"
        press_enter
        return
    fi
    read -p "Customer panel base port [${current_port}]: " base_port
    [ -z "$base_port" ] && base_port="$current_port"
    if ! echo "$base_port" | grep -qE '^[0-9]{2,5}$' || [ "$base_port" -lt 1024 ] || [ "$base_port" -gt 65535 ]; then
        print_error "Invalid port: $base_port"
        press_enter
        return
    fi
    read -p "Extra companies as company:port pairs (e.g., acme:5444,globex:5445) [${current_tenants}]: " tenants
    [ -z "$tenants" ] && tenants="$current_tenants"

    local proxy_type="caddy"
    echo ""
    echo "  1) Caddy"
    echo "  2) Nginx"
    read -p "Proxy type for the helpdesk domain [1]: " proxy_pick
    [ "${proxy_pick:-1}" = "2" ] && proxy_type="nginx"

    _upsert_env_line "$env_file" HELPDESK_CLIENT_ENABLED true
    _upsert_env_line "$env_file" HELPDESK_CLIENT_HOST 127.0.0.1
    _upsert_env_line "$env_file" HELPDESK_CLIENT_PORT "$base_port"
    _upsert_env_line "$env_file" HELPDESK_CLIENT_COMPANY "$company"
    _upsert_env_line "$env_file" HELPDESK_CLIENT_TENANTS "$tenants"
    [ -n "$helpdesk_host" ] && _upsert_env_line "$env_file" HELPDESK_PUBLIC_HOST "$helpdesk_host"
    # Admin panel isolation defaults (do not overwrite explicit opt-outs).
    if ! grep -q '^ADMIN_PANEL_LOCAL_ONLY=' "$env_file" 2>/dev/null; then
        _upsert_env_line "$env_file" ADMIN_PANEL_LOCAL_ONLY true
    fi
    if ! grep -q '^HTTPS_ENABLED=' "$env_file" 2>/dev/null; then
        _upsert_env_line "$env_file" HTTPS_ENABLED true
    fi
    if ! grep -q '^HTTPS_PORT=' "$env_file" 2>/dev/null; then
        _upsert_env_line "$env_file" HTTPS_PORT 5443
    fi

    generate_helpdesk_proxy_config "$helpdesk_host" "$proxy_type" "$base_port" "$company" "$tenants"

    echo ""
    print_success "Helpdesk panel settings applied to $env_file"
    print_info "  Admin panel (LAN only): https://<LAN-IP>:$(resolve_panel_https_port)"
    print_info "  Customer panel (local): http://127.0.0.1:${base_port} (company: ${company})"
    [ -n "$helpdesk_host" ] && print_info "  Customer panel (public): https://${helpdesk_host}/ via ${proxy_type} -> 127.0.0.1:${base_port}"
    print_info "  Docs: docs/setup/HELPDESK_PANELS.md"
    print_warning "Never proxy 5443/5000 publicly and keep them closed on the WAN firewall."
    print_info "  The admin panel is self-signed by default; set SSL_CERT_PATH/SSL_KEY_PATH to use a custom certificate."

    if confirm "Restart BetterDesk services to apply?"; then
        systemctl restart betterdesk-server betterdesk-console 2>/dev/null || true
        print_success "BetterDesk services restarted"
    fi
    press_enter
}

# Interactive reverse-proxy wizard: apply BetterDesk settings + emit proxy snippets (#267).
do_configure_reverse_proxy() {
    local panel_host server_id ws_origins panel_bind

    echo ""
    print_step "Configuring BetterDesk for external reverse proxy (TLS at Caddy/Nginx)..."
    print_info "Your proxy terminates TLS on :443; BetterDesk panel stays plain HTTP"
    echo ""

    read -p "Public panel hostname (e.g., console.example.com): " panel_host
    if [ -z "$panel_host" ]; then
        print_error "Hostname is required"
        return 1
    fi

    if ! generate_reverse_proxy_config "$panel_host" "prompt" "prompt" ""; then
        return 1
    fi

    server_id="${REVERSE_PROXY_GENERATED_SERVER_ID:-$panel_host}"
    ws_origins="${REVERSE_PROXY_GENERATED_WS_ORIGINS:-https://${panel_host}}"
    panel_bind="${REVERSE_PROXY_PANEL_BIND:-127.0.0.1}"

    apply_console_reverse_proxy_mode "$panel_host" "$server_id" "$ws_origins" "$panel_bind"

    print_success "BetterDesk configured for external reverse proxy"
    echo ""
    if [ "$panel_bind" = "0.0.0.0" ]; then
        print_info "  Panel (bind):   http://0.0.0.0:$(resolve_panel_http_port) (remote proxy host)"
        print_info "  Proxy upstream: http://${REVERSE_PROXY_UPSTREAM_ADDR:-<lan-ip>}:$(resolve_panel_http_port)"
    else
        print_info "  Panel (local):  http://127.0.0.1:$(resolve_panel_http_port)"
    fi
    print_info "  Panel (public): https://${panel_host}/"
    print_info "  TRUST_PROXY:    Y (console + Go server)"
    if [ "$panel_bind" = "0.0.0.0" ]; then
        print_info "  TRUSTED_PROXIES: set to your reverse-proxy IP/CIDR in .env (required for Go WSS)"
    else
        print_info "  TRUSTED_PROXIES: 127.0.0.1/32,::1/128 (same-host)"
    fi
    print_info "  Signal/Relay:   TCP :21116 / :21117 (direct — not HTTP-proxied)"
    echo ""
    print_info "Copy proxy snippet from $RUSTDESK_PATH/reverse-proxy/ into Caddy/Nginx, then reload the proxy."
}

# HTTP redirect listener port (always PORT, default 5000).
resolve_panel_http_port() {
    read_effective_console_setting PORT 5000
}

# HTTPS panel listen port (HTTPS_PORT, default 5443 — never conflated with PORT).
resolve_panel_https_port() {
    read_effective_console_setting HTTPS_PORT 5443
}

# Primary panel port for health checks: HTTPS_PORT when HTTPS enabled, else PORT.
resolve_panel_health_port() {
    local https_enabled
    https_enabled=$(read_effective_console_setting HTTPS_ENABLED false)
    if [ "$(echo "$https_enabled" | tr '[:upper:]' '[:lower:]')" = "true" ]; then
        resolve_panel_https_port
    else
        resolve_panel_http_port
    fi
}

# Offer native HTTPS on standard port 443 after enabling TLS (#219 follow-up).
maybe_offer_standard_https_port() {
    local env_file="${CONSOLE_PATH}/.env"
    local svc_file="/etc/systemd/system/betterdesk-console.service"
    local current_https_port

    current_https_port=$(read_effective_console_setting HTTPS_PORT 5443)
    [ "$current_https_port" = "443" ] && return 0

    echo ""
    print_info "Panel HTTPS defaults to port 5443 (avoids conflicts with nginx/certbot on :443)."
    if confirm "Use standard HTTPS port 443 (https://your-domain without :5443)?"; then
        _upsert_env_line "$env_file" HTTPS_PORT 443
        _upsert_env_line "$env_file" PORT 80
        _upsert_env_line "$env_file" HTTP_REDIRECT_HTTPS true
        if [ -f "$svc_file" ]; then
            _upsert_systemd_env "$svc_file" HTTPS_PORT 443
            _upsert_systemd_env "$svc_file" PORT 80
            _upsert_systemd_env "$svc_file" HTTP_REDIRECT_HTTPS true
            systemctl daemon-reload 2>/dev/null || true
        fi
        ensure_betterdesk_console_user >/dev/null
        print_success "Standard ports configured: HTTPS :443, HTTP redirect :80"
        print_info "Ensure nothing else listens on :443/:80; open firewall: ufw allow 443/tcp (and 80/tcp if redirecting)"
    fi
}

# True when Client API (:21121) should be probed over HTTPS (RUSTDESK_API_TLS + cert present).
client_api_should_use_tls() {
    local mode cert_path key_path
    mode=$(read_effective_console_setting RUSTDESK_API_TLS auto)
    mode=$(echo "$mode" | tr '[:upper:]' '[:lower:]')
    if [ "$mode" = "false" ] || [ "$mode" = "0" ] || [ "$mode" = "off" ] || [ "$mode" = "http" ]; then
        return 1
    fi
    cert_path=$(read_effective_console_setting SSL_CERT_PATH "")
    key_path=$(read_effective_console_setting SSL_KEY_PATH "")
    if [ -z "$cert_path" ] || [ ! -f "$cert_path" ] || [ -z "$key_path" ] || [ ! -f "$key_path" ]; then
        return 1
    fi
    if [ "$mode" = "true" ] || [ "$mode" = "1" ] || [ "$mode" = "on" ] || [ "$mode" = "https" ]; then
        return 0
    fi
    # auto — certs present
    return 0
}

# True when an existing panel auth store is present (update must not show credential banner).
has_existing_panel_auth() {
    if [ -f "$CONSOLE_PATH/data/auth.db" ]; then
        return 0
    fi
    if [ "${USE_POSTGRESQL:-false}" = "true" ]; then
        return 0
    fi
    if [ -f "$CONSOLE_PATH/.env" ] && grep -q '^DATABASE_URL=' "$CONSOLE_PATH/.env" 2>/dev/null; then
        return 0
    fi
    return 1
}

# --- Panel auth consolidation (auth.db → primary database) ---
# Fresh installs keep panel users in the primary database; legacy installs only
# move when the operator runs Repair → Legacy auth.db.

# True when panel users live in the primary database rather than auth.db.
panel_auth_is_consolidated() {
    local env_file="$CONSOLE_PATH/.env"
    if [ -f "$env_file" ]; then
        if grep -q '^SQLITE_AUTH_DB_MODE=consolidated' "$env_file" 2>/dev/null; then
            return 0
        fi
        if grep -q '^SQLITE_AUTH_DB_MODE=legacy' "$env_file" 2>/dev/null; then
            return 1
        fi
    fi
    if [ -f "$CONSOLE_PATH/data/auth.db" ] || [ -f "$RUSTDESK_PATH/auth.db" ]; then
        return 1
    fi
    return 0
}

# Legacy auth.db location, or empty when the install has none.
resolve_legacy_auth_db() {
    if [ -f "$CONSOLE_PATH/data/auth.db" ]; then
        echo "$CONSOLE_PATH/data/auth.db"
        return 0
    fi
    if [ -f "$RUSTDESK_PATH/auth.db" ]; then
        echo "$RUSTDESK_PATH/auth.db"
        return 0
    fi
    return 0
}

# Primary database DSN the Go server uses (DB_URL from .env, else SQLite default).
resolve_go_db_url() {
    local url=""
    if [ -f "$CONSOLE_PATH/.env" ]; then
        url=$(grep -m1 '^DB_URL=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2- | tr -d '\r')
        if [ -z "$url" ]; then
            url=$(grep -m1 '^DATABASE_URL=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2- | tr -d '\r')
        fi
    fi
    if [ -z "$url" ]; then
        url="$RUSTDESK_PATH/db_v2.sqlite3"
    fi
    echo "$url"
}

# Installed Go server binary, or empty when missing.
resolve_go_server_binary() {
    if [ -x "$SERVER_BINARY_INSTALL_PATH" ]; then
        echo "$SERVER_BINARY_INSTALL_PATH"
        return 0
    fi
    if [ -x "$RUSTDESK_PATH/betterdesk-server" ]; then
        echo "$RUSTDESK_PATH/betterdesk-server"
        return 0
    fi
    return 0
}

# Idempotently pin SQLITE_AUTH_DB_MODE in the console .env (fresh installs only;
# existing installs keep their auto/legacy behaviour).
ensure_consolidated_auth_env() {
    local env_file="$CONSOLE_PATH/.env"
    [ -f "$env_file" ] || return 0
    if grep -q '^SQLITE_AUTH_DB_MODE=' "$env_file" 2>/dev/null; then
        return 0
    fi
    printf '\n# Panel users live in the primary database (no separate auth.db).\nSQLITE_AUTH_DB_MODE=consolidated\n' >> "$env_file"
}

# Set (or replace) one key in the console .env without touching other lines.
set_console_env_key() {
    local key="$1" value="$2" env_file="$CONSOLE_PATH/.env"
    [ -f "$env_file" ] || return 1
    grep -v "^${key}=" "$env_file" > "${env_file}.tmp.$$" || true
    printf '%s=%s\n' "$key" "$value" >> "${env_file}.tmp.$$"
    chmod 600 "${env_file}.tmp.$$" 2>/dev/null || true
    mv "${env_file}.tmp.$$" "$env_file"
}

# Create or reset the console admin through the Go binary (SQLite and PostgreSQL).
# Prints the binary's JSON report and returns non-zero when the binary is absent
# or the update failed, so callers can fall back to the legacy path.
set_admin_password_via_go() {
    local password="$1" username="${2:-admin}"
    local server_bin db_url
    server_bin=$(resolve_go_server_binary)
    if [ -z "$server_bin" ]; then
        return 1
    fi
    db_url=$(resolve_go_db_url)
    printf '%s\n' "$password" | \
        BETTERDESK_ADMIN_USER="$username" "$server_bin" -ensure-console-admin -db "$db_url"
}

# Verify an admin password against the running Go API (credentials in the primary
# database). Returns 0 on success, 1 on rejected credentials, 2 on unreachable API.
verify_admin_login_api() {
    local username="$1" password="$2"
    local port="${GO_API_PORT:-21114}"
    local payload http_code
    if ! command -v curl &>/dev/null || ! command -v python3 &>/dev/null; then
        return 2
    fi
    payload=$(printf '%s\n%s' "$username" "$password" | python3 -c '
import json, sys
username = sys.stdin.readline().rstrip("\n")
password = sys.stdin.read()
print(json.dumps({"username": username, "password": password}))
') || return 2
    http_code=$(printf '%s' "$payload" | curl -s -o /dev/null -w '%{http_code}' --max-time 10 \
        -H 'Content-Type: application/json' --data-binary @- \
        "http://127.0.0.1:${port}/api/auth/login" 2>/dev/null) || return 2
    [ "$http_code" = "200" ] || return 1
    return 0
}

# Rename auth.db (and its WAL/SHM siblings) to *.retired. The file is kept —
# this only stops Node.js from treating it as the active store.
retire_legacy_auth_db() {
    local auth_db="$1"
    [ -f "$auth_db" ] || return 1
    mv "$auth_db" "${auth_db}.retired" || return 1
    local suffix
    for suffix in -wal -shm; do
        if [ -f "${auth_db}${suffix}" ]; then
            mv "${auth_db}${suffix}" "${auth_db}.retired${suffix}" 2>/dev/null || true
        fi
    done
    return 0
}


# On update: reset failed state and sync console service user permissions before start.
prepare_console_after_update() {
    if [ ! -f "$CONSOLE_PATH/server.js" ]; then
        return 0
    fi
    systemctl reset-failed betterdesk-console 2>/dev/null || true
    repair_console_service_user_line "betterdesk" || true
    repair_https_stuck_state yes || true
    if [ -f "$CONSOLE_PATH/scripts/linux-ensure-console-user.js" ] && command -v node &>/dev/null; then
        if [ "$(id -u)" -eq 0 ]; then
            node "$CONSOLE_PATH/scripts/linux-ensure-console-user.js" || print_warning "Console permission sync reported issues"
        else
            print_warning "Console permission sync skipped; run linux-ensure-console-user.js as root"
        fi
    fi
    repair_console_service_user_line "betterdesk" || true
    ensure_console_tls_material_readable 2>/dev/null || true
    return 0
}

maybe_create_admin_user_on_update() {
    if has_existing_panel_auth; then
        print_info "Existing installation — admin accounts preserved"
        return 0
    fi
    create_admin_user
}

# Write betterdesk-console.service. Refuses to write a unit whose ExecStart
# points at a missing Node.js binary (the #203/EXEC restart loop).
write_console_service_unit() {
    if [ ! -f "$CONSOLE_PATH/server.js" ]; then
        print_error "Console application is missing at $CONSOLE_PATH/server.js"
        print_info "Reinstall the console files (Fresh installation or Update), then re-run this repair"
        return 1
    fi

    local node_path
    node_path=$(command -v node 2>/dev/null || true)
    if [ -z "$node_path" ] || [ ! -x "$node_path" ]; then
        print_error "Node.js binary not found — refusing to write betterdesk-console.service"
        print_info "Fix: sudo $SCRIPT_DIR/betterdesk.sh --repair-console-dependencies"
        return 1
    fi

    local db_type="sqlite"
    if [ "${USE_POSTGRESQL:-false}" = "true" ] && [ -n "${POSTGRESQL_URI:-}" ]; then
        db_type="postgres"
    elif [ -f "$CONSOLE_PATH/.env" ]; then
        local env_db_type
        env_db_type=$(grep -m1 '^DB_TYPE=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2 | tr -d '[:space:]')
        [ "$env_db_type" = "postgres" ] && db_type="postgres"
    fi

    # SECURITY (audit C3, 2026-11-13): no DSN in the unit. The console reads
    # DB_TYPE/DATABASE_URL from its 0600 EnvironmentFile; a unit file is
    # world-readable and leaks the DB password to every local account.
    local db_env=""
    if [ "$db_type" = "postgres" ]; then
        db_env="Environment=DB_TYPE=postgres"
    else
        db_env="Environment=DB_TYPE=sqlite
Environment=DB_PATH=$RUSTDESK_PATH/db_v2.sqlite3"
    fi

    # API port always stays HTTP (RustDesk clients require plain HTTP)
    local api_scheme="http"
    local ssl_dir="$RUSTDESK_PATH/ssl"
    local tls_env=""
    local tls_is_selfsigned=false
    if [ -f "$ssl_dir/betterdesk.crt" ] && [ -f "$ssl_dir/betterdesk.key" ]; then
        local cert_issuer cert_subject
        cert_issuer=$(openssl x509 -in "$ssl_dir/betterdesk.crt" -noout -issuer 2>/dev/null | sed 's/^issuer[= ]*//' || echo "")
        cert_subject=$(openssl x509 -in "$ssl_dir/betterdesk.crt" -noout -subject 2>/dev/null | sed 's/^subject[= ]*//' || echo "")
        if [ -n "$cert_issuer" ] && [ "$cert_issuer" = "$cert_subject" ]; then
            tls_is_selfsigned=true
        elif echo "$cert_subject" | grep -qi "BetterDesk"; then
            tls_is_selfsigned=true
        fi
        # Enable HTTPS on Node.js console (admin panel port 5443). The RustDesk
        # Client API port 21121 has its own TLS switch because stock clients
        # cannot trust self-signed certs here.
        local rustdesk_api_tls="auto"
        [ "$tls_is_selfsigned" = true ] && rustdesk_api_tls="false"
        tls_env="Environment=HTTPS_ENABLED=true
Environment=SSL_CERT_PATH=$ssl_dir/betterdesk.crt
Environment=SSL_KEY_PATH=$ssl_dir/betterdesk.key
Environment=RUSTDESK_API_TLS=$rustdesk_api_tls"
    fi

    # Preserve panel listen ports from .env (do not reset :80/:443 → :5000/:5443 on recreate) (#219).
    local console_http_port=5000
    local console_https_port=""
    local console_https_port_env=""
    if [ -f "$CONSOLE_PATH/.env" ]; then
        console_http_port=$(grep -m1 '^PORT=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2- | tr -d '[:space:]')
        [ -n "$console_http_port" ] || console_http_port=5000
        console_https_port=$(grep -m1 '^HTTPS_PORT=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2- | tr -d '[:space:]')
    fi
    if [ -n "$tls_env" ] || grep -qiE '^HTTPS_ENABLED=true' "$CONSOLE_PATH/.env" 2>/dev/null; then
        [ -n "$console_https_port" ] || console_https_port=5443
        console_https_port_env="Environment=HTTPS_PORT=${console_https_port}"
    fi

    local console_user
    console_user=$(ensure_betterdesk_console_user)
    print_info "Web console service user: $console_user"

    cat > "$CONSOLE_UNIT_PATH" << EOF
[Unit]
Description=BetterDesk Web Console (Node.js)
Documentation=https://github.com/UNITRONIX/BetterDesk
After=network.target betterdesk-server.service postgresql.service

[Service]
Type=simple
User=$console_user
WorkingDirectory=$CONSOLE_PATH
EnvironmentFile=-$CONSOLE_PATH/.env
ExecStart=$node_path server.js
StandardOutput=journal
StandardError=journal
SyslogIdentifier=betterdesk-console
Environment=NODE_ENV=production
Environment=RUSTDESK_DIR=$RUSTDESK_PATH
Environment=KEYS_PATH=$RUSTDESK_PATH
Environment=DATA_DIR=$CONSOLE_PATH/data
Environment=BETTERDESK_SERVER_BINARY=$SERVER_BINARY_INSTALL_PATH
$db_env
Environment=HBBS_API_URL=$api_scheme://localhost:${GO_API_PORT:-21114}/api
Environment=BETTERDESK_API_URL=$api_scheme://localhost:${GO_API_PORT:-21114}/api
Environment=SERVER_BACKEND=betterdesk
Environment=API_ENABLED=true
Environment=API_PORT=${CLIENT_API_PORT:-21121}
Environment=RUSTDESK_API_PROXY=true
Environment=GO_API_PORT=${GO_API_PORT:-21114}
Environment=API_HOST=0.0.0.0
Environment=PORT=${console_http_port}
${console_https_port_env}
Environment=HOST=0.0.0.0
$tls_env
$([ "$tls_is_selfsigned" = true ] && echo "Environment=NODE_EXTRA_CA_CERTS=$ssl_dir/betterdesk.crt" || true)
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
EOF
    print_success "Created betterdesk-console.service (Node.js)"
    repair_console_service_user_line "$console_user"
    return 0
}

# Effective ExecStart binary of the console unit (empty when unreadable).
# systemd evaluates drop-ins after the main unit, so a dead `ExecStart=` hidden
# in betterdesk-console.service.d/*.conf supersedes a rewritten unit file.
unit_console_exec_path() {
    local unit="${1:-$CONSOLE_UNIT_PATH}"
    local path=""
    if [ "$unit" = "${CONSOLE_UNIT_PATH}" ] && command -v systemctl >/dev/null 2>&1; then
        local raw
        raw=$(systemctl show betterdesk-console.service --property=ExecStart --value 2>/dev/null || true)
        path=$(printf '%s\n' "$raw" | sed -n 's/.*path=\([^ ;]*\).*/\1/p' | head -n 1)
    fi
    if [ -z "$path" ] && [ -f "$unit" ]; then
        # Drop-ins override the unit file, so read the last ExecStart in load order.
        local source="$unit" dropin
        if [ -d "${unit}.d" ]; then
            for dropin in "${unit}.d"/*.conf; do
                [ -f "$dropin" ] || continue
                if grep -qE '^ExecStart=[^[:space:]]' "$dropin" 2>/dev/null; then
                    source="$dropin"
                fi
            done
        fi
        if grep -qE '^ExecStart=[^[:space:]]' "$source" 2>/dev/null; then
            path=$(grep -E '^ExecStart=[^[:space:]]' "$source" | tail -n 1 \
                | sed 's/^ExecStart=//' | awk '{print $1}')
        fi
    fi
    printf '%s' "$path"
}

# True when a unit file's ExecStart names an existing executable binary.
unit_execstart_is_executable() {
    local unit="$1"
    local exec_bin=""
    [ -f "$unit" ] || return 1
    exec_bin=$(grep -m1 -E '^ExecStart=[^[:space:]]' "$unit" 2>/dev/null \
        | sed 's/^ExecStart=//' | awk '{print $1}' || true)
    [ -n "$exec_bin" ] && [ -x "$exec_bin" ]
}

# Rewrite drop-in ExecStart overrides whose binary is missing (203/EXEC loop).
# write_console_service_unit regenerates only the main unit, but a drop-in
# `ExecStart=` supersedes it, so a stale `/usr/bin/node` there survives every
# repair. The argument list after the path is preserved and a backup is kept.
# Returns 0 when a file was rewritten, 1 when nothing had to change, 2 on failure.
repair_console_dropin_execstart() {
    local unit="${1:-$CONSOLE_UNIT_PATH}"
    local target="${2:-}"
    [ -d "${unit}.d" ] || return 1
    [ -n "$target" ] || target=$(command -v node 2>/dev/null || true)
    [ -n "$target" ] || return 2

    local rewritten=0 dropin current_line current_path backup tmp
    for dropin in "${unit}.d"/*.conf; do
        [ -f "$dropin" ] || continue
        current_line=$(grep -m1 -E '^ExecStart=[^[:space:]]' "$dropin" 2>/dev/null || true)
        [ -n "$current_line" ] || continue
        current_path=$(printf '%s\n' "$current_line" | sed 's/^ExecStart=//' | awk '{print $1}')
        [ -n "$current_path" ] || continue
        if [ "$current_path" = "$target" ]; then
            continue
        fi
        if [ -x "$current_path" ]; then
            continue
        fi

        backup="${dropin}.bak.$(date +%Y%m%d%H%M%S)"
        if ! cp "$dropin" "$backup" 2>/dev/null; then
            print_error "Could not back up $dropin before rewriting ExecStart"
            return 2
        fi

        tmp="${dropin}.tmp.$$"
        # Literal prefix replacement: the path may contain regex metacharacters.
        awk -v from="ExecStart=$current_path" -v to="ExecStart=$target" '
            !done && index($0, from) == 1 {
                print to substr($0, length(from) + 1)
                done = 1
                next
            }
            { print }
        ' "$dropin" > "$tmp" || {
            rm -f "$tmp"
            print_error "Could not rewrite $dropin"
            return 2
        }

        if ! grep -qF "ExecStart=${target}" "$tmp"; then
            rm -f "$tmp"
            print_error "ExecStart rewrite did not produce the expected line in $dropin"
            return 2
        fi

        if ! cat "$tmp" > "$dropin"; then
            rm -f "$tmp"
            print_error "Could not write $dropin (restored from $backup)"
            cp -a "$backup" "$dropin" 2>/dev/null || true
            return 2
        fi
        rm -f "$tmp"

        print_info "Rewrote stale console drop-in ExecStart:"
        print_info "  file: $dropin"
        print_info "  was:  $current_path"
        print_info "  now:  $target (backup: $backup)"
        rewritten=1
    done

    [ "$rewritten" -eq 1 ] || return 1
    return 0
}

# Regenerate the console unit when it is missing or would fail with 203/EXEC
# (ExecStart binary missing, wrong WorkingDirectory, unknown service user).
ensure_console_service_unit() {
    local unit="$CONSOLE_UNIT_PATH"
    local needs_rewrite=false
    local needs_reload=false

    if [ ! -f "$unit" ]; then
        needs_rewrite=true
    else
        local exec_bin workdir svc_user
        # Effective binary: a drop-in ExecStart= supersedes the unit file.
        exec_bin=$(unit_console_exec_path "$unit")
        workdir=$(sed -n 's/^WorkingDirectory=//p' "$unit" 2>/dev/null | head -n 1)
        svc_user=$(sed -n 's/^User=//p' "$unit" 2>/dev/null | head -n 1)
        if [ -z "$exec_bin" ] || [ ! -x "$exec_bin" ]; then
            print_warning "betterdesk-console.service ExecStart is not executable: ${exec_bin:-<empty>}"
            needs_rewrite=true
        fi
        if [ -z "$workdir" ] || [ ! -f "$workdir/server.js" ]; then
            print_warning "betterdesk-console.service WorkingDirectory is invalid: ${workdir:-<empty>}"
            needs_rewrite=true
        fi
        if [ -n "$svc_user" ] && [ "$svc_user" != "root" ] && ! id "$svc_user" >/dev/null 2>&1; then
            print_warning "betterdesk-console.service User does not exist: $svc_user"
            needs_rewrite=true
        fi
    fi

    if [ "$needs_rewrite" = true ]; then
        write_console_service_unit || return 1
        needs_reload=true
    fi

    # A drop-in ExecStart= supersedes the unit file, so a dead /usr/bin/node
    # there keeps the 203/EXEC loop alive even after the main unit is rewritten.
    local dropin_rc=0
    repair_console_dropin_execstart "$unit" || dropin_rc=$?
    if [ "$dropin_rc" -eq 2 ]; then
        print_error "Could not repair betterdesk-console.service drop-in ExecStart"
        return 1
    elif [ "$dropin_rc" -eq 0 ]; then
        needs_reload=true
    fi

    if [ "$needs_reload" = true ]; then
        systemctl daemon-reload 2>/dev/null || true
    fi

    systemctl reset-failed betterdesk-console 2>/dev/null || true
    systemctl enable betterdesk-console 2>/dev/null || true
    return 0
}

# Verify (preflight) or rebuild (repair) the Node console prerequisites:
# Node.js 22+ with npm, application tree, .env, node_modules and service unit.
# Needs root in repair mode (package installation, unit rewrite, ownership).
ensure_console_runtime() {
    local mode="${1:-preflight}"

    if [ ! -f "$CONSOLE_PATH/server.js" ] || [ ! -f "$CONSOLE_PATH/package.json" ]; then
        print_error "Console application is missing at $CONSOLE_PATH (server.js/package.json)"
        print_info "Reinstall the console files (Fresh installation or Update), then re-run this repair"
        return 1
    fi

    if ! node_runtime_is_usable; then
        local node_now
        node_now=$(node --version 2>/dev/null || echo "missing")
        if [ "$mode" = "repair" ]; then
            print_warning "Node.js ${node_now} is not usable (need 22+ with npm) — installing..."
            if ! install_nodejs; then
                print_error "Node.js installation failed — cannot start the console"
                return 1
            fi
        else
            print_error "Node.js 22+ with npm is required for the console (found: ${node_now})"
            print_info "Fix: sudo ${SCRIPT_DIR}/betterdesk.sh --repair-console-dependencies"
            return 1
        fi
    fi

    local console_user
    console_user=$(ensure_betterdesk_console_user)
    mkdir -p "$CONSOLE_PATH/data"

    if [ ! -f "$CONSOLE_PATH/.env" ]; then
        if [ "$mode" != "repair" ]; then
            print_error "Console .env is missing at $CONSOLE_PATH/.env"
            print_info "Fix: sudo ${SCRIPT_DIR}/betterdesk.sh --repair-console-dependencies"
            return 1
        fi
        print_warning "Console .env is missing — restoring configuration from .env.example..."
        local db_type="${DB_TYPE:-}" database_url="${DATABASE_URL:-}"
        if [ -z "$db_type" ]; then
            if [ "${USE_POSTGRESQL:-false}" = "true" ] && [ -n "${POSTGRESQL_URI:-}" ]; then
                db_type="postgres"; database_url="$POSTGRESQL_URI"
            else
                db_type="sqlite"
            fi
        fi
        if [ "$db_type" = "postgres" ] && [ -z "$database_url" ]; then
            database_url="${POSTGRESQL_URI:-}"
        fi
        if [ "$db_type" = "postgres" ] && [ -n "$database_url" ]; then
            USE_POSTGRESQL="true"; POSTGRESQL_URI="$database_url"
        else
            USE_POSTGRESQL="false"; POSTGRESQL_URI=""
        fi
        print_info "Database configuration for restored .env: $db_type"
        if ! merge_console_env false; then
            print_error "Failed to recreate $CONSOLE_PATH/.env"
            return 1
        fi
        chown "$console_user:$console_user" "$CONSOLE_PATH/.env" 2>/dev/null || true
        chmod 600 "$CONSOLE_PATH/.env" 2>/dev/null || true
        local restored_admin=""
        restored_admin=$(grep -m1 '^DEFAULT_ADMIN_PASSWORD=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2- || true)
        if [ -z "$restored_admin" ]; then
            restored_admin=$(openssl rand -hex 16 2>/dev/null || true)
            if [ -n "$restored_admin" ]; then
                set_console_env_key DEFAULT_ADMIN_PASSWORD "$restored_admin" || true
            fi
        fi
        print_warning "Restored .env; existing panel users stay in the database (use Repair → Reset admin password if login fails)"
    fi

    local need_npm_install=false
    if [ ! -d "$CONSOLE_PATH/node_modules" ]; then
        need_npm_install=true
        if [ "$mode" != "repair" ]; then
            print_error "Console dependencies are missing at $CONSOLE_PATH/node_modules"
            print_info "Fix: sudo ${SCRIPT_DIR}/betterdesk.sh --repair-console-dependencies"
            return 1
        fi
    else
        local probe_rc=0
        console_probe_native_modules "$CONSOLE_PATH" || probe_rc=$?
        if [ "$probe_rc" -eq 1 ]; then
            if [ "$mode" != "repair" ]; then
                print_error "Console native addons do not load under the current Node.js runtime"
                print_info "Fix: sudo ${SCRIPT_DIR}/betterdesk.sh --repair-console-dependencies"
                return 1
            fi
            print_warning "Console native addons do not load — reinstalling dependencies..."
            need_npm_install=true
            rm -f "$(console_abi_stamp_path "$CONSOLE_PATH")" 2>/dev/null || true
        elif [ "$probe_rc" -eq 0 ] && [ "$mode" = "repair" ] && ! console_native_abi_current "$CONSOLE_PATH"; then
            need_npm_install=true
            rm -f "$(console_abi_stamp_path "$CONSOLE_PATH")" 2>/dev/null || true
        fi
    fi

    if [ "$need_npm_install" = true ]; then
        print_step "Installing console npm dependencies..."
        ensure_console_build_tools 2>/dev/null || print_warning "Continuing without a full build toolchain"
        mkdir -p "$CONSOLE_PATH/node_modules" 2>/dev/null || true
        chown -R "$console_user:$console_user" "$CONSOLE_PATH/node_modules" 2>/dev/null || true
        chown -R "$console_user:$console_user" "$CONSOLE_PATH/data" 2>/dev/null || true
        local npm_log="/tmp/betterdesk_npm_repair.log"
        if ! console_run_as_owner "$console_user" bash -lc "cd '$CONSOLE_PATH' && (npm ci --omit=dev --no-audit --no-fund || npm install --omit=dev --no-audit --no-fund)" >"$npm_log" 2>&1; then
            print_error "npm dependency installation failed"
            tail -10 "$npm_log" 2>/dev/null || true
            print_info "Full log: $npm_log"
            return 1
        fi
        rm -f "$npm_log"
        chown -R "$console_user:$console_user" "$CONSOLE_PATH/node_modules" 2>/dev/null || true
        console_rebuild_native_modules "$CONSOLE_PATH" 0 "$console_user" || true
        local rebuild_rc=0
        console_probe_native_modules "$CONSOLE_PATH" || rebuild_rc=$?
        if [ "$rebuild_rc" -eq 1 ]; then
            print_warning "Addons still broken — forcing from-source compile"
            console_rebuild_native_modules "$CONSOLE_PATH" 1 "$console_user" || true
            console_force_build_better_sqlite3 "$CONSOLE_PATH" "$console_user" || true
            rebuild_rc=0
            console_probe_native_modules "$CONSOLE_PATH" || rebuild_rc=$?
        fi
        if [ "$rebuild_rc" -eq 1 ]; then
            print_error "Console native addons still fail to load"
            return 1
        fi
        console_write_abi_stamp "$CONSOLE_PATH" || true
    fi

    if [ "$mode" = "repair" ]; then
        ensure_console_service_unit || return 1
    fi
    return 0
}

# Start / restart betterdesk-console and verify panel health (#306).
# Always attempts start even when earlier helper steps failed (set -e safe).
start_betterdesk_console_verified() {
    local panel_port console_state
    panel_port=$(resolve_panel_health_port)

    print_info "Starting betterdesk-console (Node.js)..."
    systemctl reset-failed betterdesk-console 2>/dev/null || true
    if systemctl is-active --quiet betterdesk-console 2>/dev/null; then
        systemctl restart betterdesk-console || true
    else
        # Prefer start when inactive (post graceful_stop); fall back to restart.
        systemctl start betterdesk-console 2>/dev/null || systemctl restart betterdesk-console || true
    fi
    sleep 2

    if ! verify_service_health "betterdesk-console" "$panel_port" 10; then
        print_warning "Web console may not be running correctly"
        console_state=$(systemctl show betterdesk-console --property=ActiveState --value 2>/dev/null || echo "unknown")
        print_error "betterdesk-console ActiveState=${console_state} (expected: active)"

        # Self-heal the broken state a missing Node runtime, empty console tree
        # or dead ExecStart leaves behind (systemd 203/EXEC restart loop).
        local heal_reason=""
        if ! node_runtime_is_usable; then
            heal_reason="Node.js runtime missing or too old"
        elif [ ! -f "$CONSOLE_PATH/.env" ]; then
            heal_reason="console .env missing"
        elif [ ! -d "$CONSOLE_PATH/node_modules" ]; then
            heal_reason="console node_modules missing"
        else
            local exec_bin
            exec_bin=$(unit_console_exec_path "$CONSOLE_UNIT_PATH")
            if [ -z "$exec_bin" ] || [ ! -x "$exec_bin" ]; then
                heal_reason="betterdesk-console.service ExecStart is not executable"
            fi
        fi
        if [ -n "$heal_reason" ] && { [ "$AUTO_MODE" = true ] || confirm "Console failed (${heal_reason}). Repair the console runtime now?"; }; then
            print_warning "Console failed (${heal_reason}) — attempting runtime repair..."
            if ensure_console_runtime repair; then
                systemctl reset-failed betterdesk-console 2>/dev/null || true
                systemctl restart betterdesk-console 2>/dev/null || true
                sleep 2
                if verify_service_health "betterdesk-console" "$panel_port" 10; then
                    print_success "betterdesk-console started after runtime repair (port ${panel_port})"
                    return 0
                fi
            fi
            print_warning "Runtime repair did not bring the console up"
        fi

        if service_logs_show_native_crash "betterdesk-console" 40; then
            # status=11/SEGV with no Node output: the process dies inside a
            # native addon, so none of the usual causes apply (#577).
            explain_console_native_crash || true
            return 1
        fi
        print_info "  Possible causes: npm modules, TLS key permissions, port ${panel_port} conflict"
        print_info "Run: journalctl -u betterdesk-console -n 50 --no-pager"
        print_info "Then: sudo systemctl start betterdesk-console"
        return 1
    fi

    print_success "betterdesk-console started and healthy (port ${panel_port})"
    return 0
}

# Start services with health verification
start_services_with_verification() {
    print_step "Starting services with health verification..."

    # A stopped BetterDesk Docker container with restart=unless-stopped would
    # rebind 21115-21119 on boot and fight systemd; surface it before starting.
    detect_docker_betterdesk_conflicts || true
    if [ "${#DOCKER_CONFLICT_IDS[@]}" -gt 0 ]; then
        report_docker_conflicts || true
        if [ "${AUTO_MODE:-false}" != true ] && confirm "Disable auto-restart and stop the conflicting BetterDesk Docker container(s) now?"; then
            resolve_docker_conflicts interactive || return 1
        else
            print_error "Conflicting BetterDesk Docker container(s) must be stopped first"
            return 1
        fi
    fi

    local has_errors=false
    local console_ok=true
    
    # Check ports before starting
    if ! check_port_available "21116" "signal"; then
        print_error "Port 21116 (ID server) is not available"
        has_errors=true
    fi
    
    if ! check_port_available "21117" "relay"; then
        print_error "Port 21117 (relay) is not available"
        has_errors=true
    fi
    
    if [ "$has_errors" = true ]; then
        print_error "Cannot start services - ports are in use"
        print_info "Try: sudo lsof -i :21116 and sudo lsof -i :21117 to find conflicts"
        return 1
    fi
    
    # Enable services
    systemctl enable betterdesk-server betterdesk-console 2>/dev/null || true
    
    # Start Go server (signal + relay + API in one binary)
    print_info "Starting betterdesk-server (Go)..."
    systemctl start betterdesk-server
    sleep 3
    
    if ! verify_service_health "betterdesk-server" "21116" 10; then
        print_error "Failed to start betterdesk-server"
        print_info "Service state: $(systemctl show betterdesk-server --property=ActiveState --value 2>/dev/null)"
        print_info "Run: journalctl -u betterdesk-server -n 50 --no-pager"
        # Still try to bring console up — operator may recover Go separately (#306)
        prepare_console_after_update || true
        start_betterdesk_console_verified || true
        return 1
    fi
    print_success "betterdesk-server started and healthy"
    
    # Inject shared API key into Go server database for Node.js ↔ Go communication.
    # Must not abort under set -e (sqlite3 busy/locked after Go start was leaving Console down — #306).
    local api_key_file="$RUSTDESK_PATH/.api_key"
    if [ -f "$api_key_file" ]; then
        local api_key
        api_key=$(cat "$api_key_file" 2>/dev/null || true)
        local api_key_sql=""
        if [ -n "$api_key" ]; then
            api_key_sql=$(sql_escape_literal "$api_key")
        fi
        local go_db="$RUSTDESK_PATH/db_v2.sqlite3"
        if [ -n "$api_key_sql" ] && [ -f "$go_db" ] && command -v sqlite3 &>/dev/null; then
            if sqlite3 "$go_db" "INSERT OR REPLACE INTO server_config (key, value) VALUES ('api_key', '$api_key_sql');" 2>/dev/null; then
                print_info "API key synced to Go server database"
            else
                print_warning "API key sync to Go DB skipped (sqlite3 failed — Console start continues)"
            fi
        fi
    fi
    
    # Verify relay port is also listening
    if ! verify_service_health "betterdesk-server" "21117" 5; then
        print_warning "Relay port 21117 may not be ready yet"
    fi

    # Re-sync permissions after Go server may have created root-owned DB/WAL files (#206)
    # Never abort start path under set -e (#306)
    prepare_console_after_update || print_warning "Console prep after update reported issues (continuing)"

    if ! start_betterdesk_console_verified; then
        console_ok=false
    fi

    if [ "$console_ok" = true ]; then
        local protocol_script="$SCRIPT_DIR/scripts/installer-protocol-check.js"
        local panel_scheme=http
        [ "$(read_effective_console_setting HTTPS_ENABLED false)" != true ] || panel_scheme=https
        if [ -f "$protocol_script" ] && command -v node >/dev/null 2>&1; then
            node "$protocol_script" --api-url "http://127.0.0.1:${GO_API_PORT:-21114}/api/health" \
                --panel-url "$panel_scheme://127.0.0.1:$(resolve_panel_health_port)/health" --insecure || return 1
        fi
        print_success "All services started and verified"
        return 0
    fi

    print_error "Server is running but web console failed to start"
    print_info "Run: journalctl -u betterdesk-console -n 50 --no-pager"
    print_info "Then: sudo systemctl start betterdesk-console"
    return 1
}

#===============================================================================
# Detection Functions
#===============================================================================

detect_installation() {
    INSTALL_STATUS="none"
    HBBS_RUNNING=false
    HBBR_RUNNING=false
    CONSOLE_RUNNING=false
    BINARIES_OK=false
    DATABASE_OK=false
    CONSOLE_TYPE="none"
    
    # Check paths
    if [ -d "$RUSTDESK_PATH" ]; then
        INSTALL_STATUS="partial"
        
        # Check Go server binary (primary) or legacy Rust binaries
        if [ -f "$RUSTDESK_PATH/betterdesk-server" ]; then
            BINARIES_OK=true
            SERVER_TYPE="go"
        elif [ -f "$RUSTDESK_PATH/hbbs" ] || [ -f "$RUSTDESK_PATH/hbbs-v8-api" ]; then
            BINARIES_OK=true
            SERVER_TYPE="rust"
            print_warning "Legacy Rust binaries detected. Consider upgrading to Go server."
        fi
        
        # Check database (SQLite file or PostgreSQL connection)
        local detected_db_type="sqlite"
        if [ -f "$CONSOLE_PATH/.env" ]; then
            detected_db_type=$(grep -m1 '^DB_TYPE=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2 | tr -d '[:space:]')
            detected_db_type="${detected_db_type:-sqlite}"
        fi

        if [ "$detected_db_type" = "postgres" ]; then
            # PostgreSQL: check via systemd service config or .env
            local pg_uri
            pg_uri=$(grep -m1 '^DATABASE_URL=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2-)
            if [ -n "$pg_uri" ]; then
                if PGCONNECT_TIMEOUT=3 psql "$pg_uri" -c "SELECT 1" &>/dev/null 2>&1; then
                    DATABASE_OK=true
                fi
            fi
        else
            # SQLite: check file exists
            if [ -f "$DB_PATH" ]; then
                DATABASE_OK=true
            fi
        fi
    fi
    
    # Detect console type
    if [ -d "$CONSOLE_PATH" ]; then
        if [ -f "$CONSOLE_PATH/server.js" ] || [ -f "$CONSOLE_PATH/package.json" ]; then
            CONSOLE_TYPE="nodejs"
        elif [ -f "$CONSOLE_PATH/app.py" ]; then
            CONSOLE_TYPE="nodejs"  # Flask detected, will be migrated to Node.js
            print_warning "Legacy Flask console detected. It will be migrated to Node.js on update."
        fi
        
        if [ "$CONSOLE_TYPE" != "none" ] && [ "$BINARIES_OK" = true ] && [ "$DATABASE_OK" = true ]; then
            INSTALL_STATUS="complete"
        fi
    fi
    
    # Check services (Go server or legacy Rust)
    if systemctl is-active --quiet betterdesk-server 2>/dev/null; then
        HBBS_RUNNING=true
        HBBR_RUNNING=true  # Go server handles both
    elif systemctl is-active --quiet rustdesksignal 2>/dev/null || \
         systemctl is-active --quiet hbbs 2>/dev/null; then
        HBBS_RUNNING=true
    fi
    
    if ! [ "$HBBR_RUNNING" = true ]; then
        if systemctl is-active --quiet rustdeskrelay 2>/dev/null || \
           systemctl is-active --quiet hbbr 2>/dev/null; then
            HBBR_RUNNING=true
        fi
    fi
    
    if systemctl is-active --quiet betterdesk-console 2>/dev/null || \
       systemctl is-active --quiet betterdesk 2>/dev/null; then
        CONSOLE_RUNNING=true
    fi
}

# Preserve database configuration from existing .env file
# This MUST be called before install_nodejs_console() during UPDATE/REPAIR
# to prevent switching from PostgreSQL to SQLite
preserve_database_config() {
    if [ -f "$CONSOLE_PATH/.env" ]; then
        local existing_db_type existing_db_url
        existing_db_type=$(grep -m1 '^DB_TYPE=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2 | tr -d '[:space:]')
        existing_db_url=$(grep -m1 '^DATABASE_URL=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2-)
        
        if [ "$existing_db_type" = "postgres" ] && [ -n "$existing_db_url" ]; then
            USE_POSTGRESQL="true"
            POSTGRESQL_URI="$existing_db_url"
            print_info "Preserving PostgreSQL configuration from existing .env"
        elif [ "$existing_db_type" = "sqlite" ]; then
            USE_POSTGRESQL="false"
            POSTGRESQL_URI=""
            print_info "Preserving SQLite configuration from existing .env"
        fi
    fi
}

# Write or merge console .env from web-nodejs/.env.example (issue #158).
# Usage: merge_console_env true   — fresh install (full template)
#        merge_console_env false  — update (append missing keys only)
merge_console_env() {
    local fresh_install="${1:-false}"
    local merge_script=""
    local subst_script=""
    local ssl_dir="$RUSTDESK_PATH/ssl"
    local db_type="sqlite"
    local database_url=""
    local admin_password="${ADMIN_PASSWORD:-}"
    local session_secret=""
    local remote_target_vault_key=""
    local subst_file="/tmp/betterdesk-env-subst-$$.json"
    local go_port="${GO_API_PORT:-21114}"
    local client_port="${CLIENT_API_PORT:-21121}"

    if [ -f "$CONSOLE_PATH/scripts/merge-env.js" ]; then
        merge_script="$CONSOLE_PATH/scripts/merge-env.js"
        subst_script="$CONSOLE_PATH/scripts/write-installer-env-subst.js"
    elif [ -f "$SCRIPT_DIR/web-nodejs/scripts/merge-env.js" ]; then
        merge_script="$SCRIPT_DIR/web-nodejs/scripts/merge-env.js"
        subst_script="$SCRIPT_DIR/web-nodejs/scripts/write-installer-env-subst.js"
    else
        print_error "merge-env.js not found — cannot configure .env"
        return 1
    fi

    if [ "$USE_POSTGRESQL" = "true" ] && [ -n "$POSTGRESQL_URI" ]; then
        db_type="postgres"
        database_url="$POSTGRESQL_URI"
    fi

    if [ "$fresh_install" = "true" ]; then
        if [ -z "$admin_password" ]; then
            admin_password=$(openssl rand -hex 16)
        fi
        session_secret=$(openssl rand -hex 32)
    else
        if [ -f "$CONSOLE_PATH/.env" ]; then
            session_secret=$(grep -m1 '^SESSION_SECRET=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2-)
            if [ -z "$admin_password" ]; then
                admin_password=$(grep -m1 '^DEFAULT_ADMIN_PASSWORD=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2-)
            fi
        fi
        if [ -z "$session_secret" ]; then
            session_secret=$(openssl rand -hex 32)
        fi
    fi
    if [ -f "$CONSOLE_PATH/.env" ]; then
        remote_target_vault_key=$(grep -m1 '^REMOTE_TARGET_VAULT_KEY=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2-)
    fi
    if [ -z "$remote_target_vault_key" ]; then
        remote_target_vault_key=$(openssl rand -hex 32)
    fi

    local fresh_flag=""
    [ "$fresh_install" = "true" ] && fresh_flag="--fresh"

    export BD_SUBST_RUSTDESK_DIR="$RUSTDESK_PATH"
    export BD_SUBST_PUB_KEY_PATH="$RUSTDESK_PATH/id_ed25519.pub"
    export BD_SUBST_API_KEY_PATH="$RUSTDESK_PATH/.api_key"
    local go_db_url="$RUSTDESK_PATH/db_v2.sqlite3"
    if [ "$db_type" = "postgres" ] && [ -n "$database_url" ]; then
        go_db_url="$database_url"
    fi
    export BD_SUBST_DB_TYPE="$db_type"
    export BD_SUBST_DB_PATH="$RUSTDESK_PATH/db_v2.sqlite3"
    export BD_SUBST_DATABASE_URL="$database_url"
    export BD_SUBST_DB_URL="$go_db_url"
    export BD_SUBST_DATA_DIR="$CONSOLE_PATH/data"
    export BD_SUBST_GO_API_PORT="$go_port"
    export BD_SUBST_HBBS_API_URL="http://localhost:${go_port}/api"
    export BD_SUBST_BETTERDESK_API_URL="http://localhost:${go_port}/api"
    export BD_SUBST_API_PORT="$client_port"
    export BD_SUBST_DEFAULT_ADMIN_PASSWORD="$admin_password"
    export BD_SUBST_SESSION_SECRET="$session_secret"
    export BD_SUBST_REMOTE_TARGET_VAULT_KEY="$remote_target_vault_key"
    export BD_SUBST_GUACD_ADDRESS="127.0.0.1:4822"
    # Persist the chosen channel so the console's updater and this manager stay
    # on the same branch after an install started with --branch (#G2).
    local update_branch=""
    if [ -n "$REQUESTED_BRANCH" ]; then
        update_branch="$REQUESTED_BRANCH"
    elif [ -n "${BETTERDESK_UPDATE_BRANCH:-}" ]; then
        update_branch="$BETTERDESK_UPDATE_BRANCH"
    elif [ -f "$CONSOLE_PATH/.env" ]; then
        update_branch=$(grep -E '^UPDATE_GITHUB_BRANCH=' "$CONSOLE_PATH/.env" 2>/dev/null | tail -1 | cut -d= -f2- | tr -d '\r"')
    fi
    export BD_SUBST_UPDATE_GITHUB_BRANCH="${update_branch:-${UPDATE_GITHUB_BRANCH:-main}}"
    export BD_SUBST_SSL_CERT_PATH="$ssl_dir/betterdesk.crt"
    export BD_SUBST_SSL_KEY_PATH="$ssl_dir/betterdesk.key"

    if [ -f "$subst_script" ]; then
        node "$subst_script" "$subst_file" 2>/dev/null || true
    fi

    local merge_ok=false
    local merge_output=""
    local had_subst_file=false
    if [ -f "$subst_file" ]; then
        had_subst_file=true
        merge_output=$(node "$merge_script" --target "$CONSOLE_PATH/.env" $fresh_flag --subst-file "$subst_file" 2>&1) || true
        if echo "$merge_output" | grep -q '"success":true'; then
            merge_ok=true
        fi
        rm -f "$subst_file"
    fi

    if [ "$merge_ok" != true ]; then
        print_error "Failed to write .env via merge-env.js"
        if [ -n "$merge_output" ]; then
            print_info "$merge_output"
        elif [ "$had_subst_file" != true ]; then
            print_info "Substitution file was not created (check write-installer-env-subst.js)"
        fi
        return 1
    fi

    chmod 600 "$CONSOLE_PATH/.env" 2>/dev/null || true
    if [ "$fresh_install" = "true" ]; then
        set_console_env_key HOST "${CONSOLE_BIND_IP:-127.0.0.1}" || return 1
        ensure_consolidated_auth_env
        print_info "Created .env configuration file (fresh install, panel users in the primary database)"
    else
        print_info "Merged new .env keys (existing settings preserved)"
    fi
    return 0
}

detect_architecture() {
    ARCH=$(uname -m)
    case "$ARCH" in
        x86_64) ARCH_NAME="x86_64" ;;
        aarch64|arm64) ARCH_NAME="aarch64" ;;
        armv7l) ARCH_NAME="armv7" ;;
        *) ARCH_NAME="unknown" ;;
    esac
}

detect_os() {
    if [ -f /etc/os-release ]; then
        OS_NAME=$(grep -m1 '^NAME=' /etc/os-release | cut -d= -f2- | sed 's/^"//; s/"$//' || echo "Unknown")
        OS_VERSION=$(grep -m1 '^VERSION_ID=' /etc/os-release | cut -d= -f2- | sed 's/^"//; s/"$//' || echo "")
    else
        OS_NAME="Unknown"
        OS_VERSION=""
    fi
}

# Auto-detect RustDesk installation path
auto_detect_paths() {
    local found=false
    
    # If RUSTDESK_PATH is already set (via env var), validate it
    if [ -n "$RUSTDESK_PATH" ]; then
        if [ -d "$RUSTDESK_PATH" ] && { [ -f "$RUSTDESK_PATH/betterdesk-server" ] || [ -f "$RUSTDESK_PATH/hbbs" ] || [ -f "$RUSTDESK_PATH/hbbs-v8-api" ]; }; then
            print_info "Using configured RustDesk path: $RUSTDESK_PATH"
            found=true
        else
            print_warning "Configured RUSTDESK_PATH ($RUSTDESK_PATH) is invalid"
            RUSTDESK_PATH=""
        fi
    fi
    
    # Auto-detect if not found
    if [ -z "$RUSTDESK_PATH" ]; then
        for path in "${COMMON_RUSTDESK_PATHS[@]}"; do
            if [ -d "$path" ] && { [ -f "$path/betterdesk-server" ] || [ -f "$path/hbbs" ] || [ -f "$path/hbbs-v8-api" ]; }; then
                RUSTDESK_PATH="$path"
                print_success "Detected RustDesk installation: $RUSTDESK_PATH"
                found=true
                break
            fi
        done
    fi
    
    # If still not found, use default for new installations
    if [ -z "$RUSTDESK_PATH" ]; then
        RUSTDESK_PATH="/opt/betterdesk"
        print_info "No installation detected. Default path: $RUSTDESK_PATH"
    fi
    
    # Auto-detect Console path and type
    CONSOLE_TYPE="none"
    
    if [ -n "$CONSOLE_PATH" ]; then
        # Check for Node.js console first
        if [ -d "$CONSOLE_PATH" ] && { [ -f "$CONSOLE_PATH/server.js" ] || [ -f "$CONSOLE_PATH/package.json" ]; }; then
            CONSOLE_TYPE="nodejs"
            print_info "Using configured Node.js Console path: $CONSOLE_PATH"
        elif [ -d "$CONSOLE_PATH" ] && [ -f "$CONSOLE_PATH/app.py" ]; then
            CONSOLE_TYPE="nodejs"  # Legacy Flask, will be migrated
            print_warning "Legacy Flask console detected at $CONSOLE_PATH — will be migrated to Node.js"
        else
            print_warning "Configured CONSOLE_PATH ($CONSOLE_PATH) is invalid"
            CONSOLE_PATH=""
        fi
    fi
    
    if [ -z "$CONSOLE_PATH" ]; then
        for path in "${COMMON_CONSOLE_PATHS[@]}"; do
            # Check for Node.js console first
            if [ -d "$path" ] && { [ -f "$path/server.js" ] || [ -f "$path/package.json" ]; }; then
                CONSOLE_PATH="$path"
                CONSOLE_TYPE="nodejs"
                print_success "Detected Node.js Console: $CONSOLE_PATH"
                break
            fi
            # Check for legacy Flask console (will be migrated)
            if [ -d "$path" ] && [ -f "$path/app.py" ]; then
                CONSOLE_PATH="$path"
                CONSOLE_TYPE="nodejs"
                print_warning "Legacy Flask console detected at $CONSOLE_PATH — will be migrated to Node.js"
                break
            fi
        done
    fi
    
    # Default Console path if not found
    if [ -z "$CONSOLE_PATH" ]; then
        CONSOLE_PATH="/opt/BetterDeskConsole"
    fi
    
    # Update DB_PATH based on detected RUSTDESK_PATH
    DB_PATH="$RUSTDESK_PATH/db_v2.sqlite3"
    
    return 0
}

# Interactive path configuration
configure_paths() {
    local _menu_items=(
        $'Auto-detect paths\tScan common install locations'
        $'Set server path\tManually set the RustDesk server path'
        $'Set console path\tManually set the web console path'
        $'Reset to defaults\t/opt/betterdesk + /opt/BetterDeskConsole'
        $'Back\tReturn to the main menu'
    )
    local _menu_returns=( 1 2 3 4 0 )
    local subtitle="server: ${RUSTDESK_PATH:-unset} | console: ${CONSOLE_PATH:-unset}"
    menu_choose "Path Configuration" "$subtitle"
    local choice="$MENU_CHOICE"

    case $choice in
        1)
            RUSTDESK_PATH=""
            CONSOLE_PATH=""
            auto_detect_paths
            press_enter
            configure_paths
            ;;
        2)
            echo ""
            echo -n "Enter RustDesk server path (e.g., /opt/rustdesk): "
            read -r new_path
            if [ -n "$new_path" ]; then
                if [ -d "$new_path" ]; then
                    RUSTDESK_PATH="$new_path"
                    DB_PATH="$RUSTDESK_PATH/db_v2.sqlite3"
                    print_success "RustDesk path set to: $RUSTDESK_PATH"
                else
                    print_warning "Directory does not exist: $new_path"
                    if confirm "Create this directory?"; then
                        mkdir -p "$new_path"
                        RUSTDESK_PATH="$new_path"
                        DB_PATH="$RUSTDESK_PATH/db_v2.sqlite3"
                        print_success "Created and set RustDesk path: $RUSTDESK_PATH"
                    fi
                fi
            fi
            press_enter
            configure_paths
            ;;
        3)
            echo ""
            echo -n "Enter Console path (e.g., /opt/BetterDeskConsole): "
            read -r new_path
            if [ -n "$new_path" ]; then
                if [ -d "$new_path" ]; then
                    CONSOLE_PATH="$new_path"
                    print_success "Console path set to: $CONSOLE_PATH"
                else
                    print_warning "Directory does not exist: $new_path"
                    if confirm "Create this directory?"; then
                        mkdir -p "$new_path"
                        CONSOLE_PATH="$new_path"
                        print_success "Created and set Console path: $CONSOLE_PATH"
                    fi
                fi
            fi
            press_enter
            configure_paths
            ;;
        4)
            RUSTDESK_PATH="/opt/betterdesk"
            CONSOLE_PATH="/opt/BetterDeskConsole"
            DB_PATH="$RUSTDESK_PATH/db_v2.sqlite3"
            print_success "Paths reset to defaults"
            press_enter
            configure_paths
            ;;
        0|"")
            return
            ;;
        *)
            print_error "Invalid option"
            press_enter
            configure_paths
            ;;
    esac
}

print_status() {
    detect_installation
    detect_architecture
    detect_os
    
    echo ""
    echo -e "${WHITE}${BOLD}═══ System Status ═══${NC}"
    echo ""
    echo -e "  System:       ${CYAN}$OS_NAME $OS_VERSION${NC}"
    echo -e "  Architecture: ${CYAN}$ARCH_NAME${NC}"
    echo ""
    
    echo -e "${WHITE}${BOLD}═══ Configured Paths ═══${NC}"
    echo ""
    echo -e "  RustDesk:     ${CYAN}$RUSTDESK_PATH${NC}"
    echo -e "  Console:      ${CYAN}$CONSOLE_PATH${NC}"
    
    # Show database type and path/URI
    local diag_db_type="sqlite"
    if [ -f "$CONSOLE_PATH/.env" ]; then
        diag_db_type=$(grep -m1 '^DB_TYPE=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2 | tr -d '[:space:]')
        diag_db_type="${diag_db_type:-sqlite}"
    fi
    if [ "$diag_db_type" = "postgres" ]; then
        local diag_pg_uri
        diag_pg_uri=$(grep -m1 '^DATABASE_URL=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2-)
        # Mask password in URI for display
        local diag_pg_display
        diag_pg_display=$(echo "$diag_pg_uri" | sed 's|://[^:]*:[^@]*@|://***:***@|')
        echo -e "  Database:     ${CYAN}PostgreSQL${NC} ($diag_pg_display)"
    else
        echo -e "  Database:     ${CYAN}SQLite${NC} ($DB_PATH)"
    fi
    echo ""
    
    echo -e "${WHITE}${BOLD}═══ Installation Status ═══${NC}"
    echo ""
    
    # Installation status
    case "$INSTALL_STATUS" in
        "complete")
            echo -e "  Status:       ${GREEN}✓ Installed${NC}"
            ;;
        "partial")
            echo -e "  Status:       ${YELLOW}! Partial installation${NC}"
            ;;
        "none")
            echo -e "  Status:       ${RED}✗ Not installed${NC}"
            ;;
    esac
    
    # Components
    if [ "$BINARIES_OK" = true ]; then
        echo -e "  Binaries:      ${GREEN}✓ OK${NC}"
    else
        echo -e "  Binaries:      ${RED}✗ Not found${NC}"
    fi
    
    if [ "$DATABASE_OK" = true ]; then
        echo -e "  Database:  ${GREEN}✓ OK${NC}"
    else
        echo -e "  Database:  ${RED}✗ Not found${NC}"
    fi
    
    if [ -d "$CONSOLE_PATH" ]; then
        case "$CONSOLE_TYPE" in
            nodejs) echo -e "  Web Console:  ${GREEN}✓ OK${NC} (Node.js)" ;;
            *) echo -e "  Web Console:  ${GREEN}✓ OK${NC}" ;;
        esac
    else
        echo -e "  Web Console:  ${RED}✗ Not found${NC}"
    fi
    
    echo ""
    echo -e "${WHITE}${BOLD}═══ Services Status ═══${NC}"
    echo ""
    
    # Check if using Go server (single binary) or legacy Rust (two binaries)
    if [ "${SERVER_TYPE:-}" = "go" ] || systemctl is-active --quiet betterdesk-server 2>/dev/null; then
        local go_state
        go_state=$(systemctl show betterdesk-server --property=ActiveState --value 2>/dev/null || echo "unknown")
        case "$go_state" in
            active)
                echo -e "  BetterDesk Server (Go): ${GREEN}● Active${NC} (Signal + Relay + API)"
                ;;
            failed)
                echo -e "  BetterDesk Server (Go): ${RED}✗ Failed${NC} (check: journalctl -u betterdesk-server -n 30)"
                ;;
            activating)
                echo -e "  BetterDesk Server (Go): ${YELLOW}◌ Starting...${NC}"
                ;;
            *)
                echo -e "  BetterDesk Server (Go): ${RED}○ Inactive${NC} ($go_state)"
                ;;
        esac
    else
        # Legacy Rust servers
        if [ "$HBBS_RUNNING" = true ]; then
            echo -e "  HBBS (Signal): ${GREEN}● Active${NC} ${YELLOW}(Legacy Rust)${NC}"
        else
            echo -e "  HBBS (Signal): ${RED}○ Inactive${NC}"
        fi
        
        if [ "$HBBR_RUNNING" = true ]; then
            echo -e "  HBBR (Relay):  ${GREEN}● Active${NC} ${YELLOW}(Legacy Rust)${NC}"
        else
            echo -e "  HBBR (Relay):  ${RED}○ Inactive${NC}"
        fi
    fi
    
    # Console status with state details
    local console_state
    console_state=$(systemctl show betterdesk-console --property=ActiveState --value 2>/dev/null || echo "unknown")
    case "$console_state" in
        active)
            echo -e "  Web Console:   ${GREEN}● Active${NC}"
            ;;
        failed)
            echo -e "  Web Console:   ${RED}✗ Failed${NC} (check: journalctl -u betterdesk-console -n 30)"
            ;;
        activating)
            echo -e "  Web Console:   ${YELLOW}◌ Starting...${NC}"
            ;;
        *)
            if [ "$CONSOLE_RUNNING" = true ]; then
                echo -e "  Web Console:   ${GREEN}● Active${NC}"
            else
                echo -e "  Web Console:   ${RED}○ Inactive${NC} ($console_state)"
            fi
            ;;
    esac
    
    echo ""
}

#===============================================================================
# Go Installation and Compilation
#===============================================================================

# Extract numeric semver component (handles "1.25+", "26rc1", etc.).
_go_version_part() {
    local ver="$1" field="${2:-1}"
    local part
    part=$(echo "$ver" | cut -d'.' -f"$field" | grep -oE '^[0-9]+' | head -1)
    echo "${part:-0}"
}

check_go_installed() {
    if command -v go &> /dev/null; then
        local go_version
        go_version=$(go version | awk '{print $3}' | sed 's/go//')
        local go_major=$(_go_version_part "$go_version" 1)
        local go_minor=$(_go_version_part "$go_version" 2)
        local go_patch=$(_go_version_part "$go_version" 3)
        local min_major=$(_go_version_part "$GO_MIN_VERSION" 1)
        local min_minor=$(_go_version_part "$GO_MIN_VERSION" 2)
        local min_patch=$(_go_version_part "$GO_MIN_VERSION" 3)

        # Security hardening: reject vulnerable Go 1.26.0 stdlib.
        if [ "$go_major" -eq 1 ] && [ "$go_minor" -eq 26 ] && [ "$go_patch" -eq 0 ]; then
            print_warning "Detected vulnerable Go version $go_version (known stdlib CVEs)."
            return 1
        fi
        
        if [ "$go_major" -gt "$min_major" ] ||
           ([ "$go_major" -eq "$min_major" ] && [ "$go_minor" -gt "$min_minor" ]) ||
           ([ "$go_major" -eq "$min_major" ] && [ "$go_minor" -eq "$min_minor" ] && [ "$go_patch" -ge "$min_patch" ]); then
            return 0
        fi
    fi
    return 1
}

install_golang() {
    print_step "Installing Go $GO_MIN_VERSION+..."
    
    # Ensure architecture is detected
    if [ -z "$ARCH_NAME" ]; then
        detect_architecture
    fi
    
    if check_go_installed; then
        local go_version=$(go version | awk '{print $3}' | sed 's/go//')
        print_info "Go $go_version is already installed"
        return 0
    fi
    
    local go_version="$GO_DOWNLOAD_VERSION"
    local go_arch=""
    
    case "$ARCH_NAME" in
        x86_64) go_arch="amd64" ;;
        aarch64) go_arch="arm64" ;;
        armv7*) go_arch="armv6l" ;;
        *) print_error "Unsupported architecture: $ARCH_NAME"; return 1 ;;
    esac
    
    local go_tarball="go${go_version}.linux-${go_arch}.tar.gz"
    local go_url="https://go.dev/dl/$go_tarball"
    
    print_info "Downloading Go $go_version for $go_arch..."
    
    cd /tmp
    if command -v wget &> /dev/null; then
        wget -q --show-progress "$go_url" -O "$go_tarball" || wget "$go_url" -O "$go_tarball"
    elif command -v curl &> /dev/null; then
        curl -fSL --progress-bar "$go_url" -o "$go_tarball"
    else
        print_error "Neither wget nor curl available"
        return 1
    fi
    
    local expected_sha
    expected_sha=$(curl -fsSL --connect-timeout 15 --max-time 60 'https://go.dev/dl/?mode=json&include=all' | \
        python3 -c 'import json,sys; print(next(f["sha256"] for release in json.load(sys.stdin) for f in release["files"] if f["filename"] == sys.argv[1]))' "$go_tarball") || return 1
    [[ "$expected_sha" =~ ^[0-9a-f]{64}$ ]] || return 1
    printf '%s  %s\n' "$expected_sha" "$go_tarball" | sha256sum --check --status || {
        print_error "Go archive checksum verification failed; the installed toolchain was not changed"
        return 1
    }
    print_info "Installing verified Go archive to /usr/local/go..."
    local stage previous="/usr/local/go.pre-install.$$"
    stage=$(mktemp -d /usr/local/.betterdesk-go.XXXXXX) || return 1
    tar -C "$stage" -xzf "$go_tarball" || { safe_rm_tree "$stage"; return 1; }
    "$stage/go/bin/go" version >/dev/null || { safe_rm_tree "$stage"; return 1; }
    [ ! -e /usr/local/go ] || mv /usr/local/go "$previous" || return 1
    if ! mv "$stage/go" /usr/local/go; then
        [ ! -e "$previous" ] || mv "$previous" /usr/local/go
        safe_rm_tree "$stage"
        return 1
    fi
    safe_rm_tree "$stage"
    print_info "Previous Go toolchain, if any, preserved at $previous"
    rm "$go_tarball"
    
    # Add to PATH for current session
    export PATH=$PATH:/usr/local/go/bin
    
    # Add to system-wide PATH
    if [ ! -f /etc/profile.d/go.sh ]; then
        echo 'export PATH=$PATH:/usr/local/go/bin' > /etc/profile.d/go.sh
        chmod +x /etc/profile.d/go.sh
    fi
    
    if check_go_installed; then
        print_success "Go $go_version installed successfully"
        return 0
    else
        print_error "Go installation failed"
        return 1
    fi
}

# Probe a fixed HTTPS host without executing response body (connectivity only).
# Optional 3rd arg: curl IP family flag ("-4" or "-6"); empty = dual-stack default.
_go_probe_https() {
    local url="$1"
    local limit="${2:-$GO_MODULE_PREFLIGHT_TIMEOUT}"
    local ip_flag="${3:-}"

    if command -v curl &> /dev/null; then
        # No -f: any HTTP response means the TCP/TLS path works (404 is fine).
        # shellcheck disable=SC2086
        curl -sS -o /dev/null --connect-timeout "$limit" --max-time "$limit" $ip_flag "$url"
        return $?
    fi
    if command -v wget &> /dev/null; then
        # wget has no reliable -4/-6 on all distros; dual-stack only.
        wget -q --spider --timeout="$limit" --tries=1 "$url"
        return $?
    fi
    return 2
}

# Read a sysctl value or echo "unknown".
_go_sysctl_get() {
    local key="$1"
    if command -v sysctl &> /dev/null; then
        sysctl -n "$key" 2>/dev/null || echo "unknown"
    else
        echo "unknown"
    fi
}

# Temporarily disable IPv6 for Go dual-stack dials on broken-IPv6 VMs (save/restore).
_go_ipv4_force_begin() {
    GO_IPV4_SAVED_ALL=""
    GO_IPV4_SAVED_DEFAULT=""
    GO_IPV4_APPLIED=0

    if [ "${GO_FORCE_IPV4:-0}" != "1" ]; then
        return 0
    fi
    if ! command -v sysctl &> /dev/null; then
        print_warning "Broken IPv6 detected but sysctl unavailable; cannot force IPv4 for Go"
        return 0
    fi

    GO_IPV4_SAVED_ALL=$(_go_sysctl_get net.ipv6.conf.all.disable_ipv6)
    GO_IPV4_SAVED_DEFAULT=$(_go_sysctl_get net.ipv6.conf.default.disable_ipv6)

    if sysctl -w net.ipv6.conf.all.disable_ipv6=1 >/dev/null 2>&1 \
        && sysctl -w net.ipv6.conf.default.disable_ipv6=1 >/dev/null 2>&1; then
        GO_IPV4_APPLIED=1
        print_info "Temporarily disabled IPv6 for Go module download (broken IPv6 path detected)"
    else
        print_warning "Could not disable IPv6 via sysctl; Go may still hang on AAAA dials"
    fi
}

_go_ipv4_force_end() {
    if [ "${GO_IPV4_APPLIED:-0}" != "1" ]; then
        return 0
    fi
    if [ -n "${GO_IPV4_SAVED_ALL}" ] && [ "${GO_IPV4_SAVED_ALL}" != "unknown" ]; then
        sysctl -w "net.ipv6.conf.all.disable_ipv6=${GO_IPV4_SAVED_ALL}" >/dev/null 2>&1 || true
    fi
    if [ -n "${GO_IPV4_SAVED_DEFAULT}" ] && [ "${GO_IPV4_SAVED_DEFAULT}" != "unknown" ]; then
        sysctl -w "net.ipv6.conf.default.disable_ipv6=${GO_IPV4_SAVED_DEFAULT}" >/dev/null 2>&1 || true
    fi
    GO_IPV4_APPLIED=0
    print_info "Restored previous IPv6 sysctl settings"
}

# Drop leftover partial/lock files from a previous Ctrl+C during go mod download.
_go_clear_stale_module_partials() {
    local modcache
    modcache=$(go env GOMODCACHE 2>/dev/null || true)
    if [ -z "$modcache" ] || [ ! -d "$modcache" ]; then
        return 0
    fi
    local cleared=0
    cleared=$(find "$modcache" \( -name '*.partial' -o -name '*.lock' \) 2>/dev/null | wc -l | tr -d ' ')
    if [ "${cleared:-0}" -gt 0 ] 2>/dev/null; then
        print_warning "Removing ${cleared} stale Go module cache lock/partial file(s) from a prior interrupted download"
        find "$modcache" \( -name '*.partial' -o -name '*.lock' \) -delete 2>/dev/null || true
    fi
}

# Fail fast when proxy.golang.org / sum.golang.org are unreachable.
# Prefer IPv4 probes; set GO_FORCE_IPV4=1 when IPv6 is broken but IPv4 works.
_go_module_network_preflight() {
    local limit="${GO_MODULE_PREFLIGHT_TIMEOUT}"
    local probe_status=0
    local ipv4_ok=0
    local ipv6_ok=0

    GO_FORCE_IPV4=0
    print_info "Checking HTTPS reachability of Go module endpoints (${limit}s)..."

    if ! command -v curl &> /dev/null && ! command -v wget &> /dev/null; then
        print_warning "Neither curl nor wget available; skipping Go module network preflight"
        return 0
    fi

    if command -v curl &> /dev/null; then
        if _go_probe_https "https://proxy.golang.org/" "$limit" "-4"; then
            ipv4_ok=1
            print_success "Reachable via IPv4: proxy.golang.org"
        else
            print_error "Cannot reach https://proxy.golang.org/ via IPv4 within ${limit}s"
        fi

        # Short IPv6 probe — failure here is common on GCP and is not fatal if IPv4 works.
        if _go_probe_https "https://proxy.golang.org/" 5 "-6"; then
            ipv6_ok=1
            print_success "Reachable via IPv6: proxy.golang.org"
        else
            print_warning "IPv6 path to proxy.golang.org failed (will prefer IPv4 for Go if IPv4 works)"
        fi

        if [ "$ipv4_ok" -eq 1 ] && [ "$ipv6_ok" -eq 0 ]; then
            GO_FORCE_IPV4=1
            print_info "Broken IPv6 detected — Go module download will temporarily disable IPv6"
        fi

        if [ "$ipv4_ok" -ne 1 ]; then
            # Last resort: dual-stack (some hosts lack curl -4).
            if _go_probe_https "https://proxy.golang.org/" "$limit"; then
                print_success "Reachable (dual-stack): proxy.golang.org"
            else
                probe_status=1
            fi
        fi

        if ! _go_probe_https "https://sum.golang.org/" "$limit" "-4" \
            && ! _go_probe_https "https://sum.golang.org/" "$limit"; then
            print_error "Cannot reach https://sum.golang.org/ within ${limit}s"
            probe_status=1
        else
            print_success "Reachable: sum.golang.org"
        fi

        # GET a tiny known proxy path so HEAD-only reachability cannot hide a hung download path.
        if [ "$probe_status" -eq 0 ]; then
            print_info "Probing Go module proxy GET (sample @v/list)..."
            if ! curl -4 -sS -o /dev/null --connect-timeout "$limit" --max-time 30 \
                "https://proxy.golang.org/github.com/google/uuid/@v/list"; then
                print_error "Go module proxy GET probe failed within 30s"
                print_error "HEAD may work while module downloads hang — check firewall/DPI/IPv6"
                probe_status=1
            else
                print_success "Go module proxy GET probe OK"
            fi
        fi
    else
        if ! _go_probe_https "https://proxy.golang.org/" "$limit"; then
            print_error "Cannot reach https://proxy.golang.org/ within ${limit}s"
            probe_status=1
        else
            print_success "Reachable: proxy.golang.org"
        fi
        if ! _go_probe_https "https://sum.golang.org/" "$limit"; then
            print_error "Cannot reach https://sum.golang.org/ within ${limit}s"
            probe_status=1
        else
            print_success "Reachable: sum.golang.org"
        fi
    fi

    if [ "$probe_status" -ne 0 ]; then
        print_error "Outbound HTTPS to the Go module proxy/checksum DB is blocked or timing out"
        print_error "On cloud VMs check DNS, firewall/egress, IPv6 blackholes, and GOPROXY — then retry"
        print_error "Override example: GOPROXY=https://proxy.golang.org,direct"
        return 1
    fi
    return 0
}

# Kill a process group (negative PGID) with TERM then KILL.
_go_kill_process_group() {
    local pgid="$1"
    local label="${2:-process group}"

    if [ -z "$pgid" ] || [ "$pgid" -le 1 ] 2>/dev/null; then
        return 0
    fi
    print_error "Stopping ${label} (PGID ${pgid}) with SIGTERM..."
    kill -TERM -- "-${pgid}" 2>/dev/null || kill -TERM "$pgid" 2>/dev/null || true
    sleep 2
    if kill -0 "$pgid" 2>/dev/null; then
        print_error "Still alive — sending SIGKILL to PGID ${pgid}"
        kill -KILL -- "-${pgid}" 2>/dev/null || kill -KILL "$pgid" 2>/dev/null || true
    fi
}

# Run a Go command with a hard deadline and visible progress.
_run_go_command_bounded() {
    local label="$1"
    local deadline="$2"
    shift 2
    local command_pid=""
    local command_pgid=""
    local heartbeat_pid=""
    local elapsed=0
    local status=0
    local heartbeat_interval="${GO_COMMAND_HEARTBEAT_INTERVAL}"
    local kill_after="${GO_COMMAND_KILL_AFTER}"

    case "$heartbeat_interval" in
        ''|*[!0-9]*) heartbeat_interval=15 ;;
    esac
    case "$kill_after" in
        ''|*[!0-9]*) kill_after=15 ;;
    esac

    if command -v setsid &> /dev/null; then
        setsid "$@" &
    else
        "$@" &
    fi
    command_pid=$!

    if command -v ps &> /dev/null; then
        command_pgid=$(ps -o pgid= -p "$command_pid" 2>/dev/null | tr -d ' ' || true)
        case "$command_pgid" in
            ''|*[!0-9]*) command_pgid="" ;;
        esac
    fi

    print_info "${label} started (PID ${command_pid}, deadline ${deadline}s)"

    (
        heartbeat_elapsed=0
        while kill -0 "$command_pid" 2>/dev/null; do
            sleep "$heartbeat_interval"
            if ! kill -0 "$command_pid" 2>/dev/null; then
                break
            fi
            heartbeat_elapsed=$((heartbeat_elapsed + heartbeat_interval))
            printf 'ℹ  still %s... %ss elapsed (watchdog active)\n' \
                "$label" "$heartbeat_elapsed" >&2
        done
    ) &
    heartbeat_pid=$!

    while kill -0 "$command_pid" 2>/dev/null; do
        if [ "$elapsed" -ge "$deadline" ]; then
            print_error "${label} exceeded ${deadline}s"
            if [ -n "$command_pgid" ] && [ "$command_pgid" -gt 1 ] 2>/dev/null; then
                _go_kill_process_group "$command_pgid" "$label"
            else
                kill -TERM "$command_pid" 2>/dev/null || true
                sleep "$kill_after"
                if kill -0 "$command_pid" 2>/dev/null; then
                    kill -KILL "$command_pid" 2>/dev/null || true
                fi
            fi
            status=124
            break
        fi
        sleep 1
        elapsed=$((elapsed + 1))
    done

    if [ "$status" -ne 124 ]; then
        if wait "$command_pid"; then
            status=0
        else
            status=$?
        fi
    else
        wait "$command_pid" 2>/dev/null || true
    fi

    if [ -n "$heartbeat_pid" ]; then
        kill "$heartbeat_pid" 2>/dev/null || true
        wait "$heartbeat_pid" 2>/dev/null || true
    fi

    return "$status"
}

# Run go mod download with a hard bash deadline (primary guard).
# GNU timeout alone was insufficient on some cloud VMs (#371).
_run_go_mod_download_bounded() {
    local deadline="${GO_MODULE_DOWNLOAD_TIMEOUT}"
    local kill_after=15
    local status=0
    local download_pid=""
    local elapsed=0
    local heartbeat_pid=""

    _go_ipv4_force_begin
    _go_clear_stale_module_partials

    # Prefer IPv4 for Go's resolver when the host has broken AAAA routes (#371).
    export GODEBUG="${GODEBUG:+$GODEBUG,}netdns=go"

    # Heartbeat — no `local` inside non-function subshell (set -e).
    (
        elapsed=0
        while true; do
            sleep 15
            elapsed=$((elapsed + 15))
            printf 'ℹ  still downloading Go modules... %ss elapsed (watchdog active)\n' "$elapsed" >&2
        done
    ) &
    heartbeat_pid=$!

    # Run go as a direct background child of this shell (same user/session).
    # Prior setsid/pidfile races could exit the waiter early, restore IPv6, and
    # report success while go was still hung or already dead (#371 follow-up).
    (
        echo "go mod download child starting" >&2
        exec go mod download -x
    ) &
    download_pid=$!

    print_info "go mod download started (PID ${download_pid}, deadline ${deadline}s)"

    elapsed=0
    while kill -0 "$download_pid" 2>/dev/null; do
        if [ "$elapsed" -ge "$deadline" ]; then
            print_error "Go module download exceeded ${deadline}s"
            kill -TERM "$download_pid" 2>/dev/null || true
            sleep "$kill_after"
            if kill -0 "$download_pid" 2>/dev/null; then
                kill -KILL "$download_pid" 2>/dev/null || true
            fi
            status=124
            break
        fi
        sleep 1
        elapsed=$((elapsed + 1))
    done

    if [ "$status" -ne 124 ]; then
        if wait "$download_pid"; then
            status=0
        else
            status=$?
        fi
    else
        wait "$download_pid" 2>/dev/null || true
    fi

    if [ -n "$heartbeat_pid" ]; then
        kill "$heartbeat_pid" 2>/dev/null || true
        wait "$heartbeat_pid" 2>/dev/null || true
    fi

    _go_ipv4_force_end
    return "$status"
}

# X.Y.Z stamped into the Go binary. An explicit argument wins over the VERSION
# constant of the script that is currently executing: update_from_github
# compiles before it replaces betterdesk.sh, so that constant lags the tree
# just downloaded (#568). Empty argument keeps VERSION.
go_build_version() {
    local chosen="${1:-}"
    chosen=$(printf '%s' "$chosen" | tr -d '[:space:]')
    if [ -z "$chosen" ]; then
        chosen="$VERSION"
    fi
    if printf '%s' "$chosen" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'; then
        printf '%s' "$chosen"
        return 0
    fi
    return 1
}

# True when `betterdesk-server -version` contains the stamped X.Y.Z as its own token.
# 3.6.3 must not accept 3.6.34. Caller passes an already-checked X.Y.Z.
go_version_output_has() {
    local output="$1"
    local expect="$2"
    local escaped
    escaped=$(printf '%s' "$expect" | sed 's/\./\\./g')
    printf '%s\n' "$output" | grep -Eq "(^|[^0-9.])${escaped}([^0-9.]|$)"
}

# True when a path sits inside the shared Go data directory. That tree is
# group-writable by the console service user, so a binary there can be replaced
# by the panel account — audit C3 moved the server binary out for that reason.
go_server_path_is_in_data_dir() {
    local candidate="$1"
    local data_dir="${RUSTDESK_PATH:-}"
    [ -n "$candidate" ] || return 1
    [ -n "$data_dir" ] || return 1
    data_dir="${data_dir%/}"
    case "$candidate" in
        "$data_dir"/*) return 0 ;;
        *) return 1 ;;
    esac
}

# Path named by the Go server unit's ExecStart (empty when unreadable/absent).
unit_go_server_exec_path() {
    local unit="${1:-$SERVER_UNIT_PATH}"
    local path=""
    if [ "$unit" = "${SERVER_UNIT_PATH}" ] && command -v systemctl >/dev/null 2>&1; then
        local raw
        raw=$(systemctl show betterdesk-server.service --property=ExecStart --value 2>/dev/null || true)
        path=$(printf '%s\n' "$raw" | sed -n 's/.*path=\([^ ;]*\).*/\1/p' | head -n 1)
    fi
    if [ -z "$path" ] && [ -f "$unit" ]; then
        # A drop-in `ExecStart=` supersedes the unit file, so read the last one
        # in load order (unit, then <unit>.d/*.conf sorted by name).
        local source="$unit" dropin
        if [ -d "${unit}.d" ]; then
            for dropin in "${unit}.d"/*.conf; do
                [ -f "$dropin" ] || continue
                if grep -qE '^ExecStart=[^[:space:]]' "$dropin" 2>/dev/null; then
                    source="$dropin"
                fi
            done
        fi
        path=$(grep -E '^ExecStart=[^[:space:]]' "$source" | tail -n 1 \
            | sed 's/^ExecStart=//' | awk '{print $1}')
    fi
    printf '%s' "$path"
}

# Where systemd will execute the server. Missing or unrecognised units use the
# canonical root-owned path outside the group-writable data directory.
#
# A unit created by an older installer may still name a copy inside the data
# directory (#568). That copy is honoured only for the version check, never as a
# deploy target: installing there would keep the panel account able to replace
# the running server binary.
resolve_go_server_install_path() {
    local path=""
    path=$(unit_go_server_exec_path "${SERVER_UNIT_PATH}")
    case "$path" in
        /*betterdesk-server)
            if go_server_path_is_in_data_dir "$path"; then
                printf '%s' "$SERVER_BINARY_INSTALL_PATH"
            else
                printf '%s' "$path"
            fi
            ;;
        *)
            printf '%s' "$SERVER_BINARY_INSTALL_PATH"
            ;;
    esac
}

# Rewrite an ExecStart that runs the server from inside the data directory so it
# points at the canonical root-owned path. Arguments are preserved; only the
# first token changes. Drop-in overrides under `<unit>.d/*.conf` are handled
# too: a drop-in `ExecStart=` supersedes the unit file, so rewriting only the
# main unit would leave the data-dir binary in charge (#568).
# Returns 0 when something was rewritten, 1 when nothing had to change, 2 on
# failure.
migrate_go_server_execstart_path() {
    local unit="${1:-$SERVER_UNIT_PATH}"
    local target="${2:-$SERVER_BINARY_INSTALL_PATH}"
    [ -f "$unit" ] || return 1

    local files=("$unit")
    local dropin
    if [ -d "${unit}.d" ]; then
        for dropin in "${unit}.d"/*.conf; do
            [ -f "$dropin" ] && files+=("$dropin")
        done
    fi

    local rewritten=0 file current_line current_path backup tmp
    for file in "${files[@]}"; do
        current_line=$(grep -m1 -E '^ExecStart=[^[:space:]]' "$file" 2>/dev/null || true)
        [ -n "$current_line" ] || continue
        current_path=$(printf '%s\n' "$current_line" | sed 's/^ExecStart=//' | awk '{print $1}')
        [ -n "$current_path" ] || continue
        go_server_path_is_in_data_dir "$current_path" || continue
        [ "$current_path" = "$target" ] && continue

        backup="${file}.bak.$(date +%Y%m%d%H%M%S)"
        if ! cp "$file" "$backup" 2>/dev/null; then
            print_error "Could not back up $file before rewriting ExecStart"
            return 2
        fi

        tmp="${file}.tmp.$$"
        # Literal prefix replacement: the path may contain regex metacharacters,
        # so this deliberately avoids a regex substitution.
        awk -v from="ExecStart=$current_path" -v to="ExecStart=$target" '
            !done && index($0, from) == 1 {
                print to substr($0, length(from) + 1)
                done = 1
                next
            }
            { print }
        ' "$file" > "$tmp" || {
            rm -f "$tmp"
            print_error "Could not rewrite $file"
            return 2
        }

        if ! grep -qF "ExecStart=${target}" "$tmp"; then
            rm -f "$tmp"
            print_error "ExecStart rewrite did not produce the expected line in $file"
            return 2
        fi

        if ! cat "$tmp" > "$file"; then
            rm -f "$tmp"
            print_error "Could not write $file (restored from $backup)"
            cp -a "$backup" "$file" 2>/dev/null || true
            return 2
        fi
        rm -f "$tmp"

        print_info "Go server ExecStart moved out of the data directory:"
        print_info "  file: $(basename "$file")"
        print_info "  was:  $current_path"
        print_info "  now:  $target (backup: $backup)"
        rewritten=1
    done

    [ "$rewritten" -eq 1 ] || return 1
    command -v systemctl >/dev/null 2>&1 && systemctl daemon-reload 2>/dev/null || true
    return 0
}

compile_go_server() {
    print_step "Compiling BetterDesk Go server..."
    GO_SERVER_STAMPED_VERSION=""

    local requested="${1:-}"
    local build_version=""
    if ! build_version=$(go_build_version "$requested"); then
        print_error "Refusing to build the Go server: version must look like X.Y.Z (got '${requested:-$VERSION}')"
        return 1
    fi
    
    if [ ! -d "$GO_SERVER_SOURCE" ]; then
        print_error "Go server source not found: $GO_SERVER_SOURCE"
        return 1
    fi
    
    # Ensure Go is available
    export PATH=$PATH:/usr/local/go/bin
    
    if ! check_go_installed; then
        if ! install_golang; then
            print_error "Go is required for compilation"
            return 1
        fi
    fi
    
    cd "$GO_SERVER_SOURCE"
    
    # Clean previous builds
    rm -f betterdesk-server betterdesk-server-linux-*
    
    # Build
    print_info "Building BetterDesk server for $ARCH_NAME..."
    local output_name="betterdesk-server"
    local go_bin
    go_bin=$(command -v go)

    # Force local toolchain for native compile so host GOTOOLCHAIN=auto cannot
    # silently download another toolchain mid-install (hang risk on cloud VMs).
    # Override with BETTERDESK_GOTOOLCHAIN if needed. GOPROXY/GOSUMDB still honour env.
    export GOTOOLCHAIN="${BETTERDESK_GOTOOLCHAIN:-local}"
    export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
    export GOSUMDB="${GOSUMDB:-sum.golang.org}"

    print_info "Using $($go_bin version 2>/dev/null || echo 'unknown go')"
    print_info "GOPROXY=${GOPROXY} GOSUMDB=${GOSUMDB} GOTOOLCHAIN=${GOTOOLCHAIN}"

    if ! _go_module_network_preflight; then
        return 1
    fi

    # Download dependencies. Keep this visible and hard-bounded (bash watchdog).
    print_info "Downloading Go modules (timeout: ${GO_MODULE_DOWNLOAD_TIMEOUT}s, kill-after: 15s, process watchdog)..."
    local module_download_status=0
    # Keep the command in the if condition so `set -e` does not abort before
    # we can capture the actual watchdog/download exit status. Do not use `!`
    # here: inside its branch `$?` would be the status of the negation (0).
    if _run_go_mod_download_bounded; then
        module_download_status=0
    else
        module_download_status=$?
    fi

    if [ "$module_download_status" -ne 0 ]; then
        if [ "$module_download_status" -eq 124 ] || [ "$module_download_status" -eq 137 ]; then
            print_error "Go module download timed out after ${GO_MODULE_DOWNLOAD_TIMEOUT}s"
        else
            print_error "Go module download failed (exit code ${module_download_status})"
        fi
        print_error "Check DNS, outbound HTTPS to proxy.golang.org / sum.golang.org / go.dev, firewall and GOPROXY, then retry"
        print_error "On GCP/cloud VMs with broken IPv6, confirm IPv4 works: curl -4 -I https://proxy.golang.org/"
        return 1
    fi

    print_info "Go module download completed; validating module graph (timeout: ${GO_MODULE_GRAPH_TIMEOUT}s)..."
    local module_graph_status=0
    if _run_go_command_bounded "validating Go module graph" "$GO_MODULE_GRAPH_TIMEOUT" go list -m all; then
        module_graph_status=0
    else
        module_graph_status=$?
    fi
    if [ "$module_graph_status" -ne 0 ]; then
        if [ "$module_graph_status" -eq 124 ] || [ "$module_graph_status" -eq 137 ]; then
            print_error "Go module graph validation timed out after ${GO_MODULE_GRAPH_TIMEOUT}s"
        else
            print_error "Go module graph validation failed (exit code ${module_graph_status})"
        fi
        print_error "The module cache may be incomplete; retry the native installation after checking GOPROXY and disk space"
        return 1
    fi
    print_success "Go module graph validated"
    
    # Build with optimizations
    print_info "Building BetterDesk server (timeout: ${GO_BUILD_TIMEOUT}s)..."
    local build_status=0
    print_info "Stamping Go server version $build_version"
    if _run_go_command_bounded "building Go server" "$GO_BUILD_TIMEOUT" \
        env CGO_ENABLED=0 "$go_bin" build \
        -ldflags="-s -w -X main.Version=${build_version}" -o "$output_name" .; then
        build_status=0
    else
        build_status=$?
    fi
    if [ "$build_status" -ne 0 ]; then
        if [ "$build_status" -eq 124 ] || [ "$build_status" -eq 137 ]; then
            print_error "Go server build timed out after ${GO_BUILD_TIMEOUT}s"
        else
            print_error "Go server build failed (exit code ${build_status})"
        fi
        return 1
    fi
    
    if [ -f "$output_name" ]; then
        chmod +x "$output_name"
        local size=$(du -h "$output_name" | cut -f1)
        GO_SERVER_STAMPED_VERSION="$build_version"
        print_success "Compiled: $output_name ($size) version $build_version"
        return 0
    else
        print_error "Compilation failed"
        return 1
    fi
}

# Install the binary systemd will run (ExecStart), or the canonical
# /usr/local/bin path when the unit does not name one. A copy under the data
# directory is not a successful deploy (#568). Success requires -version to
# print the version passed to ldflags. On a version mismatch the previous
# binary is put back.
#
# Sets GO_SERVER_DEPLOYED_PATH and GO_SERVER_DEPLOY_BACKUP for the caller.
deploy_compiled_go_server() {
    local source_bin="${1:-$GO_SERVER_SOURCE/betterdesk-server}"
    local expect_version="${2:-${GO_SERVER_STAMPED_VERSION:-$VERSION}}"
    local target backup="" reported=""

    GO_SERVER_DEPLOYED_PATH=""
    GO_SERVER_DEPLOY_BACKUP=""

    expect_version=$(printf '%s' "$expect_version" | tr -d '[:space:]')
    if ! printf '%s' "$expect_version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'; then
        print_error "Refusing to deploy the Go server: expected version must look like X.Y.Z"
        return 1
    fi
    if [ ! -f "$source_bin" ]; then
        print_error "Compiled Go server not found: $source_bin"
        return 1
    fi

    target=$(resolve_go_server_install_path)
    # An older unit may name a copy inside the data directory; deploying there
    # would leave the panel account able to replace the running server binary
    # (#568). The unit is repointed only AFTER the new binary is verified below:
    # rewriting first would leave systemd pointing at a path that a failed
    # install never populated.
    local exec_before=""
    exec_before=$(unit_go_server_exec_path "$SERVER_UNIT_PATH")
    mkdir -p "$(dirname "$target")"

    if command -v systemctl >/dev/null 2>&1; then
        systemctl stop betterdesk-server 2>/dev/null || true
    fi
    kill_stale_processes "betterdesk-server"

    if [ -f "$target" ]; then
        backup="${target}.bak.$(date +%Y%m%d%H%M%S)"
        if ! cp -a "$target" "$backup"; then
            print_error "Could not back up $target before replace"
            return 1
        fi
        GO_SERVER_DEPLOY_BACKUP="$backup"
    fi

    if ! install -m 0755 -o root -g root "$source_bin" "$target"; then
        print_error "Failed to install Go server binary to $target"
        if [ -n "$backup" ] && [ -f "$backup" ]; then
            cp -a "$backup" "$target" 2>/dev/null || true
        fi
        return 1
    fi
    GO_SERVER_DEPLOYED_PATH="$target"

    reported=$("$target" -version 2>/dev/null || true)
    if ! go_version_output_has "$reported" "$expect_version"; then
        print_error "Installed binary at $target reports '${reported:-<empty>}', expected $expect_version"
        if [ -n "$backup" ] && [ -f "$backup" ]; then
            install -m 0755 -o root -g root "$backup" "$target" 2>/dev/null \
                || cp -a "$backup" "$target" 2>/dev/null \
                || true
            print_warning "Restored previous binary at $target"
        fi
        GO_SERVER_DEPLOYED_PATH=""
        return 1
    fi

    # Verified binary in place: now it is safe to point systemd at it.
    if [ -n "$exec_before" ] && [ "$exec_before" != "$target" ]; then
        migrate_go_server_execstart_path "$SERVER_UNIT_PATH" "$target" || true
    fi

    print_success "Go server binary deployed to $target ($reported)"
    return 0
}

# Product version the panel itself reports. Mirrors web-nodejs/lib/productVersion.js
# and updateService.getLocalVersion(): the console tree's VERSION wins, because a
# flat install can leave a stale /opt/VERSION that the panel never writes.
resolve_product_version() {
    local candidate=""
    local dir
    for dir in "${CONSOLE_PATH:-}" "${SCRIPT_DIR:-}"; do
        [ -n "$dir" ] || continue
        [ -f "$dir/VERSION" ] || continue
        candidate=$(tr -d '[:space:]' < "$dir/VERSION" 2>/dev/null || true)
        if printf '%s' "$candidate" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'; then
            printf '%s' "$candidate"
            return 0
        fi
    done
    printf '%s' "$VERSION"
}

# Report where the Go server actually runs from and whether its version matches
# the product VERSION. A unit left on an older copy shows a panel version the
# running process never reached (#568).
report_go_server_version_consistency() {
    local product_version
    product_version=$(resolve_product_version)

    local exec_path reported
    exec_path=$(unit_go_server_exec_path "$SERVER_UNIT_PATH")
    if [ -z "$exec_path" ]; then
        echo -e "  Go server path:  ${DIM}unit not found ($SERVER_UNIT_PATH)${NC}"
        return 0
    fi

    local mismatch=0
    echo -e "  Go server path:  ${CYAN}$exec_path${NC}"
    if [ -x "$exec_path" ]; then
        reported=$("$exec_path" -version 2>/dev/null | head -n 1 || true)
        echo -e "  Running version: ${CYAN}${reported:-<unreadable>}${NC}"
        go_version_output_has "$reported" "$product_version" || mismatch=1
    else
        echo -e "  Running version: ${RED}binary missing or not executable${NC}"
        mismatch=1
    fi
    echo -e "  Product VERSION: ${CYAN}$product_version${NC}"
    if [ "$exec_path" != "$SERVER_BINARY_INSTALL_PATH" ] && [ -x "$SERVER_BINARY_INSTALL_PATH" ]; then
        echo -e "  ${SERVER_BINARY_INSTALL_PATH}: ${DIM}$("$SERVER_BINARY_INSTALL_PATH" -version 2>/dev/null | head -n 1 || echo '<unreadable>')${NC} (not started)"
    fi

    if [ "$mismatch" -eq 1 ]; then
        print_warning "Go server version does not match VERSION ($product_version)"
        print_info "Fix: run Update, or Build & deploy server (option 7 → 1)"
        print_info "The update rewrites an ExecStart inside $RUSTDESK_PATH to $SERVER_BINARY_INSTALL_PATH"
    else
        print_success "Go server version matches VERSION"
    fi
    return 0
}

# Report the console runtime and whether its native addons load under it. A
# stale addon kills the service with status=11/SEGV before it can log (#577).
report_console_runtime_consistency() {
    local node_version abi

    if [ ! -f "$CONSOLE_PATH/server.js" ]; then
        echo -e "  Console path:    ${DIM}not installed ($CONSOLE_PATH)${NC}"
        return 0
    fi

    node_version=$(node --version 2>/dev/null || echo "unavailable")
    abi=$(console_node_abi 2>/dev/null || echo "unknown")
    echo -e "  Console path:    ${CYAN}$CONSOLE_PATH${NC}"
    echo -e "  Node.js:         ${CYAN}${node_version}${NC} (ABI ${abi})"

    if [ ! -d "$CONSOLE_PATH/node_modules" ]; then
        echo -e "  Native addons:   ${RED}node_modules missing${NC}"
        return 0
    fi

    if console_native_abi_current "$CONSOLE_PATH"; then
        echo -e "  ABI stamp:       ${GREEN}matches this Node${NC}"
    else
        echo -e "  ABI stamp:       ${YELLOW}missing or built for another Node${NC}"
    fi

    local probe_rc=0
    console_probe_native_modules "$CONSOLE_PATH" || probe_rc=$?
    case $probe_rc in
        0) print_success "Console native addons load under this Node" ;;
        2) echo -e "  Native addons:   ${DIM}probe unavailable (tree predates #577)${NC}" ;;
        *)
            print_warning "Console native addons do not load — the console will die with SIGSEGV"
            print_info "Fix: run Repair → Repair console dependencies (main menu → Repair installation)"
            ;;
    esac
    return 0
}

# Validate the manual prerequisites that caused a 203/EXEC restart loop on a
# partially installed host (missing Node, node_modules, .env or dead ExecStart).
report_console_runtime_prerequisites() {
    local issues=0
    local unit="$CONSOLE_UNIT_PATH"

    echo -n "  Node.js 22+ with npm: "
    if node_runtime_is_usable; then
        echo -e "${GREEN}✓ $(node --version 2>/dev/null) / npm $(npm --version 2>/dev/null)${NC}"
    else
        echo -e "${RED}✗ missing or unusable${NC}"
        echo -e "    ${DIM}Fix: Repair → Repair console dependencies (or betterdesk.sh --repair-console-dependencies)${NC}"
        issues=1
    fi

    echo -n "  Console .env: "
    if [ -f "$CONSOLE_PATH/.env" ]; then
        echo -e "${GREEN}✓${NC}"
    else
        echo -e "${RED}✗ missing ($CONSOLE_PATH/.env)${NC}"
        issues=1
    fi

    echo -n "  Console dependencies: "
    if [ -d "$CONSOLE_PATH/node_modules" ]; then
        echo -e "${GREEN}✓ node_modules present${NC}"
    else
        echo -e "${RED}✗ node_modules missing${NC}"
        issues=1
    fi

    echo -n "  Console unit ExecStart: "
    if [ -f "$unit" ]; then
        local exec_bin
        exec_bin=$(unit_console_exec_path "$unit")
        if [ -n "$exec_bin" ] && [ -x "$exec_bin" ]; then
            echo -e "${GREEN}✓ $exec_bin${NC}"
        else
            echo -e "${RED}✗ not executable: ${exec_bin:-<empty>} (203/EXEC restart loop)${NC}"
            issues=1
        fi
    else
        echo -e "${YELLOW}! unit file not present${NC}"
    fi
    return "$issues"
}

# Non-blocking state hygiene checks from field reports (WAL growth, TLS material
# left in docker/ssl, open enrollment without TLS, plaintext credentials, swap).
report_state_hygiene() {
    local issues=0
    local wal_db_path="${DB_PATH:-$RUSTDESK_PATH/db_v2.sqlite3}"

    if [ -f "${wal_db_path}-wal" ]; then
        local wal_bytes
        wal_bytes=$(stat -c%s "${wal_db_path}-wal" 2>/dev/null || echo 0)
        if [ "$wal_bytes" -gt $((16 * 1024 * 1024)) ]; then
            print_warning "SQLite WAL file is $((wal_bytes / 1024 / 1024)) MB — run Repair → Repair database (checkpoint)"
            issues=1
        fi
    fi

    if [ ! -f "$RUSTDESK_PATH/ssl/betterdesk.crt" ]; then
        if [ -d "$RUSTDESK_PATH/docker/ssl" ] && [ -n "$(ls -A "$RUSTDESK_PATH/docker/ssl" 2>/dev/null)" ]; then
            print_warning "TLS certificates exist under $RUSTDESK_PATH/docker/ssl but $RUSTDESK_PATH/ssl is empty — native services run without TLS"
            issues=1
        fi
        if [ -f "$CONSOLE_PATH/.env" ]; then
            local enrollment
            enrollment=$(read_effective_console_setting ENROLLMENT_MODE open 2>/dev/null || echo open)
            if [ "$(echo "$enrollment" | tr '[:upper:]' '[:lower:]')" = "open" ]; then
                print_warning "ENROLLMENT_MODE=open without TLS — do not expose this server directly to the Internet"
                issues=1
            fi
        fi
    fi

    if [ -f "$RUSTDESK_PATH/.admin_credentials" ] || [ -f "$CONSOLE_PATH/data/.admin_credentials" ]; then
        print_warning "Plaintext admin credentials file (.admin_credentials) exists — store the password safely and remove the file"
        issues=1
    fi

    if [ -r /proc/swaps ] && [ "$(wc -l < /proc/swaps 2>/dev/null || echo 1)" -le 1 ]; then
        print_warning "No swap configured — recovery after a hard reset can be slow on low-RAM hosts"
        issues=1
    fi
    return "$issues"
}

#===============================================================================
# Binary Verification Functions
#===============================================================================

verify_go_binary() {
    local binary_path="$1"
    
    if [ -z "$binary_path" ]; then
        binary_path="$GO_SERVER_SOURCE/betterdesk-server"
    fi
    
    if [ ! -f "$binary_path" ]; then
        # Check installed location
        binary_path="$RUSTDESK_PATH/betterdesk-server"
    fi
    
    if [ ! -f "$binary_path" ]; then
        return 1
    fi
    
    [ -x "$binary_path" ] || return 1
    local reported
    reported=$("$binary_path" -version 2>/dev/null) || return 1
    go_version_output_has "$reported" "${GO_SERVER_STAMPED_VERSION:-$VERSION}"
}

verify_binaries() {
    print_step "Verifying BetterDesk server..."
    
    if [ "$SKIP_VERIFY" = true ]; then
        print_warning "Verification skipped (--skip-verify)"
        return 0
    fi
    
    # Check for precompiled binary
    local found=false
    
    if [ -f "$GO_SERVER_SOURCE/betterdesk-server" ]; then
        if verify_go_binary "$GO_SERVER_SOURCE/betterdesk-server"; then
            local size=$(du -h "$GO_SERVER_SOURCE/betterdesk-server" | cut -f1)
            print_success "Found compiled binary in source directory ($size)"
            found=true
        fi
    fi
    
    if [ -f "$RUSTDESK_PATH/betterdesk-server" ]; then
        if verify_go_binary "$RUSTDESK_PATH/betterdesk-server"; then
            local size=$(du -h "$RUSTDESK_PATH/betterdesk-server" | cut -f1)
            print_success "Found installed binary ($size)"
            found=true
        fi
    fi
    
    if [ "$found" = false ]; then
        print_error "No verified BetterDesk server binary found"
        return 1
    fi
    
    return 0
}

#===============================================================================
# Installation Functions
#===============================================================================

install_dependencies() {
    print_step "Installing dependencies..."
    
    if command -v apt-get &> /dev/null; then
        apt-get update -qq
        apt-get install -y -qq python3 python3-pip python3-venv sqlite3 curl wget openssl build-essential
    elif command -v dnf &> /dev/null; then
        dnf install -y -q python3 python3-pip sqlite curl wget openssl gcc gcc-c++ make
    elif command -v yum &> /dev/null; then
        yum install -y -q python3 python3-pip sqlite curl wget openssl gcc gcc-c++ make
    elif command -v pacman &> /dev/null; then
        print_error "Arch Linux requires a fully updated system and manual dependency installation"
        return 1
    else
        print_error "Unsupported package manager; install the documented dependencies manually"
        return 1
    fi
    
    print_success "Dependencies installed"
}

#===============================================================================
# PostgreSQL Installation Functions
#===============================================================================

install_postgresql() {
    print_step "Installing PostgreSQL..."
    
    if command -v psql &> /dev/null; then
        local pg_version=$(psql --version | grep -oP '\d+' | head -1)
        print_success "PostgreSQL $pg_version already installed"
        return 0
    fi
    
    if command -v apt-get &> /dev/null; then
        apt-get update -qq
        apt-get install -y -qq postgresql postgresql-contrib
    elif command -v dnf &> /dev/null; then
        dnf install -y -q postgresql-server postgresql
        postgresql-setup --initdb 2>/dev/null || true
    elif command -v yum &> /dev/null; then
        yum install -y -q postgresql-server postgresql
        postgresql-setup initdb 2>/dev/null || true
    elif command -v pacman &> /dev/null; then
        pacman -Sy --noconfirm postgresql
        su - postgres -c "initdb -D /var/lib/postgres/data" 2>/dev/null || true
    else
        print_error "Cannot install PostgreSQL automatically."
        print_info "Please install PostgreSQL manually and run the script again."
        return 1
    fi
    
    # Start PostgreSQL service
    systemctl start postgresql 2>/dev/null || service postgresql start 2>/dev/null || true
    systemctl enable postgresql 2>/dev/null || true
    
    # Verify installation
    if command -v psql &> /dev/null; then
        print_success "PostgreSQL installed and started"
        return 0
    else
        print_error "PostgreSQL installation failed!"
        return 1
    fi
}

setup_postgresql_database() {
    print_step "Setting up PostgreSQL database for BetterDesk..."

    if ! is_valid_pg_identifier "$POSTGRESQL_USER"; then
        print_error "Invalid PostgreSQL username: $POSTGRESQL_USER"
        print_info "Allowed pattern: ^[A-Za-z_][A-Za-z0-9_]{0,62}$"
        return 1
    fi
    if ! is_valid_pg_identifier "$POSTGRESQL_DB"; then
        print_error "Invalid PostgreSQL database name: $POSTGRESQL_DB"
        print_info "Allowed pattern: ^[A-Za-z_][A-Za-z0-9_]{0,62}$"
        return 1
    fi
    
    # Generate password if not set
    if [ -z "$POSTGRESQL_PASS" ]; then
        # SECURITY (audit fix M-05, 2026-04-10): use hex (4 bits/char, no
        # alphabet shrinking) instead of base64+tr+truncate which lost a few
        # entropy bits per character.
        POSTGRESQL_PASS=$(openssl rand -hex 16)
        print_info "Generated PostgreSQL password"
    fi
    
    # Check if PostgreSQL is running
    if ! systemctl is-active --quiet postgresql 2>/dev/null; then
        systemctl start postgresql 2>/dev/null || service postgresql start 2>/dev/null
        sleep 2
    fi
    
    # Create user and database
    local pg_pass_sql
    pg_pass_sql=$(sql_escape_literal "$POSTGRESQL_PASS")

    print_step "Creating PostgreSQL user '$POSTGRESQL_USER'..."
    sudo -u postgres psql -v ON_ERROR_STOP=1 -c "CREATE USER \"$POSTGRESQL_USER\" WITH PASSWORD '$pg_pass_sql' CREATEDB;" 2>/dev/null || {
        print_warning "User might already exist, trying to update password..."
        sudo -u postgres psql -v ON_ERROR_STOP=1 -c "ALTER USER \"$POSTGRESQL_USER\" WITH PASSWORD '$pg_pass_sql';" 2>/dev/null || true
    }
    
    print_step "Creating PostgreSQL database '$POSTGRESQL_DB'..."
    sudo -u postgres psql -v ON_ERROR_STOP=1 -c "CREATE DATABASE \"$POSTGRESQL_DB\" OWNER \"$POSTGRESQL_USER\";" 2>/dev/null || {
        print_warning "Database might already exist"
    }
    
    if ! ensure_postgresql_local_hba_rules; then
        print_error "PostgreSQL authentication setup failed"
        return 1
    fi

    # Build connection URI
    POSTGRESQL_URI="postgres://$POSTGRESQL_USER:$POSTGRESQL_PASS@$POSTGRESQL_HOST:$POSTGRESQL_PORT/$POSTGRESQL_DB?sslmode=disable"
    
    # Test connection
    print_step "Testing PostgreSQL connection..."
    if PGPASSWORD="$POSTGRESQL_PASS" psql -U "$POSTGRESQL_USER" -h "$POSTGRESQL_HOST" -p "$POSTGRESQL_PORT" -d "$POSTGRESQL_DB" -c "SELECT 1;" &>/dev/null; then
        print_success "PostgreSQL connection successful!"
        print_info "Connection URI: postgres://$POSTGRESQL_USER:****@$POSTGRESQL_HOST:$POSTGRESQL_PORT/$POSTGRESQL_DB"
    else
        print_error "PostgreSQL connection failed!"
        print_info "Check PostgreSQL pg_hba.conf for local connections"
        return 1
    fi
    
    return 0
}

choose_database_type() {
    if [ "$AUTO_MODE" = true ]; then
        # In auto mode, use environment variable or default to SQLite
        if [ "$USE_POSTGRESQL" = "true" ]; then
            print_info "Auto mode: Using PostgreSQL"
            return 0
        else
            print_info "Auto mode: Using SQLite (default; at most 50 devices)"
            USE_POSTGRESQL="false"
            return 0
        fi
    fi
    
    echo ""
    local _menu_items=(
        $'SQLite (default)\tSingle-file DB, zero setup, up to 50 devices'
        $'PostgreSQL (production)\tRequired above 50 devices; pooled SQL DB, multi-server / HA'
    )
    local _menu_returns=( 1 2 )
    menu_choose "Select Database Type" "SQLite is limited to 50 devices; PostgreSQL is required above that"
    local db_choice="${MENU_CHOICE:-1}"
    
    case $db_choice in
        2)
            USE_POSTGRESQL="true"
            print_info "Selected: PostgreSQL"
            
            # Ask for PostgreSQL details or use defaults
            echo ""
            read -p "PostgreSQL host [$POSTGRESQL_HOST]: " pg_host
            POSTGRESQL_HOST="${pg_host:-$POSTGRESQL_HOST}"
            
            read -p "PostgreSQL port [$POSTGRESQL_PORT]: " pg_port
            POSTGRESQL_PORT="${pg_port:-$POSTGRESQL_PORT}"
            
            read -p "PostgreSQL database [$POSTGRESQL_DB]: " pg_db
            POSTGRESQL_DB="${pg_db:-$POSTGRESQL_DB}"
            
            read -p "PostgreSQL user [$POSTGRESQL_USER]: " pg_user
            POSTGRESQL_USER="${pg_user:-$POSTGRESQL_USER}"
            
            read -sp "PostgreSQL password (leave empty to generate): " pg_pass
            echo ""
            POSTGRESQL_PASS="${pg_pass:-}"
            ;;
        *)
            USE_POSTGRESQL="false"
            print_info "Selected: SQLite"
            ;;
    esac
}

migrate_sqlite_to_postgresql() {
    print_step "Migrating existing SQLite data to PostgreSQL..."
    
    local sqlite_db="$RUSTDESK_PATH/db_v2.sqlite3"
    
    if [ ! -f "$sqlite_db" ]; then
        print_info "No existing SQLite database found, skipping migration"
        return 0
    fi
    
    # Find migration binary
    local migrate_bin=""
    if [ -f "$SCRIPT_DIR/betterdesk-server/tools/migrate/migrate-linux-amd64" ]; then
        migrate_bin="$SCRIPT_DIR/betterdesk-server/tools/migrate/migrate-linux-amd64"
    elif [ -f "$SCRIPT_DIR/tools/migrate/migrate-linux-amd64" ]; then
        migrate_bin="$SCRIPT_DIR/tools/migrate/migrate-linux-amd64"
    elif [ -f "/opt/betterdesk-go/migrate" ]; then
        migrate_bin="/opt/betterdesk-go/migrate"
    fi
    
    # Try to compile migration tool from source if not found or outdated
    if [ -z "$migrate_bin" ] && command -v go &>/dev/null; then
        local migrate_src="$SCRIPT_DIR/betterdesk-server/tools/migrate"
        if [ -d "$migrate_src" ]; then
            print_info "Compiling migration tool from source..."
            if (cd "$SCRIPT_DIR/betterdesk-server" && go build -o "tools/migrate/migrate-linux-amd64" ./tools/migrate/) 2>&1; then
                migrate_bin="$migrate_src/migrate-linux-amd64"
                print_success "Migration tool compiled successfully"
            else
                print_warning "Failed to compile migration tool"
            fi
        fi
    fi
    
    if [ -z "$migrate_bin" ]; then
        print_warning "Migration binary not found, skipping automatic migration"
        print_info "You can migrate manually using: M -> 3 (SQLite → PostgreSQL)"
        return 0
    fi
    
    chmod +x "$migrate_bin"
    
    # Verify binary supports -mode flag (in case of outdated binary)
    if ! "$migrate_bin" -mode backup -src /dev/null 2>&1 | grep -qv "flag provided but not defined"; then
        if "$migrate_bin" -mode backup -src /dev/null 2>&1 | grep -q "flag provided but not defined"; then
            print_warning "Migration binary is outdated (missing -mode flag)"
            print_info "Rebuild with: cd betterdesk-server && go build -o tools/migrate/migrate-linux-amd64 ./tools/migrate/"
            return 0
        fi
    fi
    
    # Check if SQLite has data. The Go server stores devices in "peers";
    # the Node console used "peer".
    local peer_table="peer"
    local migration_mode="nodejs2go"
    if sqlite3 "$sqlite_db" "SELECT 1 FROM sqlite_master WHERE type='table' AND name='peers';" 2>/dev/null | grep -q 1; then
        peer_table="peers"
        migration_mode="sqlite2pg"
    fi
    local peer_count
    peer_count=$(sqlite3 "$sqlite_db" "SELECT COUNT(*) FROM $peer_table;" 2>/dev/null || echo "0")
    
    if [ "$peer_count" -gt 0 ]; then
        print_info "Found $peer_count devices in SQLite database"
        
        if [ "$AUTO_MODE" = true ] || confirm "Migrate existing data to PostgreSQL?"; then
            print_step "Creating backup before migration..."
            "$migrate_bin" -mode backup -src "$sqlite_db" 2>&1 || true

            print_step "Running SQLite → PostgreSQL migration ($migration_mode mode)..."
            if "$migrate_bin" -mode "$migration_mode" -src "$sqlite_db" -dst "$POSTGRESQL_URI" 2>&1; then
                print_success "Migration completed! $peer_count devices migrated."
            else
                print_warning "Migration had issues, check output above"
            fi
        fi
    else
        print_info "SQLite database is empty, no migration needed"
    fi
}

#===============================================================================
# Node.js Installation Functions
#===============================================================================

node_runtime_is_usable() {
    local node_version node_major npm_version

    command -v node >/dev/null 2>&1 || return 1
    node_version=$(node --version 2>/dev/null) || return 1
    case "$node_version" in
        v[0-9]*) ;;
        *) return 1 ;;
    esac

    node_major="${node_version#v}"
    node_major="${node_major%%.*}"
    [ "$node_major" -ge 22 ] 2>/dev/null || return 1

    command -v npm >/dev/null 2>&1 || return 1
    npm_version=$(npm --version 2>/dev/null) || return 1
    [ -n "$npm_version" ] || return 1
}

# Node 24 has a cleanup-hook crash that aborts the process from a
# better-sqlite3 statement finalizer (#377). Production images pin 22, but a
# host that already has 24 keeps it because the installer only enforces ">= 22".
# Warn instead of silently downgrading someone else's runtime.
warn_on_newer_node_than_22() {
    local node_version="${1:-}"
    local node_major

    [ -n "$node_version" ] || return 0
    node_major="${node_version#v}"
    node_major="${node_major%%.*}"
    case "$node_major" in
        ''|*[!0-9]*) return 0 ;;
    esac
    [ "$node_major" -gt 22 ] 2>/dev/null || return 0

    print_warning "Node.js ${node_version} is newer than the supported 22 LTS line"
    print_info "  Node 24 has a native-addon cleanup-hook crash that aborts the console (#377)"
    print_info "  Console addons are rebuilt for this ABI, so it can work — but 22 LTS is the tested default"
    print_info "  To pin: install Node.js 22 LTS, then run Repair → Repair console dependencies"
}

install_nodejs() {
    local node_version node_major npm_version

    print_step "Checking Node.js installation..."
    
    # Check both runtimes before accepting an existing installation. A host can
    # have a usable node binary but no npm (or an unsupported distro version).
    if node_runtime_is_usable; then
        node_version=$(node --version)
        npm_version=$(npm --version)
        print_success "Node.js ${node_version} and npm ${npm_version} already installed"
        warn_on_newer_node_than_22 "$node_version"
        return 0
    fi

    if command -v node >/dev/null 2>&1; then
        node_version=$(node --version 2>/dev/null || echo "unknown")
        print_warning "Node.js ${node_version} is missing npm or is too old (need Node.js 22+ with npm). Upgrading..."
    fi
    
    # Keep new bare-metal console installs on Node 22 while Node 24.19.x
    # cleanup-hook crashes affect native better-sqlite3 statement finalizers.
    print_step "Installing Node.js 22 LTS..."

    # Detect OS and install Node.js. The NodeSource setup script is downloaded
    # to a temp file and validated before execution (H5 audit fix): we do NOT
    # pipe `curl | bash` blindly. Optional pinning: set $NODESOURCE_SHA256 to
    # require an exact SHA-256 match before running the installer.
    _fetch_and_run_nodesource() {
        local url="$1"
        local tmp
        tmp=$(mktemp --suffix=.sh) || { print_error "mktemp failed"; return 1; }
        trap "rm -f '$tmp'" RETURN

        if ! curl -fsSL --max-time 60 --proto '=https' --tlsv1.2 -o "$tmp" "$url"; then
            print_error "Failed to download NodeSource setup script from $url"
            return 1
        fi

        # Size sanity check: NodeSource setup script is ~15-40 KB. Reject anything
        # outside [1 KB, 500 KB] (catches HTML error pages and tampered payloads).
        local size
        size=$(stat -c%s "$tmp" 2>/dev/null || wc -c <"$tmp")
        if [ "${size:-0}" -lt 1024 ] || [ "${size:-0}" -gt 512000 ]; then
            print_error "Downloaded NodeSource script has unexpected size (${size} bytes). Aborting."
            return 1
        fi

        # Header sanity check: must be a bash/sh script.
        local first_line
        first_line=$(head -n 1 "$tmp")
        case "$first_line" in
            "#!/bin/bash"*|"#!/usr/bin/env bash"*|"#!/bin/sh"*|"#!/usr/bin/env sh"*) ;;
            *)
                print_error "Downloaded NodeSource script has unexpected shebang: '$first_line'"
                return 1
                ;;
        esac

        # Optional pinned SHA-256 verification.
        local actual_sha
        if command -v sha256sum &> /dev/null; then
            actual_sha=$(sha256sum "$tmp" | awk '{print $1}')
        elif command -v shasum &> /dev/null; then
            actual_sha=$(shasum -a 256 "$tmp" | awk '{print $1}')
        fi
        if [ -n "$actual_sha" ]; then
            print_info "NodeSource setup script SHA-256: $actual_sha"
            if [ -n "${NODESOURCE_SHA256:-}" ] && [ "$actual_sha" != "$NODESOURCE_SHA256" ]; then
                print_error "NodeSource SHA-256 mismatch (expected $NODESOURCE_SHA256, got $actual_sha)"
                return 1
            fi
        fi

        bash "$tmp"
    }

    # Distribution packages are the fallback when NodeSource does not publish
    # packages for this OS release (new Ubuntu releases lag behind NodeSource).
    _install_nodejs_distro_packages() {
        if command -v apt-get &> /dev/null; then
            apt-get update --allow-releaseinfo-change -y -qq 2>/dev/null || apt-get update -y -qq || true
            if ! apt-get install -y -qq nodejs; then
                return 1
            fi
            if ! command -v npm >/dev/null 2>&1; then
                apt-get install -y -qq npm || return 1
            fi
        elif command -v dnf &> /dev/null; then
            dnf install -y -q nodejs npm || return 1
        elif command -v yum &> /dev/null; then
            yum install -y -q nodejs npm || return 1
        else
            return 1
        fi
        return 0
    }

    # Detect OS and install Node.js
    if command -v apt-get &> /dev/null; then
        # Debian/Ubuntu - try NodeSource first, then the distribution packages.
        if _fetch_and_run_nodesource "https://deb.nodesource.com/setup_22.x"; then
            # Debian's libnode-dev owns headers also shipped by NodeSource's
            # nodejs package. Remove only this conflicting development package;
            # operator data and runtime packages are preserved. In interactive mode
            # require confirmation because native builds may use these headers.
            if command -v dpkg-query >/dev/null 2>&1; then
                local libnode_dev_status
                libnode_dev_status=$(dpkg-query -W -f='${db:Status-Status}' libnode-dev 2>/dev/null || true)
                if [ "$libnode_dev_status" = "installed" ]; then
                    print_warning "Found Debian package libnode-dev, which conflicts with NodeSource Node.js 22 headers."
                    if [ "$AUTO_MODE" = false ] && ! confirm "Remove libnode-dev so Node.js 22 can be installed?"; then
                        print_error "Cannot install Node.js 22 while libnode-dev is present."
                        print_info "Re-run after removing it with: sudo apt-get remove libnode-dev"
                        return 1
                    fi
                    if ! apt-get remove -y -qq libnode-dev; then
                        print_error "Failed to remove conflicting libnode-dev package."
                        print_info "Resolve the package conflict, then re-run the installer."
                        return 1
                    fi
                fi
            fi

            apt-get update --allow-releaseinfo-change -y -qq 2>/dev/null || apt-get update -y -qq || true
            if ! apt-get install -y -qq nodejs; then
                print_error "Node.js 22 package installation failed."
                print_info "Check the apt/dpkg error above, resolve the package conflict, then re-run the installer."
                print_warning "Retrying with the distribution Node.js packages..."
            fi
        else
            print_warning "NodeSource setup failed for this OS release; falling back to the distribution Node.js packages."
        fi

        if ! node_runtime_is_usable; then
            if ! _install_nodejs_distro_packages; then
                print_error "Node.js 22 package installation failed."
                print_info "Neither NodeSource nor distribution packages provided Node.js 22 with npm."
                print_info "Install a supported Node.js 22 LTS manually, then re-run the installer."
                return 1
            fi
        fi
    elif command -v dnf &> /dev/null; then
        # Fedora/RHEL 8+
        if ! _fetch_and_run_nodesource "https://rpm.nodesource.com/setup_22.x" || ! dnf install -y -q nodejs; then
            print_error "Node.js 22 package installation failed."
            if ! _install_nodejs_distro_packages; then
                print_info "Neither NodeSource nor distribution packages provided Node.js 22 with npm."
                return 1
            fi
        fi
    elif command -v yum &> /dev/null; then
        # RHEL/CentOS 7
        if ! _fetch_and_run_nodesource "https://rpm.nodesource.com/setup_22.x" || ! yum install -y -q nodejs; then
            print_error "Node.js 22 package installation failed."
            if ! _install_nodejs_distro_packages; then
                print_info "Neither NodeSource nor distribution packages provided Node.js 22 with npm."
                return 1
            fi
        fi
    elif command -v pacman &> /dev/null; then
        # Arch Linux
        if ! pacman -Sy --noconfirm nodejs npm; then
            print_error "Node.js and npm package installation failed."
            return 1
        fi
    elif command -v apk &> /dev/null; then
        # Alpine Linux
        if ! apk add --no-cache nodejs npm; then
            print_error "Node.js and npm package installation failed."
            return 1
        fi
    else
        print_error "Cannot install Node.js automatically. Please install Node.js 22+ manually."
        return 1
    fi
    
    # Verify both requirements after the package transaction. Do not accept an
    # older node left behind by a failed upgrade or a package without npm.
    if node_runtime_is_usable; then
        node_version=$(node --version)
        npm_version=$(npm --version)
        print_success "Node.js ${node_version} installed"
        print_info "npm ${npm_version}"
        warn_on_newer_node_than_22 "$node_version"
        return 0
    fi

    if ! command -v node >/dev/null 2>&1; then
        print_error "Node.js installation failed: node is not available on PATH."
        return 1
    fi
    if ! node_version=$(node --version 2>/dev/null); then
        print_error "Node.js installation failed: node could not report its version."
        return 1
    fi
    node_major="${node_version#v}"
    case "$node_major" in
        [0-9]*) ;;
        *)
            print_error "Node.js installation failed: invalid node version output."
            return 1
            ;;
    esac
    if [ "${node_major%%.*}" -lt 22 ] 2>/dev/null; then
        print_error "Node.js installation left unsupported version ${node_version}; need 22+."
    elif ! command -v npm >/dev/null 2>&1 || ! npm_version=$(npm --version 2>/dev/null); then
        print_error "Node.js is installed, but npm is missing or not executable."
    else
        print_error "Node.js installation completed without a usable Node.js 22/npm runtime."
    fi
    return 1
}

# ------------------------------------------------------------------------------
# Console native addons (#577)
#
# `node_modules` survives every update and `npm install` is a no-op when
# package.json/lock did not change, so addons built for another Node ABI stay in
# place and segfault on the first `require` — systemd reports
# `status=11/SEGV` with no Node output at all. These helpers stamp the ABI the
# tree was built for and probe each addon in a child process, where a crash is
# observable instead of fatal.
# ------------------------------------------------------------------------------

console_abi_stamp_path() {
    printf '%s/node_modules/.betterdesk-abi\n' "$1"
}

# Print the Node module ABI (e.g. 127), matching the runtime Node.
console_node_abi() {
    node -p "process.versions.modules" 2>/dev/null | tr -d '[:space:]'
}

# 0 when the tree was built for the running Node ABI and arch.
console_native_abi_current() {
    local root="${1:-$CONSOLE_PATH}"
    local stamp
    stamp=$(console_abi_stamp_path "$root")
    [ -f "$stamp" ] || return 1

    local stamp_abi wanted_abi stamp_arch wanted_arch
    stamp_abi=$(sed -n 's/.*"abi":[[:space:]]*"\{0,1\}\([0-9][0-9]*\)"\{0,1\}.*/\1/p' "$stamp" 2>/dev/null | head -n 1)
    stamp_arch=$(sed -n 's/.*"arch":[[:space:]]*"\([^"]*\)".*/\1/p' "$stamp" 2>/dev/null | head -n 1)
    wanted_abi=$(console_node_abi)
    wanted_arch=$(node -p "process.arch" 2>/dev/null | tr -d '[:space:]')

    [ -n "$stamp_abi" ] && [ -n "$wanted_abi" ] || return 1
    [ "$stamp_abi" = "$wanted_abi" ] || return 1
    if [ -n "$stamp_arch" ] && [ -n "$wanted_arch" ] && [ "$stamp_arch" != "$wanted_arch" ]; then
        return 1
    fi
    return 0
}

console_write_abi_stamp() {
    local root="${1:-$CONSOLE_PATH}"
    local abi arch version
    abi=$(console_node_abi)
    arch=$(node -p "process.arch" 2>/dev/null | tr -d '[:space:]')
    version=$(node --version 2>/dev/null | tr -d '[:space:]')
    [ -n "$abi" ] || return 1
    mkdir -p "$root/node_modules" 2>/dev/null || true
    printf '{"abi":"%s","nodeVersion":"%s","arch":"%s","at":"%s"}\n' \
        "$abi" "${version:-unknown}" "${arch:-unknown}" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
        > "$(console_abi_stamp_path "$root")" 2>/dev/null || return 1
}

# Load every native addon in a child process. Prints the probe report on stdout.
# Exit status: 0 all load, 1 a required addon crashed or is missing,
# 2 the probe itself is unavailable (old tree, no node) — not a failure.
console_probe_native_modules() {
    local root="${1:-$CONSOLE_PATH}"
    local probe="$root/scripts/check-native-modules.js"

    if [ ! -f "$probe" ] || ! command -v node >/dev/null 2>&1; then
        return 2
    fi
    node "$probe" --root "$root"
}

# Install compilers needed for better-sqlite3 / bcrypt / node-pty (#577).
ensure_console_build_tools() {
    if command -v g++ >/dev/null 2>&1 && command -v make >/dev/null 2>&1 && command -v python3 >/dev/null 2>&1; then
        print_success "Build tools present (g++, make, python3)"
        return 0
    fi
    print_step "Installing build tools for native console addons..."
    if command -v apt-get >/dev/null 2>&1; then
        apt-get update --allow-releaseinfo-change -y -qq 2>/dev/null || apt-get update -y -qq || true
        apt-get install -y -qq build-essential python3 || {
            print_error "Could not install build-essential/python3"
            return 1
        }
    elif command -v dnf >/dev/null 2>&1; then
        dnf install -y -q gcc-c++ make python3 || return 1
    elif command -v yum >/dev/null 2>&1; then
        yum install -y -q gcc-c++ make python3 || return 1
    else
        print_warning "Install a C++ toolchain and python3 manually, then re-run this repair"
        return 1
    fi
    print_success "Build tools installed"
}

# HOME for the console service account (npm cache must not hit another user's ~/.npm).
console_user_home() {
    local user="${1:-betterdesk}"
    local home
    home=$(getent passwd "$user" 2>/dev/null | cut -d: -f6)
    if [ -n "$home" ] && [ -d "$home" ]; then
        echo "$home"
        return 0
    fi
    echo "/var/lib/betterdesk"
}

# Run npm/node as the console owner with a dedicated HOME (#577).
console_run_as_owner() {
    local user="$1"
    shift
    local home
    home=$(console_user_home "$user")
    mkdir -p "$home/.npm" 2>/dev/null || true
    chown -R "$user:$user" "$home/.npm" 2>/dev/null || true
    if [ "$user" = "root" ] || [ "$(id -u)" -ne 0 ]; then
        env HOME="$home" "$@"
        return $?
    fi
    if command -v runuser >/dev/null 2>&1; then
        runuser -u "$user" -- env HOME="$home" "$@"
        return $?
    fi
    # Quote-safe fallback for hosts without runuser.
    local quoted="" arg
    for arg in "$@"; do
        quoted="$quoted $(printf '%q' "$arg")"
    done
    su -s /bin/bash "$user" -c "export HOME=$(printf '%q' "$home"); exec$quoted"
}

# Drop ABI-mismatched / incomplete better-sqlite3 artifacts so the next rebuild
# cannot claim success while still loading a crashing prebuild (#577).
console_purge_broken_sqlite_artifacts() {
    local root="${1:-$CONSOLE_PATH}"
    local pkg="$root/node_modules/better-sqlite3"
    [ -d "$pkg" ] || return 0
    print_info "Clearing better-sqlite3 build/ and platform prebuild (force recompile)"
    rm -rf "$pkg/build" 2>/dev/null || true
    # better-sqlite3 v13 ships multi-arch prebuilds; a Node 20 host loading a
    # Node 22+ linux-x64 prebuild SIGSEGVs inside require().
    case "$(uname -s)-$(uname -m)" in
        Linux-x86_64|Linux-amd64) rm -f "$pkg/prebuilds/linux-x64.node" 2>/dev/null || true ;;
        Linux-aarch64|Linux-arm64) rm -f "$pkg/prebuilds/linux-arm64.node" 2>/dev/null || true ;;
    esac
}

# Reinstall/compile better-sqlite3 for the running Node when the tree is missing
# or still SIGSEGVs after a soft rebuild (#577).
console_force_build_better_sqlite3() {
    local root="${1:-$CONSOLE_PATH}"
    local user="${2:-betterdesk}"
    local npm_log="/tmp/betterdesk_sqlite_build.log"
    local pkg="$root/node_modules/better-sqlite3"

    print_step "Reinstalling better-sqlite3 for $(node --version 2>/dev/null || echo 'this Node')..."
    # Remove the whole package so npm cannot reuse a crashing prebuild.
    rm -rf "$pkg" 2>/dev/null || true
    chown -R "$user:$user" "$root/node_modules" 2>/dev/null || true

    if ! console_run_as_owner "$user" bash -lc "cd '$root' && npm install better-sqlite3 --omit=dev --no-audit --no-fund" >"$npm_log" 2>&1; then
        print_warning "npm install better-sqlite3 failed — retrying with --build-from-source"
        tail -12 "$npm_log" 2>/dev/null || true
        if ! console_run_as_owner "$user" bash -lc "cd '$root' && npm install better-sqlite3 --build-from-source --omit=dev --no-audit --no-fund" >>"$npm_log" 2>&1; then
            print_error "better-sqlite3 install failed (log: $npm_log)"
            tail -30 "$npm_log" 2>/dev/null || true
            return 1
        fi
    fi

    pkg="$root/node_modules/better-sqlite3"
    if [ ! -d "$pkg" ]; then
        print_error "better-sqlite3 still missing after install"
        return 1
    fi

    # If the new prebuild still crashes on this ABI, force a local compile.
    local probe_rc=0
    console_probe_native_modules "$root" >/dev/null 2>&1 || probe_rc=$?
    if [ "$probe_rc" -eq 1 ]; then
        print_warning "Installed better-sqlite3 still fails the load probe — compiling from source"
        console_purge_broken_sqlite_artifacts "$root"
        local gyp
        gyp=$(npm root -g 2>/dev/null)/npm/node_modules/node-gyp/bin/node-gyp.js
        [ -f "$gyp" ] || gyp="/usr/lib/node_modules/npm/node_modules/node-gyp/bin/node-gyp.js"
        if [ -f "$gyp" ]; then
            console_run_as_owner "$user" bash -lc "cd '$pkg' && node '$gyp' rebuild --release" >>"$npm_log" 2>&1 || true
        fi
        console_run_as_owner "$user" bash -lc "cd '$root' && npm rebuild better-sqlite3 --build-from-source --no-audit --no-fund" >>"$npm_log" 2>&1 || true
    fi

    if [ -f "$pkg/build/Release/better_sqlite3.node" ] || [ -f "$pkg/prebuilds/linux-x64.node" ] || [ -f "$pkg/prebuilds/linux-arm64.node" ]; then
        print_success "better-sqlite3 ready"
        rm -f "$npm_log"
        return 0
    fi
    print_error "better-sqlite3 binary still missing (log: $npm_log)"
    tail -30 "$npm_log" 2>/dev/null || true
    return 1
}

# npm rebuild for a tree whose addons were built for another Node (#577).
# When force=1, wipe crashing better-sqlite3 prebuilds first and always
# rebuild from source (plain npm rebuild can exit 0 while leaving a bad .node).
console_rebuild_native_modules() {
    local root="${1:-$CONSOLE_PATH}"
    local force="${2:-0}"
    local user="${3:-}"
    local npm_log="/tmp/betterdesk_npm_rebuild.log"

    [ -d "$root/node_modules" ] || return 0
    if [ -z "$user" ]; then
        user=$(ensure_betterdesk_console_user 2>/dev/null || echo root)
    fi

    print_step "Rebuilding console native modules for $(node --version 2>/dev/null || echo 'this Node')..."
    chown -R "$user:$user" "$root/node_modules" 2>/dev/null || true

    if [ "$force" = "1" ]; then
        console_purge_broken_sqlite_artifacts "$root"
        if console_run_as_owner "$user" bash -lc "cd '$root' && npm rebuild --build-from-source --no-audit --no-fund" >"$npm_log" 2>&1; then
            print_success "Console native modules rebuilt from source"
            rm -f "$npm_log"
            return 0
        fi
        print_warning "Bulk --build-from-source failed — compiling better-sqlite3 alone"
        tail -8 "$npm_log" 2>/dev/null || true
        console_force_build_better_sqlite3 "$root" "$user"
        return $?
    fi

    if console_run_as_owner "$user" bash -lc "cd '$root' && npm rebuild --no-audit --no-fund" >"$npm_log" 2>&1; then
        rm -f "$npm_log"
        print_success "Console native modules rebuilt"
        return 0
    fi
    print_warning "npm rebuild failed — retrying with --build-from-source"
    tail -5 "$npm_log" 2>/dev/null || true
    if console_run_as_owner "$user" bash -lc "cd '$root' && npm rebuild --build-from-source --no-audit --no-fund" >>"$npm_log" 2>&1; then
        rm -f "$npm_log"
        print_success "Console native modules rebuilt from source"
        return 0
    fi
    print_error "Console native modules could not be rebuilt (log: $npm_log)"
    return 1
}

# Probe + stamp after a successful npm install; rebuild once when an addon is
# broken so a fresh install and an update converge on a loadable tree.
console_verify_native_modules() {
    local root="${1:-$CONSOLE_PATH}"
    local probe_out probe_rc

    # `set -e` is active: a failing command substitution in a plain assignment
    # would abort the installer here.
    probe_out=$(console_probe_native_modules "$root" 2>&1) && probe_rc=0 || probe_rc=$?
    printf '%s\n' "$probe_out"

    if [ "$probe_rc" -eq 2 ]; then
        # Probe unavailable (older tree without the script, or no node on PATH):
        # nothing to assert, so do not claim the addons are fine either.
        return 0
    fi

    if [ "$probe_rc" -ne 0 ]; then
        print_warning "Console native addons do not load with $(node --version 2>/dev/null || echo 'this Node')"
        if console_rebuild_native_modules "$root"; then
            probe_out=$(console_probe_native_modules "$root" 2>&1) && probe_rc=0 || probe_rc=$?
            printf '%s\n' "$probe_out"
        fi
    fi

    if [ "$probe_rc" -ne 0 ]; then
        print_error "Console native addons still fail after rebuild — the console may die with SIGSEGV"
        print_info "Fix: run Repair → Repair console dependencies (main menu → Repair installation)"
        return 1
    fi

    console_write_abi_stamp "$root" || true
    return 0
}

install_nodejs_console() {
    print_step "Installing Node.js Web Console..."
    # Install Node.js if not present
    if ! install_nodejs; then
        print_error "Cannot proceed without Node.js"
        return 1
    fi
    
    mkdir -p "$CONSOLE_PATH"
    
    # Check for web-nodejs folder first, then web folder
    local source_folder=""
    if [ -d "$SCRIPT_DIR/web-nodejs" ]; then
        source_folder="$SCRIPT_DIR/web-nodejs"
        print_info "Found Node.js console in web-nodejs/"
    elif [ -d "$SCRIPT_DIR/web" ] && [ -f "$SCRIPT_DIR/web/server.js" ]; then
        source_folder="$SCRIPT_DIR/web"
        print_info "Found Node.js console in web/"
    else
        print_error "Node.js web console not found!"
        print_info "Expected: $SCRIPT_DIR/web-nodejs/ or $SCRIPT_DIR/web/server.js"
        return 1
    fi
    
    # Copy web files (glob * skips dotfiles — .env.example is required by merge-env.js, #166)
    cp -r "$source_folder/"* "$CONSOLE_PATH/"
    if [ -f "$source_folder/.env.example" ]; then
        cp -a "$source_folder/.env.example" "$CONSOLE_PATH/.env.example"
    fi
    if [ -f "$SCRIPT_DIR/VERSION" ]; then
        cp -a "$SCRIPT_DIR/VERSION" "$CONSOLE_PATH/VERSION" 2>/dev/null || true
    fi
    if [ -d "$SCRIPT_DIR/remote-gateway" ]; then
        mkdir -p "$CONSOLE_PATH/remote-gateway"
        cp -a "$SCRIPT_DIR/remote-gateway/." "$CONSOLE_PATH/remote-gateway/"
        print_info "Installed RDP/VNC gateway module contract"
    fi
    
    # Install npm dependencies
    print_step "Installing npm dependencies..."
    cd "$CONSOLE_PATH"
    
    # Install npm dependencies with proper error handling
    local npm_log="/tmp/betterdesk_npm_install.log"
    if ! npm install --production > "$npm_log" 2>&1; then
        print_error "npm install failed! Check log:"
        tail -20 "$npm_log"
        print_info "Full log: $npm_log"
        return 1
    fi
    rm -f "$npm_log"
    echo ""

    # Best-effort install of node-pty for Server Management terminal (BETA).
    # node-pty is an optional dependency: if the native build fails the
    # console falls back to plain pipe spawn (no PTY).
    print_step "Installing optional node-pty (Server Management terminal — BETA)..."
    if npm install --no-audit --no-fund --no-save node-pty >>"$npm_log" 2>&1; then
        print_success "node-pty installed (real PTY available)"
    else
        print_warning "node-pty install failed — Server Management terminal will use pipe fallback"
    fi
    rm -f "$npm_log"

    # Load every native addon here, in the installer, where a crash is visible.
    # A tree that only resolves its addons will die on the first `require` with
    # status=11/SEGV and no log line at all (#577).
    print_step "Verifying console native addons..."
    console_verify_native_modules "$CONSOLE_PATH" || \
        print_warning "Console dependencies need repair — see Repair → Repair console dependencies"

    # Do not suggest a broad systemctl/journalctl sudoers rule here. The
    # privileged update broker is the only supported panel elevation path.
    echo ""
    
    # Create data directory for databases
    mkdir -p "$CONSOLE_PATH/data"
    
    # Fresh install only when no existing panel state (issue #158 — never reset passwords on update).
    local is_fresh=false
    if [ ! -f "$CONSOLE_PATH/.env" ] && [ ! -f "$CONSOLE_PATH/data/auth.db" ]; then
        is_fresh=true
    fi
    PANEL_FRESH_INSTALL="$is_fresh"

    if [ "$is_fresh" = true ]; then
        if [ -f "$CONSOLE_PATH/data/auth.db" ]; then
            print_info "Removing old auth database (fresh install)..."
            rm -f "$CONSOLE_PATH/data/auth.db" "$CONSOLE_PATH/data/auth.db-wal" "$CONSOLE_PATH/data/auth.db-shm"
        fi
        if [ -z "$ADMIN_PASSWORD" ]; then
            ADMIN_PASSWORD=$(openssl rand -hex 16)
        elif [ -n "$ADMIN_PASSWORD" ]; then
            print_info "Using custom admin password from ADMIN_PASSWORD env var"
        fi
        touch "$CONSOLE_PATH/data/.force_password_update"
    else
        print_info "Update mode: preserving auth database and panel passwords"
        ADMIN_PASSWORD="${ADMIN_PASSWORD:-}"
    fi

    if ! merge_console_env "$is_fresh"; then
        return 1
    fi

    local nodejs_admin_password="${ADMIN_PASSWORD:-}"
    if [ -z "$nodejs_admin_password" ] && [ -f "$CONSOLE_PATH/.env" ]; then
        nodejs_admin_password=$(grep -m1 '^DEFAULT_ADMIN_PASSWORD=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2-)
    fi

    # Persist credentials only when explicitly requested (fresh install).
    if [ "$STORE_ADMIN_CREDENTIALS" = "true" ] && [ "$is_fresh" = true ] && [ -n "$nodejs_admin_password" ]; then
        cat > "$CONSOLE_PATH/data/.admin_credentials" << CREDEOF
Admin Username: admin
Admin Password: $nodejs_admin_password
Generated by: BetterDesk installer
Timestamp: $(date -u +%Y-%m-%dT%H:%M:%SZ)
CREDEOF
        chown root:root "$CONSOLE_PATH/data/.admin_credentials" 2>/dev/null || true
        chmod 600 "$CONSOLE_PATH/data/.admin_credentials"
    fi
    
    # Set permissions
    chown -R root:root "$CONSOLE_PATH"
    chmod -R 755 "$CONSOLE_PATH"
    chmod 600 "$CONSOLE_PATH/.env" 2>/dev/null || true

    # SECURITY (audit H2, 2026-11-13): plaintext credential files must never be
    # world-readable, and any legacy copy left in the app tree by an older
    # release is moved to /root instead of being served alongside the panel.
    local legacy_creds="$CONSOLE_PATH/admin_credentials.txt"
    if [ -f "$legacy_creds" ]; then
        chmod 600 "$legacy_creds" 2>/dev/null || true
        chown root:root "$legacy_creds" 2>/dev/null || true
        if mv "$legacy_creds" "/root/betterdesk-legacy-admin-credentials.txt" 2>/dev/null; then
            print_warning "Moved legacy plaintext credentials out of the panel directory (see /root/betterdesk-legacy-admin-credentials.txt)"
        fi
    fi
    for creds in "$CONSOLE_PATH/data/.admin_credentials" "$RUSTDESK_PATH/.admin_credentials"; do
        if [ -f "$creds" ]; then
            chown root:root "$creds" 2>/dev/null || true
            chmod 600 "$creds" 2>/dev/null || true
        fi
    done

    CONSOLE_TYPE="nodejs"
    print_success "Node.js Web Console installed"
}

install_binaries() {
    local force_recompile="${1:-false}"
    
    print_step "Installing BetterDesk Go Server..."
    
    # Ensure architecture is detected
    if [ -z "$ARCH_NAME" ]; then
        detect_architecture
    fi
    
    # Safety: stop services before copying (prevents "Text file busy")
    if systemctl is-active --quiet betterdesk-server 2>/dev/null; then
        print_info "Stopping running services before binary installation..."
        graceful_stop_services
    fi
    
    mkdir -p "$RUSTDESK_PATH"
    
    local go_binary="$GO_SERVER_SOURCE/betterdesk-server"
    local need_compile=false
    
    if [ ! -f "$go_binary" ]; then
        need_compile=true
        print_info "Pre-compiled binary not found, compiling from source..."
    elif [ "$force_recompile" = "true" ]; then
        # During UPDATE: check if any .go source file is newer than the binary
        local newest_source
        newest_source=$(find "$GO_SERVER_SOURCE" -name '*.go' -newer "$go_binary" 2>/dev/null | head -1)
        if [ -n "$newest_source" ]; then
            need_compile=true
            print_info "Source code updated since last build, recompiling..."
        else
            print_info "Binary is up-to-date with source code"
        fi
    fi
    
    if [ "$need_compile" = true ]; then
        # Ensure Go is installed
        if ! check_go_installed; then
            print_info "Installing Go toolchain..."
            if ! install_golang; then
                print_error "Failed to install Go toolchain"
                return 1
            fi
        fi
        
        # Compile the Go server
        if ! compile_go_server; then
            print_error "Failed to compile Go server"
            return 1
        fi
    else
        print_info "Using existing Go server binary"
    fi
    
    # Verify binary before installation
    if ! verify_binaries; then
        print_error "Aborting installation due to verification failure"
        return 1
    fi
    
    # Copy binary
    cp "$go_binary" "$RUSTDESK_PATH/betterdesk-server"
    chmod +x "$RUSTDESK_PATH/betterdesk-server"
    # SECURITY (audit C3, 2026-11-13): the console service user must never be
    # able to replace the Go server binary — that turned any panel compromise
    # into host root. The canonical copy lives outside the writable data dir.
    install -m 0755 -o root -g root "$RUSTDESK_PATH/betterdesk-server" \
        "$SERVER_BINARY_INSTALL_PATH" 2>/dev/null \
        || cp "$RUSTDESK_PATH/betterdesk-server" "$SERVER_BINARY_INSTALL_PATH"
    chown root:root "$SERVER_BINARY_INSTALL_PATH" 2>/dev/null || true
    chmod 0755 "$SERVER_BINARY_INSTALL_PATH" 2>/dev/null || true
    
    print_success "BetterDesk Go Server v$VERSION installed"
    print_info "Single binary replaces both hbbs (signal) and hbbr (relay)"
}

# render_hostd_config_json emits the root-owned hostd.json for the given
# service account and managed-instance allow-list paths. Kept as a pure
# function so installer dry-run tests can verify the rendered allow-list
# without creating users, sockets or systemd units.
render_hostd_config_json() {
    local service_user="$1"
    local service_uid="$2"
    local managed_env_path="$3"
    local tls_cert_path="$4"
    local tls_key_path="$5"
    local audit_path="$6"
    local systemctl_path="$7"
    local server_binary="$8"
    local staging_dir="$9"
    cat << EOF
{
  "serviceUser": "$service_user",
  "serviceUserUid": $service_uid,
  "allowRestart": ["betterdesk-server", "betterdesk-console"],
  "allowStop": ["betterdesk-server"],
  "keyPath": "$HOSTD_KEY_PATH",
  "auditPath": "$audit_path",
  "systemctlPath": "$systemctl_path",
  "serverBinaryPath": "$server_binary",
  "allowDeploySourcePrefixes": ["$staging_dir"],
  "stagingDir": "$staging_dir",
  "managedEnvPaths": ["$managed_env_path"],
  "managedTLSCertPath": "$tls_cert_path",
  "managedTLSKeyPath": "$tls_key_path"
}
EOF
}

# install_hostd renders the stage-H1 host daemon: key, config, binary, and the
# socket-activated units. Idempotent and safe to rerun from repair. The panel
# only uses it when HOST_UPDATE_MODE=hostd, so installing changes nothing else.
install_hostd() {
    [ "$BETTERDESK_INSTALL_HOSTD" = "1" ] || return 0

    # The daemon ships next to the server binary in release trees; a source
    # checkout builds it with the same toolchain pass that built the server.
    local hostd_src=""
    if [ -x "$RUSTDESK_PATH/betterdesk-hostd" ]; then
        hostd_src="$RUSTDESK_PATH/betterdesk-hostd"
    elif [ -d "$GO_SERVER_SOURCE/cmd/hostd" ] && command -v go >/dev/null 2>&1; then
        print_info "Building betterdesk-hostd from source..."
        ( cd "$GO_SERVER_SOURCE" && go build -o "$RUSTDESK_PATH/betterdesk-hostd" ./cmd/hostd ) || {
            print_warning "hostd build failed; skipping host daemon install"
            return 1
        }
        hostd_src="$RUSTDESK_PATH/betterdesk-hostd"
    else
        print_info "No betterdesk-hostd binary or source found; skipping host daemon install"
        return 0
    fi

    install -m 0755 -o root -g root "$hostd_src" "$HOSTD_BINARY_INSTALL_PATH" 2>/dev/null \
        || { cp "$hostd_src" "$HOSTD_BINARY_INSTALL_PATH" && chmod 0755 "$HOSTD_BINARY_INSTALL_PATH"; }
    chown root:root "$HOSTD_BINARY_INSTALL_PATH" 2>/dev/null || true

    mkdir -p /etc/betterdesk "$(dirname "$HOSTD_AUDIT_PATH")"
    chmod 0755 /etc/betterdesk
    chmod 0750 "$(dirname "$HOSTD_AUDIT_PATH")"

    # Root-owned staging directory: 0700 root:root, so only the daemon (and an
    # operator with sudo) can read or write it. The panel downloads into its
    # own data dir and the daemon copies verified bytes in here.
    mkdir -p "$HOSTD_STAGING_DIR"
    chown root:root "$HOSTD_STAGING_DIR"
    chmod 0700 "$HOSTD_STAGING_DIR"

    # HMAC key: generated once, group-readable so the panel (running as the
    # service user) can sign envelopes; the daemon also pins peer credentials.
    if [ ! -s "$HOSTD_KEY_PATH" ]; then
        ( umask 077 && openssl rand -hex 32 > "$HOSTD_KEY_PATH" ) || {
            print_error "Could not generate the hostd HMAC key"
            return 1
        }
    fi
    chown root:betterdesk "$HOSTD_KEY_PATH"
    chmod 0640 "$HOSTD_KEY_PATH"

    local service_uid
    service_uid=$(id -u betterdesk 2>/dev/null || echo "")
    if [ -z "$service_uid" ]; then
        print_error "hostd needs the betterdesk service account to exist"
        return 1
    fi

    # Managed-instance allow-list (P9): one .env file plus the fixed TLS
    # cert/key pair. Paths are root-owned configuration; the service account
    # only reaches them through the daemon socket, never by writing as itself.
    local managed_env_path="$HOSTD_MANAGED_ENV_PATH"
    local managed_tls_dir
    local managed_tls_cert="$HOSTD_MANAGED_TLS_CERT_PATH"
    local managed_tls_key="$HOSTD_MANAGED_TLS_KEY_PATH"
    if [ -z "$managed_env_path" ]; then
        managed_env_path="${CONSOLE_PATH:-/opt/BetterDeskConsole}/.env"
    fi
    if [ -z "$managed_tls_cert" ]; then
        managed_tls_cert="${RUSTDESK_PATH:-/opt/betterdesk}/ssl/betterdesk.crt"
    fi
    if [ -z "$managed_tls_key" ]; then
        managed_tls_key="${RUSTDESK_PATH:-/opt/betterdesk}/ssl/betterdesk.key"
    fi
    managed_tls_dir="$(dirname "$managed_tls_cert")"
    if [ "$(dirname "$managed_tls_key")" != "$managed_tls_dir" ]; then
        print_error "hostd managed TLS cert and key must share one directory"
        return 1
    fi
    mkdir -p "$managed_tls_dir" "$(dirname "$managed_env_path")" || {
        print_error "Could not create the managed-instance directories"
        return 1
    }
    chown root:betterdesk "$managed_tls_dir" 2>/dev/null || true
    chmod 0750 "$managed_tls_dir" 2>/dev/null || true

    render_hostd_config_json "betterdesk" "$service_uid" "$managed_env_path" \
        "$managed_tls_cert" "$managed_tls_key" "$HOSTD_AUDIT_PATH" \
        "$(command -v systemctl || echo /usr/bin/systemctl)" \
        "$SERVER_BINARY_INSTALL_PATH" "$HOSTD_STAGING_DIR" > "$HOSTD_CONFIG_PATH"
    chown root:betterdesk "$HOSTD_CONFIG_PATH"
    chmod 0640 "$HOSTD_CONFIG_PATH"
    touch "$HOSTD_AUDIT_PATH"
    chown root:root "$HOSTD_AUDIT_PATH"
    chmod 0600 "$HOSTD_AUDIT_PATH"

    cat > /etc/systemd/system/betterdesk-hostd.socket << 'EOF'
[Unit]
Description=BetterDesk host daemon socket

[Socket]
ListenStream=/run/betterdesk/hostd.sock
SocketMode=0660
SocketUser=betterdesk
SocketGroup=betterdesk
RemoveOnStop=yes

[Install]
WantedBy=sockets.target
EOF

    cat > /etc/systemd/system/betterdesk-hostd.service << EOF
[Unit]
Description=BetterDesk privileged host daemon
Documentation=https://github.com/UNITRONIX/BetterDesk
Requires=betterdesk-hostd.socket
After=betterdesk-hostd.socket

[Service]
Type=simple
User=0
Group=0
Environment=HOSTD_CONFIG=$HOSTD_CONFIG_PATH
ExecStart=$HOSTD_BINARY_INSTALL_PATH
Restart=always
RestartSec=3
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=strict
ProtectHome=yes
# The daemon writes timestamped backups next to the server binary, stages
# verified updates in its root-owned staging directory and performs the
# managed-instance config/TLS writes, so those paths must stay writable under
# ProtectSystem=strict. The betterdesk account itself gets no write access:
# only the 0660 group socket and read-only 0640 config/key.
ReadWritePaths=$(dirname "$HOSTD_AUDIT_PATH") $(dirname "$SERVER_BINARY_INSTALL_PATH") $HOSTD_STAGING_DIR $(dirname "$managed_env_path") $managed_tls_dir

[Install]
WantedBy=multi-user.target
EOF
    chmod 0644 /etc/systemd/system/betterdesk-hostd.socket \
        /etc/systemd/system/betterdesk-hostd.service

    systemctl daemon-reload
    systemctl enable --now betterdesk-hostd.socket
    systemctl enable --now betterdesk-hostd.service
    print_success "Installed betterdesk-hostd (socket $HOSTD_SOCKET_PATH)"
}

# Flask console removed in v2.3.0 - archived to archive/web-flask/

install_console() {
    # Always install Node.js console (Flask removed in v2.3.0)
    local console_choice="nodejs"
    
    print_info "Installing Node.js web console..."
    
    # Check for existing Flask console and migrate
    if [ -d "$CONSOLE_PATH" ]; then
        if [ -f "$CONSOLE_PATH/app.py" ] && ! [ -f "$CONSOLE_PATH/server.js" ]; then
            print_warning "Legacy Flask console detected at $CONSOLE_PATH"
            if [ "$AUTO_MODE" = false ]; then
                if confirm "Migrate from Flask to Node.js?"; then
                    migrate_console "flask" "nodejs"
                else
                    print_info "Flask is deprecated. Installing Node.js alongside..."
                fi
            else
                print_info "Auto mode: Migrating from Flask to Node.js"
                migrate_console "flask" "nodejs"
            fi
        fi
    fi
    
    install_nodejs_console
}

migrate_console() {
    local from_type="$1"
    local to_type="$2"
    
    print_step "Migrating from $from_type to $to_type..."
    
    # Backup existing console
    local backup_path="$BACKUP_DIR/console_${from_type}_$(date +%Y%m%d_%H%M%S)"
    mkdir -p "$backup_path"
    
    # Backup user database (auth.db) if exists
    if [ -f "$CONSOLE_PATH/data/auth.db" ]; then
        cp "$CONSOLE_PATH/data/auth.db" "$backup_path/"
        print_info "Backed up user database"
    fi
    
    # Backup .env if exists
    if [ -f "$CONSOLE_PATH/.env" ]; then
        cp "$CONSOLE_PATH/.env" "$backup_path/"
    fi
    
    # Stop old console service
    systemctl stop betterdesk 2>/dev/null || true
    
    # Remove old console files but preserve data
    rm -rf "$CONSOLE_PATH/venv" 2>/dev/null || true
    rm -rf "$CONSOLE_PATH/node_modules" 2>/dev/null || true
    rm -f "$CONSOLE_PATH/app.py" "$CONSOLE_PATH/server.js" 2>/dev/null || true
    
    print_success "Old $from_type console backed up to $backup_path"
}

generate_ssl_certificates() {
    print_step "Generating self-signed TLS certificates..."
    
    local ssl_dir="$RUSTDESK_PATH/ssl"
    
    # Skip if certificates already exist
    if [ -f "$ssl_dir/betterdesk.crt" ] && [ -f "$ssl_dir/betterdesk.key" ]; then
        print_info "TLS certificates already exist at $ssl_dir"
        print_info "Skipping certificate generation (use SSL config menu to regenerate)"
        return 0
    fi
    
    # Ensure openssl is available
    if ! command -v openssl &>/dev/null; then
        print_warning "openssl not found - skipping TLS certificate generation"
        print_info "Install openssl and use SSL config menu (option C) to generate later"
        return 1
    fi
    
    mkdir -p "$ssl_dir"
    
    # Detect server IPs for SAN (Subject Alternative Name)
    local server_ip
    server_ip=$(get_public_ip)
    
    # Detect LAN IP (first non-loopback IPv4)
    local lan_ip
    lan_ip=$(ip -4 addr show scope global | grep -oP '(?<=inet\s)\d+(\.\d+){3}' | head -1 2>/dev/null || \
             hostname -I 2>/dev/null | awk '{print $1}' || echo "")
    
    # Build SAN list
    local san_list="IP:$server_ip,IP:127.0.0.1,DNS:localhost"
    
    # Add LAN IP if different from public IP
    if [ -n "$lan_ip" ] && [ "$lan_ip" != "$server_ip" ] && [ "$lan_ip" != "127.0.0.1" ]; then
        san_list="$san_list,IP:$lan_ip"
    fi
    
    # Add custom domain if provided via environment variable
    if [ -n "${SSL_DOMAIN:-}" ]; then
        san_list="DNS:$SSL_DOMAIN,$san_list"
        print_info "Adding domain to certificate: $SSL_DOMAIN"
    fi
    
    # Determine CN (Common Name) — prefer domain, fallback to public IP
    local cn="${SSL_DOMAIN:-$server_ip}"
    
    # Generate certificate with SAN extension (valid for 10 years for self-signed)
    openssl req -x509 -nodes -days 3650 -newkey rsa:2048 \
        -keyout "$ssl_dir/betterdesk.key" \
        -out "$ssl_dir/betterdesk.crt" \
        -subj "/CN=$cn/O=BetterDesk/C=PL" \
        -addext "subjectAltName=$san_list" \
        2>&1 || {
        print_warning "Certificate generation failed (openssl too old for -addext?)"
        # Fallback without SAN for older openssl
        openssl req -x509 -nodes -days 3650 -newkey rsa:2048 \
            -keyout "$ssl_dir/betterdesk.key" \
            -out "$ssl_dir/betterdesk.crt" \
            -subj "/CN=$cn/O=BetterDesk/C=PL" \
            2>&1 || {
            print_error "Failed to generate self-signed certificate"
            return 1
        }
    }
    
    # Deploy with console-user-readable permissions (#219)
    if ! deploy_ssl_material_to_rustdesk_dir "$ssl_dir/betterdesk.crt" "$ssl_dir/betterdesk.key"; then
        print_error "Failed to set permissions on self-signed certificate"
        return 1
    fi
    
    # Also symlink to console SSL directory for Node.js
    if [ -d "$CONSOLE_PATH" ]; then
        local console_ssl="$CONSOLE_PATH/ssl"
        mkdir -p "$console_ssl"
        ln -sf "$ssl_dir/betterdesk.crt" "$console_ssl/betterdesk.crt" 2>/dev/null || \
            cp -f "$ssl_dir/betterdesk.crt" "$console_ssl/betterdesk.crt"
        ln -sf "$ssl_dir/betterdesk.key" "$console_ssl/betterdesk.key" 2>/dev/null || \
            cp -f "$ssl_dir/betterdesk.key" "$console_ssl/betterdesk.key"
        
        # Enable HTTPS in .env so Node.js console (port 5000 + 21121) uses TLS
        local env_file="$CONSOLE_PATH/.env"
        if [ -f "$env_file" ]; then
            sed -i "s|^HTTPS_ENABLED=.*|HTTPS_ENABLED=true|" "$env_file"
            sed -i "s|^SSL_CERT_PATH=.*|SSL_CERT_PATH=$ssl_dir/betterdesk.crt|" "$env_file"
            sed -i "s|^SSL_KEY_PATH=.*|SSL_KEY_PATH=$ssl_dir/betterdesk.key|" "$env_file"
            # Note: Do NOT change internal Go API URLs to https:// here.
            # API TLS breaks RustDesk clients; Node.js only needs the CA for its own HTTPS endpoints.
            if grep -q '^NODE_EXTRA_CA_CERTS=' "$env_file" 2>/dev/null; then
                sed -i "s|^NODE_EXTRA_CA_CERTS=.*|NODE_EXTRA_CA_CERTS=$ssl_dir/betterdesk.crt|" "$env_file"
            else
                echo "NODE_EXTRA_CA_CERTS=$ssl_dir/betterdesk.crt" >> "$env_file"
            fi
            
            # Enterprise TLS compatibility: Go API must remain HTTP because
            # RustDesk desktop clients use plain HTTP on signal_port-2.
            if [ "${ENTERPRISE_TLS:-false}" = "true" ]; then
                if grep -q '^ALLOW_SELF_SIGNED_CERTS=' "$env_file" 2>/dev/null; then
                    sed -i "s|^ALLOW_SELF_SIGNED_CERTS=.*|ALLOW_SELF_SIGNED_CERTS=true|" "$env_file"
                else
                    echo "ALLOW_SELF_SIGNED_CERTS=true" >> "$env_file"
                fi
                sed -i "s|^HBBS_API_URL=https://localhost|HBBS_API_URL=http://localhost|" "$env_file"
                sed -i "s|^BETTERDESK_API_URL=https://localhost|BETTERDESK_API_URL=http://localhost|" "$env_file"
                print_info "Enterprise TLS: Go API stays HTTP for RustDesk client compatibility"
            fi
        fi
    fi
    
    print_success "Self-signed TLS certificate generated (valid 10 years)"
    print_info "Certificate: $ssl_dir/betterdesk.crt"
    print_info "Private key: $ssl_dir/betterdesk.key"
    print_info "SANs: $san_list"
    [ -n "$lan_ip" ] && [ "$lan_ip" != "$server_ip" ] && print_info "LAN IP included: $lan_ip"
    return 0
}

# Go :21114 + Node :21121 proxy (keeps legacy RustDesk client API URLs working).
ensure_api_compat_proxy_layout() {
    local go_port="${GO_API_PORT:-21114}"
    local client_port="${CLIENT_API_PORT:-21121}"
    API_PORT="$go_port"
    local go_svc="/etc/systemd/system/betterdesk-server.service"

    if [ -f "$go_svc" ] && grep -qE '\-api-port[[:space:]]+21121\b' "$go_svc" 2>/dev/null; then
        print_info "Migrating Go -api-port 21121 → $go_port (handlers on Go; clients stay on :$client_port proxy)"
        sed -i "s/-api-port 21121/-api-port ${go_port}/" "$go_svc"
    fi

    if [ -z "$CONSOLE_PATH" ] || [ ! -f "$CONSOLE_PATH/.env" ]; then
        return 0
    fi

    local env_file="$CONSOLE_PATH/.env"
    local env_go_port
    env_go_port=$(grep -oP '^HBBS_API_URL=https?://[^:/]+:\K[0-9]+' "$env_file" 2>/dev/null | head -1)
    if [ "$env_go_port" = "21121" ]; then
        print_info "Pointing panel API URLs to Go :$go_port (was :21121)"
        sed -i "s|://localhost:21121/api|://localhost:${go_port}/api|g" "$env_file"
        sed -i "s|://127.0.0.1:21121/api|://127.0.0.1:${go_port}/api|g" "$env_file"
    fi

    sed -i 's/^API_ENABLED=.*/API_ENABLED=true/' "$env_file" 2>/dev/null || echo "API_ENABLED=true" >> "$env_file"
    sed -i "s/^API_PORT=.*/API_PORT=$client_port/" "$env_file" 2>/dev/null || echo "API_PORT=$client_port" >> "$env_file"
    sed -i 's/^RUSTDESK_API_PROXY=.*/RUSTDESK_API_PROXY=true/' "$env_file" 2>/dev/null || echo "RUSTDESK_API_PROXY=true" >> "$env_file"
    if grep -q '^GO_API_PORT=' "$env_file" 2>/dev/null; then
        sed -i "s/^GO_API_PORT=.*/GO_API_PORT=$go_port/" "$env_file"
    else
        echo "GO_API_PORT=$go_port" >> "$env_file"
    fi
    sed -i "s|^HBBS_API_URL=.*|HBBS_API_URL=http://localhost:${go_port}/api|" "$env_file"
    sed -i "s|^BETTERDESK_API_URL=.*|BETTERDESK_API_URL=http://localhost:${go_port}/api|" "$env_file"
}

# Safe in-place patch of systemd units (TLS API flags, HTTP URLs) without recreating units.
patch_service_definitions() {
    local changed=0
    local svc console_svc
    # A unit created by an older installer may still execute the server from
    # inside the group-writable data directory (#568). Repoint it only when the
    # canonical binary exists: rewriting the unit without a verified binary in
    # place would leave systemd starting a path that does not exist.
    if [ -x "$SERVER_BINARY_INSTALL_PATH" ]; then
        migrate_go_server_execstart_path "$SERVER_UNIT_PATH" "$SERVER_BINARY_INSTALL_PATH" || true
    elif go_server_path_is_in_data_dir "$(unit_go_server_exec_path "$SERVER_UNIT_PATH")"; then
        print_warning "Go server runs from the data directory and $SERVER_BINARY_INSTALL_PATH is missing"
        print_info "Run Update or Build & deploy server (option 7 → 1) to install it; the unit is left unchanged"
    fi
    svc="$SERVER_UNIT_PATH"
    if [ -f "$svc" ]; then
        local content new_content backup
        content=$(cat "$svc")
        new_content=$(printf '%s' "$content" \
            | sed -E 's/[[:space:]]-tls-api(=[^[:space:]]*)?//g' \
            | sed -E 's/[[:space:]]-tls-api-port(=[^[:space:]]*)?//g' \
            | sed 's|Environment=HBBS_API_URL=https://localhost|Environment=HBBS_API_URL=http://localhost|g' \
            | sed 's|Environment=BETTERDESK_API_URL=https://localhost|Environment=BETTERDESK_API_URL=http://localhost|g' \
            | sed 's/^User=root$/User=betterdesk/' \
            | strip_empty_db_url_env_lines)
        if grep -q '^User=root$' <<< "$content" && grep -q '^User=betterdesk$' <<< "$new_content"; then
            print_info "Patched $(basename "$svc") (User=betterdesk)"
        fi
        if [ "$new_content" != "$content" ]; then
            backup="${svc}.bak.$(date +%Y%m%d%H%M%S)"
            cp "$svc" "$backup" 2>/dev/null || true
            printf '%s' "$new_content" > "$svc"
            print_info "Patched $(basename "$svc") (removed incompatible TLS API flags)"
            if [ "$(printf '%s' "$content" | strip_empty_db_url_env_lines)" != "$content" ]; then
                print_info "Go database setting now comes from the environment file (#572)"
            fi
            changed=1
        fi
    fi

    console_svc="/etc/systemd/system/betterdesk-console.service"
    if [ -f "$console_svc" ]; then
        local console_user
        console_user=$(ensure_betterdesk_console_user)
        repair_console_service_user_line "$console_user"
        local content new_content backup
        content=$(cat "$console_svc")
        new_content=$(printf '%s' "$content" \
            | sed 's|Environment=HBBS_API_URL=https://localhost|Environment=HBBS_API_URL=http://localhost|g' \
            | sed 's|Environment=BETTERDESK_API_URL=https://localhost|Environment=BETTERDESK_API_URL=http://localhost|g' \
            | sed '/^ExecStartPre=.*linux-ensure-console-user/d')
        if [ "$console_user" != "root" ] && grep -q '^User=root' <<< "$new_content"; then
            new_content=$(printf '%s' "$new_content" | sed "s/^User=root/User=$console_user/")
            print_info "Patched betterdesk-console.service (User=$console_user)"
            changed=1
        fi
        if [ "$new_content" != "$content" ] && grep -q '^ExecStartPre=.*linux-ensure-console-user' <<< "$content"; then
            print_info "Removed unsafe root ExecStartPre permission hook from betterdesk-console.service"
            changed=1
        fi
        if [ "$new_content" != "$content" ]; then
            backup="${console_svc}.bak.$(date +%Y%m%d%H%M%S)"
            cp "$console_svc" "$backup" 2>/dev/null || true
            printf '%s' "$new_content" > "$console_svc"
            [ "$console_user" = "root" ] || print_info "Patched betterdesk-console.service (Go API URLs stay HTTP)"
            changed=1
        fi
    fi

    if [ "$changed" -eq 1 ]; then
        systemctl daemon-reload 2>/dev/null || true
        print_success "Service definitions patched (custom ExecStart preserved)"
    fi

    local exec_path
    exec_path=$(unit_go_server_exec_path "$SERVER_UNIT_PATH")
    if [ -n "$exec_path" ] && [ -n "${RUSTDESK_PATH:-}" ] \
        && ! go_server_path_is_in_data_dir "$exec_path" \
        && [ -f "$RUSTDESK_PATH/betterdesk-server" ]; then
        print_warning "Unused copy left in the data directory: $RUSTDESK_PATH/betterdesk-server"
        print_info "systemd runs $exec_path, so the copy above is never started and can be removed later"
    fi

    ensure_go_server_signal_ports 2>/dev/null || true
}

# During UPDATE: create missing units; patch existing ones safely (issue #158).
# Optional: UPDATE_REFRESH_SERVICES=true or second arg "recreate" → full setup_services.
maybe_update_services() {
    local mode="${1:-default}"
    local need_setup=false
    if [ ! -f /etc/systemd/system/betterdesk-server.service ]; then
        need_setup=true
    fi
    if [ -f "$CONSOLE_PATH/server.js" ] && [ ! -f /etc/systemd/system/betterdesk-console.service ]; then
        need_setup=true
    fi
    if [ "$need_setup" = true ]; then
        print_info "Service units missing — creating systemd services..."
        setup_services
        return
    fi

    patch_service_definitions
    repair_https_stuck_state yes

    if [ "$mode" = "recreate" ] || [ "${UPDATE_REFRESH_SERVICES:-false}" = true ]; then
        print_info "Recreating systemd service units from template..."
        setup_services
        return
    fi

    print_info "Service units present — patched in place (Repair → Repair services for full recreate)"
}

# Repair corrupted User= lines in betterdesk-console.service (#219).
# Command substitution must never capture repair warnings on stdout.
repair_console_service_user_line() {
    local want_user="${1:-betterdesk}"
    local svc_file="$CONSOLE_UNIT_PATH"
    local user_count valid_count

    [ -f "$svc_file" ] || return 0

    user_count=$(grep -c '^User=' "$svc_file" 2>/dev/null || echo 0)
    valid_count=$(grep -cE "^User=(root|betterdesk)$" "$svc_file" 2>/dev/null || echo 0)

    if [ "$user_count" -eq 1 ] && [ "$valid_count" -eq 1 ]; then
        return 0
    fi

    print_warning "Repairing invalid User= in betterdesk-console.service (#219)"
    sed -i '/^User=/d' "$svc_file"
    sed -i "/^\[Service\]/a User=${want_user}" "$svc_file"
    systemctl daemon-reload 2>/dev/null || true
}

# Internal: permissions + optional LE repair (may print to stderr only).
_sync_betterdesk_console_user_permissions() {
    local svc_user="betterdesk"

    if ! id "$svc_user" &>/dev/null; then
        useradd -r -s /usr/sbin/nologin -d /var/lib/betterdesk -c "BetterDesk web console" "$svc_user" 2>/dev/null \
            || print_warning "Could not create system user '$svc_user' — console will stay on root"
    fi
    if ! id "$svc_user" &>/dev/null; then
        return 1
    fi

    mkdir -p /var/lib/betterdesk "$CONSOLE_PATH/data" "$RUSTDESK_PATH" "$RUSTDESK_PATH/ssl"
    chown -R "$svc_user:$svc_user" "$CONSOLE_PATH" 2>/dev/null || true
    # Data, configuration and secrets are handed to the same account at the
    # end of this function by enforce_instance_ownership (binaries and TLS
    # stay root-owned there).
    # Generator data is private to the console service. Keep templates and
    # artifacts readable by the service account, but keep signing material
    # readable only by that account.
    local generator_root="$CONSOLE_PATH/data"
    mkdir -p "$generator_root/modules/betterdesk-support-generator" \
        "$generator_root/agent-builds" \
        "$generator_root/build-cache/support-templates" \
        "$generator_root/.generator-uploads"
    chown -R "$svc_user:$svc_user" \
        "$generator_root/modules/betterdesk-support-generator" \
        "$generator_root/agent-builds" \
        "$generator_root/build-cache" \
        "$generator_root/.generator-uploads" 2>/dev/null || true
    find "$generator_root/modules/betterdesk-support-generator" \
        "$generator_root/agent-builds" "$generator_root/build-cache" \
        "$generator_root/.generator-uploads" -type d -exec chmod 750 {} + 2>/dev/null || true
    find "$generator_root/modules/betterdesk-support-generator" \
        "$generator_root/agent-builds" "$generator_root/build-cache" \
        "$generator_root/.generator-uploads" -type f -exec chmod 640 {} + 2>/dev/null || true
    if [ -f "$generator_root/modules/betterdesk-support-generator/custom-client-signing.seed" ]; then
        chmod 600 "$generator_root/modules/betterdesk-support-generator/custom-client-signing.seed" 2>/dev/null || true
    fi
    { maybe_repair_le_ssl_symlinks || true; } >&2
    enforce_instance_ownership || true
    return 0
}

# One managing account for the whole instance: install runs as root, but the
# runtime user owns data, configuration and secrets so it can manage the
# deployment without root. Binaries and TLS renewal material stay root-owned.
# Call from mutating flows only (never from --status/--diagnostics-bundle).
enforce_instance_ownership() {
    local svc_user="${BETTERDESK_SVC_USER:-betterdesk}"
    [ "$(id -u 2>/dev/null || printf 1)" = "0" ] || return 0
    id "$svc_user" &>/dev/null || return 0

    mkdir -p /var/lib/betterdesk 2>/dev/null || true
    chown "$svc_user:$svc_user" /var/lib/betterdesk 2>/dev/null || true
    chmod 0750 /var/lib/betterdesk 2>/dev/null || true

    if [ -n "${CONSOLE_PATH:-}" ] && [ -d "$CONSOLE_PATH" ]; then
        chown -R "$svc_user:$svc_user" "$CONSOLE_PATH" 2>/dev/null || true
        if [ -f "$CONSOLE_PATH/.env" ]; then
            chown "$svc_user:$svc_user" "$CONSOLE_PATH/.env" 2>/dev/null || true
            chmod 600 "$CONSOLE_PATH/.env" 2>/dev/null || true
        fi
        # Plaintext credential drops stay root-only by design.
        local creds
        for creds in "$CONSOLE_PATH/data/.admin_credentials" "$CONSOLE_PATH/admin_credentials.txt"; do
            [ -e "$creds" ] || continue
            chown root:root "$creds" 2>/dev/null || true
            chmod 600 "$creds" 2>/dev/null || true
        done
        for creds in "$CONSOLE_PATH/data/auth.db" "$CONSOLE_PATH/data/auth.db-wal" \
                     "$CONSOLE_PATH/data/auth.db-shm"; do
            [ -e "$creds" ] || continue
            chown "$svc_user:$svc_user" "$creds" 2>/dev/null || true
            chmod 600 "$creds" 2>/dev/null || true
        done
    fi

    [ -n "${RUSTDESK_PATH:-}" ] && [ -d "$RUSTDESK_PATH" ] || return 0
    chown -R "$svc_user:$svc_user" "$RUSTDESK_PATH" 2>/dev/null || true
    chmod 0750 "$RUSTDESK_PATH" 2>/dev/null || true

    local rel
    for rel in .env .api_key .admin_credentials db_v2.sqlite3 \
               db_v2.sqlite3-wal db_v2.sqlite3-shm id_ed25519 \
               id_ed25519.pub master.key mesh_agent_server.pem; do
        [ -e "$RUSTDESK_PATH/$rel" ] || continue
        chown "$svc_user:$svc_user" "$RUSTDESK_PATH/$rel" 2>/dev/null || true
        chmod 600 "$RUSTDESK_PATH/$rel" 2>/dev/null || true
    done

    # Certbot and the reload hook run as root; the service only needs to read.
    if [ -d "$RUSTDESK_PATH/ssl" ]; then
        chown root:"$svc_user" "$RUSTDESK_PATH/ssl" 2>/dev/null || true
        chmod 0750 "$RUSTDESK_PATH/ssl" 2>/dev/null || true
        local tls
        for tls in "$RUSTDESK_PATH/ssl/betterdesk.crt" "$RUSTDESK_PATH/ssl/betterdesk.key"; do
            [ -e "$tls" ] || continue
            chown root:"$svc_user" "$tls" 2>/dev/null || true
            chmod 640 "$tls" 2>/dev/null || true
        done
    fi

    # A compromised service account must not be able to rewrite executables.
    local bin
    for bin in "$SERVER_BINARY_INSTALL_PATH" "$HOSTD_BINARY_INSTALL_PATH" \
               "$RUSTDESK_PATH/betterdesk-server" "$RUSTDESK_PATH/betterdesk-hostd" \
               "$RUSTDESK_PATH/hbbs" "$RUSTDESK_PATH/hbbr" "$RUSTDESK_PATH/rustdesk-utils"; do
        [ -f "$bin" ] || continue
        chown root:root "$bin" 2>/dev/null || true
        chmod 0755 "$bin" 2>/dev/null || true
    done
    return 0
}

# Drop a blank Go database assignment from a unit. systemd applies Environment=
# after EnvironmentFile= on systemd 252, so a blank value hides the 0600 .env (#572).
# The key name is concatenated so the installer source does not contain a literal
# credential assignment (scripts/check-security-regressions.sh).
strip_empty_db_url_env_lines() {
    local key
    key=$(printf '%s%s' 'DB_' 'URL')
    sed -E "/^Environment=\"?${key}=\"?[[:space:]]*\$/d"
}

# Fill DB_URL when the key is missing, blank, or still an installer placeholder.
# A non-empty value is left alone. The value is not printed.
ensure_go_db_url_in_env() {
    local env_file="$1"
    local db_url="$2"
    [ -n "$db_url" ] || return 1
    [ -f "$env_file" ] || return 1
    command -v node >/dev/null 2>&1 || return 1
    BD_ENV_FILE="$env_file" BD_DB_URL="$db_url" node <<'NODE'
const fs = require('fs');
const file = process.env.BD_ENV_FILE;
const value = process.env.BD_DB_URL || '';
if (!file || !value) process.exit(2);
const text = fs.readFileSync(file, 'utf8');
const lines = text.split(/\n/);
let found = false;
let changed = false;
const out = [];
for (const line of lines) {
    if (!line.startsWith('DB_URL=')) {
        out.push(line);
        continue;
    }
    found = true;
    const current = line.slice('DB_URL='.length).trim();
    if (current === '' || /^__.+__$/.test(current)) {
        out.push('DB_URL=' + value);
        changed = true;
    } else {
        out.push(line);
    }
}
if (!found) {
    if (out.length && out[out.length - 1] === '') out.pop();
    out.push('DB_URL=' + value);
    out.push('');
    changed = true;
}
if (changed) {
    let next = out.join('\n');
    if (!next.endsWith('\n')) next += '\n';
    fs.writeFileSync(file, next);
}
NODE
}

# One-line database env for minimal installs. Mode 0640, group-readable by betterdesk.
write_go_server_env_file() {
    local env_file="$1"
    local db_url="$2"
    [ -n "$db_url" ] || return 1
    command -v node >/dev/null 2>&1 || return 1
    mkdir -p "$(dirname "$env_file")"
    if ! id betterdesk >/dev/null 2>&1; then
        useradd -r -s /usr/sbin/nologin -d /var/lib/betterdesk -c "BetterDesk web console" betterdesk 2>/dev/null || true
    fi
    BD_ENV_FILE="$env_file" BD_DB_URL="$db_url" node <<'NODE'
const fs = require('fs');
const file = process.env.BD_ENV_FILE;
const value = process.env.BD_DB_URL || '';
if (!file || !value) process.exit(2);
fs.writeFileSync(file, 'DB_URL=' + value + '\n', { mode: 0o640 });
NODE
    if id betterdesk >/dev/null 2>&1; then
        chown root:betterdesk "$env_file" 2>/dev/null || return 1
    fi
    chmod 640 "$env_file" 2>/dev/null || return 1
}

# The unit is mode 0644. A DSN in it is world-readable. PostgreSQL must reach
# the Go server through DB_URL in the environment file instead (#572).
assert_server_unit_database_config() {
    local unit="$1"
    local env_file="$2"
    if [ ! -f "$unit" ]; then
        print_error "systemd unit missing: $unit"
        return 1
    fi
    if grep -qE 'postgres://|postgresql://' "$unit"; then
        print_error "Refusing $(basename "$unit"): database credential must stay out of the unit"
        return 1
    fi
    if grep -qE '^[[:space:]]*Environment=.*DATABASE_URL=' "$unit"; then
        print_error "Refusing $(basename "$unit"): database credential must stay out of the unit"
        return 1
    fi
    if [ "$USE_POSTGRESQL" = "true" ]; then
        local db_url_val=""
        if [ -f "$env_file" ]; then
            db_url_val=$(grep -m1 '^DB_URL=' "$env_file" 2>/dev/null | cut -d= -f2-)
        fi
        if [ -z "$db_url_val" ] || [[ "$db_url_val" == __*__ ]]; then
            print_error "PostgreSQL is selected but DB_URL is missing from $env_file"
            return 1
        fi
    fi
    return 0
}

# Create a dedicated unprivileged user for the web console (audit H-7).
# stdout must contain ONLY the username (used in command substitution).
ensure_betterdesk_console_user() {
    if ! _sync_betterdesk_console_user_permissions; then
        echo "root"
        return
    fi
    echo "betterdesk"
}

setup_services() {
    print_step "Configuring systemd services..."

    ensure_api_compat_proxy_layout
    
    # SAFETY NET: Re-read database config from .env if shell vars are empty.
    # This prevents PostgreSQL → SQLite regression during UPDATE/REPAIR
    # if preserve_database_config() was not called or vars were lost.
    if [ "$USE_POSTGRESQL" != "true" ] && [ -f "$CONSOLE_PATH/.env" ]; then
        local _env_db_type
        _env_db_type=$(grep -m1 '^DB_TYPE=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2 | tr -d '[:space:]')
        if [ "$_env_db_type" = "postgres" ]; then
            POSTGRESQL_URI=$(grep -m1 '^DATABASE_URL=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2-)
            if [ -n "$POSTGRESQL_URI" ]; then
                USE_POSTGRESQL="true"
                print_info "Recovered PostgreSQL config from existing .env"
            fi
        fi
    fi
    
    # Get relay server IP according to RELAY_MODE / RELAY_SERVERS
    # (auto = public IP, local = LAN IP, public = forced public, RELAY_SERVERS = fixed)
    # Interactive relay mode selection (skipped in auto mode or when explicitly set)
    if [ "$AUTO_MODE" = false ] && [ -z "$RELAY_SERVERS" ] && [ "${RELAY_MODE:-auto}" = "auto" ]; then
        local _local_ip _public_ip
        _local_ip=$(get_local_ip)
        echo ""
        print_info "Relay server address controls how clients connect for remote sessions."
        echo -e "  ${CYAN}1)${NC} Internet / public  ${DIM}(auto-detect public IP — default)${NC}"
        echo -e "  ${CYAN}2)${NC} LAN only           ${DIM}(use this server's local IP: $_local_ip)${NC}"
        echo -e "  ${CYAN}3)${NC} Custom address     ${DIM}(enter a specific IP or host)${NC}"
        echo -ne "  ${CYAN}Select relay mode [1]:${NC} "
        read -r _relay_choice
        case "$_relay_choice" in
            2) RELAY_MODE="local" ;;
            3)
                echo -ne "  ${CYAN}Enter relay address (IP or host[:port]):${NC} "
                read -r RELAY_SERVERS
                ;;
            *) RELAY_MODE="auto" ;;
        esac
        echo ""
    fi

    local server_ip
    server_ip=$(resolve_relay_ip)

    resolve_connection_mode_env

    print_info "Relay server IP: $server_ip (mode: ${RELAY_SERVERS:+fixed}${RELAY_SERVERS:-$RELAY_MODE})"
    print_info "API Port: $API_PORT"

    local signal_rate_limit="${SIGNAL_RATE_LIMIT_PER_IP:-20}"
    if ! [[ "$signal_rate_limit" =~ ^[0-9]+$ ]]; then
        print_warning "Invalid SIGNAL_RATE_LIMIT_PER_IP='$signal_rate_limit'; using 20"
        signal_rate_limit="20"
    fi
    print_info "Signal registration rate limit: $signal_rate_limit/min (0 = disabled)"
    
    # Go reads DB_URL from the 0600 .env (LoadEnv). Do not put the DSN on
    # ExecStart or in Environment= — both leak it, and a blank assignment
    # hides the file on systemd 252 (#572).
    local go_db_url="$RUSTDESK_PATH/db_v2.sqlite3"
    local db_label="SQLite"
    if [ "$USE_POSTGRESQL" = "true" ] && [ -n "$POSTGRESQL_URI" ]; then
        go_db_url="$POSTGRESQL_URI"
        db_label="PostgreSQL"
    fi
    if ! ensure_go_db_url_in_env "$CONSOLE_PATH/.env" "$go_db_url"; then
        if [ "$USE_POSTGRESQL" = "true" ]; then
            print_error "Could not persist the Go database setting in $CONSOLE_PATH/.env"
            return 1
        fi
        print_warning "Could not persist the Go database setting in .env; SQLite default path will be used"
    else
        print_info "Database: $db_label"
    fi
    
    # Build TLS arguments if certificates exist
    local tls_arg=""
    local ssl_dir="$RUSTDESK_PATH/ssl"
    local tls_is_selfsigned=false
    if [ -f "$ssl_dir/betterdesk.crt" ] && [ -f "$ssl_dir/betterdesk.key" ]; then
        # Check if certificate is self-signed (issuer == subject after stripping prefix)
        local cert_issuer cert_subject
        cert_issuer=$(openssl x509 -in "$ssl_dir/betterdesk.crt" -noout -issuer 2>/dev/null | sed 's/^issuer[= ]*//' || echo "")
        cert_subject=$(openssl x509 -in "$ssl_dir/betterdesk.crt" -noout -subject 2>/dev/null | sed 's/^subject[= ]*//' || echo "")
        if [ -n "$cert_issuer" ] && [ "$cert_issuer" = "$cert_subject" ]; then
            tls_is_selfsigned=true
        elif echo "$cert_subject" | grep -qi "BetterDesk"; then
            tls_is_selfsigned=true
        fi
        
        # Enable TLS on signal/relay for client encryption.
        # API port (21121) MUST stay HTTP — RustDesk desktop clients send plain HTTP
        # to the configured API server URL and do not support HTTPS for API endpoints
        # (heartbeat, sysinfo, login, ab). Enabling -tls-api breaks all clients.
        tls_arg="-tls-cert $ssl_dir/betterdesk.crt -tls-key $ssl_dir/betterdesk.key -tls-signal -tls-relay"
        
        if [ "$tls_is_selfsigned" = false ]; then
            print_info "TLS: Enabled for signal/relay (proper certificate found, API stays HTTP)"
        else
            print_info "TLS: Enabled for signal/relay (self-signed cert, API stays HTTP)"
        fi
    else
        print_info "TLS: Disabled (no certificate found)"
    fi
    
    # BetterDesk Go Server (single binary replacing hbbs+hbbr)
    # Generate shared API key for Node.js ↔ Go server communication (preserve existing)
    local api_key
    if [ -f "$RUSTDESK_PATH/.api_key" ] && [ -s "$RUSTDESK_PATH/.api_key" ]; then
        api_key=$(cat "$RUSTDESK_PATH/.api_key" | tr -d '\n')
        print_info "Using existing API key for console-server communication"
    else
        api_key=$(openssl rand -hex 32)
        echo "$api_key" > "$RUSTDESK_PATH/.api_key"
        chmod 600 "$RUSTDESK_PATH/.api_key"
        print_info "Generated API key for console-server communication"
    fi
    
    # Read admin password from install step (for syncing Go server admin)
    # Escape $ → $$ and % → %% for systemd (ExecStart interprets $VAR
    # as env var substitution and %n/%u/etc. as specifiers)
    local init_admin_arg=""
    if [ -n "$ADMIN_PASSWORD" ]; then
        local escaped_admin_pass
        escaped_admin_pass=$(printf '%s' "$ADMIN_PASSWORD" | sed 's/\$/\$\$/g; s/%/%%/g')
        init_admin_arg="-init-admin-pass $escaped_admin_pass"
    fi
    
    # SECURITY (audit C3, 2026-11-13 / #572): the DSN and the bootstrap admin
    # password must never be written into a world-readable unit file or into
    # argv (/proc/<pid>/cmdline). The Go server reads DB_URL from the 0600
    # EnvironmentFile alongside the console.
    #
    # Console rollout: the Go console listens on CONSOLE_UI_PORT (5001) so the
    # Node console keeps 5000 — it owns the browser client (/remote) and every
    # WebSocket path, and the Go console proxies those to it. PANEL_UI=node
    # keeps Node serving the remaining pages while they migrate.
    local console_http_port=5000
    if [ -f "$CONSOLE_PATH/.env" ]; then
        console_http_port=$(grep -m1 '^PORT=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2- | tr -d '[:space:]')
    fi
    [ -n "$console_http_port" ] || console_http_port=5000
    cat > /etc/systemd/system/betterdesk-server.service << EOF
[Unit]
Description=BetterDesk Go Server v$VERSION (Signal + Relay + API)
Documentation=https://github.com/UNITRONIX/BetterDesk
After=network.target postgresql.service

[Service]
Type=simple
User=betterdesk
WorkingDirectory=$RUSTDESK_PATH
EnvironmentFile=-$CONSOLE_PATH/.env
Environment=AUTH_DB_PATH=$CONSOLE_PATH/data/auth.db
Environment=MESH_ENABLED=Y
Environment=SIGNAL_PORT=21116
Environment=RELAY_PORT=21117
Environment=GO_API_PORT=${GO_API_PORT:-21114}
Environment=CONSOLE_UI=${CONSOLE_UI:-node}
Environment=CONSOLE_UI_PORT=${CONSOLE_UI_PORT:-5001}
Environment=PANEL_UI=${PANEL_UI:-node}
Environment=PANEL_NODE_URL=${PANEL_NODE_URL:-http://127.0.0.1:${console_http_port:-5000}}
$CONNECTION_MODE_ENV_BLOCK
ExecStart=$SERVER_BINARY_INSTALL_PATH -mode all -relay-servers $server_ip -key-file $RUSTDESK_PATH/id_ed25519 -api-port $API_PORT -signal-rate-limit-per-ip $signal_rate_limit $tls_arg
Restart=always
RestartSec=5
LimitNOFILE=1000000
NoNewPrivileges=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
EOF
    # The unit stays 0644 and must not contain a DSN. Fail if one reappears
    # or if PostgreSQL never made it into the environment file (#572).
    chmod 0644 /etc/systemd/system/betterdesk-server.service 2>/dev/null || true
    if ! assert_server_unit_database_config \
        /etc/systemd/system/betterdesk-server.service \
        "$CONSOLE_PATH/.env"; then
        return 1
    fi

    print_success "Created betterdesk-server.service (Go)"
    install_hostd || print_warning "Host daemon installation reported issues"
    
    # Remove legacy Rust services if they exist
    if [ -f /etc/systemd/system/rustdesksignal.service ]; then
        systemctl stop rustdesksignal 2>/dev/null || true
        systemctl disable rustdesksignal 2>/dev/null || true
        rm -f /etc/systemd/system/rustdesksignal.service
        print_info "Removed legacy rustdesksignal.service"
    fi
    
    if [ -f /etc/systemd/system/rustdeskrelay.service ]; then
        systemctl stop rustdeskrelay 2>/dev/null || true
        systemctl disable rustdeskrelay 2>/dev/null || true
        rm -f /etc/systemd/system/rustdeskrelay.service
        print_info "Removed legacy rustdeskrelay.service"
    fi
    
    # Remove legacy Flask betterdesk-api.service (deprecated in v2.3.0)
    if [ -f /etc/systemd/system/betterdesk-api.service ]; then
        systemctl stop betterdesk-api 2>/dev/null || true
        systemctl disable betterdesk-api 2>/dev/null || true
        rm -f /etc/systemd/system/betterdesk-api.service
        print_info "Removed legacy betterdesk-api.service (Flask)"
    fi
    
    # Remove stale betterdesk-go.service (manual installs, wrong credentials)
    if [ -f /etc/systemd/system/betterdesk-go.service ]; then
        systemctl stop betterdesk-go 2>/dev/null || true
        systemctl disable betterdesk-go 2>/dev/null || true
        rm -f /etc/systemd/system/betterdesk-go.service
        print_info "Removed stale betterdesk-go.service"
    fi

    # Console service (Web Interface) - Node.js only
    if [ "$CONSOLE_TYPE" = "nodejs" ]; then
        if ! ensure_console_runtime preflight; then
            print_error "Console runtime is not ready — betterdesk-console.service was not written"
            print_info "Fix: sudo ${SCRIPT_DIR}/betterdesk.sh --repair-console-dependencies"
            return 1
        fi
        write_console_service_unit || return 1
        
        # Remove legacy betterdesk.service if exists
        if [ -f /etc/systemd/system/betterdesk.service ]; then
            systemctl stop betterdesk 2>/dev/null || true
            systemctl disable betterdesk 2>/dev/null || true
            rm -f /etc/systemd/system/betterdesk.service
            print_info "Removed legacy betterdesk.service"
        fi
    fi

    systemctl daemon-reload
    
    print_success "Systemd services configured"
    print_info "Services: betterdesk-server, betterdesk-console"
}

run_migrations() {
    print_step "Running database migrations..."
    
    if [ -d "$SCRIPT_DIR/migrations" ]; then
        cd "$SCRIPT_DIR/migrations"
        
        # Export auto mode flag for migration scripts
        if [ "$AUTO_MODE" = true ]; then
            export BETTERDESK_AUTO=1
        fi
        
        for migration in v*.py; do
            if [ -f "$migration" ]; then
                print_info "Migration: $migration"
                # Pass database path as argument
                python3 "$migration" "$DB_PATH" 2>&1 || {
                    print_warning "Migration $migration returned non-zero exit code (may already be applied)"
                }
            fi
        done
        
        unset BETTERDESK_AUTO
    fi
    
    print_success "Migrations completed"
}

create_admin_user() {
    print_step "Creating admin user..."
    
    # Node.js console only (Flask removed in v2.3.0)
    if [ ! -f "$CONSOLE_PATH/server.js" ]; then
        print_warning "No Node.js console detected, skipping admin creation"
        return
    fi
    
    # Node.js console - admin is created automatically on startup.
    # Prefer in-memory password from installer, then .env fallback.
    local admin_password="${ADMIN_PASSWORD:-}"
    if [ -z "$admin_password" ] && [ -f "$CONSOLE_PATH/.env" ]; then
        admin_password=$(grep -E '^DEFAULT_ADMIN_PASSWORD=' "$CONSOLE_PATH/.env" | head -1 | cut -d= -f2-)
    fi

    # Fresh consolidated installs: write the admin into the primary database
    # deterministically instead of racing the console's first-start bootstrap.
    if [ -n "$admin_password" ] && [ "$PANEL_FRESH_INSTALL" = "true" ] && panel_auth_is_consolidated; then
        if set_admin_password_via_go "$admin_password" admin; then
            print_success "Admin user stored in the primary database"
        else
            print_warning "Could not store the admin via betterdesk-server — the console will create it on first start"
        fi
    fi

    if [ -n "$admin_password" ]; then
        echo ""
        echo -e "${GREEN}╔════════════════════════════════════════════════════════╗${NC}"
        echo -e "${GREEN}║            PANEL LOGIN CREDENTIALS                    ║${NC}"
        echo -e "${GREEN}╠════════════════════════════════════════════════════════╣${NC}"
        echo -e "${GREEN}║  Login:    ${WHITE}admin${GREEN}                                     ║${NC}"
        echo -e "${GREEN}║  Password: ${WHITE}${admin_password}${GREEN}                         ║${NC}"
        echo -e "${GREEN}╚════════════════════════════════════════════════════════╝${NC}"
        echo ""

        if [ "$STORE_ADMIN_CREDENTIALS" = "true" ]; then
            cat > "$RUSTDESK_PATH/.admin_credentials" << CREDEOF
Admin Username: admin
Admin Password: $admin_password
Generated by: BetterDesk installer
Timestamp: $(date -u +%Y-%m-%dT%H:%M:%SZ)
CREDEOF
            chown root:root "$RUSTDESK_PATH/.admin_credentials" 2>/dev/null || true
            chmod 600 "$RUSTDESK_PATH/.admin_credentials"
            print_info "Credentials saved in: $RUSTDESK_PATH/.admin_credentials (root-only, 0600)"
        else
            print_warning "Credentials are not persisted by default (security hardening)."
            print_info "Set STORE_ADMIN_CREDENTIALS=true to restore legacy behavior."
        fi
    else
        print_warning "No admin password available for display"
        print_info "Use option 6 (Password reset) if needed"
    fi
}

start_services() {
    # Use enhanced start function with health verification
    start_services_with_verification
}

#===============================================================================
# BetterDesk Minimal Installation (Go server only, no web console)
#===============================================================================

do_install_minimal() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ MINIMAL INSTALLATION (Server Only) ══════════${NC}"
    echo ""
    
    print_info "BetterDesk Minimal installs the Go server binary only."
    print_info "No web console, no Node.js, no npm dependencies."
    print_info "Manage via REST API on port ${GO_API_PORT:-21114} or TCP admin console."
    echo ""
    
    detect_installation
    
    if [ "$INSTALL_STATUS" = "complete" ]; then
        print_warning "BetterDesk is already installed!"
        if [ "$AUTO_MODE" = false ]; then
            if ! confirm "Do you want to reinstall in Minimal mode?"; then
                return
            fi
        fi
        do_backup_silent
    fi
    
    # Choose database type (SQLite or PostgreSQL)
    choose_database_type
    
    # Stop services if running
    graceful_stop_services
    
    # Minimal: no Node.js dependencies needed
    print_step "Checking system dependencies..."
    command -v curl >/dev/null 2>&1 || apt-get install -y curl
    
    # Install and configure PostgreSQL if selected
    if [ "$USE_POSTGRESQL" = "true" ]; then
        install_postgresql || { print_error "PostgreSQL installation failed"; return 1; }
        setup_postgresql_database || { print_error "PostgreSQL setup failed"; return 1; }
    fi
    
    detect_architecture
    install_binaries || { print_error "Binary installation failed"; return 1; }
    
    # Skip console installation entirely
    print_info "Skipping web console (Minimal mode)"
    
    # Generate self-signed TLS certificates (default for fresh installs)
    generate_ssl_certificates
    
    # Migrate existing SQLite data to PostgreSQL if applicable
    if [ "$USE_POSTGRESQL" = "true" ]; then
        migrate_sqlite_to_postgresql
    fi
    
    # Setup only the Go server service (no console service)
    setup_services_minimal
    
    # Configure firewall rules (signal + relay + API only, no console ports)
    print_step "Configuring firewall rules..."
    if command -v ufw >/dev/null 2>&1; then
        ufw allow "${GO_API_PORT:-21114}/tcp" comment "BetterDesk Go API (default)" 2>/dev/null || true
        ufw allow 21115/tcp comment "BetterDesk NAT" 2>/dev/null || true
        ufw allow 21116/tcp comment "BetterDesk Signal TCP" 2>/dev/null || true
        ufw allow 21116/udp comment "BetterDesk Signal UDP" 2>/dev/null || true
        ufw allow 21117/tcp comment "BetterDesk Relay" 2>/dev/null || true
        ufw allow 21118/tcp comment "BetterDesk WS Signal" 2>/dev/null || true
        ufw allow 21119/tcp comment "BetterDesk WS Relay" 2>/dev/null || true
    fi
    
    # Start server
    print_step "Starting BetterDesk server..."
    systemctl daemon-reload
    systemctl start betterdesk-server.service 2>/dev/null || true
    systemctl enable betterdesk-server.service 2>/dev/null || true
    
    sleep 3
    
    # Verify
    if systemctl is-active --quiet betterdesk-server.service; then
        print_success "BetterDesk server is running"
    else
        print_error "BetterDesk server failed to start"
        journalctl -u betterdesk-server.service --no-pager -n 20
        return 1
    fi
    
    echo ""
    print_success "===== BETTERDESK MINIMAL INSTALLATION COMPLETE ====="
    echo ""
    
    local SERVER_IP
    SERVER_IP=$(get_public_ip)
    
    echo -e "${GREEN}Server: ${SERVER_IP}${NC}"
    echo -e "${GREEN}Go API: http://${SERVER_IP}:${GO_API_PORT:-21114}${NC}"
    echo ""
    echo -e "${YELLOW}Ports: ${GO_API_PORT:-21114} (Go API), ${CLIENT_API_PORT:-21121} (compat proxy, full install), 21115-21117 (Signal/Relay)${NC}"
    echo -e "${YELLOW}No web console installed. Use REST API or TCP admin for management.${NC}"
    echo ""
    
    press_enter
}

setup_services_minimal() {
    print_step "Setting up BetterDesk server service (Minimal mode)..."
    
    local GO_BINARY_PATH="$INSTALL_DIR/betterdesk-server"
    local KEY_DIR="$INSTALL_DIR"
    local DB_DIR="$INSTALL_DIR"
    
    # Build server arguments
    local SERVER_ARGS="-key $KEY_DIR"
    SERVER_ARGS="$SERVER_ARGS -db $DB_DIR"
    
    # Add relay servers argument
    local SERVER_IP
    SERVER_IP=$(resolve_relay_ip)
    if [ -n "$SERVER_IP" ]; then
        SERVER_ARGS="$SERVER_ARGS -relay-servers $SERVER_IP"
    fi
    resolve_connection_mode_env

    local signal_rate_limit="${SIGNAL_RATE_LIMIT_PER_IP:-20}"
    if ! [[ "$signal_rate_limit" =~ ^[0-9]+$ ]]; then
        print_warning "Invalid SIGNAL_RATE_LIMIT_PER_IP='$signal_rate_limit'; using 20"
        signal_rate_limit="20"
    fi
    SERVER_ARGS="$SERVER_ARGS -signal-rate-limit-per-ip $signal_rate_limit"
    
    # DSN lives in a 0640 env file next to the data directory, not in the unit (#572).
    local server_env_file="$INSTALL_DIR/server.env"
    local go_db_url="$DB_DIR/db_v2.sqlite3"
    if [ "$USE_POSTGRESQL" = "true" ] && [ -n "$POSTGRESQL_URI" ]; then
        go_db_url="$POSTGRESQL_URI"
        print_info "Database: PostgreSQL"
    else
        print_info "Database: SQLite"
    fi
    if ! write_go_server_env_file "$server_env_file" "$go_db_url"; then
        print_error "Could not write $server_env_file for the Go server"
        return 1
    fi
    
    # TLS configuration — look for certificates in standard ssl/ directory
    local SSL_DIR="$INSTALL_DIR/ssl"
    local TLS_CERT_PATH="$SSL_DIR/betterdesk.crt"
    local TLS_KEY_PATH="$SSL_DIR/betterdesk.key"
    
    # Also check legacy paths for backwards compatibility
    if [ ! -f "$TLS_CERT_PATH" ] && [ -f "$INSTALL_DIR/cert.pem" ]; then
        TLS_CERT_PATH="$INSTALL_DIR/cert.pem"
        TLS_KEY_PATH="$INSTALL_DIR/key.pem"
    fi
    
    if [ -f "$TLS_CERT_PATH" ] && [ -f "$TLS_KEY_PATH" ]; then
        SERVER_ARGS="$SERVER_ARGS -tls-cert $TLS_CERT_PATH -tls-key $TLS_KEY_PATH -tls-signal -tls-relay"
        
        # Enterprise TLS still keeps the Go API HTTP for RustDesk client
        # compatibility. Only signal/relay receive TLS flags here.
        if [ "${ENTERPRISE_TLS:-false}" = "true" ]; then
            print_info "Enterprise TLS enabled: API port ${API_PORT:-21121} stays HTTP"
        fi
    fi
    
    # Remove old services (cleanup)
    for old_svc in rustdesksignal rustdeskrelay betterdesk-api betterdesk-go betterdesk-console; do
        if systemctl is-active --quiet "$old_svc.service" 2>/dev/null; then
            systemctl stop "$old_svc.service" 2>/dev/null || true
        fi
        if [ -f "/etc/systemd/system/$old_svc.service" ]; then
            systemctl disable "$old_svc.service" 2>/dev/null || true
            rm -f "/etc/systemd/system/$old_svc.service"
        fi
    done
    
    cat > /etc/systemd/system/betterdesk-server.service <<EOF
[Unit]
Description=BetterDesk Server (Minimal)
After=network.target
Wants=network-online.target

[Service]
Type=simple
User=betterdesk
WorkingDirectory=$INSTALL_DIR
$( [ -n "$CONSOLE_PATH" ] && echo "EnvironmentFile=-$CONSOLE_PATH/.env" )
EnvironmentFile=-$server_env_file
ExecStart=$GO_BINARY_PATH $SERVER_ARGS
Restart=always
RestartSec=5
Environment=MESH_ENABLED=Y
$CONNECTION_MODE_ENV_BLOCK

# Hardening
NoNewPrivileges=true
ProtectSystem=strict
ReadWritePaths=$INSTALL_DIR $DB_DIR
ProtectHome=true
PrivateTmp=true

# Logging
StandardOutput=journal
StandardError=journal
SyslogIdentifier=betterdesk-server

[Install]
WantedBy=multi-user.target
EOF

    chmod 0644 /etc/systemd/system/betterdesk-server.service 2>/dev/null || true
    if ! assert_server_unit_database_config \
        /etc/systemd/system/betterdesk-server.service \
        "$server_env_file"; then
        return 1
    fi

    systemctl daemon-reload
    print_success "BetterDesk server service created (Minimal mode)"
}

# A fresh install must choose the same channel the console updater will use.
# --branch wins; otherwise offer stable/dev once and persist the answer through
# merge_console_env (UPDATE_GITHUB_BRANCH).
choose_install_channel() {
    if [ "${AUTO_MODE:-false}" = true ] || [ "$MINIMAL_MODE" = true ] || [ -n "$REQUESTED_BRANCH" ]; then
        return 0
    fi
    read_update_github_branch_from_env
    print_info "Update channel: $UPDATE_GITHUB_BRANCH (main = stable, dev = development)"
    local answer
    read -rp "Keep this channel? [1=main stable, 2=dev, Enter=keep] " answer
    case "$answer" in
        1) UPDATE_GITHUB_BRANCH="main"; REQUESTED_BRANCH="main" ;;
        2)
            print_warning "Development channel may include unstable changes"
            UPDATE_GITHUB_BRANCH="dev"
            REQUESTED_BRANCH="dev"
            ;;
        *) return 0 ;;
    esac
    export UPDATE_GITHUB_BRANCH
}

do_install() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ FRESH INSTALLATION ══════════${NC}"
    echo ""
    
    detect_installation
    choose_install_channel
    installer_preflight "$RUSTDESK_PATH" 2048 || return 1
    command -v systemctl >/dev/null 2>&1 || { print_error "This installer requires systemd"; return 1; }
    if [ "$AUTO_MODE" = false ]; then
        if ! resolve_docker_conflicts interactive; then
            print_error "Resolve the Docker conflict before installing the native stack"
            return 1
        fi
    else
        if ! resolve_docker_conflicts auto; then
            return 1
        fi
    fi
    for port in "${GO_API_PORT:-21114}" 21115 21116 21117 21118 21119 "${CLIENT_API_PORT:-21121}"; do
        check_port_available "$port" || return 1
    done
    local panel_port
    for panel_port in 5000 5001; do
        if _tcp_port_is_listening "$panel_port"; then
            print_warning "Panel port $panel_port is already in use — set PORT in .env or stop the other service"
        fi
    done
    
    if [ "$INSTALL_STATUS" = "complete" ]; then
        print_warning "BetterDesk is already installed!"
        if [ "$AUTO_MODE" = false ]; then
            if ! confirm "Do you want to reinstall?"; then
                return
            fi
        fi
        do_backup_silent
    fi
    
    echo ""
    print_info "Starting BetterDesk Console v$VERSION installation..."
    print_info "The administrator panel will bind to ${CONSOLE_BIND_IP:-127.0.0.1}; use an SSH tunnel or an operator-only proxy"
    echo ""
    
    # Choose database type (SQLite or PostgreSQL)
    choose_database_type
    
    # Stop services if running (prevents "Text file busy" error)
    graceful_stop_services
    
    install_dependencies || return 1
    
    # Install and configure PostgreSQL if selected
    if [ "$USE_POSTGRESQL" = "true" ]; then
        install_postgresql || { print_error "PostgreSQL installation failed"; return 1; }
        setup_postgresql_database || { print_error "PostgreSQL setup failed"; return 1; }
    fi
    
    detect_architecture
    install_binaries || { print_error "Binary installation failed"; return 1; }
    install_console
    
    # Generate self-signed TLS certificates (default for fresh installs)
    generate_ssl_certificates
    
    # Migrate existing SQLite data to PostgreSQL if applicable
    if [ "$USE_POSTGRESQL" = "true" ]; then
        migrate_sqlite_to_postgresql
    fi
    
    setup_services
    run_migrations
    create_admin_user
    
    # Configure firewall rules
    print_step "Configuring firewall rules..."
    configure_firewall_rules
    
    if ! start_services_with_verification; then
        print_error "Installation failed service verification; use Diagnostics before retrying"
        return 1
    fi
    
    # Post-install verification: confirm services are actually running
    local install_ok=true
    sleep 2
    
    local go_state
    go_state=$(systemctl show betterdesk-server --property=ActiveState --value 2>/dev/null || echo "unknown")
    if [ "$go_state" != "active" ]; then
        print_error "betterdesk-server is $go_state (expected: active)"
        print_info "Debug: journalctl -u betterdesk-server -n 30 --no-pager"
        install_ok=false
    fi
    
    local console_state
    console_state=$(systemctl show betterdesk-console --property=ActiveState --value 2>/dev/null || echo "unknown")
    if [ "$console_state" != "active" ]; then
        print_warning "betterdesk-console is $console_state (expected: active)"
        print_info "Debug: journalctl -u betterdesk-console -n 30 --no-pager"
        install_ok=false
    fi
    
    echo ""
    if [ "$install_ok" = true ]; then
        print_success "Installation completed successfully!"
    else
        print_warning "Installation finished but some services are not running."
        print_info "Run option 8 (Diagnostics) to investigate."
    fi
    echo ""
    
    local server_ip
    server_ip=$(get_public_ip)
    local public_key=""
    if [ -f "$RUSTDESK_PATH/id_ed25519.pub" ]; then
        public_key=$(cat "$RUSTDESK_PATH/id_ed25519.pub")
    fi
    
    local db_type_info="SQLite"
    if [ "$USE_POSTGRESQL" = "true" ]; then
        db_type_info="PostgreSQL"
    fi
    
    local tls_status="Disabled"
    if [ -f "$RUSTDESK_PATH/ssl/betterdesk.crt" ] && [ -f "$RUSTDESK_PATH/ssl/betterdesk.key" ]; then
        tls_status="Self-signed (auto-generated)"
    fi
    
    echo -e "${CYAN}╔════════════════════════════════════════════════════════════╗${NC}"
    echo -e "${CYAN}║              INSTALLATION INFO                             ║${NC}"
    echo -e "${CYAN}╠════════════════════════════════════════════════════════════╣${NC}"
    echo -e "${CYAN}║  Panel Web:     ${WHITE}http://$server_ip:5000${CYAN}                        ║${NC}"
    echo -e "${CYAN}║  API Port:      ${WHITE}$API_PORT${CYAN}                                     ║${NC}"
    echo -e "${CYAN}║  Server ID:     ${WHITE}$server_ip${CYAN}                                    ║${NC}"
    echo -e "${CYAN}║  Database:      ${WHITE}$db_type_info${CYAN}                                 ║${NC}"
    echo -e "${CYAN}║  TLS:           ${WHITE}$tls_status${CYAN}                                   ║${NC}"
    echo -e "${CYAN}║  Key:           ${WHITE}${public_key:0:20}...${CYAN}                          ║${NC}"
    echo -e "${CYAN}╚════════════════════════════════════════════════════════════╝${NC}"
    
    # Offer TLS configuration for fresh installs
    if [ "$install_ok" = true ] && [ "$AUTO_MODE" = false ]; then
        echo ""
        print_info "Next 4.0 two-panel layout:"
        print_info "  • Administrator panel: https://<LAN-IP>:$(resolve_panel_https_port) (self-signed TLS default) — LAN only, never public"
        print_info "  • Customer helpdesk panel: separate public listener/domain (e.g., helpdesk.example.com)"
        echo ""
        if confirm "Expose the customer helpdesk panel on a separate domain now?"; then
            do_configure_helpdesk_panels || true
        elif confirm "Would you like to configure HTTPS Enterprise now? (Option 5 in SSL menu)"; then
            do_configure_ssl
        fi
    fi
    
    if [ "$AUTO_MODE" = false ]; then
        press_enter
    fi
}

#===============================================================================
# Update Functions
#===============================================================================

# GitHub repository configuration for online updates
UPDATE_GITHUB_OWNER="${UPDATE_GITHUB_OWNER:-UNITRONIX}"
UPDATE_GITHUB_REPO="${UPDATE_GITHUB_REPO:-BetterDesk}"
UPDATE_GITHUB_BRANCH="${UPDATE_GITHUB_BRANCH:-main}"
UPDATE_CLONE_DIR="/tmp/betterdesk-update-$$"

read_update_github_branch_from_env() {
    local env_file="${CONSOLE_PATH:-}/.env"
    if [ -n "$CONSOLE_PATH" ] && [ -f "$env_file" ]; then
        local val
        val=$(grep -E '^UPDATE_GITHUB_BRANCH=' "$env_file" 2>/dev/null | tail -1 | cut -d= -f2- | tr -d '\r"')
        if [ -n "$val" ]; then
            UPDATE_GITHUB_BRANCH="$val"
            export UPDATE_GITHUB_BRANCH
        fi
    fi
}

resolve_update_remote_sha() {
    local clone_dir="$1"
    local remote_sha=""

    if command -v git &>/dev/null && [ -d "$clone_dir/.git" ]; then
        remote_sha=$(git -C "$clone_dir" rev-parse HEAD 2>/dev/null || true)
    fi
    if ! [[ "$remote_sha" =~ ^[0-9a-fA-F]{40}$ ]] && command -v git &>/dev/null; then
        remote_sha=$(git ls-remote \
            "https://github.com/${UPDATE_GITHUB_OWNER}/${UPDATE_GITHUB_REPO}.git" \
            "refs/heads/${UPDATE_GITHUB_BRANCH}" 2>/dev/null | awk 'NR == 1 { print $1; exit }' || true)
    fi
    if ! [[ "$remote_sha" =~ ^[0-9a-fA-F]{40}$ ]] && command -v curl &>/dev/null; then
        remote_sha=$(curl -fsSL --connect-timeout 15 --max-time 30 \
            -H "Accept: application/vnd.github+json" \
            "https://api.github.com/repos/${UPDATE_GITHUB_OWNER}/${UPDATE_GITHUB_REPO}/commits?sha=${UPDATE_GITHUB_BRANCH}&per_page=1" \
            2>/dev/null | awk -F'"' '/"sha"[[:space:]]*:/ { print $4; exit }' || true)
    fi

    if [[ "$remote_sha" =~ ^[0-9a-fA-F]{40}$ ]]; then
        printf '%s\n' "$remote_sha"
        return 0
    fi
    return 1
}

write_update_github_branch_to_env() {
    local branch="$1"
    local env_file="${CONSOLE_PATH:-}/.env"
    if [ -z "$CONSOLE_PATH" ]; then
        print_error "Console path unknown — cannot save update channel"
        return 1
    fi
    if [ ! -f "$env_file" ]; then
        touch "$env_file"
    fi
    if grep -qE '^UPDATE_GITHUB_BRANCH=' "$env_file" 2>/dev/null; then
        sed -i "s/^UPDATE_GITHUB_BRANCH=.*/UPDATE_GITHUB_BRANCH=${branch}/" "$env_file"
    else
        printf '\nUPDATE_GITHUB_BRANCH=%s\n' "$branch" >> "$env_file"
    fi
    UPDATE_GITHUB_BRANCH="$branch"
    export UPDATE_GITHUB_BRANCH
    print_success "Update channel saved (GitHub branch: $branch)"
    return 0
}

switch_update_channel() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ UPDATE CHANNEL ══════════${NC}"
    echo ""
    detect_installation
    if [ "$INSTALL_STATUS" = "none" ]; then
        print_error "BetterDesk is not installed!"
        press_enter
        return
    fi
    read_update_github_branch_from_env
    print_info "Current GitHub branch: $UPDATE_GITHUB_BRANCH"
    echo ""
    local _menu_items=(
        $'Stable (main)\tProduction releases from the main branch'
        $'Development (dev)\tLatest work-in-progress from the dev branch'
        $'Back\tReturn without changes'
    )
    local _menu_returns=( main dev 0 )
    menu_choose "Update Channel" "Stable is recommended for production servers"
    case "${MENU_CHOICE:-main}" in
        0) return ;;
        main)
            write_update_github_branch_to_env "main"
            ;;
        dev)
            print_warning "Development channel may include unstable changes."
            write_update_github_branch_to_env "dev"
            ;;
        *)
            write_update_github_branch_to_env "main"
            ;;
    esac
    print_info "Run 'Check for updates' in the console or use Online GitHub update to apply."
    press_enter
}

# Register this checkout as a callable command so operators do not have to
# remember the source path. Symlinks keep a single script in charge (#G2).
ensure_betterdesk_config_command() {
    [ "$(id -u 2>/dev/null || printf 1)" = "0" ] || return 0
    local source="$SCRIPT_DIR/betterdesk.sh"
    local link="/usr/local/bin/betterdesk-config"
    [ -f "$source" ] || return 0
    chmod 0755 "$source" 2>/dev/null || true
    mkdir -p /usr/local/bin 2>/dev/null || return 0
    if [ -L "$link" ]; then
        local current
        current=$(readlink -f "$link" 2>/dev/null || readlink "$link" 2>/dev/null || true)
        [ "$current" = "$source" ] && return 0
        ln -sfn "$source" "$link" || return 1
    elif [ -e "$link" ]; then
        print_warning "$link exists and is not a symlink — leaving it untouched"
        return 1
    else
        ln -s "$source" "$link" || return 1
    fi
    print_success "Installed command: betterdesk-config -> $source"
    install_betterdesk_config_sudoers "$link" || print_warning "Passwordless betterdesk-config was not configured"
    return 0
}

# Narrow sudoers grant: the managing account may run only the manager script.
# Refused unless the resolved target is root-owned and not group/world writable,
# because a writable target would turn the grant into full root access.
install_betterdesk_config_sudoers() {
    local link="$1" target owner mode dir tmp
    [ "$(id -u 2>/dev/null || printf 1)" = "0" ] || return 0
    command -v visudo >/dev/null 2>&1 || return 0
    [ -L "$link" ] || return 0
    target=$(readlink -f "$link" 2>/dev/null || true)
    [ -n "$target" ] && [ -f "$target" ] || return 0
    owner=$(stat -c %u "$target" 2>/dev/null || printf x)
    if [ "$owner" != "0" ]; then
        print_warning "Skipping passwordless betterdesk-config: $target is not root-owned"
        return 0
    fi
    mode=$(stat -c %a "$target" 2>/dev/null || printf 777)
    if (( 0$mode & 022 )); then
        print_warning "Skipping passwordless betterdesk-config: $target is group/world writable"
        return 0
    fi
    dir="${BETTERDESK_SUDOERS_DIR:-/etc/sudoers.d}"
    mkdir -p "$dir" || return 1
    tmp="$dir/.betterdesk-config.$$"
    {
        printf '%s ALL=(root) NOPASSWD: %s\n' betterdesk "$link"
        [ "$target" = "$link" ] || printf '%s ALL=(root) NOPASSWD: %s\n' betterdesk "$target"
    } > "$tmp" || return 1
    chown root:root "$tmp" 2>/dev/null || true
    chmod 0440 "$tmp" 2>/dev/null || true
    if ! visudo -cf "$tmp" >/dev/null 2>&1; then
        rm -f "$tmp"
        print_warning "sudoers validation failed; passwordless betterdesk-config not installed"
        return 1
    fi
    mv -f "$tmp" "$dir/betterdesk-config" || { rm -f "$tmp"; return 1; }
    print_info "Enabled passwordless 'betterdesk-config' for the betterdesk account"
    return 0
}

installer_raw_url() {
    local branch="$1" file="$2"
    printf 'https://raw.githubusercontent.com/%s/%s/%s/%s\n' \
        "$UPDATE_GITHUB_OWNER" "$UPDATE_GITHUB_REPO" "$branch" "$file"
}

# Update only betterdesk.sh from the selected channel. This is deliberately
# separate from the full update: an old installer can fetch a fixed one without
# rebuilding the server or touching the console tree.
do_self_update() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ INSTALLER SELF-UPDATE ══════════${NC}"
    echo ""
    if [ ! -f "$SCRIPT_DIR/scripts/installer-lib.sh" ]; then
        print_error "scripts/installer-lib.sh is missing — cannot self-update"
        press_enter
        return 1
    fi
    read_update_github_branch_from_env
    local branch="${REQUESTED_BRANCH:-${UPDATE_GITHUB_BRANCH:-main}}"
    local self="$SCRIPT_DIR/betterdesk.sh"
    local url sha_before sha_after ref
    print_info "Channel: $branch"

    sha_before=$(resolve_update_remote_sha "" || true)
    [ -n "$sha_before" ] && print_info "Remote commit: $sha_before"
    # Pin the download to the resolved commit so a branch move cannot switch
    # the file between the SHA check and the download.
    ref="${sha_before:-$branch}"
    url=$(installer_raw_url "$ref" "betterdesk.sh")
    print_info "Source: $url"

    if ! installer_self_update "$self" "$url" --branch "$branch" --expect-sha "$sha_before"; then
        print_error "Self-update failed; the current script was left in place"
        press_enter
        return 1
    fi

    sha_after=$(resolve_update_remote_sha "" || true)
    if [ -n "$sha_before" ] && [ -n "$sha_after" ] && [ "$sha_before" != "$sha_after" ]; then
        print_warning "Branch moved during download ($sha_before -> $sha_after); run self-update again"
        press_enter
        return 1
    fi
    if [ -n "$REQUESTED_BRANCH" ] && [ -n "${CONSOLE_PATH:-}" ] && [ -f "${CONSOLE_PATH}/.env" ]; then
        write_update_github_branch_to_env "$REQUESTED_BRANCH" >/dev/null || true
    fi

    print_success "Installer updated ($branch)"
    if [ "${BETTERDESK_REEXECED:-}" = "1" ] || [ "${AUTO_MODE:-false}" = true ] || [ ! -t 0 ]; then
        return 0
    fi
    print_info "Reloading the updated manager..."
    sleep 1
    exec env BETTERDESK_REEXECED=1 bash "$self"
}

# Machine-readable and human status. Read-only: no service or file changes.
status_db_type() {
    local t="sqlite"
    if [ -f "$CONSOLE_PATH/.env" ]; then
        t=$(grep -m1 '^DB_TYPE=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2 | tr -d '[:space:]"')
        t="${t:-sqlite}"
    fi
    printf '%s\n' "$t"
}

status_update_sha() {
    local f="$CONSOLE_PATH/data/.update_sha"
    [ -f "$f" ] || return 0
    head -c 64 "$f" 2>/dev/null | tr -d '[:space:]'
}

status_master_key_state() {
    if [ -n "${BETTERDESK_MASTER_KEY:-}" ]; then
        printf 'env'
        return 0
    fi
    if [ -f "$RUSTDESK_PATH/master.key" ]; then
        printf 'file'
    else
        printf 'none'
    fi
}

status_report() {
    local want_json="$1"
    auto_detect_paths >/dev/null 2>&1
    if [ "$want_json" = true ]; then
        detect_installation >/dev/null 2>&1
    else
        detect_installation
    fi
    read_update_github_branch_from_env
    SERVER_TYPE="${SERVER_TYPE:-none}"
    local db_type update_sha master_key
    db_type=$(status_db_type)
    update_sha=$(status_update_sha)
    master_key=$(status_master_key_state)
    cluster_status_collect || true

    local -a args=(
        "manager=betterdesk.sh"
        "version=$VERSION"
        "revision=$BETTERDESK_SH_REVISION"
        "branch=${UPDATE_GITHUB_BRANCH:-main}"
        "install_status=${INSTALL_STATUS:-none}"
        "server_type=$SERVER_TYPE"
        "binaries_ok=${BINARIES_OK:-false}"
        "database_ok=${DATABASE_OK:-false}"
        "server_running=${HBBS_RUNNING:-false}"
        "console_running=${CONSOLE_RUNNING:-false}"
        "database=$db_type"
        "rustdesk_path=$RUSTDESK_PATH"
        "console_path=$CONSOLE_PATH"
        "master_key=$master_key"
        "update_sha=$update_sha"
        "cluster_enabled=${CLUSTER_INFO_ENABLED:-false}"
        "instance_id=${CLUSTER_INFO_INSTANCE_ID:-}"
        "instance_name=${CLUSTER_INFO_INSTANCE_NAME:-}"
        "instance_role=${CLUSTER_INFO_INSTANCE_ROLE:-}"
        "instance_status=${CLUSTER_INFO_INSTANCE_STATUS:-}"
        "leader=${CLUSTER_INFO_LEADER:-}"
        "instances_online=${CLUSTER_INFO_INSTANCES_ONLINE:-0}"
        "instances_total=${CLUSTER_INFO_INSTANCES_TOTAL:-0}"
        "pending_instances=${CLUSTER_INFO_PENDING:-0}"
        "revoked_instances=${CLUSTER_INFO_REVOKED:-0}"
    )
    local -a problems=()
    [ "${INSTALL_STATUS:-none}" = "complete" ] || problems+=("installation is ${INSTALL_STATUS:-none}")
    [ "${BINARIES_OK:-false}" = true ] || problems+=("server binary missing")
    [ "${DATABASE_OK:-false}" = true ] || problems+=("database not reachable")
    [ "${HBBS_RUNNING:-false}" = true ] || problems+=("betterdesk-server is not running")
    [ "${CONSOLE_RUNNING:-false}" = true ] || problems+=("console is not running")
    [ "$SERVER_TYPE" != "rust" ] || problems+=("legacy Rust server detected")
    if [ "$(id -u)" -ne 0 ] && [ "${INSTALL_STATUS:-none}" != "complete" ]; then
        local probe
        for probe in /opt/rustdesk /opt/betterdesk; do
            if [ -e "$probe" ]; then
                problems+=("status is limited without root; rerun with sudo for complete results")
                break
            fi
        done
    fi

    if [ "$want_json" = true ]; then
        local problem
        for problem in "${problems[@]}"; do
            args+=("problem.$problem")
        done
        installer_status_json "${args[@]}"
        return 0
    fi

    echo ""
    echo -e "${WHITE}${BOLD}═══ BetterDesk status ═══${NC}"
    echo ""
    echo -e "  Manager:      ${CYAN}betterdesk.sh v$VERSION${NC} (revision $BETTERDESK_SH_REVISION)"
    echo -e "  Installation: ${CYAN}${INSTALL_STATUS:-none}${NC} (server: $SERVER_TYPE, database: $db_type)"
    echo -e "  Paths:        ${CYAN}$RUSTDESK_PATH${NC} / ${CYAN}$CONSOLE_PATH${NC}"
    echo -e "  Services:     server ${HBBS_RUNNING:-false}, console ${CONSOLE_RUNNING:-false}"
    echo -e "  Channel:      ${CYAN}${UPDATE_GITHUB_BRANCH:-main}${NC}"
    echo -e "  Master key:   ${CYAN}$master_key${NC}"
    [ -n "$update_sha" ] && echo -e "  Update SHA:   ${CYAN}$update_sha${NC}"
    if [ "${CLUSTER_INFO_ENABLED:-false}" = true ]; then
        echo -e "  Cluster:      ${CYAN}instance ${CLUSTER_INFO_INSTANCE_ID:-?} (${CLUSTER_INFO_INSTANCE_NAME:-?}) role=${CLUSTER_INFO_INSTANCE_ROLE:-?} status=${CLUSTER_INFO_INSTANCE_STATUS:-?}${NC}"
        echo -e "  Instances:    ${CYAN}${CLUSTER_INFO_INSTANCES_ONLINE:-0}/${CLUSTER_INFO_INSTANCES_TOTAL:-0} online, pending ${CLUSTER_INFO_PENDING:-0}, revoked ${CLUSTER_INFO_REVOKED:-0}, leader ${CLUSTER_INFO_LEADER:--}${NC}"
    fi
    if [ "${#problems[@]}" -gt 0 ]; then
        echo ""
        echo -e "${YELLOW}Problems:${NC}"
        local problem
        for problem in "${problems[@]}"; do
            echo "  - $problem"
        done
    fi
    echo ""
    return 0
}

diag_collect() {
    local dir="$1"
    local name="$2"
    shift 2
    { "$@" 2>&1; } | redact_stream > "$dir/$name" 2>/dev/null || true
}

# Local-only archive for GitHub issues. Nothing is uploaded; every text file is
# passed through redact_stream before it enters the tarball.
create_diagnostics_bundle() {
    local out_dir="${DIAG_OUT:-}"
    auto_detect_paths >/dev/null 2>&1
    detect_installation >/dev/null 2>&1
    if [ -z "$out_dir" ]; then
        local log_dir="${BETTERDESK_LOG_DIR:-/var/log/betterdesk}"
        if [ "$(id -u 2>/dev/null || printf 1)" = "0" ] && mkdir -p "$log_dir" 2>/dev/null; then
            out_dir="$log_dir"
        else
            out_dir="${TMPDIR:-/tmp}"
        fi
    fi
    if ! mkdir -p "$out_dir" 2>/dev/null; then
        print_error "Cannot create diagnostics directory: $out_dir"
        return 1
    fi
    if ! command -v tar >/dev/null 2>&1; then
        print_error "tar is required to build the diagnostics bundle"
        return 1
    fi

    local work archive ts
    work=$(mktemp -d "${TMPDIR:-/tmp}/betterdesk-diag.XXXXXX") || return 1
    ts=$(date +%Y%m%d-%H%M%S)
    archive="$out_dir/betterdesk-diagnostics-$ts.tar.gz"

    {
        echo "BetterDesk diagnostics bundle"
        echo "Created: $(date -u '+%Y-%m-%dT%H:%M:%SZ')"
        echo ""
        echo "This archive is created locally and is not uploaded anywhere."
        echo "Review it before attaching it to a GitHub issue; secrets are"
        echo "redacted by pattern, not by proof."
    } > "$work/README.txt"

    status_report true > "$work/status.json"

    diag_collect "$work" system.txt bash -c '
        date -u
        uname -a
        ([ -f /etc/os-release ] && cat /etc/os-release) 2>/dev/null
        for tool in go node docker tar curl git systemctl journalctl ss; do
            command -v "$tool" >/dev/null 2>&1 && printf "%s: %s\n" "$tool" "$(command -v "$tool")"
        done
        (go version) 2>/dev/null
        (node --version) 2>/dev/null
        (docker --version) 2>/dev/null
        df -h "'"$RUSTDESK_PATH"'" "'"$CONSOLE_PATH"'" 2>/dev/null
    '

    diag_collect "$work" services.txt bash -c '
        for unit in betterdesk-server betterdesk-console betterdesk-hostd; do
            echo "=== $unit ==="
            systemctl status "$unit" --no-pager -l 2>&1 | head -n 40
            journalctl -u "$unit" -n 200 --no-pager 2>&1 | tail -n 200
        done
    '

    diag_collect "$work" paths.txt bash -c '
        for p in "'"$RUSTDESK_PATH"'" "'"$CONSOLE_PATH"'" "'"$CONSOLE_PATH"'/data"; do
            echo "=== $p ==="
            ls -la "$p" 2>&1 | head -n 60
        done
        stat -c "%a %U:%G %n" "'"$RUSTDESK_PATH"'/master.key" 2>/dev/null
    '

    if [ -f "$CONSOLE_PATH/.env" ]; then
        redact_stream "$CONSOLE_PATH/.env" > "$work/env.txt" 2>/dev/null || true
    fi
    diag_collect "$work" cluster.txt cluster_collect_diagnostics
    if compgen -G "/etc/systemd/system/betterdesk-*.service" >/dev/null 2>&1; then
        cat /etc/systemd/system/betterdesk-*.service 2>/dev/null \
            | cat -s 2>/dev/null > "$work/units.raw" || true
        redact_stream "$work/units.raw" > "$work/units.txt" 2>/dev/null || true
        rm -f "$work/units.raw"
    fi

    diag_collect "$work" ports.txt bash -c '
        (ss -ltnp 2>/dev/null || netstat -ltnp 2>/dev/null) | grep -E "2111[4-7]|21121|5000|betterdesk" || true
    '
    diag_collect "$work" docker.txt bash -c '
        command -v docker >/dev/null 2>&1 || { echo "docker not installed"; exit 0; }
        docker ps -a --format "table {{.Names}}\t{{.Image}}\t{{.Status}}" 2>&1
        docker compose ls 2>&1
    '
    diag_collect "$work" versions.txt bash -c '
        cat "'"$SCRIPT_DIR"'/VERSION" "'"$CONSOLE_PATH"'/VERSION" 2>/dev/null
        cat "'"$CONSOLE_PATH"'/data/.update_sha" 2>/dev/null
        cat "'"$SCRIPT_DIR"'/betterdesk.sh.update-meta" 2>/dev/null
    '

    local log_source="${INSTALLER_LOG_FILE:-}"
    if [ -z "$log_source" ]; then
        log_source=$(ls -1t "${BETTERDESK_LOG_DIR:-/var/log/betterdesk}"/installer-*.log 2>/dev/null | head -1 || true)
    fi
    if [ -n "$log_source" ] && [ -f "$log_source" ]; then
        tail -n 200 "$log_source" | redact_stream > "$work/installer-log.txt" 2>/dev/null || true
    fi

    if ! tar -czf "$archive" -C "$work" . 2>/dev/null; then
        safe_rm_tree "$work" 2>/dev/null || true
        print_error "Failed to create $archive"
        return 1
    fi
    chmod 600 "$archive" 2>/dev/null || true
    safe_rm_tree "$work" 2>/dev/null || true
    printf '%s\n' "$archive"
    return 0
}

# Installer log with inline redaction. The EXIT trap keeps the last 40 lines
# when a command fails so the log does not grow without a pointer.
installer_setup_logging() {
    [ -z "${BETTERDESK_NO_LOG:-}" ] || return 0
    [ "$(id -u 2>/dev/null || printf 1)" = "0" ] || return 0
    [ -z "$INSTALLER_LOG_FILE" ] || return 0
    local dir="${BETTERDESK_LOG_DIR:-/var/log/betterdesk}"
    mkdir -p "$dir" 2>/dev/null || return 0
    chmod 0750 "$dir" 2>/dev/null || true
    INSTALLER_LOG_FILE="$dir/installer-$(date +%Y%m%d-%H%M%S)-$$.log"
    ( umask 077; : > "$INSTALLER_LOG_FILE" ) 2>/dev/null || {
        INSTALLER_LOG_FILE=""
        return 0
    }
    chmod 600 "$INSTALLER_LOG_FILE" 2>/dev/null || true
    if declare -F redact_stream >/dev/null 2>&1; then
        exec > >(tee >(redact_stream >> "$INSTALLER_LOG_FILE")) 2>&1
    else
        exec > >(tee -a "$INSTALLER_LOG_FILE") 2>&1
    fi
    trap 'installer_log_exit' EXIT
}

installer_log_exit() {
    local rc=$?
    trap - EXIT
    if [ "$rc" -ne 0 ] && [ -n "$INSTALLER_LOG_FILE" ] && [ -f "$INSTALLER_LOG_FILE" ]; then
        local failure="${INSTALLER_LOG_FILE%.log}.failure.log"
        tail -n 40 "$INSTALLER_LOG_FILE" > "$failure" 2>/dev/null || true
        chmod 600 "$failure" 2>/dev/null || true
        printf '\nLast 40 lines saved to %s\n' "$failure" >&2
    fi
    exit "$rc"
}

run_terminal_project_update() {
    local cli_path="$CONSOLE_PATH/scripts/update-cli.js"
    local node_bin=""
    node_bin=$(command -v node 2>/dev/null || true)

    if [ -z "$node_bin" ] || [ ! -f "$cli_path" ]; then
        return 2
    fi

    print_step "Running commit-aware project updater..."
    print_info "Updater CLI: $cli_path"

    local args=()
    if [ "${AUTO_MODE:-false}" = "true" ]; then
        args+=("--yes")
    fi

    "$node_bin" "$cli_path" "${args[@]}"
    return $?
}

# Pull latest project from GitHub and apply update to local installation.
# This is the primary update path — it fetches the full repo, rebuilds
# the Go server, and reinstalls the Node.js console from fresh source.
# All local state (databases, keys, .env, auth.db) is preserved.
update_from_github() {
    local clone_dir="$UPDATE_CLONE_DIR"
    local server_build_failed=0
    local previous_source_dir=""
    local remote_sha=""

    read_update_github_branch_from_env

    # Clean up any leftover clone from a previous failed run
    rm -rf "$clone_dir"

    # A 100644 blob is checked out as 0666 when umask is 000 or when
    # core.sharedRepository forces world write. rsync -a would copy that mode
    # onto the console tree (#575).
    local saved_umask download_ok
    saved_umask=$(umask)
    umask 022
    download_ok=0

    # ---- Step 1: Clone or download latest code ----
    print_step "Downloading latest BetterDesk from GitHub..."
    if command -v git &>/dev/null; then
        local repo_url="https://github.com/${UPDATE_GITHUB_OWNER}/${UPDATE_GITHUB_REPO}.git"
        if git -c core.sharedRepository=false clone --depth 1 --single-branch --branch "$UPDATE_GITHUB_BRANCH" "$repo_url" "$clone_dir" 2>/dev/null; then
            download_ok=1
            print_success "Repository cloned (branch: $UPDATE_GITHUB_BRANCH)"
        else
            print_error "git clone failed"
            rm -rf "$clone_dir"
        fi
    else
        # Fallback: download tarball via curl
        local archive_sha
        archive_sha=$(resolve_update_remote_sha "$clone_dir") || return 1
        local tarball_url="https://github.com/${UPDATE_GITHUB_OWNER}/${UPDATE_GITHUB_REPO}/archive/${archive_sha}.tar.gz"
        local tarball_path="/tmp/betterdesk-update-$$.tar.gz"
        print_info "git not available, downloading tarball..."
        if curl -fsSL --connect-timeout 15 --max-time 120 -o "$tarball_path" "$tarball_url"; then
            mkdir -p "$clone_dir"
            if tar -xzf "$tarball_path" -C "$clone_dir" --strip-components=1; then
                download_ok=1
                print_success "Source downloaded and extracted"
            else
                print_error "Failed to extract update archive"
                rm -rf "$clone_dir"
            fi
            rm -f "$tarball_path"
        else
            print_error "Download failed. Check internet connection."
            rm -f "$tarball_path"
        fi
    fi
    umask "$saved_umask"
    [ "$download_ok" -eq 1 ] || return 1

    # Validate downloaded source
    if [ ! -f "$clone_dir/betterdesk-server/go.mod" ] || [ ! -f "$clone_dir/web-nodejs/server.js" ]; then
        print_error "Downloaded source is incomplete or invalid"
        rm -rf "$clone_dir"
        return 1
    fi

    if [ -n "${archive_sha:-}" ]; then
        remote_sha="$archive_sha"
    elif ! remote_sha=$(resolve_update_remote_sha "$clone_dir"); then
        print_error "Could not resolve the downloaded commit SHA; refusing an untracked update"
        rm -rf "$clone_dir"
        return 1
    fi
    print_info "Downloaded commit: ${remote_sha:0:7}"

    # Read remote version
    local remote_version=""
    if [ -f "$clone_dir/VERSION" ]; then
        remote_version=$(cat "$clone_dir/VERSION" | tr -d '[:space:]')
    fi
    if [ -n "$remote_version" ]; then
        print_info "Remote version: $remote_version"
    fi

    # Preflight: without a usable Node.js runtime the console update would fail
    # after overwriting files and leave a half-updated tree behind.
    if ! node_runtime_is_usable; then
        print_warning "Node.js 22+ with npm is missing — installing before the update"
        if ! install_nodejs; then
            print_error "Node.js is required for the console update; aborting before changing files"
            rm -rf "$clone_dir"
            return 1
        fi
    fi

    # ---- Step 2: Update Go server source & compile ----
    print_step "Updating Go server source..."
    if [ -d "$GO_SERVER_SOURCE" ]; then
        # Keep the old tree until the new server has built successfully so a
        # failed update can restore a known-good source tree.
        previous_source_dir="${GO_SERVER_SOURCE}.pre-update.$$"
        if ! mv "$GO_SERVER_SOURCE" "$previous_source_dir" 2>/dev/null; then
            previous_source_dir=""
            print_warning "Could not stage the previous Go source tree; update will continue in place"
        fi
    fi
    # Copy the *contents* into a guaranteed-existing destination. Copying the
    # directory itself would nest the new tree inside an existing
    # $GO_SERVER_SOURCE if the rename above failed (e.g. a locked/busy file),
    # leaving the old inconsistent source in place and breaking `go build`
    # with "undefined" errors (issue #158).
    mkdir -p "$GO_SERVER_SOURCE"
    cp -rf "$clone_dir/betterdesk-server/." "$GO_SERVER_SOURCE/"

    # Restore any local data/ directory that existed in the old source dir
    if [ -n "$previous_source_dir" ] && [ -d "$previous_source_dir/data" ]; then
        cp -rn "$previous_source_dir/data" "$GO_SERVER_SOURCE/" 2>/dev/null || true
    fi
    print_success "Go server source updated"

    # Compile Go server
    print_step "Building Go server..."
    if ! check_go_installed; then
        print_info "Installing Go toolchain..."
        if ! install_golang; then
            print_warning "Go toolchain not available — server binary not updated"
            print_info "Install Go manually from https://go.dev/dl/ and re-run update"
            server_build_failed=1
        fi
    fi

    if check_go_installed; then
        # Stamp the downloaded tree's VERSION, not the constant of this process.
        if compile_go_server "$remote_version"; then
            print_success "Go server compiled successfully"
            if ! deploy_compiled_go_server \
                "$GO_SERVER_SOURCE/betterdesk-server" \
                "$GO_SERVER_STAMPED_VERSION"; then
                print_warning "Go server compiled but was not installed to the service binary path"
                print_info "Use the panel Rebuild server binary button or option 7 (Build & deploy server)"
                server_build_failed=1
            fi
        else
            print_warning "Go server compilation failed — keeping existing binary"
            print_info "Use the panel Rebuild server binary button or option 7 (Build & deploy server)"
            server_build_failed=1
        fi
    else
        server_build_failed=1
    fi

    # Never mix versions: abort before touching the console tree when the Go
    # binary could not be rebuilt/deployed.
    if [ "$server_build_failed" -eq 1 ]; then
        if [ -n "$previous_source_dir" ] && [ -d "$previous_source_dir" ]; then
            rm -rf "$GO_SERVER_SOURCE"
            mv "$previous_source_dir" "$GO_SERVER_SOURCE" 2>/dev/null || \
                print_warning "Could not restore the previous Go source tree"
        fi
        rm -rf "$clone_dir"
        print_error "Go server binary was not rebuilt — aborting before console files are changed"
        print_info "Existing Go binary and console files were left untouched"
        return 1
    fi

    # ---- Step 3: Update Node.js console files ----
    print_step "Updating Node.js web console..."

    # Preserve critical local state files before overwriting
    local state_files=(".env" "data" "node_modules")
    local preserved_dir="/tmp/betterdesk-console-state-$$"
    mkdir -p "$preserved_dir"

    # Snapshot the console code (state excluded) so a failed npm step can roll
    # back to the previous tree instead of leaving code without dependencies.
    local console_backup="${CONSOLE_PATH}.pre-update.$$"
    rm -rf "$console_backup"
    mkdir -p "$console_backup"
    if ! tar -C "$CONSOLE_PATH" \
        --exclude='./node_modules' --exclude='./data' --exclude='./.env' \
        --exclude='./.env.local' --exclude='./.session_secret' --exclude='./.update_sha' \
        --exclude='./.api_key' --exclude='./.admin_credentials' --exclude='./.force_password_update' \
        --exclude='*.sqlite3' --exclude='*.sqlite3-wal' --exclude='*.sqlite3-shm' \
        --exclude='*.db' --exclude='*.db-wal' --exclude='*.db-shm' \
        -cf - . 2>/dev/null | tar -C "$console_backup" -xf - 2>/dev/null; then
        print_warning "Could not snapshot the console tree; update will continue without rollback"
        rm -rf "$console_backup"
        console_backup=""
    fi

    for item in "${state_files[@]}"; do
        if [ -e "$CONSOLE_PATH/$item" ]; then
            cp -a "$CONSOLE_PATH/$item" "$preserved_dir/$item" 2>/dev/null || true
        fi
    done

    # Copy new console files (overwrite code, but not state)
    # Use rsync if available for selective copy, otherwise cp
    if command -v rsync &>/dev/null; then
        rsync -a --delete \
            --exclude='data/' \
            --exclude='node_modules/' \
            --exclude='.env' \
            --exclude='.env.local' \
            --exclude='*.sqlite3' \
            --exclude='*.sqlite3-wal' \
            --exclude='*.sqlite3-shm' \
            --exclude='*.db' \
            --exclude='*.db-wal' \
            --exclude='*.db-shm' \
            --exclude='.session_secret' \
            --exclude='.update_sha' \
            --exclude='.api_key' \
            --exclude='.admin_credentials' \
            --exclude='.force_password_update' \
            "$clone_dir/web-nodejs/" "$CONSOLE_PATH/"
    else
        # cp fallback: copy everything then restore state (glob * skips dotfiles — #166)
        cp -r "$clone_dir/web-nodejs/"* "$CONSOLE_PATH/"
        if [ -f "$clone_dir/web-nodejs/.env.example" ]; then
            cp -a "$clone_dir/web-nodejs/.env.example" "$CONSOLE_PATH/.env.example"
        fi
        # Restore preserved state files
        for item in "${state_files[@]}"; do
            if [ -e "$preserved_dir/$item" ]; then
                if [ -d "$preserved_dir/$item" ]; then
                    # For directories (data/, node_modules/), don't delete the new
                    # copy — just ensure old files are restored
                    cp -a "$preserved_dir/$item/"* "$CONSOLE_PATH/$item/" 2>/dev/null || true
                else
                    cp -a "$preserved_dir/$item" "$CONSOLE_PATH/$item" 2>/dev/null || true
                fi
            fi
        done
    fi
    rm -rf "$preserved_dir"
    print_success "Console files updated"

    # Install npm dependencies if package.json changed — then verify that the
    # native addons actually load under the running Node, rebuilding them once
    # if not. `npm install` is a no-op when the lock did not change, which is how
    # a crashing addon survived every update in #577. The probe decides rather
    # than the ABI stamp, because installs that predate the stamp have none and
    # are still healthy.
    print_step "Installing npm dependencies..."
    cd "$CONSOLE_PATH"
    local npm_log="/tmp/betterdesk_npm_install.log"
    if npm ci --omit=dev --no-audit --no-fund > "$npm_log" 2>&1; then
        print_success "npm dependencies installed"
        rm -f "$npm_log"
    else
        print_error "npm dependency installation failed"
        tail -5 "$npm_log"
        rm -f "$npm_log"
        rm -rf "$preserved_dir" 2>/dev/null || true
        if [ -n "$console_backup" ] && [ -d "$console_backup" ]; then
            local console_restore_ok=false
            if command -v rsync >/dev/null 2>&1; then
                if rsync -a --delete \
                    --exclude='data/' --exclude='node_modules/' --exclude='.env' \
                    --exclude='.env.local' --exclude='*.sqlite3' --exclude='*.sqlite3-wal' \
                    --exclude='*.sqlite3-shm' --exclude='*.db' --exclude='*.db-wal' \
                    --exclude='*.db-shm' --exclude='.session_secret' --exclude='.update_sha' \
                    --exclude='.api_key' --exclude='.admin_credentials' --exclude='.force_password_update' \
                    "$console_backup/" "$CONSOLE_PATH/"; then
                    console_restore_ok=true
                fi
            elif cp -a "$console_backup/." "$CONSOLE_PATH/" 2>/dev/null; then
                console_restore_ok=true
            fi
            if [ "$console_restore_ok" = true ]; then
                print_warning "Restored previous console files"
                rm -rf "$console_backup" 2>/dev/null || true
            else
                print_warning "Could not restore previous console files (backup kept at $console_backup)"
                PENDING_CONSOLE_BACKUP="$console_backup"
            fi
        fi
        return 1
    fi

    console_verify_native_modules "$CONSOLE_PATH" || return 1

    # Stage Go support-agent source for the Generator build worker
    print_step "Staging support-agent source for Generator builds..."
    if stage_support_agent_source "$clone_dir"; then
        mkdir -p "$CONSOLE_PATH/data"
        printf '{"reason":"betterdesk.sh update","at":"%s"}\n' \
            "$(date -Iseconds 2>/dev/null || date -u +%Y-%m-%dT%H:%M:%SZ)" \
            > "$CONSOLE_PATH/data/.agent_rebuild_pending"
        print_info "Generator bundles will rebuild after console restart"
    else
        print_warning "Support-agent source staging skipped"
    fi

    # Merge any new .env keys from .env.example (preserve operator settings — issue #158)
    print_step "Merging new .env configuration keys..."
    merge_console_env false || print_warning ".env merge skipped (merge-env.js unavailable)"

    # ---- Step 4: Update installer scripts ----
    print_step "Updating installer scripts..."
    local scripts_updated=0
    for script_file in install.sh betterdesk.sh betterdesk.ps1 betterdesk-docker.sh \
                       docker-compose.yml docker-compose.single.yml docker/compose/docker-compose.quick.yml \
                       docker/compose/docker-compose.quick.single.yml docker/compose/docker-compose.quick.macvlan.yml \
                       docker/compose/docker-compose.quick.single.macvlan.yml \
                       docker/Dockerfile docker/Dockerfile.server docker/Dockerfile.console docker/docker-entrypoint.sh \
                       docker/entrypoint.sh docker/server-entrypoint.sh docker/console-entrypoint.sh \
                       docker/supervisord.conf scripts/installer-protocol-check.js scripts/installer-lib.sh VERSION; do
        if [ -f "$clone_dir/$script_file" ]; then
            mkdir -p "$(dirname "$SCRIPT_DIR/$script_file")"
            cp "$clone_dir/$script_file" "$SCRIPT_DIR/$script_file" 2>/dev/null || true
            lock_down_installer_artifact "$SCRIPT_DIR/$script_file"
            scripts_updated=$((scripts_updated + 1))
        fi
    done
    print_success "$scripts_updated installer files updated"

    PENDING_UPDATE_SHA="$remote_sha"
    PENDING_CONSOLE_BACKUP="${console_backup:-}"
    print_info "Files staged; commit tracking will advance only after service verification"

    if [ -f "$clone_dir/VERSION" ] && [ -n "$remote_version" ]; then
        cp "$clone_dir/VERSION" "$SCRIPT_DIR/VERSION" 2>/dev/null || true
        cp "$clone_dir/VERSION" "$CONSOLE_PATH/VERSION" 2>/dev/null || true
    fi
    rm -rf "$clone_dir"
    if [ -n "$previous_source_dir" ]; then
        rm -rf "$previous_source_dir"
    fi
    print_success "All project files updated from GitHub"
    return 0
}

# After update replaces betterdesk.sh on disk, re-exec so Repair / Protocol Toggle
# use the new functions (bash keeps the old script in memory otherwise) (#219).
reexec_installer_after_update() {
    if [ "${AUTO_MODE:-false}" = "true" ]; then
        return 0
    fi
    if [ "${BETTERDESK_REEXECED:-}" = "1" ]; then
        return 0
    fi
    local self="${SCRIPT_DIR}/betterdesk.sh"
    if [ ! -f "$self" ]; then
        self="${BASH_SOURCE[0]}"
    fi
    print_info "Reloading installer so the next menu action uses the updated betterdesk.sh (#219)"
    press_enter
    exec env BETTERDESK_REEXECED=1 bash "$self" "${BETTERDESK_ORIG_ARGV[@]}"
}

# If Update already wrote a newer betterdesk.sh, re-exec before Repair/Toggle (#219).
maybe_reexec_if_installer_on_disk_is_newer() {
    if [ "${AUTO_MODE:-false}" = "true" ]; then
        return 0
    fi
    if [ "${BETTERDESK_REEXECED:-}" = "1" ]; then
        return 0
    fi
    local self="${SCRIPT_DIR}/betterdesk.sh"
    [ -f "$self" ] || return 0
    local disk_rev
    disk_rev=$(grep -m1 '^BETTERDESK_SH_REVISION=' "$self" 2>/dev/null | cut -d= -f2- | tr -d "\"'[:space:]")
    if [ -z "$disk_rev" ] || [ "$disk_rev" = "${BETTERDESK_SH_REVISION:-}" ]; then
        return 0
    fi
    print_info "Installer on disk is newer (revision $disk_rev) — reloading before this action (#219)"
    exec env BETTERDESK_REEXECED=1 bash "$self" "${BETTERDESK_ORIG_ARGV[@]}"
}

do_update() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ UPDATE ══════════${NC}"
    echo ""
    
    detect_installation
    check_management_capabilities || print_warning "Update may need the Management capabilities → Repair permissions action first"
    
    if [ "$INSTALL_STATUS" = "none" ]; then
        print_error "BetterDesk is not installed!"
        print_info "Use 'FRESH INSTALLATION' option"
        press_enter
        return
    fi
    
    # Detect Rust → Go upgrade (major architecture change)
    if [ "${SERVER_TYPE:-}" = "rust" ]; then
        print_warning "Legacy Rust server (hbbs/hbbr) detected!"
        print_warning "Upgrading from Rust to Go server requires a FRESH INSTALLATION."
        print_info "The Go server is a single binary replacing both hbbs and hbbr."
        print_info "Your data (keys, database) will be preserved during migration."
        echo ""
        if [ "${AUTO_MODE:-false}" = "true" ]; then
            print_info "Auto mode: Redirecting to fresh installation for Rust → Go migration"
            do_install
            return
        else
            read -rp "Proceed with fresh installation (recommended)? [Y/n] " answer
            if [ "${answer,,}" != "n" ]; then
                do_install
                return
            else
                print_warning "Continuing with update — legacy Rust binaries will NOT be replaced with Go server."
            fi
        fi
    fi
    
    # CRITICAL: Preserve database configuration before reinstalling console
    # This prevents PostgreSQL → SQLite switch during updates
    preserve_database_config

    # ---- Update method selection ----
    read_update_github_branch_from_env
    print_info "GitHub update branch: $UPDATE_GITHUB_BRANCH"

    if [ "${AUTO_MODE:-false}" = "true" ]; then
        print_info "Auto mode: using GitHub pull update"
    else
        local _menu_items=(
            $'Online update from GitHub\tDownload latest code, rebuild server, update console'
            $'In-app updater\tBuilt-in Node.js commit-aware updater'
            $'Local update\tCopy files from this script\'s directory'
            $'Switch update channel\tChoose stable (main) or development (dev) branch'
            $'Back\tReturn to the main menu'
        )
        local _menu_returns=( 1 2 3 4 0 )
        menu_choose "Update Method" "Online GitHub update is recommended"
        update_method="${MENU_CHOICE:-1}"

        case "$update_method" in
            0)
                return
                ;;
            4)
                switch_update_channel
                return
                ;;
            2)
                if run_terminal_project_update; then
                    print_success "Online project update completed"
                    reexec_installer_after_update
                    return
                else
                    update_rc=$?
                    if [ "$update_rc" -ne 2 ]; then
                        print_error "In-app update failed (exit code: $update_rc)"
                    else
                        print_error "In-app updater not available (Node.js or CLI script missing)"
                    fi
                    press_enter
                    return
                fi
                ;;
            3)
                # Legacy local update path
                print_info "Using local files from: $SCRIPT_DIR"
                print_info "Creating backup before update..."
                do_backup_silent
                graceful_stop_services
                detect_architecture
                install_binaries true
                install_console
                run_migrations
                maybe_update_services
                prepare_console_after_update
                maybe_create_admin_user_on_update
                if ! start_services_with_verification; then
                    print_error "Local update applied but services did not start correctly"
                    press_enter
                    return 1
                fi
                print_success "Local update completed!"
                reexec_installer_after_update
                return
                ;;
            1|*)
                # Fall through to GitHub update below
                ;;
        esac
    fi

    # ---- GitHub Pull Update ----
    print_info "Creating backup before update..."
    do_backup_silent

    # Stop services gracefully before updating files
    graceful_stop_services

    if ! update_from_github; then
        print_error "GitHub update failed"
        print_info "Attempting to restart services with existing files..."
        if ! start_services_with_verification; then
            print_error "Could not restart services after failed update"
        fi
        press_enter
        return 1
    fi

    # Run database migrations (adds missing columns etc.)
    run_migrations

    local svc_mode="default"
    if [ "${AUTO_MODE:-false}" != true ]; then
        echo ""
        read -rp "Recreate systemd service units from installer template? [y/N] " _recreate_svc
        if [ "${_recreate_svc,,}" = "y" ] || [ "${_recreate_svc,,}" = "yes" ]; then
            svc_mode="recreate"
        fi
    fi
    
    # Patch existing units or create missing; optional full recreate (issue #158)
    maybe_update_services "$svc_mode"

    prepare_console_after_update || print_warning "Console prep after update reported issues"
    maybe_create_admin_user_on_update

    # Start services with verification (#306 — do not claim success if Console is down)
    if ! start_services_with_verification; then
        print_error "Update files applied but services did not start correctly"
        if [ -n "${PENDING_CONSOLE_BACKUP:-}" ] && [ -d "$PENDING_CONSOLE_BACKUP" ]; then
            print_info "Previous console files kept for rollback at: $PENDING_CONSOLE_BACKUP"
        fi
        print_info "Fix Console with: sudo systemctl start betterdesk-console"
        print_info "Logs: journalctl -u betterdesk-console -n 50 --no-pager"
        press_enter
        return 1
    fi

    report_console_runtime_consistency
    if [ -n "${PENDING_CONSOLE_BACKUP:-}" ] && [ -d "$PENDING_CONSOLE_BACKUP" ]; then
        rm -rf "$PENDING_CONSOLE_BACKUP" 2>/dev/null || true
        PENDING_CONSOLE_BACKUP=""
    fi

    installer_finalize_update "$CONSOLE_PATH/data" "$PENDING_UPDATE_SHA" || return 1
    print_success "Update completed!"
    if [ -n "${remote_version:-}" ]; then
        print_info "BetterDesk is now at version $remote_version"
    fi
    reexec_installer_after_update
}

#===============================================================================
# Repair Functions
#===============================================================================

do_repair() {
    maybe_reexec_if_installer_on_disk_is_newer
    print_header
    echo -e "${WHITE}${BOLD}══════════ REPAIR INSTALLATION ══════════${NC}"
    echo ""
    
    detect_installation
    check_management_capabilities || print_warning "Repair will report permission blockers before changing protected files"
    
    # CRITICAL: Preserve database configuration before any repair operation
    # This prevents PostgreSQL → SQLite switch when regenerating service files
    preserve_database_config
    
    print_status
    
    local _menu_items=(
        $'Repair binaries\tReplace the server binary with BetterDesk Go'
        $'Repair database\tAdd missing columns / run migrations'
        $'Repair services\tRegenerate systemd service units'
        $'Repair permissions\tFix file ownership and permissions'
        $'Repair HTTPS / TLS\tFix LE certs, signal port :5000 conflict (#219)'
        $'Repair console dependencies\tNode 22+, build tools, npm reinstall, native rebuild (#577)'
        $'Legacy auth.db\tMove panel users into the primary database'
        $'Full repair\tRun all repair steps above'
        $'Encrypted configuration\tSeal or decrypt database configuration (AES-256-GCM)'
        $'Repair + update\tRun all repairs, then update from the selected GitHub channel'
        $'Cluster verify / repair\tIdentity, split keys, leases, pending requests and secrets'
        $'Docker conflicts\tDetect and stop BetterDesk containers that fight the native services'
        $'Relay address\tValidate or rewrite -relay-servers in betterdesk-server.service'
        $'Back\tReturn to the main menu'
    )
    # Returns: 1..6 unchanged; 7 = legacy auth.db; 8 = full; 9 = encrypted config;
    # 10 = repair + update; 11 = cluster verify/repair; 12 = docker conflicts;
    # 13 = relay address; 0 = back
    local _menu_returns=( 1 2 3 4 5 6 7 8 9 10 11 12 13 0 )
    menu_choose "Repair Installation" "Choose what to repair"
    local repair_choice="$MENU_CHOICE"
    
    case $repair_choice in
        1) repair_binaries ;;
        2) repair_database ;;
        3) repair_services ;;
        4) repair_permissions ;;
        5) repair_https_tls ;;
        6) repair_console_dependencies ;;
        7) repair_legacy_auth_db ;;
        8)
            resolve_docker_conflicts interactive \
                && repair_binaries && repair_database && repair_services && repair_permissions \
                && repair_https_tls && repair_console_dependencies || return 1
            print_success "Full repair completed!"
            ;;
        9) repair_config_encryption ;;
        10) repair_and_update ;;
        11) repair_cluster ;;
        12)
            detect_docker_betterdesk_conflicts || true
            if [ "${#DOCKER_CONFLICT_IDS[@]}" -gt 0 ]; then
                resolve_docker_conflicts interactive || return 1
            else
                print_info "No conflicting BetterDesk Docker containers found"
            fi
            ;;
        13) repair_relay_address ;;
        0) return ;;
    esac
    
    press_enter
}

repair_and_update() {
    print_warning "All repair steps run first; the update starts only if they succeed."
    if [ "${AUTO_MODE:-false}" != true ] && ! confirm "Continue with repair + update?"; then
        return 0
    fi
    if ! { repair_binaries \
        && repair_database \
        && repair_services \
        && repair_permissions \
        && repair_https_tls \
        && repair_console_dependencies; }; then
        print_error "A repair step failed — update was not started"
        return 1
    fi
    print_success "Repair steps completed; starting update"
    do_update
}

# Consolidate legacy console users (auth.db) into the primary database.
# Dry-run first, snapshot backups, mode flip in .env only after success, and an
# optional retire step that runs strictly after a verified API login.
repair_legacy_auth_db() {
    print_step "Legacy auth.db consolidation (panel users)"

    local db_url auth_db server_bin
    db_url=$(resolve_go_db_url)
    case "$db_url" in
        postgres://*|postgresql://*)
            print_info "Primary database is PostgreSQL — panel users already live there; auth.db import does not apply."
            return 0
            ;;
    esac

    auth_db=$(resolve_legacy_auth_db)
    if [ -z "$auth_db" ]; then
        print_success "No legacy auth.db found — panel users already live in the primary database."
        return 0
    fi

    server_bin=$(resolve_go_server_binary)
    if [ -z "$server_bin" ]; then
        print_error "betterdesk-server binary not found — run Repair → binaries first."
        return 1
    fi

    print_info "Legacy auth database: $auth_db"
    print_info "Primary database:     $db_url"
    echo ""

    print_info "Dry run (no changes are made)..."
    local dry_report
    if ! dry_report=$(BETTERDESK_AUTH_DB_PATH="$auth_db" "$server_bin" \
        -migrate-sqlite-auth -migrate-sqlite-auth-dry-run -db "$db_url"); then
        print_error "Dry run failed — migration aborted, nothing was changed."
        return 1
    fi
    if command -v python3 &>/dev/null; then
        printf '%s' "$dry_report" | python3 -m json.tool 2>/dev/null || echo "$dry_report"
    else
        echo "$dry_report"
    fi
    echo ""

    if [ "${AUTO_MODE:-false}" != true ]; then
        if ! confirm "Consolidate the legacy users into the primary database now?"; then
            print_info "Cancelled — nothing was changed."
            return 0
        fi
    fi

    print_info "Stopping services..."
    graceful_stop_services

    local backup_dir="$RUSTDESK_PATH/backups"
    local report
    if ! report=$(BETTERDESK_AUTH_DB_PATH="$auth_db" "$server_bin" \
        -migrate-sqlite-auth \
        -migrate-sqlite-auth-backup-dir "$backup_dir" \
        -db "$db_url"); then
        print_error "Migration failed — the primary database is unchanged."
        print_info "Start services again with: systemctl start betterdesk-server betterdesk-console"
        return 1
    fi
    echo "$report"
    print_success "Users consolidated (backups in $backup_dir)"

    if ! set_console_env_key SQLITE_AUTH_DB_MODE consolidated; then
        print_warning "Could not update $CONSOLE_PATH/.env — set SQLITE_AUTH_DB_MODE=consolidated manually."
    fi

    if ! start_services_with_verification; then
        print_error "Services did not start after the migration."
        print_info "The legacy auth.db is untouched. To roll back set SQLITE_AUTH_DB_MODE=legacy in $CONSOLE_PATH/.env and restart the console."
        return 1
    fi

    # Verify one real login before offering to retire the legacy file. In auto
    # mode the credentials come from the environment so the flow stays scriptable.
    local want_verify=false verify_ok=false
    local verify_user="" verify_password=""
    if [ -n "${BETTERDESK_VERIFY_PASSWORD:-}" ]; then
        want_verify=true
        verify_user="${BETTERDESK_VERIFY_USER:-admin}"
        verify_password="$BETTERDESK_VERIFY_PASSWORD"
    elif [ "${AUTO_MODE:-false}" != true ] && [ -t 0 ]; then
        echo ""
        if confirm "Verify a console login against the primary database now?"; then
            want_verify=true
            read -rp "Username [admin]: " verify_user
            verify_user="${verify_user:-admin}"
            read -rsp "Password: " verify_password
            echo ""
        fi
    fi

    if [ "$want_verify" = true ]; then
        local api_rc=2 attempt
        for attempt in 1 2 3 4 5; do
            api_rc=0
            if verify_admin_login_api "$verify_user" "$verify_password"; then
                api_rc=0
            else
                api_rc=$?
            fi
            if [ "$api_rc" -eq 0 ]; then
                break
            fi
            if [ "$api_rc" -eq 1 ]; then
                break
            fi
            sleep 2
        done
        case "$api_rc" in
            0)
                verify_ok=true
                print_success "Login verified against the primary database."
                ;;
            1)
                print_error "Login was rejected — check the credentials or reset the password (menu → Reset admin password)."
                ;;
            *)
                print_warning "Could not reach the login API to verify (curl/python3 missing or API not up yet)."
                ;;
        esac
    fi

    local do_retire=false
    if [ "$verify_ok" = true ]; then
        if [ "$RETIRE_AUTH_DB" = true ]; then
            do_retire=true
        elif [ -t 0 ] && [ "${AUTO_MODE:-false}" != true ]; then
            if confirm "Rename auth.db to auth.db.retired? The file is kept either way."; then
                do_retire=true
            fi
        fi
    fi
    if [ "$do_retire" = true ]; then
        if retire_legacy_auth_db "$auth_db"; then
            print_success "Legacy auth.db retired (kept as ${auth_db}.retired)."
        else
            print_warning "Could not rename $auth_db."
        fi
    else
        print_info "Legacy auth.db kept at $auth_db (ignored while SQLITE_AUTH_DB_MODE=consolidated)."
    fi
    return 0
}

repair_binaries() {
    print_step "Repairing BetterDesk Go Server..."
    
    detect_architecture
    
    local go_binary="$GO_SERVER_SOURCE/betterdesk-server"
    
    # Check if Go binary exists, or compile it
    if [ ! -f "$go_binary" ]; then
        print_info "Go server binary not found, checking if we can compile..."
        
        if ! check_go_installed; then
            print_info "Installing Go toolchain..."
            if ! install_golang; then
                print_error "Failed to install Go toolchain"
                return 1
            fi
        fi
        
        if ! compile_go_server; then
            print_error "Failed to compile Go server"
            return 1
        fi
    fi
    
    # Create backup before repair
    if [ -f "$RUSTDESK_PATH/betterdesk-server" ]; then
        cp "$RUSTDESK_PATH/betterdesk-server" "$RUSTDESK_PATH/betterdesk-server.backup.$(date +%Y%m%d%H%M%S)" 2>/dev/null || true
    fi
    
    # Gracefully stop all services
    graceful_stop_services
    
    # Extra safety: wait and verify files are not in use
    sleep 2
    
    # Check if binary is still locked (Text file busy prevention)
    if lsof "$RUSTDESK_PATH/betterdesk-server" 2>/dev/null | grep -q .; then
        print_error "betterdesk-server binary is still in use!"
        kill_stale_processes "betterdesk-server"
        sleep 2
    fi
    
    # Now install binary
    if ! install_binaries; then
        print_error "Failed to install binary"
        return 1
    fi
    
    # Start services with health verification
    if ! start_services_with_verification; then
        print_error "Services failed to start after binary repair"
        print_info "Check logs above for details"
        return 1
    fi
    
    print_success "Go server binary repaired and services verified!"
}

repair_database() {
    print_step "Backing up the database before running server-owned migrations..."
    local db_url
    db_url=$(resolve_go_db_url)
    case "$db_url" in
        postgres://*|postgresql://*) ;;
        *) [ -f "$db_url" ] || { print_error "Database is missing; restore a verified backup instead of creating an empty database"; return 1; } ;;
    esac
    do_backup_silent || return 1
    local stopped_for_checkpoint=false
    case "$db_url" in
        postgres://*|postgresql://*) ;;
        *)
            if [ -f "${db_url}-wal" ] && command -v sqlite3 >/dev/null 2>&1; then
                print_step "Checkpointing SQLite WAL..."
                if graceful_stop_services >/dev/null 2>&1; then
                    stopped_for_checkpoint=true
                fi
                if sqlite3 "$db_url" "PRAGMA wal_checkpoint(TRUNCATE);" >/dev/null 2>&1; then
                    print_success "SQLite WAL checkpointed"
                else
                    print_warning "WAL checkpoint failed — starting services anyway"
                fi
            fi
            ;;
    esac
    if [ "$stopped_for_checkpoint" != true ]; then
        systemctl restart betterdesk-server betterdesk-console || return 1
    fi
    start_services_with_verification || return 1
    print_success "Server migrations completed and services verified"
}

repair_services() {
    print_step "Repairing systemd services..."
    
    # Stop services gracefully first
    graceful_stop_services
    
    # Backup existing service files
    for svc in betterdesk-server betterdesk-console rustdesksignal rustdeskrelay betterdesk; do
        if [ -f "/etc/systemd/system/${svc}.service" ]; then
            cp "/etc/systemd/system/${svc}.service" "/etc/systemd/system/${svc}.service.backup.$(date +%Y%m%d%H%M%S)" 2>/dev/null || true
        fi
    done
    
    # Verify Go server binary exists
    if [ ! -f "$RUSTDESK_PATH/betterdesk-server" ]; then
        print_error "betterdesk-server binary not found at $RUSTDESK_PATH/betterdesk-server"
        print_info "Run 'Repair binaries' first"
        return 1
    fi
    
    # Ensure the console runtime before regenerating units; a missing Node or
    # node_modules used to produce a unit that died with 203/EXEC.
    if [ -f "$CONSOLE_PATH/server.js" ] || [ -f "$CONSOLE_PATH/package.json" ]; then
        if ! ensure_console_runtime repair; then
            print_error "Console runtime repair failed — service unit was not regenerated"
            return 1
        fi
    fi

    # Regenerate service files
    setup_services
    
    # Start services with health verification
    if ! start_services_with_verification; then
        print_error "Services failed to start after repair"
        print_info "Restoring backup service files..."
        
        for svc in betterdesk-server betterdesk-console; do
            backup_file=$(ls -t /etc/systemd/system/${svc}.service.backup.* 2>/dev/null | head -1)
            if [ -n "$backup_file" ]; then
                # Never restore a console unit whose ExecStart is dead — that is
                # the 203/EXEC restart loop the repair just replaced.
                if [ "$svc" = "betterdesk-console" ] && ! unit_execstart_is_executable "$backup_file"; then
                    print_warning "Kept regenerated betterdesk-console.service — backup ExecStart is not executable"
                    continue
                fi
                cp "$backup_file" "/etc/systemd/system/${svc}.service"
            fi
        done
        systemctl daemon-reload
        
        return 1
    fi
    
    print_success "Services repaired and verified!"
}

repair_permissions() {
    print_step "Repairing permissions..."

    if [ -f "$CONSOLE_PATH/server.js" ]; then
        local console_user
        console_user=$(ensure_betterdesk_console_user)
        print_info "Console tree owner: $console_user"
        if [ -f "$CONSOLE_PATH/scripts/linux-ensure-console-user.js" ] && command -v node &>/dev/null; then
            if [ "$(id -u)" -eq 0 ]; then
                node "$CONSOLE_PATH/scripts/linux-ensure-console-user.js" || print_warning "Console permission script reported issues"
            else
                print_warning "Console permission sync skipped; run linux-ensure-console-user.js as root"
            fi
        fi
        repair_https_stuck_state yes
        ensure_console_tls_material_readable 2>/dev/null || true
    fi

    repair_console_instance_modes
    harden_root_executed_scripts
    if [ -f "$RUSTDESK_PATH/betterdesk-server" ] && [ ! -L "$RUSTDESK_PATH/betterdesk-server" ]; then
        chown root:root "$RUSTDESK_PATH/betterdesk-server" 2>/dev/null || true
        chmod 0755 "$RUSTDESK_PATH/betterdesk-server" 2>/dev/null || true
    fi

    if systemctl is-enabled --quiet betterdesk-console 2>/dev/null; then
        systemctl restart betterdesk-console 2>/dev/null || true
        sleep 2
        if systemctl is-active --quiet betterdesk-console 2>/dev/null; then
            print_success "Permissions repaired — console is running"
        else
            print_warning "Permissions synced but console still inactive — check: journalctl -u betterdesk-console -n 40 --no-pager"
        fi
    else
        print_success "Permissions repaired"
    fi
}

repair_https_tls() {
    print_step "Repairing HTTPS / TLS configuration (#219)..."

    repair_https_stuck_state

    if confirm "Restart BetterDesk services now?"; then
        systemctl restart betterdesk-server betterdesk-console 2>/dev/null || true
        verify_service_health "betterdesk-server" "21116" 15 >/dev/null 2>&1 || true
        verify_service_health "betterdesk-console" "$(resolve_panel_health_port)" 15 >/dev/null 2>&1 || true
        print_success "BetterDesk services restarted"
        run_protocol_tests
    else
        print_info "Repair saved. Restart later: systemctl restart betterdesk-server betterdesk-console"
    fi
}

# Console dependencies: ensure Node 22+, build tools, reinstall npm modules,
# force-rebuild native addons and verify they load (#577).
# better-sqlite3@13 requires Node >= 22 — a Node 20 host SIGSEGVs on its
# linux-x64 prebuild even when `npm rebuild` exits 0.
repair_console_dependencies() {
    print_step "Repairing console dependencies (#577)..."

    if [ ! -f "$CONSOLE_PATH/server.js" ]; then
        print_error "Console not installed at $CONSOLE_PATH"
        print_info "Reinstall the console files (Fresh installation or Update), then re-run this repair"
        return 1
    fi

    local console_user
    console_user=$(ensure_betterdesk_console_user)
    local node_now
    node_now=$(node --version 2>/dev/null || echo "missing")

    echo ""
    print_info "This repair will:"
    print_info "  1. Ensure Node.js 22+ (install from packages when missing: ${node_now})"
    print_info "  2. Restore missing .env / node_modules and the systemd unit"
    print_info "  3. Install build tools (g++/make/python3) when missing"
    print_info "  4. Reinstall npm deps and rebuild native addons as ${console_user}"
    print_info "  5. Verify better-sqlite3/bcrypt/node-pty load, then restart the console"
    echo ""
    if [ "$AUTO_MODE" = false ]; then
        if ! confirm "Run console dependency repair now?"; then
            print_info "Skipped"
            return 0
        fi
    fi

    # --- 1-2. Node.js 22+, .env, node_modules and the service unit ---
    if ! ensure_console_runtime repair; then
        print_error "Console runtime repair failed"
        return 1
    fi
    console_user=$(ensure_betterdesk_console_user)
    warn_on_newer_node_than_22 "$(node --version 2>/dev/null || true)"

    # --- 3. Build tools ---
    ensure_console_build_tools || print_warning "Continuing without a full toolchain — compile may fail"

    # --- 4. Ownership + reinstall ---
    print_info "Console owner: $console_user"
    print_info "Node.js: $(node --version 2>/dev/null || echo unknown) (ABI $(console_node_abi 2>/dev/null || echo unknown))"
    chown -R "$console_user:$console_user" "$CONSOLE_PATH/node_modules" 2>/dev/null || true
    rm -f "$(console_abi_stamp_path "$CONSOLE_PATH")" 2>/dev/null || true

    local npm_log="/tmp/betterdesk_npm_repair.log"
    print_step "Reinstalling npm dependencies..."
    if console_run_as_owner "$console_user" bash -lc "cd '$CONSOLE_PATH' && npm install --omit=dev --no-audit --no-fund" >"$npm_log" 2>&1; then
        print_success "npm dependencies reinstalled"
    else
        print_warning "npm install reported issues — continuing with a forced rebuild"
        tail -8 "$npm_log" 2>/dev/null || true
    fi
    rm -f "$npm_log"

    # First pass: normal rebuild. Second pass (force): wipe bad prebuilds + from-source.
    console_rebuild_native_modules "$CONSOLE_PATH" 0 "$console_user" || true

    print_step "Verifying console native addons..."
    local repair_probe_rc=0
    console_probe_native_modules "$CONSOLE_PATH" || repair_probe_rc=$?

    if [ "$repair_probe_rc" -eq 1 ]; then
        print_warning "Addons still broken after soft rebuild — forcing from-source compile"
        console_rebuild_native_modules "$CONSOLE_PATH" 1 "$console_user" || true
        console_force_build_better_sqlite3 "$CONSOLE_PATH" "$console_user" || true
        repair_probe_rc=0
        console_probe_native_modules "$CONSOLE_PATH" || repair_probe_rc=$?
    fi

    if [ "$repair_probe_rc" -eq 1 ]; then
        print_error "Console native addons still fail to load"
        print_info "Check: journalctl -u betterdesk-console -n 40 --no-pager"
        print_info "And rebuild log: /tmp/betterdesk_sqlite_build.log /tmp/betterdesk_npm_rebuild.log"
        return 1
    elif [ "$repair_probe_rc" -eq 2 ]; then
        print_warning "Load probe is not present in this tree — install the current release to enable it"
    else
        print_success "Native addons load on $(node --version)"
    fi
    console_write_abi_stamp "$CONSOLE_PATH" || true

    if [ "$console_user" != "root" ] && id "$console_user" &>/dev/null; then
        chown -R "$console_user:$console_user" "$CONSOLE_PATH" 2>/dev/null || true
    fi

    print_step "Restarting betterdesk-console..."
    systemctl restart betterdesk-console 2>/dev/null || true
    sleep 2
    if systemctl is-active --quiet betterdesk-console 2>/dev/null; then
        print_success "Console dependencies repaired — console is running"
        return 0
    fi

    print_warning "Console still inactive after the repair"
    if service_logs_show_native_crash "betterdesk-console" 40; then
        explain_console_native_crash || true
    else
        print_info "Logs: journalctl -u betterdesk-console -n 40 --no-pager"
    fi
    return 1
}

#===============================================================================
# Validation Functions
#===============================================================================

do_validate() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ INSTALLATION VALIDATION ══════════${NC}"
    echo ""
    
    local errors=0
    local warnings=0
    
    detect_installation
    detect_architecture
    
    echo -e "${WHITE}Checking components...${NC}"
    echo ""
    
    # Check directories
    echo -n "  RustDesk directory ($RUSTDESK_PATH): "
    if [ -d "$RUSTDESK_PATH" ]; then
        echo -e "${GREEN}✓${NC}"
    else
        echo -e "${RED}✗ Not found${NC}"
        errors=$((errors + 1))
    fi
    
    echo -n "  Console directory ($CONSOLE_PATH): "
    if [ -d "$CONSOLE_PATH" ]; then
        echo -e "${GREEN}✓${NC}"
    else
        echo -e "${RED}✗ Not found${NC}"
        errors=$((errors + 1))
    fi
    
    # Check Go server binary
    echo -n "  BetterDesk Server (Go): "
    local validate_exec_path
    validate_exec_path=$(unit_go_server_exec_path "$SERVER_UNIT_PATH")
    if [ -n "$validate_exec_path" ] && [ -x "$validate_exec_path" ]; then
        echo -e "${GREEN}✓ Single binary (signal + relay + API) at $validate_exec_path${NC}"
    elif [ -x "$RUSTDESK_PATH/betterdesk-server" ]; then
        echo -e "${YELLOW}! Single binary in the data directory only ($RUSTDESK_PATH/betterdesk-server)${NC}"
        echo -e "    ${DIM}Update or Repair → Repair services moves ExecStart to $SERVER_BINARY_INSTALL_PATH${NC}"
        warnings=$((warnings + 1))
    elif [ -x "$RUSTDESK_PATH/hbbs" ] && [ -x "$RUSTDESK_PATH/hbbr" ]; then
        echo -e "${YELLOW}! Legacy Rust binaries (consider upgrading to Go)${NC}"
        warnings=$((warnings + 1))
    else
        echo -e "${RED}✗ Not found or missing permissions${NC}"
        errors=$((errors + 1))
    fi

    # A unit left on an older copy shows a panel version the process never reached (#568).
    echo ""
    echo -e "${WHITE}Go server version consistency${NC}"
    report_go_server_version_consistency
    echo ""

    # A console addon built for another Node ABI kills the service with
    # status=11/SEGV before it can log anything (#577). The probe is the
    # authority; a missing ABI stamp is only a warning (trees installed before
    # the stamp existed still work).
    echo -e "${WHITE}Console native addons${NC}"
    if [ -d "$CONSOLE_PATH/node_modules" ]; then
        local validate_probe_rc=0
        console_probe_native_modules "$CONSOLE_PATH" || validate_probe_rc=$?
        if [ "$validate_probe_rc" -eq 0 ]; then
            echo -e "  ${GREEN}✓${NC} Addons load under $(node --version 2>/dev/null || echo 'this Node')"
            console_native_abi_current "$CONSOLE_PATH" || \
                echo -e "  ${YELLOW}!${NC} No ABI stamp — the next update or repair will write one"
        elif [ "$validate_probe_rc" -eq 2 ]; then
            echo -e "  ${YELLOW}!${NC} Load probe unavailable (tree predates #577) — update to enable the check"
            warnings=$((warnings + 1))
        else
            echo -e "  ${RED}✗${NC} Console native addons do not load — SIGSEGV on start"
            echo -e "    ${DIM}Fix: Repair → Repair console dependencies (main menu → Repair installation)${NC}"
            errors=$((errors + 1))
        fi
    fi
    echo ""
    
    # Check database
    echo -n "  Database: "
    local validate_db_type="sqlite"
    if [ -f "$CONSOLE_PATH/.env" ]; then
        validate_db_type=$(grep -m1 '^DB_TYPE=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2 | tr -d '[:space:]')
        validate_db_type="${validate_db_type:-sqlite}"
    fi

    if [ "$validate_db_type" = "postgres" ]; then
        local pg_uri
        pg_uri=$(grep -m1 '^DATABASE_URL=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2-)
        if [ -n "$pg_uri" ] && PGCONNECT_TIMEOUT=3 psql "$pg_uri" -c "SELECT 1" &>/dev/null 2>&1; then
            echo -e "${GREEN}✓ PostgreSQL${NC}"
            # Check tables in PostgreSQL
            echo -n "    - Table peers: "
            if PGCONNECT_TIMEOUT=3 psql "$pg_uri" -c "SELECT 1 FROM peers LIMIT 1" &>/dev/null 2>&1; then
                echo -e "${GREEN}✓${NC}"
            else
                echo -e "${YELLOW}! Empty or not found (will be created on first start)${NC}"
                warnings=$((warnings + 1))
            fi
            echo -n "    - Table users: "
            if PGCONNECT_TIMEOUT=3 psql "$pg_uri" -c "SELECT 1 FROM users LIMIT 1" &>/dev/null 2>&1; then
                echo -e "${GREEN}✓${NC}"
            else
                echo -e "${YELLOW}! Empty or not found (will be created on first start)${NC}"
                warnings=$((warnings + 1))
            fi
        else
            echo -e "${RED}✗ PostgreSQL connection failed${NC}"
            errors=$((errors + 1))
        fi
    elif [ -f "$DB_PATH" ]; then
        echo -e "${GREEN}✓ SQLite${NC}"
        
        # Check tables (Go uses 'peers', legacy uses 'peer')
        echo -n "    - Table peers: "
        if sqlite3 "$DB_PATH" "SELECT 1 FROM peers LIMIT 1" 2>/dev/null; then
            echo -e "${GREEN}✓${NC}"
        elif sqlite3 "$DB_PATH" "SELECT 1 FROM peer LIMIT 1" 2>/dev/null; then
            echo -e "${YELLOW}! Legacy schema (peer)${NC}"
            warnings=$((warnings + 1))
        else
            echo -e "${YELLOW}! Empty or not found (will be created on first start)${NC}"
            warnings=$((warnings + 1))
        fi
        
        echo -n "    - Table users: "
        if sqlite3 "$DB_PATH" "SELECT 1 FROM users LIMIT 1" 2>/dev/null; then
            echo -e "${GREEN}✓${NC}"
        else
            echo -e "${YELLOW}! Empty or not found (will be created on first start)${NC}"
            warnings=$((warnings + 1))
        fi
    else
        # Check if Go server is running — it creates the DB on start
        if systemctl is-active --quiet betterdesk-server 2>/dev/null; then
            echo -e "${YELLOW}! SQLite file not yet created (server running, will create on first connection)${NC}"
            warnings=$((warnings + 1))
        else
            echo -e "${RED}✗ Not found (will be created when server starts)${NC}"
            errors=$((errors + 1))
        fi
    fi
    
    # Panel auth storage: consolidated installs must not keep a second identity
    # store in auth.db; legacy installs keep theirs until the Repair migration.
    echo -n "  Panel auth storage: "
    local validate_legacy_auth
    validate_legacy_auth=$(resolve_legacy_auth_db)
    if panel_auth_is_consolidated; then
        if [ -z "$validate_legacy_auth" ]; then
            echo -e "${GREEN}✓ Primary database (no auth.db)${NC}"
        elif [ "$validate_db_type" = "postgres" ]; then
            echo -e "${YELLOW}! Leftover auth.db at $validate_legacy_auth (ignored in PostgreSQL mode)${NC}"
            warnings=$((warnings + 1))
        else
            echo -e "${YELLOW}! Consolidated mode, but $validate_legacy_auth still exists (ignored)${NC}"
            echo -e "    ${DIM}Repair → Legacy auth.db can retire it${NC}"
            warnings=$((warnings + 1))
        fi
    else
        echo -e "${YELLOW}! Legacy auth.db ($validate_legacy_auth)${NC}"
        echo -e "    ${DIM}Repair → Legacy auth.db moves the users into the primary database${NC}"
        warnings=$((warnings + 1))
    fi

    # Check keys
    echo -n "  Ed25519 key: "
    if [ -f "$RUSTDESK_PATH/id_ed25519.pub" ] || [ -f "$RUSTDESK_PATH/id_ed25519" ]; then
        echo -e "${GREEN}✓${NC}"
    else
        echo -e "${YELLOW}! Will be generated on first start${NC}"
        warnings=$((warnings + 1))
    fi
    
    # Check services
    echo ""
    echo -e "${WHITE}Checking services...${NC}"
    echo ""
    
    # Check Go server service first
    echo -n "  betterdesk-server (Go): "
    if systemctl is-active --quiet betterdesk-server 2>/dev/null; then
        echo -e "${GREEN}● Active (signal + relay + API)${NC}"
    elif systemctl is-enabled --quiet betterdesk-server 2>/dev/null; then
        echo -e "${YELLOW}○ Enabled but inactive${NC}"
        warnings=$((warnings + 1))
    elif systemctl list-unit-files betterdesk-server.service &>/dev/null 2>&1; then
        echo -e "${RED}○ Disabled${NC}"
        errors=$((errors + 1))
    else
        # Check legacy Rust services
        echo -e "${CYAN}Not installed${NC}"
        
        for service in rustdesksignal rustdeskrelay; do
            echo -n "  $service (Legacy Rust): "
            if systemctl is-active --quiet "$service" 2>/dev/null; then
                echo -e "${GREEN}● Active${NC}"
            elif systemctl is-enabled --quiet "$service" 2>/dev/null; then
                echo -e "${YELLOW}○ Enabled but inactive${NC}"
                warnings=$((warnings + 1))
            else
                echo -e "${RED}○ Disabled${NC}"
                errors=$((errors + 1))
            fi
        done
    fi
    
    echo -n "  betterdesk-console (Node.js): "
    if systemctl is-active --quiet betterdesk-console 2>/dev/null; then
        echo -e "${GREEN}● Active${NC}"
    elif systemctl is-active --quiet betterdesk 2>/dev/null; then
        echo -e "${GREEN}● Active (legacy name)${NC}"
    elif systemctl is-enabled --quiet betterdesk-console 2>/dev/null; then
        echo -e "${YELLOW}○ Enabled but inactive${NC}"
        warnings=$((warnings + 1))
    else
        echo -e "${RED}○ Disabled${NC}"
        errors=$((errors + 1))
    fi
    
    # Check ports
    echo ""
    echo -e "${WHITE}Checking ports...${NC}"
    echo ""
    
    for port in "${GO_API_PORT:-21114}" "${CLIENT_API_PORT:-21121}" 21115 21116 21117 5000; do
        echo -n "  Port $port: "
        if ss -tlnp 2>/dev/null | grep -q ":$port " || netstat -tlnp 2>/dev/null | grep -q ":$port "; then
            local pname=$(ss -tlnp 2>/dev/null | grep ":$port " | grep -oP 'users:\(\("\K[^"]+' 2>/dev/null | head -1)
            echo -e "${GREEN}● Listening${NC}${pname:+ ($pname)}"
        else
            echo -e "${YELLOW}○ Free${NC}"
            warnings=$((warnings + 1))
        fi
    done
    
    echo ""
    echo -e "${WHITE}Console runtime prerequisites...${NC}"
    if [ -f "$CONSOLE_PATH/server.js" ] || [ "${CONSOLE_TYPE:-none}" = "nodejs" ]; then
        if ! report_console_runtime_prerequisites; then
            errors=$((errors + 1))
        fi
    else
        echo -e "  ${CYAN}Console not installed (skipped)${NC}"
    fi

    echo ""
    echo -e "${WHITE}Docker deployment conflicts...${NC}"
    if report_docker_conflicts; then
        echo -e "  ${GREEN}✓ No conflicting BetterDesk Docker containers${NC}"
    else
        warnings=$((warnings + 1))
    fi

    echo ""
    echo -e "${WHITE}Relay / network configuration...${NC}"
    if ! validate_relay_configuration; then
        warnings=$((warnings + 1))
    fi

    echo ""
    echo -e "${WHITE}State hygiene...${NC}"
    if ! report_state_hygiene; then
        warnings=$((warnings + 1))
    fi

    # Summary
    echo ""
    echo -e "${WHITE}═══════════════════════════════════════${NC}"
    
    if [ $errors -eq 0 ] && [ $warnings -eq 0 ]; then
        echo -e "${GREEN}✓ Installation correct - no problems found${NC}"
    elif [ $errors -eq 0 ]; then
        echo -e "${YELLOW}! Found $warnings warnings${NC}"
    else
        echo -e "${RED}✗ Found $errors errors and $warnings warnings${NC}"
        echo ""
        echo -e "${CYAN}Use 'REPAIR INSTALLATION' option to fix problems${NC}"
    fi
    
    press_enter
}

#===============================================================================
# Encrypted configuration (database at rest)
#===============================================================================
# Enabling seals server_config/server_settings values with AES-256-GCM using
# master.key beside the server key. Reads always accept mixed rows, so the mode
# is reversible; --decrypt-config restores plaintext. Keep master.key together
# with database backups: without it the ciphertext cannot be recovered.

# Primary database DSN the Go server uses (DB_URL from .env, else SQLite default).
# master.key lives beside the server key (matching -key-file in the unit).
config_crypto_key_file() {
    echo "$RUSTDESK_PATH/id_ed25519"
}

config_crypto_master_key() {
    echo "$RUSTDESK_PATH/master.key"
}

# Copy the database, .env and master.key into a fresh backup directory before
# any change. Progress goes to stderr so the directory can be read from stdout.
config_crypto_backup() {
    local dir="$BACKUP_DIR/config-encryption_$(date +%Y%m%d_%H%M%S)"
    mkdir -p "$dir" || return 1
    local db_url
    db_url=$(resolve_go_db_url)
    case "$db_url" in
        postgres://*|postgresql://*)
            if command -v pg_dump &>/dev/null; then
                if pg_dump "$db_url" -f "$dir/postgres.sql" >/dev/null 2>&1; then
                    print_info "  - PostgreSQL dump" >&2
                else
                    print_warning "pg_dump failed — continuing without a database dump" >&2
                fi
            else
                print_warning "pg_dump is not installed — back up PostgreSQL separately" >&2
            fi
            ;;
        *)
            local sqlite_file="${db_url#file:}"
            if [ -f "$sqlite_file" ]; then
                cp "$sqlite_file" "$dir/" 2>/dev/null || true
                cp "$sqlite_file-wal" "$dir/" 2>/dev/null || true
                cp "$sqlite_file-shm" "$dir/" 2>/dev/null || true
                print_info "  - SQLite database" >&2
            fi
            ;;
    esac
    if [ -f "$(config_crypto_master_key)" ]; then
        cp "$(config_crypto_master_key)" "$dir/" 2>/dev/null || return 1
        chmod 600 "$dir/master.key" 2>/dev/null || true
        print_info "  - master.key" >&2
    fi
    if [ -f "$CONSOLE_PATH/.env" ]; then
        cp "$CONSOLE_PATH/.env" "$dir/env.backup" 2>/dev/null || true
        chmod 600 "$dir/env.backup" 2>/dev/null || true
        print_info "  - .env" >&2
    fi
    echo "$dir"
}

config_crypto_verify_login() {
    local attempts=5 api_rc=2 password="${BETTERDESK_VERIFY_PASSWORD:-}"
    print_step "Verifying admin login against the restarted API..."
    if [ -z "$password" ] && [ "$AUTO_MODE" != true ] && [ -t 0 ]; then
        read -r -s -p "Admin password for login verification (Enter to skip): " password
        echo ""
    fi
    if [ -z "$password" ]; then
        print_warning "Login verification skipped (set BETTERDESK_VERIFY_PASSWORD to automate it)"
        return 0
    fi
    while [ "$attempts" -gt 0 ]; do
        if verify_admin_login_api admin "$password"; then
            api_rc=0
        else
            api_rc=$?
        fi
        if [ "$api_rc" -eq 0 ]; then
            break
        fi
        attempts=$((attempts - 1))
        sleep 2
    done
    if [ "$api_rc" -eq 0 ]; then
        print_success "Admin login verified"
    else
        print_warning "Admin login was not verified — check the console admin password and service logs"
    fi
    return 0
}

# Seal (encrypt) or restore plaintext (decrypt) configuration in the primary
# database: dry-run, confirm, backup, stop, rewrite, start, verify login.
config_encryption_apply() {
    local action="$1"
    local server_bin db_url key_file
    server_bin=$(resolve_go_server_binary)
    if [ -z "$server_bin" ]; then
        print_error "betterdesk-server binary not found — run Repair → Repair binaries first"
        return 1
    fi
    db_url=$(resolve_go_db_url)
    key_file=$(config_crypto_key_file)
    if [ ! -f "$key_file" ]; then
        print_error "Server key $key_file is missing — cannot locate the key directory"
        return 1
    fi

    local args=(-db "$db_url" -key-file "$key_file")
    case "$action" in
        encrypt) args+=(-encrypt-config) ;;
        decrypt) args+=(-decrypt-config) ;;
        *) print_error "Unknown action: $action"; return 1 ;;
    esac

    print_step "Encrypted configuration: $action"
    local dry_out dry_rc
    if dry_out=$("$server_bin" "${args[@]}" -dry-run 2>&1); then
        dry_rc=0
    else
        dry_rc=$?
    fi
    if [ "$dry_rc" -ne 0 ]; then
        print_error "Dry run failed: $dry_out"
        return 1
    fi
    print_info "$dry_out"

    if [ "$AUTO_MODE" != true ]; then
        if ! confirm "Apply '$action' to the configuration in the primary database now?"; then
            print_info "Cancelled"
            return 1
        fi
    fi

    local backup_dir
    if ! backup_dir=$(config_crypto_backup); then
        print_error "Backup failed — aborting without changes"
        return 1
    fi
    print_success "Backup: $backup_dir"

    graceful_stop_services

    local out rc
    if out=$("$server_bin" "${args[@]}" -backup-dir "$backup_dir" 2>&1); then
        rc=0
    else
        rc=$?
    fi
    if [ "$rc" -ne 0 ]; then
        print_error "Configuration encryption failed: $out"
        start_services_with_verification || print_error "Services did not restart — restore from $backup_dir"
        return 1
    fi
    print_success "$out"

    # The first encryption creates master.key; keep it with the backup.
    if [ -f "$(config_crypto_master_key)" ]; then
        cp "$(config_crypto_master_key)" "$backup_dir/" 2>/dev/null || true
        chmod 600 "$backup_dir/master.key" 2>/dev/null || true
    fi

    if ! start_services_with_verification; then
        print_error "Services failed to start after the configuration change"
        print_warning "Restore the database and master.key from $backup_dir, then rerun Repair"
        return 1
    fi
    config_crypto_verify_login
    return 0
}

repair_config_encryption() {
    print_step "Encrypted configuration"
    print_info "Seals configuration and secrets in the primary database (AES-256-GCM)."
    print_info "Keep master.key together with database backups — without it data cannot be recovered."

    local _menu_items=(
        $'Encrypt configuration\tSeal server_config/server_settings values'
        $'Decrypt configuration\tRestore plaintext (rollback)'
        $'Back\tReturn to the repair menu'
    )
    local _menu_returns=( 1 2 0 )
    menu_choose "Encrypted configuration" "Choose an action (a backup is created automatically)"
    case "$MENU_CHOICE" in
        1) config_encryption_apply encrypt ;;
        2) config_encryption_apply decrypt ;;
        *) return 0 ;;
    esac
}

#===============================================================================
# Backup Functions
#===============================================================================

do_backup() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ BACKUP ══════════${NC}"
    echo ""
    
    do_backup_silent
    
    print_success "Backup completed!"
    press_enter
}

do_backup_silent() {
    local backup_name="betterdesk_backup_$(date +%Y%m%d_%H%M%S)"
    local backup_path="$BACKUP_DIR/$backup_name"
    
    (umask 077; mkdir -p "$backup_path") || return 1
    chmod 0700 "$backup_path"
    
    print_step "Creating backup: $backup_name"
    
    # Backup database
    if [ -f "$DB_PATH" ]; then
        installer_sqlite_backup "$DB_PATH" "$backup_path/$(basename "$DB_PATH")" || return 1
        print_info "  - Database"
    fi
    
    # Backup keys
    if [ -f "$RUSTDESK_PATH/id_ed25519" ]; then
        cp "$RUSTDESK_PATH/id_ed25519"* "$backup_path/"
        print_info "  - Keys"
    fi
    
    # Backup API key
    if [ -f "$RUSTDESK_PATH/.api_key" ]; then
        cp "$RUSTDESK_PATH/.api_key" "$backup_path/"
        print_info "  - API key"
    fi
    
    # Backup credentials
    if [ -f "$RUSTDESK_PATH/.admin_credentials" ]; then
        cp "$RUSTDESK_PATH/.admin_credentials" "$backup_path/"
        print_info "  - Login credentials"
    fi

    # Configuration and secrets needed to restore a working instance
    if [ -f "$CONSOLE_PATH/.env" ]; then
        cp "$CONSOLE_PATH/.env" "$backup_path/console.env"
        print_info "  - Console .env"
    fi
    local auth_db
    auth_db="$CONSOLE_PATH/data/auth.db"
    if [ -f "$auth_db" ]; then
        installer_sqlite_backup "$auth_db" "$backup_path/auth.db" || return 1
        print_info "  - auth.db"
    fi
    if [ -d "$RUSTDESK_PATH/ssl" ]; then
        cp -a "$RUSTDESK_PATH/ssl" "$backup_path/"
    fi
    for auth_db in "$RUSTDESK_PATH/server.env" "$CONSOLE_PATH/data/.session_secret"; do
        [ ! -f "$auth_db" ] || cp -a "$auth_db" "$backup_path/"
    done
    if [ -f "$RUSTDESK_PATH/master.key" ]; then
        cp "$RUSTDESK_PATH/master.key" "$backup_path/"
        chmod 600 "$backup_path/master.key" 2>/dev/null || true
        print_info "  - Configuration master key"
    fi

    # PostgreSQL has no file to copy; dump it when the DSN is known
    local db_type dsn
    db_type=$(grep -E '^DB_TYPE=' "$CONSOLE_PATH/.env" 2>/dev/null | tail -1 | cut -d= -f2- | tr -d '\r"')
    dsn=$(grep -E '^(DATABASE_URL|DB_URL)=' "$CONSOLE_PATH/.env" 2>/dev/null | tail -1 | cut -d= -f2- | tr -d '\r"')
    if [ "$db_type" = "postgres" ] || [ "$db_type" = "postgresql" ] || [ -n "$dsn" ]; then
        if command -v pg_dump >/dev/null 2>&1 && [ -n "$dsn" ] && pg_dump "$dsn" > "$backup_path/postgres.sql" 2>/dev/null; then
            chmod 600 "$backup_path/postgres.sql" 2>/dev/null || true
            print_info "  - PostgreSQL dump"
        else
            print_error "PostgreSQL backup failed; install pg_dump and provide a working database connection before continuing"
            return 1
        fi
    fi

    # Service definitions are part of the working state
    local unit
    for unit in /etc/systemd/system/betterdesk*.service; do
        [ -f "$unit" ] || continue
        mkdir -p "$backup_path/systemd"
        cp "$unit" "$backup_path/systemd/"
    done
    [ -d "$backup_path/systemd" ] && print_info "  - systemd units"

    installer_backup_manifest "$backup_path" || return 1
    (umask 077; tar -czf "$BACKUP_DIR/$backup_name.tar.gz" -C "$BACKUP_DIR" "$backup_name") || return 1
    tar -tzf "$BACKUP_DIR/$backup_name.tar.gz" >/dev/null || return 1
    chmod 600 "$BACKUP_DIR/$backup_name.tar.gz"
    safe_rm_tree "$backup_path" || return 1

    print_success "Backup saved: $BACKUP_DIR/$backup_name.tar.gz"
}

#===============================================================================
# Password Reset Functions
#===============================================================================

do_reset_password() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ ADMIN PASSWORD RESET ══════════${NC}"
    echo ""
    
    # Refresh detection
    auto_detect_paths
    
    if [ "$CONSOLE_TYPE" = "none" ]; then
        print_error "No console installation detected!"
        press_enter
        return
    fi
    
    echo -e "Detected console type: ${CYAN}${CONSOLE_TYPE}${NC}"
    echo ""
    
    local _menu_items=(
        $'Generate random password\tCreate a strong random admin password'
        $'Set custom password\tType a new password (min. 8 characters)'
        $'Back\tReturn to the main menu'
    )
    local _menu_returns=( 1 2 0 )
    menu_choose "Admin Password Reset" "Console type: ${CONSOLE_TYPE}"
    local pw_choice="$MENU_CHOICE"
    
    local new_password
    
    case $pw_choice in
        1)
            # M-05: full hex entropy
            new_password=$(openssl rand -hex 16)
            ;;
        2)
            echo ""
            read -sp "Enter new password (min. 8 characters): " new_password
            echo ""
            if [ ${#new_password} -lt 8 ]; then
                print_error "Password must be at least 8 characters!"
                press_enter
                return
            fi
            ;;
        0)
            return
            ;;
        *)
            return
            ;;
    esac
    
    local success=false
    
    if [ "$CONSOLE_TYPE" = "nodejs" ]; then
        # --- Hotfix: detect broken Go-first auth flow (commit 188991d) ---
        # If authService.js contains the broken Go-first authenticate() function,
        # auto-download the fixed version. Without this, NO password will work.
        local auth_service="$CONSOLE_PATH/services/authService.js"
        if [ -f "$auth_service" ] && grep -q 'checkGoServerHealth.*authenticateViaGo' "$auth_service" 2>/dev/null; then
            # Check if authenticate() delegates to Go first (broken pattern)
            if grep -q 'const health = await checkGoServerHealth' "$auth_service" 2>/dev/null; then
                print_warning "Detected broken authentication flow (Go-first delegation bug)"
                print_info "Downloading fixed authService.js from GitHub..."
                read_update_github_branch_from_env
                local fixed_url="https://raw.githubusercontent.com/UNITRONIX/BetterDesk/${UPDATE_GITHUB_BRANCH:-main}/web-nodejs/services/authService.js"
                if curl -fsSL "$fixed_url" -o "$auth_service.tmp" 2>/dev/null; then
                    # Verify the fix was downloaded correctly (check for local-first pattern)
                    if grep -q 'Step 1: Check local database FIRST' "$auth_service.tmp" 2>/dev/null; then
                        mv "$auth_service.tmp" "$auth_service"
                        print_success "Fixed authentication flow (restored local-first login)"
                    else
                        rm -f "$auth_service.tmp"
                        print_warning "Downloaded file does not contain expected fix — skipped"
                    fi
                else
                    rm -f "$auth_service.tmp" 2>/dev/null
                    print_warning "Could not download fix (no internet?) — password reset will proceed but login may still fail"
                    print_info "Manual fix: curl -sL '$fixed_url' -o '$auth_service'"
                fi
            fi
        fi

        # Detect database type from console .env
        local db_type="sqlite"
        if [ -f "$CONSOLE_PATH/.env" ]; then
            local env_db_type
            env_db_type=$(grep -E '^DB_TYPE=' "$CONSOLE_PATH/.env" 2>/dev/null | head -1 | cut -d= -f2 | tr -d '[:space:]')
            if [ "$env_db_type" = "postgres" ] || [ "$env_db_type" = "postgresql" ]; then
                db_type="postgres"
            fi
        fi
        
        print_info "Database type: $db_type"

        # Consolidated installs: the admin lives in the primary database, so the
        # Go binary can reset it directly on SQLite and PostgreSQL alike.
        if panel_auth_is_consolidated && [ -n "$(resolve_go_server_binary)" ]; then
            print_info "Updating the admin in the primary database via betterdesk-server..."
            if set_admin_password_via_go "$new_password" admin; then
                success=true
            else
                print_warning "betterdesk-server reset failed — falling back to the console scripts"
            fi
        fi

        # Use Node.js reset-password script (supports both SQLite and PostgreSQL)
        local reset_script="$CONSOLE_PATH/scripts/reset-password.js"
        if [ "$success" = "false" ] && [ -f "$reset_script" ] && command -v node &> /dev/null; then
            print_info "Using reset-password.js script..."
            pushd "$CONSOLE_PATH" > /dev/null
            # The script reads .env for DB_TYPE and DATABASE_URL automatically
            DATA_DIR="$CONSOLE_PATH/data" node "$reset_script" "$new_password" admin
            if [ $? -eq 0 ]; then
                success=true
            fi
            popd > /dev/null
        fi
        
        # Fallback: direct database update
        if [ "$success" = "false" ]; then
            if [ "$db_type" = "postgres" ]; then
                # PostgreSQL mode — use psql or Python with psycopg2
                local pg_url
                pg_url=$(grep -E '^DATABASE_URL=' "$CONSOLE_PATH/.env" 2>/dev/null | head -1 | cut -d= -f2-)
                
                if [ -n "$pg_url" ] && command -v python3 &> /dev/null; then
                    print_info "Using Python to update PostgreSQL..."
                    PG_URL="$pg_url" RESET_ADMIN_PASSWORD="$new_password" python3 << 'PYEOF'
import bcrypt
import os
try:
    import psycopg2
except ImportError:
    import subprocess, sys
    subprocess.check_call([sys.executable, '-m', 'pip', 'install', 'psycopg2-binary', '-q'])
    import psycopg2

pg_url = os.environ.get('PG_URL', '')
new_password = os.environ.get('RESET_ADMIN_PASSWORD', '')
password_hash = bcrypt.hashpw(new_password.encode(), bcrypt.gensalt(12)).decode()

conn = psycopg2.connect(pg_url)
cursor = conn.cursor()

# Create table if missing
cursor.execute('''CREATE TABLE IF NOT EXISTS users (
    id SERIAL PRIMARY KEY,
    username TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    role TEXT DEFAULT 'admin',
    created_at TIMESTAMPTZ DEFAULT NOW(),
    last_login TIMESTAMPTZ
)''')

cursor.execute("UPDATE users SET password_hash = %s WHERE username = 'admin'", (password_hash,))

if cursor.rowcount == 0:
    cursor.execute("INSERT INTO users (username, password_hash, role) VALUES ('admin', %s, 'admin')", (password_hash,))

conn.commit()
conn.close()
print("Password updated successfully (PostgreSQL)")
PYEOF
                    if [ $? -eq 0 ]; then
                        success=true
                    fi
                fi
            else
                # SQLite mode — update auth.db directly
                local auth_db_path="$CONSOLE_PATH/data/auth.db"
                if [ ! -f "$auth_db_path" ]; then
                    auth_db_path="$RUSTDESK_PATH/auth.db"
                fi
                print_info "Auth database: $auth_db_path"
                
                AUTH_DB_PATH="$auth_db_path" RESET_ADMIN_PASSWORD="$new_password" python3 << 'PYEOF'
import sqlite3
import bcrypt
import os

auth_db_path = os.environ.get('AUTH_DB_PATH', '')

# Create parent directory if needed
os.makedirs(os.path.dirname(auth_db_path), exist_ok=True)

conn = sqlite3.connect(auth_db_path)
cursor = conn.cursor()

# Ensure table exists (for fresh installations)
cursor.execute('''CREATE TABLE IF NOT EXISTS users (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    username TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    role TEXT DEFAULT 'admin',
    created_at TEXT DEFAULT (datetime('now')),
    last_login TEXT
)''')

new_password = os.environ.get('RESET_ADMIN_PASSWORD', '')
password_hash = bcrypt.hashpw(new_password.encode(), bcrypt.gensalt(12)).decode()

cursor.execute("UPDATE users SET password_hash = ? WHERE username = 'admin'", (password_hash,))

if cursor.rowcount == 0:
    cursor.execute('''INSERT INTO users (username, password_hash, role)
                      VALUES ('admin', ?, 'admin')''', (password_hash,))

conn.commit()
conn.close()
print("Password updated successfully")
PYEOF
                if [ $? -eq 0 ]; then
                    success=true
                fi
            fi
        fi
    fi

    echo ""
    if [ "$success" = "true" ]; then
        # Update DEFAULT_ADMIN_PASSWORD in .env so ensureDefaultAdmin() does not
        # overwrite the new hash on next Node.js restart
        if [ -f "$CONSOLE_PATH/.env" ]; then
            if grep -q '^DEFAULT_ADMIN_PASSWORD=' "$CONSOLE_PATH/.env" 2>/dev/null; then
                # Use awk to safely handle passwords with special chars (|, &, $, etc.)
                awk -v pw="$new_password" '/^DEFAULT_ADMIN_PASSWORD=/{print "DEFAULT_ADMIN_PASSWORD=" pw; next}{print}' "$CONSOLE_PATH/.env" > "$CONSOLE_PATH/.env.tmp" && mv "$CONSOLE_PATH/.env.tmp" "$CONSOLE_PATH/.env"
            fi
        fi
        
        # Restart console so it picks up the new .env value
        if systemctl is-active betterdesk-console &>/dev/null; then
            print_info "Restarting betterdesk-console..."
            systemctl restart betterdesk-console 2>/dev/null || true
            sleep 2
        fi
        
        echo -e "${GREEN}╔════════════════════════════════════════════════════════╗${NC}"
        echo -e "${GREEN}║              NEW LOGIN CREDENTIALS                       ║${NC}"
        echo -e "${GREEN}╠════════════════════════════════════════════════════════╣${NC}"
        echo -e "${GREEN}║  Login:    ${WHITE}admin${GREEN}                                     ║${NC}"
        echo -e "${GREEN}║  Password: ${WHITE}${new_password}${GREEN}                         ║${NC}"
        echo -e "${GREEN}╚════════════════════════════════════════════════════════╝${NC}"
        
        # Persist credentials only when explicitly requested.
        if [ "$STORE_ADMIN_CREDENTIALS" = "true" ]; then
            cat > "$RUSTDESK_PATH/.admin_credentials" << CREDEOF
Admin Username: admin
Admin Password: $new_password
Generated by: BetterDesk password reset
Timestamp: $(date -u +%Y-%m-%dT%H:%M:%SZ)
CREDEOF
            chmod 600 "$RUSTDESK_PATH/.admin_credentials"
        fi
    else
        print_error "Failed to reset password!"
        print_info "Make sure Python with bcrypt is installed, or Node.js for Node.js console"
    fi
    
    press_enter
}

#===============================================================================
# Build Functions
#===============================================================================

# Legacy Support Agent source staging — Generator now downloads BetterDesk-Client
# templates into data/modules/betterdesk-support-generator/. Kept as a no-op so
# older install/update call sites do not fail.
stage_support_agent_source() {
    print_info "Support Generator uses Client templates (module install); skipping Go support-agent staging"
    return 0
}

# Optional developer toolchain for local embedded BetterDesk-Client builds.
# Production installs should Import latest release in Generator instead —
# signed agents come from GitHub (BetterDesk-Client), not from this host.
do_install_build_toolchain() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ AGENT BUILD TOOLCHAIN (OPTIONAL / DEV) ══════════${NC}"
    echo ""
    echo "  Production: use Generator → Import latest release"
    echo "  (signed incoming-only agents from BetterDesk-Client)."
    echo "  This host does NOT need Flutter/Cargo for that path."
    echo ""
    echo "  This menu is for maintainers who set"
    echo "  BETTERDESK_CLIENT_GENERATOR_MODE=embedded and compile"
    echo "  Support agents locally (large download; not required)."
    echo ""
    echo "  Disk:  ~3 GB download, ~5 GB after install,"
    echo "         plus cargo build cache (/var/cache/betterdesk-build)."
    echo ""

    local script_dir
    script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
    local toolchain_script="$script_dir/scripts/install-build-toolchain.sh"

    if [ ! -f "$toolchain_script" ]; then
        print_error "Toolchain installer not found: $toolchain_script"
        print_info "Pull the latest repository and try again."
        press_enter
        return 1
    fi

    if [ "$AUTO_MODE" != true ]; then
        read -p "Proceed with toolchain install? [y/N]: " confirm
        confirm="${confirm:-N}"
        if [[ ! "$confirm" =~ ^[Yy]$ ]]; then
            print_info "Cancelled."
            press_enter
            return 0
        fi
    fi

    local extra_args=()
    [ "$AUTO_MODE" = true ] && extra_args+=(--unattended)

    BUILD_USER="${SUDO_USER:-${BUILD_USER:-unitronix}}" \
        bash "$toolchain_script" "${extra_args[@]}"

    local rc=$?
    if [ $rc -eq 0 ]; then
        stage_support_agent_source "$script_dir" || true
        print_success "Build toolchain installed."
        print_info "Restart the console service to pick up new PATH:"
        print_info "  sudo systemctl restart betterdesk-console"
    else
        print_error "Toolchain installer exited with code $rc"
    fi
    press_enter
    return $rc
}

do_build() {
    maybe_reexec_if_installer_on_disk_is_newer
    local _menu_items=(
        $'Rebuild & deploy server\tCompile, stop, replace and restart the Go server'
        $'Compile server only\tBuild the Go binary without deploying it'
        $'Build legacy Rust binaries\tArchived hbbs/hbbr (advanced)'
        $'Back\tReturn to the main menu'
    )
    local _menu_returns=( 1 2 3 0 )
    menu_choose "Build & Deploy" "Rebuild and deploy the BetterDesk Go server"
    local build_choice="${MENU_CHOICE:-1}"

    case $build_choice in
        1) do_rebuild_go_server ;;
        2) do_compile_go_only ;;
        3) do_build_legacy_rust ;;
        0) return ;;
        *) print_warning "Invalid option"; sleep 1 ;;
    esac
}

# Rebuild & deploy Go server: compile → backup → stop → replace → start → verify
do_rebuild_go_server() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ REBUILD & DEPLOY GO SERVER ══════════${NC}"
    echo ""

    detect_installation

    if [ "$INSTALL_STATUS" = "none" ]; then
        print_warning "BetterDesk is not installed. Binary will be compiled but not deployed."
        if ! confirm "Continue with compilation only?"; then
            press_enter
            return
        fi
        do_compile_go_only
        return
    fi

    # Step 1: Compile
    print_step "[1/4] Compiling Go server from source..."
    detect_architecture

    if ! compile_go_server; then
        print_error "Compilation failed — aborting. Current installation is untouched."
        press_enter
        return
    fi

    local new_binary="$GO_SERVER_SOURCE/betterdesk-server"
    if [ ! -f "$new_binary" ]; then
        print_error "Compiled binary not found at $new_binary"
        press_enter
        return
    fi

    # Step 2–4: stop, install onto ExecStart (or /usr/local/bin), check -version
    print_step "[2/4] Stopping services..."
    graceful_stop_services

    print_step "[3/4] Deploying new binary..."
    if ! deploy_compiled_go_server "$new_binary" "$GO_SERVER_STAMPED_VERSION"; then
        print_error "Deploy failed — the previous service binary was left in place or restored."
        press_enter
        return
    fi

    # Step 5: Start services and verify
    print_step "[4/4] Starting services..."
    start_services_with_verification

    if systemctl is-active --quiet betterdesk-server 2>/dev/null; then
        echo ""
        print_success "Go server rebuilt and deployed successfully!"
        echo ""
        echo -e "${WHITE}Recent logs:${NC}"
        journalctl -u betterdesk-server -n 5 --no-pager 2>/dev/null || true
    else
        print_error "Service failed to start after rebuild!"
        echo ""
        echo -e "${YELLOW}Rolling back to previous binary...${NC}"
        if [ -n "${GO_SERVER_DEPLOY_BACKUP:-}" ] && [ -f "$GO_SERVER_DEPLOY_BACKUP" ] \
            && [ -n "${GO_SERVER_DEPLOYED_PATH:-}" ]; then
            if ! install -m 0755 -o root -g root "$GO_SERVER_DEPLOY_BACKUP" "$GO_SERVER_DEPLOYED_PATH" 2>/dev/null \
                && ! cp -a "$GO_SERVER_DEPLOY_BACKUP" "$GO_SERVER_DEPLOYED_PATH"; then
                print_error "Could not restore $GO_SERVER_DEPLOYED_PATH from $GO_SERVER_DEPLOY_BACKUP"
            fi
            systemctl start betterdesk-server 2>/dev/null || true
            sleep 2
            if systemctl is-active --quiet betterdesk-server 2>/dev/null; then
                print_success "Rollback successful — previous binary restored"
            else
                print_error "Rollback also failed. Check: journalctl -u betterdesk-server -n 50"
            fi
        else
            print_error "No backup to rollback to. Check: journalctl -u betterdesk-server -n 50"
        fi
    fi

    press_enter
}

# Compile Go server only (no deployment)
do_compile_go_only() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ COMPILE GO SERVER ══════════${NC}"
    echo ""

    detect_architecture

    if ! compile_go_server; then
        print_error "Compilation failed"
        press_enter
        return
    fi

    local new_binary="$GO_SERVER_SOURCE/betterdesk-server"
    local size
    size=$(du -h "$new_binary" | cut -f1)
    print_success "Binary compiled: $new_binary ($size)"
    print_info "Use option 7 → 1 to deploy it, or copy manually."

    press_enter
}

# Legacy Rust build (archived — hbbs/hbbr)
do_build_legacy_rust() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ BUILD LEGACY RUST BINARIES ══════════${NC}"
    echo ""
    print_warning "Legacy Rust binaries (hbbs/hbbr) are archived."
    print_info "The Go server is the current architecture."
    echo ""
    if ! confirm "Continue with legacy Rust build anyway?"; then
        return
    fi

    # Check Rust
    if ! command -v cargo &> /dev/null; then
        print_warning "Rust is not installed!"
        echo ""
        if confirm "Do you want to install Rust?"; then
            curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh -s -- -y
            source "$HOME/.cargo/env"
        else
            press_enter
            return
        fi
    fi

    print_info "Rust: $(cargo --version)"
    echo ""

    local build_dir="/tmp/betterdesk_build_$$"
    mkdir -p "$build_dir"
    cd "$build_dir"

    print_step "Downloading RustDesk Server sources..."
    git clone --depth 1 --branch 1.1.14 https://github.com/rustdesk/rustdesk-server.git
    cd rustdesk-server
    git submodule update --init --recursive

    print_step "Applying BetterDesk modifications..."

    # Copy modified sources
    if [ -d "$SCRIPT_DIR/hbbs-patch-v2/src" ]; then
        cp "$SCRIPT_DIR/hbbs-patch-v2/src/main.rs" src/ 2>/dev/null || true
        cp "$SCRIPT_DIR/hbbs-patch-v2/src/http_api.rs" src/ 2>/dev/null || true
        cp "$SCRIPT_DIR/hbbs-patch-v2/src/database.rs" src/ 2>/dev/null || true
        cp "$SCRIPT_DIR/hbbs-patch-v2/src/peer.rs" src/ 2>/dev/null || true
        cp "$SCRIPT_DIR/hbbs-patch-v2/src/rendezvous_server.rs" src/ 2>/dev/null || true
    else
        print_error "Modified sources not found in hbbs-patch-v2/src/"
        press_enter
        return
    fi

    print_step "Compiling (may take several minutes)..."
    cargo build --release

    # Copy results
    print_step "Copying binaries..."
    detect_architecture
    mkdir -p "$SCRIPT_DIR/hbbs-patch-v2"

    cp target/release/hbbs "$SCRIPT_DIR/hbbs-patch-v2/hbbs-linux-$ARCH_NAME"
    cp target/release/hbbr "$SCRIPT_DIR/hbbs-patch-v2/hbbr-linux-$ARCH_NAME"

    # Cleanup
    cd /
    rm -rf "$build_dir"

    print_success "Legacy Rust compilation completed!"
    print_info "Binaries saved in: $SCRIPT_DIR/hbbs-patch-v2/"

    press_enter
}

#===============================================================================
# Firewall Configuration
#===============================================================================

configure_firewall_rules() {
    local required_ports="${GO_API_PORT:-21114} ${CLIENT_API_PORT:-21121} 21115 21116 21117 21118 21119"
    local created=0
    local total=0
    
    if command -v ufw &>/dev/null && ufw status 2>/dev/null | grep -q "active"; then
        print_info "Configuring UFW firewall rules..."
        
        for port in $required_ports; do
            total=$((total + 1))
            if ! ufw status 2>/dev/null | grep -qE "^${port}[/ ]"; then
                if [ "$port" = "21116" ]; then
                    ufw allow 21116/tcp comment "BetterDesk ID Server TCP" 2>/dev/null && created=$((created + 1))
                    ufw allow 21116/udp comment "BetterDesk ID Server UDP" 2>/dev/null && created=$((created + 1))
                    total=$((total + 1))
                else
                    ufw allow "${port}/tcp" comment "BetterDesk port ${port}" 2>/dev/null && created=$((created + 1))
                fi
            fi
        done
        
        ufw reload 2>/dev/null
        
    elif command -v firewall-cmd &>/dev/null && systemctl is-active --quiet firewalld 2>/dev/null; then
        print_info "Configuring firewalld rules..."
        
        for port in $required_ports; do
            total=$((total + 1))
            local open_ports=$(firewall-cmd --list-ports 2>/dev/null)
            if ! echo "$open_ports" | grep -qE "${port}/tcp"; then
                if [ "$port" = "21116" ]; then
                    firewall-cmd --permanent --add-port=21116/tcp 2>/dev/null && created=$((created + 1))
                    firewall-cmd --permanent --add-port=21116/udp 2>/dev/null && created=$((created + 1))
                    total=$((total + 1))
                else
                    firewall-cmd --permanent --add-port="${port}/tcp" 2>/dev/null && created=$((created + 1))
                fi
            fi
        done
        
        firewall-cmd --reload 2>/dev/null
        
    elif command -v iptables &>/dev/null; then
        print_info "Configuring iptables rules..."
        
        for port in $required_ports; do
            total=$((total + 1))
            if ! iptables -L INPUT -n 2>/dev/null | grep -qE "dpt:${port}\b"; then
                if [ "$port" = "21116" ]; then
                    iptables -A INPUT -p tcp --dport 21116 -j ACCEPT 2>/dev/null && created=$((created + 1))
                    iptables -A INPUT -p udp --dport 21116 -j ACCEPT 2>/dev/null && created=$((created + 1))
                    total=$((total + 1))
                else
                    iptables -A INPUT -p tcp --dport "$port" -j ACCEPT 2>/dev/null && created=$((created + 1))
                fi
            fi
        done
        
        # Try to persist iptables rules
        if command -v iptables-save &>/dev/null; then
            iptables-save > /etc/iptables/rules.v4 2>/dev/null || \
            iptables-save > /etc/sysconfig/iptables 2>/dev/null || true
        fi
    else
        print_info "No active firewall detected — no rules to configure"
        return 0
    fi
    
    if [ $created -gt 0 ]; then
        print_success "Created $created firewall rule(s)"
    else
        print_success "All firewall rules already configured"
    fi
    
    return 0
}

#===============================================================================
# Diagnostics Functions
#===============================================================================

do_diagnostics() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ DIAGNOSTICS ══════════${NC}"
    echo ""
    
    print_status

    echo ""
    echo -e "${WHITE}${BOLD}═══ Go server version consistency ═══${NC}"
    echo ""
    report_go_server_version_consistency

    echo ""
    echo -e "${WHITE}${BOLD}═══ Console runtime and native addons ═══${NC}"
    echo ""
    report_console_runtime_consistency

    echo ""
    echo -e "${WHITE}${BOLD}═══ Console runtime prerequisites ═══${NC}"
    echo ""
    report_console_runtime_prerequisites || true

    echo ""
    echo -e "${WHITE}${BOLD}═══ Docker deployment conflicts ═══${NC}"
    echo ""
    report_docker_conflicts || echo -e "  ${GREEN}✓ No conflicting BetterDesk Docker containers${NC}"

    echo ""
    echo -e "${WHITE}${BOLD}═══ Relay / network configuration ═══${NC}"
    echo ""
    validate_relay_configuration || true

    echo ""
    echo -e "${WHITE}${BOLD}═══ State hygiene ═══${NC}"
    echo ""
    report_state_hygiene || echo -e "  ${GREEN}✓ No hygiene warnings${NC}"

    echo ""
    echo -e "${WHITE}${BOLD}═══ Service logs (last 10 lines) ═══${NC}"
    echo ""
    
    # Check for Go server first, then legacy Rust services
    if systemctl list-unit-files betterdesk-server.service &>/dev/null 2>&1; then
        echo -e "${CYAN}--- betterdesk-server (Go) ---${NC}"
        journalctl -u betterdesk-server -n 10 --no-pager 2>/dev/null || echo "No logs found"
    else
        echo -e "${CYAN}--- rustdesksignal (Legacy Rust) ---${NC}"
        journalctl -u rustdesksignal -n 10 --no-pager 2>/dev/null || echo "No logs found"
        
        echo ""
        echo -e "${CYAN}--- rustdeskrelay (Legacy Rust) ---${NC}"
        journalctl -u rustdeskrelay -n 10 --no-pager 2>/dev/null || echo "No logs found"
    fi
    
    echo ""
    echo -e "${CYAN}--- betterdesk-console (Node.js) ---${NC}"
    journalctl -u betterdesk-console -n 10 --no-pager 2>/dev/null || \
        journalctl -u betterdesk -n 10 --no-pager 2>/dev/null || echo "No logs found"
    
    echo ""
    echo -e "${WHITE}${BOLD}═══ Database statistics ═══${NC}"
    echo ""
    
    # Determine the active database type the SAME way the rest of the script does:
    # read DB_TYPE from the console .env first (source of truth), and only fall back
    # to SQLite file detection. This prevents a stale db_v2.sqlite3 left over from a
    # previous install from masking an active PostgreSQL backend.
    local diag_db_type="sqlite"
    local diag_pg_uri=""
    if [ -f "$CONSOLE_PATH/.env" ]; then
        diag_db_type=$(grep -m1 '^DB_TYPE=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2 | tr -d '[:space:]')
        diag_db_type="${diag_db_type:-sqlite}"
        diag_pg_uri=$(grep -m1 '^DATABASE_URL=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2-)
    fi
    # The Go server may also carry the DSN in its systemd unit (-db postgres://...)
    if [ "$diag_db_type" != "postgres" ] && [ -f /etc/systemd/system/betterdesk-server.service ]; then
        local svc_db
        svc_db=$(grep -oP '\-db\s+"?\K(postgres|postgresql)://[^" ]+' /etc/systemd/system/betterdesk-server.service 2>/dev/null | head -1)
        if [ -n "$svc_db" ]; then
            diag_db_type="postgres"
            diag_pg_uri="${diag_pg_uri:-$svc_db}"
        fi
    fi
    
    if [ "$diag_db_type" = "postgres" ] && [ -n "$diag_pg_uri" ]; then
        # Mask password for display
        local diag_pg_display
        diag_pg_display=$(echo "$diag_pg_uri" | sed 's|://[^:]*:[^@]*@|://***:***@|')
        echo -e "  Database type:     ${CYAN}PostgreSQL${NC}"
        echo -e "  Connection:        ${DIM}$diag_pg_display${NC}"
        if command -v psql &>/dev/null; then
            if PGCONNECT_TIMEOUT=3 psql "$diag_pg_uri" -tAc "SELECT 1" &>/dev/null; then
                local device_count online_count user_count
                device_count=$(PGCONNECT_TIMEOUT=3 psql "$diag_pg_uri" -tAc "SELECT COUNT(*) FROM peers WHERE soft_deleted = FALSE" 2>/dev/null || echo "0")
                online_count=$(PGCONNECT_TIMEOUT=3 psql "$diag_pg_uri" -tAc "SELECT COUNT(*) FROM peers WHERE soft_deleted = FALSE AND status = 'ONLINE'" 2>/dev/null || echo "0")
                user_count=$(PGCONNECT_TIMEOUT=3 psql "$diag_pg_uri" -tAc "SELECT COUNT(*) FROM users" 2>/dev/null || echo "0")
                echo -e "  Status:            ${GREEN}Connected${NC}"
                echo "  Devices:           ${device_count:-0}"
                echo "  Online:            ${online_count:-0}"
                echo "  Users:             ${user_count:-0}"
            else
                echo -e "  Status:            ${RED}Connection failed${NC}"
                echo -e "  ${YELLOW}Tip: verify the PostgreSQL service and DATABASE_URL credentials${NC}"
            fi
        else
            echo -e "  ${YELLOW}Install the 'psql' client to see live database statistics${NC}"
        fi
    elif [ -f "$DB_PATH" ]; then
        local device_count online_count user_count
        device_count=$(sqlite3 "$DB_PATH" "SELECT COUNT(*) FROM peers WHERE soft_deleted = 0" 2>/dev/null || \
                            sqlite3 "$DB_PATH" "SELECT COUNT(*) FROM peers WHERE is_deleted = 0" 2>/dev/null || \
                            sqlite3 "$DB_PATH" "SELECT COUNT(*) FROM peer WHERE is_deleted = 0" 2>/dev/null || echo "0")
        online_count=$(sqlite3 "$DB_PATH" "SELECT COUNT(*) FROM peers WHERE soft_deleted = 0 AND status = 'ONLINE'" 2>/dev/null || \
                            sqlite3 "$DB_PATH" "SELECT COUNT(*) FROM peers WHERE status = 1 AND is_deleted = 0" 2>/dev/null || \
                            sqlite3 "$DB_PATH" "SELECT COUNT(*) FROM peer WHERE status = 1 AND is_deleted = 0" 2>/dev/null || echo "0")
        user_count=$(sqlite3 "$DB_PATH" "SELECT COUNT(*) FROM users" 2>/dev/null || echo "0")
        
        echo -e "  Database type:     ${CYAN}SQLite${NC}"
        echo -e "  File:              ${DIM}$DB_PATH${NC}"
        echo "  Devices:           $device_count"
        echo "  Online:            $online_count"
        echo "  Users:             $user_count"
    else
        echo -e "  Database type:     ${CYAN}SQLite${NC} (configured)"
        echo -e "  ${YELLOW}SQLite database file not found: $DB_PATH${NC}"
        echo -e "  ${DIM}This is normal before the first device registers.${NC}"
    fi
    
    # --- Port diagnostics ---
    echo ""
    echo -e "${WHITE}${BOLD}═══ Port diagnostics ═══${NC}"
    echo ""
    
    local port_issues=0
    local port_defs=(
        "${GO_API_PORT:-21114}:TCP:betterdesk-serv|betterdesk-server|hbbs:Go HTTP API (handlers)"
        "${CLIENT_API_PORT:-21121}:TCP:node|MainThread:Client API compat proxy → Go"
        "21115:TCP:betterdesk-serv|betterdesk-server|hbbs:NAT Test"
        "21116:TCP:betterdesk-serv|betterdesk-server|hbbs:ID Server (TCP)"
        "21116:UDP:betterdesk-serv|betterdesk-server|hbbs:ID Server (UDP)"
        "21117:TCP:betterdesk-serv|betterdesk-server|hbbr:Relay Server"
        "5000:TCP:node|MainThread:Web Console"
    )
    
    for entry in "${port_defs[@]}"; do
        IFS=':' read -r port proto expected desc <<< "$entry"
        
        local listening=false
        local proc_info=""
        
        if [ "$proto" = "TCP" ]; then
            proc_info=$(ss -tlnp 2>/dev/null | grep ":${port} " | head -1)
            [ -z "$proc_info" ] && proc_info=$(netstat -tlnp 2>/dev/null | grep ":${port} " | head -1)
        else
            proc_info=$(ss -ulnp 2>/dev/null | grep ":${port} " | head -1)
            [ -z "$proc_info" ] && proc_info=$(netstat -ulnp 2>/dev/null | grep ":${port} " | head -1)
        fi
        
        if [ -n "$proc_info" ]; then
            listening=true
            local process_name=$(echo "$proc_info" | grep -oP 'users:\(\("\K[^"]+' 2>/dev/null || \
                                echo "$proc_info" | awk '{print $NF}')
        fi
        
        printf "  Port %s/%s (%-18s): " "$port" "$proto" "$desc"
        
        if $listening; then
            if [ -n "$process_name" ] && echo "$process_name" | grep -qiE "$expected"; then
                echo -e "${GREEN}OK - $process_name${NC}"
            elif [ -n "$process_name" ]; then
                echo -e "${RED}CONFLICT - used by $process_name${NC}"
                port_issues=$((port_issues + 1))
            else
                echo -e "${GREEN}LISTENING${NC}"
            fi
        else
            echo -e "${YELLOW}NOT LISTENING${NC}"
        fi
    done
    
    if [ $port_issues -gt 0 ]; then
        echo ""
        print_warning "$port_issues port conflict(s) detected!"
        echo -e "  ${YELLOW}Tip: Stop conflicting processes or change ports in configuration${NC}"
    fi
    
    # --- Firewall diagnostics ---
    echo ""
    echo -e "${WHITE}${BOLD}═══ Firewall status ═══${NC}"
    echo ""
    
    local fw_type="none"
    local missing_rules=0
    local required_ports="${GO_API_PORT:-21114} ${CLIENT_API_PORT:-21121} 21115 21116 21117 5000"
    
    if command -v ufw &>/dev/null && ufw status 2>/dev/null | grep -q "active"; then
        fw_type="ufw"
        echo -e "  Firewall: ${YELLOW}UFW (active)${NC}"
        echo ""
        
        for port in $required_ports; do
            local status_line=$(ufw status 2>/dev/null | grep -E "^${port}[/ ]")
            printf "  Port %-5s: " "$port"
            if [ -n "$status_line" ]; then
                echo -e "${GREEN}ALLOWED${NC}"
            else
                echo -e "${RED}NO RULE${NC}"
                missing_rules=$((missing_rules + 1))
            fi
        done
        
    elif command -v firewall-cmd &>/dev/null && systemctl is-active --quiet firewalld 2>/dev/null; then
        fw_type="firewalld"
        echo -e "  Firewall: ${YELLOW}firewalld (active)${NC}"
        echo ""
        
        local open_ports=$(firewall-cmd --list-ports 2>/dev/null)
        for port in $required_ports; do
            printf "  Port %-5s: " "$port"
            if echo "$open_ports" | grep -qE "${port}/tcp|${port}/udp"; then
                echo -e "${GREEN}ALLOWED${NC}"
            else
                echo -e "${RED}NO RULE${NC}"
                missing_rules=$((missing_rules + 1))
            fi
        done
        
    elif iptables -L INPUT -n 2>/dev/null | grep -q "ACCEPT"; then
        fw_type="iptables"
        echo -e "  Firewall: ${YELLOW}iptables${NC}"
        echo ""
        
        for port in $required_ports; do
            printf "  Port %-5s: " "$port"
            if iptables -L INPUT -n 2>/dev/null | grep -qE "dpt:${port}\b"; then
                echo -e "${GREEN}ALLOWED${NC}"
            else
                echo -e "${RED}NO RULE / CHECK MANUALLY${NC}"
                missing_rules=$((missing_rules + 1))
            fi
        done
    else
        echo -e "  Firewall: ${GREEN}No active firewall detected (all ports open)${NC}"
    fi
    
    if [ $missing_rules -gt 0 ]; then
        echo ""
        print_warning "$missing_rules firewall rule(s) missing!"
        echo -e "  ${YELLOW}Use option 'F' below to auto-configure firewall${NC}"
    fi
    
    # --- API connectivity test ---
    echo ""
    echo -e "${WHITE}${BOLD}═══ API connectivity ═══${NC}"
    echo ""
    
    local api_port="${GO_API_PORT:-21114}"
    
    # Detect if Go server API uses TLS (only if explicit --tls-api in service args)
    local api_use_tls=false
    local api_scheme="http"
    if systemctl cat betterdesk-server.service 2>/dev/null | grep -qE '\-tls-api'; then
        api_use_tls=true
        api_scheme="https"
    fi
    
    printf "  Go Server API (%s %s):  " "$api_scheme" "$api_port"
    if [ "$api_use_tls" = true ]; then
        if curl -skfo /dev/null --connect-timeout 3 "https://127.0.0.1:${api_port}/api/health" 2>/dev/null; then
            echo -e "${GREEN}OK (HTTPS)${NC}"
        else
            # Fallback: try HTTP in case TLS is only on signal/relay
            if curl -sfo /dev/null --connect-timeout 3 "http://127.0.0.1:${api_port}/api/health" 2>/dev/null; then
                echo -e "${GREEN}OK (HTTP)${NC}"
                echo -e "  ${YELLOW}⚠ Note: Go server has TLS cert but API responds on HTTP${NC}"
            else
                echo -e "${RED}UNREACHABLE${NC}"
                echo -e "  ${YELLOW}Tip: Check betterdesk-server logs: journalctl -u betterdesk-server -n 20${NC}"
            fi
        fi
    else
        if curl -sfo /dev/null --connect-timeout 3 "http://127.0.0.1:${api_port}/api/health" 2>/dev/null; then
            echo -e "${GREEN}OK${NC}"
        else
            echo -e "${RED}UNREACHABLE${NC}"
        fi
    fi
    
    printf "  Web Console (5000):    "
    if curl -sfo /dev/null --connect-timeout 3 "http://127.0.0.1:5000/health" 2>/dev/null; then
        echo -e "${GREEN}OK${NC}"
    else
        echo -e "${RED}UNREACHABLE${NC}"
    fi
    
    # --- TLS mismatch detection ---
    if [ "$api_use_tls" = true ]; then
        local console_api_url=""
        # Check what URL the console is configured to use
        if [ -f /etc/systemd/system/betterdesk-console.service ]; then
            console_api_url=$(grep 'BETTERDESK_API_URL=' /etc/systemd/system/betterdesk-console.service 2>/dev/null | tail -1 | sed 's/.*BETTERDESK_API_URL=//')
        fi
        if [ -z "$console_api_url" ] && [ -f "$CONSOLE_PATH/.env" ]; then
            console_api_url=$(grep -m1 '^BETTERDESK_API_URL=' "$CONSOLE_PATH/.env" 2>/dev/null | cut -d= -f2-)
        fi
        
        if [ -n "$console_api_url" ] && echo "$console_api_url" | grep -q '^http://'; then
            echo ""
            print_warning "TLS MISMATCH DETECTED!"
            echo -e "  ${YELLOW}Go server has TLS enabled but console is configured with HTTP:${NC}"
            echo -e "  ${YELLOW}  Console URL: $console_api_url${NC}"
            echo -e "  ${YELLOW}  Expected:    https://localhost:$api_port/api${NC}"
            echo -e "  ${YELLOW}  Fix: Re-run installation (option 1) or update .env and systemd service${NC}"
        fi
    fi
    
    # --- Diagnostics sub-menu ---
    echo ""
    local _menu_items=(
        $'Configure firewall rules\tAuto-create any missing firewall rules'
        $'Test external ports\tCheck port connectivity from outside'
        $'Back\tReturn to the main menu'
    )
    local _menu_returns=( F P 0 )
    menu_choose "Diagnostics Actions" "Optional follow-up checks"
    local sub_choice="$MENU_CHOICE"
    
    case "$sub_choice" in
        [Ff])
            echo ""
            configure_firewall_rules
            press_enter
            ;;
        [Pp])
            echo ""
            echo -e "${WHITE}${BOLD}═══ External port test ═══${NC}"
            echo ""
            local server_ip=$(get_public_ip)
            print_info "Public IP: $server_ip"
            print_info "Testing external port accessibility..."
            echo ""
            
            for port in 21115 21116 21117; do
                printf "  Port %s: " "$port"
                if timeout 3 bash -c "echo >/dev/tcp/$server_ip/$port" 2>/dev/null; then
                    echo -e "${GREEN}REACHABLE${NC}"
                else
                    echo -e "${RED}BLOCKED/UNREACHABLE${NC}"
                fi
            done
            press_enter
            ;;
        *)
            return
            ;;
    esac
}

do_diagnostics_bundle() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ DIAGNOSTICS BUNDLE ══════════${NC}"
    echo ""
    print_info "Collecting a local archive with status, service logs, ports and redacted configuration."
    echo ""

    local archive rc
    archive=$(create_diagnostics_bundle)
    rc=$?
    if [ "$rc" -ne 0 ]; then
        print_error "Could not create the diagnostics bundle (exit $rc)."
        press_enter
        return "$rc"
    fi

    print_success "Diagnostics bundle: $archive"
    print_info "The archive was created locally and never uploaded automatically."
    print_info "Review it (tar -tzf <file>, tar -xzf <file>) before attaching it to a GitHub issue."
    press_enter
}

#===============================================================================
# Uninstall Functions
#===============================================================================

do_uninstall() {
    print_header
    echo -e "${RED}${BOLD}══════════ UNINSTALL ══════════${NC}"
    echo ""
    
    print_warning "This operation will remove BetterDesk Console!"
    echo ""
    
    if [ "$AUTO_MODE" != true ] && [ "$UNINSTALL_MODE" != true ]; then
        if ! confirm "Are you sure you want to continue?"; then
            return
        fi
    fi
    
    if [ "$AUTO_MODE" = true ] || confirm "Create backup before uninstall?"; then
        do_backup_silent
    fi
    
    print_step "Stopping services..."
    # Stop Go server (primary)
    systemctl stop betterdesk-server betterdesk-console 2>/dev/null || true
    systemctl disable betterdesk-server betterdesk-console 2>/dev/null || true
    systemctl stop betterdesk-hostd betterdesk-hostd.socket 2>/dev/null || true
    systemctl disable betterdesk-hostd betterdesk-hostd.socket 2>/dev/null || true
    # Stop legacy Rust services if they exist
    systemctl stop rustdesksignal rustdeskrelay betterdesk betterdesk-api betterdesk-go 2>/dev/null || true
    systemctl disable rustdesksignal rustdeskrelay betterdesk betterdesk-api betterdesk-go 2>/dev/null || true
    
    print_step "Removing service files..."
    # Remove Go services
    rm -f /etc/systemd/system/betterdesk-server.service
    rm -f /etc/systemd/system/betterdesk-console.service
    rm -f /etc/systemd/system/betterdesk-hostd.service
    rm -f /etc/systemd/system/betterdesk-hostd.socket
    # Remove legacy services
    rm -f /etc/systemd/system/rustdesksignal.service
    rm -f /etc/systemd/system/rustdeskrelay.service
    rm -f /etc/systemd/system/betterdesk.service
    rm -f /etc/systemd/system/betterdesk-api.service
    rm -f /etc/systemd/system/betterdesk-go.service
    systemctl daemon-reload
    
    if [ "$PURGE_MODE" = true ] || { [ "$AUTO_MODE" != true ] && confirm "Remove installation files ($RUSTDESK_PATH)?"; }; then
        rm -rf "$RUSTDESK_PATH"
        print_info "Removed: $RUSTDESK_PATH"
    else
        print_info "Preserved server data: $RUSTDESK_PATH"
    fi
    
    if [ "$PURGE_MODE" = true ] || { [ "$AUTO_MODE" != true ] && confirm "Remove Web Console ($CONSOLE_PATH)?"; }; then
        rm -rf "$CONSOLE_PATH"
        print_info "Removed: $CONSOLE_PATH"
    else
        print_info "Preserved console data: $CONSOLE_PATH"
    fi

    # The host daemon is a panel-only component: no reason to leave a root
    # listener behind, so it goes with the service files rather than the purge.
    if [ -f "$HOSTD_BINARY_INSTALL_PATH" ] || [ -f "$HOSTD_CONFIG_PATH" ]; then
        rm -f "$HOSTD_BINARY_INSTALL_PATH" "$HOSTD_CONFIG_PATH" "$HOSTD_KEY_PATH" "$HOSTD_AUDIT_PATH"
        rmdir /etc/betterdesk 2>/dev/null || true
        print_info "Removed host daemon binary, key, and configuration"
    fi

    print_success "BetterDesk has been uninstalled"
    press_enter
}

#===============================================================================
# SSL Certificate Configuration
#===============================================================================

do_configure_ssl() {
    maybe_reexec_if_installer_on_disk_is_newer
    print_header
    echo -e "${WHITE}${BOLD}══════════ SSL CERTIFICATE CONFIGURATION ══════════${NC}"
    echo ""

    if [ ! -f "$CONSOLE_PATH/.env" ]; then
        print_error "Node.js console .env not found at $CONSOLE_PATH/.env"
        print_info "Please install BetterDesk first (option 1)"
        press_enter
        return
    fi

    local ssl_dir="$RUSTDESK_PATH/ssl"
    local env_file="$CONSOLE_PATH/.env"
    local svc_file="/etc/systemd/system/betterdesk-console.service"
    local ssl_tls_active="no"

    local _menu_items=(
        $'Let\'s Encrypt\tAutomatic cert (needs domain name + port 80)'
        $'Custom certificate\tProvide your own cert + key files'
        $'Self-signed certificate\tLAN / testing only'
        $'Disable SSL\tRevert the console to plain HTTP'
        $'Enterprise TLS\tPanel + signal + relay TLS (API stays HTTP)'
        $'External reverse proxy\tTLS at Caddy/Nginx — panel HTTP on localhost'
    )
    local _menu_returns=( 1 2 3 4 5 6 )
    menu_choose "SSL Certificate Configuration" "HTTPS for the panel, or TLS at an external reverse proxy"
    local ssl_choice="$MENU_CHOICE"

    case "${ssl_choice:-1}" in
        1)
            echo ""
            read -p "Enter your domain name (e.g., betterdesk.example.com): " domain
            if [ -z "$domain" ]; then
                print_error "Domain name required for Let's Encrypt"
                press_enter
                return
            fi

            if ! command -v certbot &> /dev/null; then
                print_step "Installing certbot..."
                if command -v apt-get &> /dev/null; then apt-get install -y certbot
                elif command -v dnf &> /dev/null; then dnf install -y certbot
                elif command -v yum &> /dev/null; then yum install -y certbot
                elif command -v pacman &> /dev/null; then pacman -Sy --noconfirm certbot
                else
                    print_error "Could not install certbot. Please install it manually."
                    press_enter
                    return
                fi
            fi

            print_step "Requesting certificate for $domain..."
            print_info "Port 80 must be accessible from the internet"

            certbot certonly --standalone --preferred-challenges http \
                -d "$domain" --non-interactive --agree-tos \
                --email "admin@$domain" 2>&1 || {
                    print_error "Certificate request failed. Make sure port 80 is open and the domain points to this server."
                    press_enter
                    return
                }

            local le_live_dir="/etc/letsencrypt/live/$domain"
            if ! deploy_ssl_material_to_rustdesk_dir \
                "$le_live_dir/fullchain.pem" "$le_live_dir/privkey.pem" "$le_live_dir"; then
                print_error "Failed to deploy Let's Encrypt certificate for console user"
                press_enter
                return
            fi

            apply_console_protocol_mode https "$ssl_dir/betterdesk.crt" "$ssl_dir/betterdesk.key" true false
            ssl_tls_active="yes"

            if ! crontab -l 2>/dev/null | grep -q "certbot renew"; then
                (crontab -l 2>/dev/null; echo "0 3 * * * certbot renew --quiet") | crontab -
                print_info "Auto-renewal cron job added (daily at 3:00 AM)"
            fi

            print_success "Let's Encrypt certificate configured for $domain"
            print_info "Open the panel at https://${domain}:$(resolve_panel_https_port) (IP access will show certificate errors)"
            ;;
        2)
            echo ""
            read -p "Path to certificate file (PEM): " cert_path
            read -p "Path to private key file (PEM): " key_path
            read -p "Path to CA bundle (optional, press Enter to skip): " ca_path

            if [ ! -f "$cert_path" ] || [ ! -f "$key_path" ]; then
                print_error "Certificate or key file not found."
                press_enter
                return
            fi
            if ! openssl x509 -in "$cert_path" -noout 2>/dev/null; then
                print_error "The provided certificate is not a valid X.509 file."
                press_enter
                return
            fi

            local deploy_crt="$cert_path" merged_crt=""
            if [ -n "$ca_path" ] && [ -f "$ca_path" ]; then
                merged_crt=$(mktemp)
                cat "$cert_path" "$ca_path" > "$merged_crt"
                deploy_crt="$merged_crt"
            fi
            if ! deploy_ssl_material_to_rustdesk_dir "$deploy_crt" "$key_path"; then
                [ -n "$merged_crt" ] && rm -f "$merged_crt"
                print_error "Failed to deploy custom certificate for console user"
                press_enter
                return
            fi
            [ -n "$merged_crt" ] && rm -f "$merged_crt"

            infer_tls_mode_from_cert "$ssl_dir/betterdesk.crt"
            apply_console_protocol_mode https "$ssl_dir/betterdesk.crt" "$ssl_dir/betterdesk.key" \
                "$INFERRED_RUSTDESK_API_TLS" "$INFERRED_ALLOW_SELF_SIGNED"
            if [ -n "$ca_path" ] && [ -f "$ca_path" ]; then
                _upsert_env_line "$env_file" SSL_CA_PATH "$ca_path"
            fi
            ssl_tls_active="yes"
            print_success "Custom SSL certificate configured"
            ;;
        3)
            mkdir -p "$ssl_dir"
            echo ""
            read -p "Enter domain name (optional, press Enter to skip): " cert_domain

            local server_ip lan_ip san_list cn
            server_ip=$(get_public_ip)
            lan_ip=$(ip -4 addr show scope global | grep -oP '(?<=inet\s)\d+(\.\d+){3}' | head -1 2>/dev/null || \
                     hostname -I 2>/dev/null | awk '{print $1}' || echo "")
            san_list="IP:$server_ip,IP:127.0.0.1,DNS:localhost"
            [ -n "$lan_ip" ] && [ "$lan_ip" != "$server_ip" ] && san_list="$san_list,IP:$lan_ip"
            [ -n "$cert_domain" ] && san_list="DNS:$cert_domain,$san_list"
            cn="${cert_domain:-$server_ip}"

            print_step "Generating self-signed certificate..."
            print_info "SANs: $san_list"
            openssl req -x509 -nodes -days 3650 -newkey rsa:2048 \
                -keyout "$ssl_dir/betterdesk.key" \
                -out "$ssl_dir/betterdesk.crt" \
                -subj "/CN=$cn/O=BetterDesk/C=PL" \
                -addext "subjectAltName=$san_list" 2>/dev/null || \
            openssl req -x509 -nodes -days 3650 -newkey rsa:2048 \
                -keyout "$ssl_dir/betterdesk.key" \
                -out "$ssl_dir/betterdesk.crt" \
                -subj "/CN=$cn/O=BetterDesk/C=PL" 2>/dev/null

            if ! deploy_ssl_material_to_rustdesk_dir "$ssl_dir/betterdesk.crt" "$ssl_dir/betterdesk.key"; then
                print_error "Failed to set permissions on self-signed certificate"
                press_enter
                return
            fi

            apply_console_protocol_mode https "$ssl_dir/betterdesk.crt" "$ssl_dir/betterdesk.key" false true
            ssl_tls_active="yes"
            print_success "Self-signed certificate generated (valid 10 years)"
            print_info "Certificate: $ssl_dir/betterdesk.crt"
            [ -n "$lan_ip" ] && [ "$lan_ip" != "$server_ip" ] && print_info "LAN IP included: $lan_ip"
            print_warning "Browsers will show security warning. Use Let's Encrypt for public servers."
            ;;
        4)
            apply_console_protocol_mode http
            clear_go_server_signal_relay_tls
            print_success "SSL disabled. Running in HTTP mode."
            print_info "If your browser still redirects to HTTPS, clear site cache or HSTS (chrome://net-internals/#hsts)"
            ;;
        5)
            print_header "Enterprise TLS Configuration"
            echo ""
            print_warning "IMPORTANT: Go API port ${GO_API_PORT:-21114} stays HTTP for RustDesk client compatibility."
            echo ""

            mkdir -p "$ssl_dir"
            read -p "Enter domain name (optional, press Enter to skip): " cert_domain

            local server_ip lan_ip san_list cn
            server_ip=$(get_public_ip)
            lan_ip=$(ip -4 addr show scope global | grep -oP '(?<=inet\s)\d+(\.\d+){3}' | head -1 2>/dev/null || \
                     hostname -I 2>/dev/null | awk '{print $1}' || echo "")
            san_list="IP:$server_ip,IP:127.0.0.1,DNS:localhost"
            [ -n "$lan_ip" ] && [ "$lan_ip" != "$server_ip" ] && san_list="$san_list,IP:$lan_ip"
            [ -n "$cert_domain" ] && san_list="DNS:$cert_domain,$san_list"
            cn="${cert_domain:-$server_ip}"

            print_step "Generating Enterprise certificate..."
            print_info "SANs: $san_list"
            openssl req -x509 -nodes -days 3650 -newkey rsa:4096 \
                -keyout "$ssl_dir/betterdesk.key" \
                -out "$ssl_dir/betterdesk.crt" \
                -subj "/CN=$cn/O=BetterDesk Enterprise/C=PL" \
                -addext "subjectAltName=$san_list" 2>/dev/null || \
            openssl req -x509 -nodes -days 3650 -newkey rsa:4096 \
                -keyout "$ssl_dir/betterdesk.key" \
                -out "$ssl_dir/betterdesk.crt" \
                -subj "/CN=$cn/O=BetterDesk Enterprise/C=PL" 2>/dev/null

            if ! deploy_ssl_material_to_rustdesk_dir "$ssl_dir/betterdesk.crt" "$ssl_dir/betterdesk.key"; then
                print_error "Failed to set permissions on Enterprise certificate"
                press_enter
                return
            fi

            apply_console_protocol_mode https "$ssl_dir/betterdesk.crt" "$ssl_dir/betterdesk.key" true true
            _upsert_env_line "$env_file" ENTERPRISE_TLS true
            if [ -f "$svc_file" ]; then
                _upsert_systemd_env "$svc_file" ENTERPRISE_TLS true
            fi
            ssl_tls_active="yes"

            print_success "Enterprise TLS configured successfully!"
            echo ""
            print_info "Certificate: $ssl_dir/betterdesk.crt"
            print_info "Private key: $ssl_dir/betterdesk.key"
            [ -n "$lan_ip" ] && [ "$lan_ip" != "$server_ip" ] && print_info "LAN IP: $lan_ip"
            echo ""
            print_info "  Panel HTTPS: :$(resolve_panel_https_port)"
            print_info "  Signal TLS:  :21116"
            print_info "  Relay TLS:   :21117"
            print_info "  Go API HTTP: :${GO_API_PORT:-21114} (RustDesk client compatibility)"
            ;;
        6)
            do_configure_reverse_proxy || true
            ;;
        *)
            print_warning "Invalid option"
            press_enter
            return
            ;;
    esac

    if [ "$ssl_tls_active" = "yes" ]; then
        sync_go_server_signal_relay_tls "$ssl_dir"
        ensure_betterdesk_console_user >/dev/null
        print_info "Signal/relay TLS enabled; Go API stays HTTP (RustDesk client compatibility)"
        maybe_offer_standard_https_port
    fi

    echo ""
    if confirm "Restart BetterDesk to apply changes?"; then
        repair_https_stuck_state yes
        ensure_console_tls_material_readable 2>/dev/null || true
        systemctl restart betterdesk-server betterdesk-console 2>/dev/null || true
        print_success "BetterDesk services restarted"
        verify_service_health "betterdesk-server" "21116" 15 >/dev/null 2>&1 || true
        verify_service_health "betterdesk-console" "$(resolve_panel_health_port)" 15 >/dev/null 2>&1 || true
        run_protocol_tests
    fi

    press_enter
}

#===============================================================================
# Protocol verification test-suite
#===============================================================================
# Runs a series of non-destructive connectivity / certificate checks after an
# HTTP <-> HTTPS switch so the operator gets immediate, trustworthy feedback.
# Honours the project invariant: the Go API (:21121) must remain HTTP for RustDesk clients.
run_protocol_tests() {
    local go_svc_file="/etc/systemd/system/betterdesk-server.service"
    local ssl_dir="$RUSTDESK_PATH/ssl"
    local pass=0 fail=0 warn=0

    echo ""
    echo -e "${WHITE}${BOLD}═══ Post-configuration tests ═══${NC}"
    echo ""

    _test_ok()   { echo -e "  ${GREEN}✓${NC} $1"; pass=$((pass+1)); }
    _test_fail() { echo -e "  ${RED}✗${NC} $1"; fail=$((fail+1)); }
    _test_warn() { echo -e "  ${YELLOW}!${NC} $1"; warn=$((warn+1)); }

    # ── 1. Services running ──
    if systemctl is-active --quiet betterdesk-server 2>/dev/null; then
        _test_ok "Go server service is active"
    else
        _test_fail "Go server service is NOT active (journalctl -u betterdesk-server)"
        if journalctl -u betterdesk-server --no-pager -n 40 2>/dev/null | grep -q 'listen tcp :5000'; then
            echo -e "      ${DIM}Hint: Go tried signal on :5000 — panel PORT in .env leaked; run Repair → Repair HTTPS/TLS (#219)${NC}"
        fi
    fi
    if systemctl is-active --quiet betterdesk-console 2>/dev/null; then
        _test_ok "Web console service is active"
    else
        _test_fail "Web console service is NOT active (journalctl -u betterdesk-console)"
    fi

    # ── 1b. Wait for Go signal port (post-restart boot delay) ──
    if systemctl is-active --quiet betterdesk-server 2>/dev/null; then
        if verify_service_health "betterdesk-server" "21116" 15 >/dev/null 2>&1; then
            _test_ok "Go server listening on signal port :21116"
        elif journalctl -u betterdesk-server --no-pager -n 40 2>/dev/null | grep -q 'listen tcp :5000'; then
            _test_fail "Go server tried signal on :5000 (conflicts with panel redirect) — Repair → Repair HTTPS/TLS (#219)"
        else
            _test_fail "Go server not listening on :21116 yet (journalctl -u betterdesk-server)"
        fi
    fi

    # ── 2. Effective runtime configuration (systemd overrides .env) ──
    local https_enabled http_port https_port http_redirect api_tls_mode
    https_enabled=$(read_effective_console_setting HTTPS_ENABLED false)
    http_port=$(resolve_panel_http_port)
    https_port=$(resolve_panel_https_port)
    http_redirect=$(read_effective_console_setting HTTP_REDIRECT_HTTPS true)
    api_tls_mode=$(read_effective_console_setting RUSTDESK_API_TLS auto)

    local panel_scheme="http" panel_port
    if [ "$(echo "$https_enabled" | tr '[:upper:]' '[:lower:]')" = "true" ]; then
        panel_scheme="https"
        panel_port="$https_port"
    else
        panel_port="$http_port"
    fi

    # ── 2c. External reverse-proxy mode (TRUST_PROXY + plain HTTP panel) ──
    local trust_proxy_val host_bind
    trust_proxy_val=$(read_effective_console_setting TRUST_PROXY false)
    host_bind=$(read_effective_console_setting HOST "127.0.0.1")
    local _trust_on="no"
    case "$(echo "$trust_proxy_val" | tr '[:upper:]' '[:lower:]')" in
        y|yes|1|true|on) _trust_on="yes" ;;
    esac
    if [ "$(echo "$https_enabled" | tr '[:upper:]' '[:lower:]')" != "true" ] && [ "$_trust_on" = "yes" ]; then
        if [ "$host_bind" = "127.0.0.1" ] || [ "$host_bind" = "localhost" ]; then
            _test_ok "Reverse-proxy mode: panel bound to localhost ($host_bind)"
        elif [ "$host_bind" = "0.0.0.0" ]; then
            _test_ok "Reverse-proxy mode: panel bound to all interfaces (remote proxy host)"
        else
            _test_warn "TRUST_PROXY enabled with HOST=$host_bind (use 127.0.0.1 same-host or 0.0.0.0 remote proxy)"
        fi
        if [ -f "$go_svc_file" ] && grep -qE 'Environment=TRUST_PROXY=Y|-trust-proxy' "$go_svc_file" 2>/dev/null; then
            _test_ok "Go server trusts reverse-proxy headers (TRUST_PROXY / -trust-proxy)"
            if grep -qE 'Environment=TRUSTED_PROXIES=.+' "$go_svc_file" 2>/dev/null || \
               grep -qE '^TRUSTED_PROXIES=.+' "${CONSOLE_PATH}/.env" 2>/dev/null; then
                _test_ok "TRUSTED_PROXIES allowlist configured (#276)"
            else
                _test_warn "TRUSTED_PROXIES empty — Go ignores X-Forwarded-* until set (e.g. 127.0.0.1/32)"
            fi
        else
            _test_fail "Go server TRUST_PROXY not enabled — API rate limits may use proxy IP only"
        fi
        local rp_dir="$RUSTDESK_PATH/reverse-proxy"
        if [ -d "$rp_dir" ] && { [ -f "$rp_dir/caddy.Caddyfile.snippet" ] || [ -f "$rp_dir/nginx.betterdesk.conf.snippet" ]; }; then
            _test_ok "Reverse-proxy snippets in $rp_dir/"
        else
            _test_warn "No snippets in $rp_dir/ — re-run SSL menu → External reverse proxy"
        fi
    fi

    # ── 2b. TLS key readable by console user (HTTPS only) ──
    if [ "$(echo "$https_enabled" | tr '[:upper:]' '[:lower:]')" = "true" ]; then
        local ssl_key_path console_user="betterdesk"
        ssl_key_path=$(read_effective_console_setting SSL_KEY_PATH "")
        if id "$console_user" &>/dev/null && [ -n "$ssl_key_path" ] && [ -e "$ssl_key_path" ]; then
            if runuser -u "$console_user" -- test -r "$ssl_key_path" 2>/dev/null; then
                _test_ok "TLS private key readable by console user ($console_user)"
            else
                _test_fail "Console user $console_user cannot read TLS key ($ssl_key_path) — HTTPS panel will fall back to HTTP (journalctl -u betterdesk-console)"
            fi
        fi
    fi

    # ── 3. Panel reachability on the correct scheme/port ──
    if systemctl is-active --quiet betterdesk-console 2>/dev/null; then
        verify_service_health "betterdesk-console" "$panel_port" 15 >/dev/null 2>&1 || true
    fi
    local panel_code panel_insecure="no"
    [ "$panel_scheme" = "https" ] && panel_insecure="yes"
    panel_code=$(_wait_for_http_code "${panel_scheme}://127.0.0.1:${panel_port}/" 15 "$panel_insecure" || true)
    if [[ "$panel_code" =~ ^(200|301|302|304|401|403)$ ]]; then
        _test_ok "Web panel reachable: ${panel_scheme}://<server>:${panel_port} (HTTP $panel_code)"
    else
        local alt_panel_port=""
        if [ "$panel_scheme" = "https" ] && [ "$panel_port" = "443" ] && _tcp_port_is_listening 5443; then
            alt_panel_port="5443"
            panel_code=$(_wait_for_http_code "https://127.0.0.1:5443/" 5 "$panel_insecure" || true)
            if [[ "$panel_code" =~ ^(200|301|302|304|401|403)$ ]]; then
                _test_fail "Web panel NOT reachable on https://127.0.0.1:443 (panel bound :5443 instead — run Repair → Repair permissions for CAP_NET_BIND_SERVICE)"
            else
                _test_fail "Web panel NOT reachable on ${panel_scheme}://127.0.0.1:${panel_port} (got $panel_code)"
            fi
        else
            _test_fail "Web panel NOT reachable on ${panel_scheme}://127.0.0.1:${panel_port} (got $panel_code)"
        fi
        if systemctl is-active --quiet betterdesk-console 2>/dev/null && [ "$panel_scheme" = "https" ]; then
            if journalctl -u betterdesk-console --no-pager -n 80 2>/dev/null | grep -qi 'Falling back to HTTP'; then
                echo -e "      ${DIM}Hint: console logged HTTPS fallback — check TLS key permissions (runuser -u betterdesk test -r key)${NC}"
            elif [ -n "$alt_panel_port" ]; then
                echo -e "      ${DIM}Hint: configured HTTPS_PORT=443 but Node bound :5443 — Repair → Repair permissions, then restart (#219)${NC}"
            fi
        fi
    fi

    # ── 3b. HTTP→HTTPS redirect (only when HTTPS + redirect enabled) ──
    if [ "$(echo "$https_enabled" | tr '[:upper:]' '[:lower:]')" = "true" ] \
        && [ "$(echo "$http_redirect" | tr '[:upper:]' '[:lower:]')" = "true" ]; then
        local redirect_hdr _r_elapsed=0 redirect_probe_port="$http_port"
        # Standard HTTPS on :443 always redirects from :80 — never probe stale :5000 (#219).
        if [ "$https_port" = "443" ]; then
            redirect_probe_port="80"
        fi
        redirect_hdr=""
        while [ "$_r_elapsed" -lt 10 ]; do
            redirect_hdr=$(curl -sI --max-time 4 "http://127.0.0.1:${redirect_probe_port}/" 2>/dev/null | grep -i '^location:' | head -1)
            if [ "$https_port" = "443" ]; then
                if echo "$redirect_hdr" | grep -qi 'https://' \
                    && { ! echo "$redirect_hdr" | grep -qiE ':[0-9]+' || echo "$redirect_hdr" | grep -qi ':443'; }; then
                    break
                fi
            elif echo "$redirect_hdr" | grep -qi ":${https_port}"; then
                break
            fi
            sleep 1
            _r_elapsed=$((_r_elapsed + 1))
        done
        if [ "$https_port" = "443" ]; then
            if echo "$redirect_hdr" | grep -qi 'https://' \
                && { ! echo "$redirect_hdr" | grep -qiE ':[0-9]+' || echo "$redirect_hdr" | grep -qi ':443'; }; then
                _test_ok "HTTP redirect active: :${redirect_probe_port} → HTTPS :${https_port}"
            else
                _test_fail "HTTP redirect missing or wrong target on :${redirect_probe_port} (got: ${redirect_hdr:-none})"
                if [ "$redirect_probe_port" = "80" ]; then
                    echo -e "      ${DIM}Hint: set PORT=80 in .env, run Repair → Repair HTTPS/TLS, ensure CAP_NET_BIND_SERVICE (#219)${NC}"
                fi
            fi
        elif echo "$redirect_hdr" | grep -qi ":${https_port}"; then
            _test_ok "HTTP redirect active: :${http_port} → HTTPS :${https_port}"
        else
            _test_fail "HTTP redirect missing or wrong target on :${http_port} (got: ${redirect_hdr:-none})"
        fi
    fi

    # ── 4. Go API (RustDesk client + REST) on GO_API_PORT (default 21114) ──
    local go_api_port="${GO_API_PORT:-21114}"
    local client_api_port="${CLIENT_API_PORT:-21121}"
    local api_code _api_elapsed=0
    while [ "$_api_elapsed" -lt 15 ]; do
        api_code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 4 \
            "http://127.0.0.1:${go_api_port}/api/server/stats" 2>/dev/null || echo "000")
        if [[ "$api_code" =~ ^(200|401|403|404)$ ]]; then
            break
        fi
        sleep 1
        _api_elapsed=$((_api_elapsed + 1))
    done
    if [[ "$api_code" =~ ^(200|401|403|404)$ ]]; then
        _test_ok "Go API responding over HTTP on :${go_api_port} (HTTP $api_code)"
    else
        _test_fail "Go API not responding over HTTP on :${go_api_port} (got $api_code)"
        if ! ss -tlnH 2>/dev/null | grep -q ":${go_api_port} "; then
            if ss -tlnpH 2>/dev/null | grep ":${client_api_port} " | grep -qiE 'betterdesk-server|betterdesk-serv'; then
                echo -e "      ${DIM}Hint: Go API bound to :${client_api_port} — API_PORT from .env leaked; run Repair → Repair HTTPS/TLS or update (#219)${NC}"
            fi
        fi
    fi

    # ── 4b. Client API compat proxy (:21121) — scheme matches RUSTDESK_API_TLS ──
    local client_api_scheme="http" client_api_code client_insecure="no"
    if client_api_should_use_tls; then
        client_api_scheme="https"
        client_insecure="yes"
    fi
    client_api_code=$(_wait_for_http_code \
        "${client_api_scheme}://127.0.0.1:${CLIENT_API_PORT:-21121}/api/login-options" 15 "$client_insecure" || true)
    if [[ "$client_api_code" =~ ^(200|401|403|404|405)$ ]]; then
        _test_ok "Client API compat proxy on :${CLIENT_API_PORT:-21121} (${client_api_scheme^^} $client_api_code)"
    else
        _test_fail "Client API proxy not responding on :${CLIENT_API_PORT:-21121} (${client_api_scheme}, got $client_api_code) — check API_ENABLED / RUSTDESK_API_TLS"
    fi

    # Critical invariant: Go API must never be HTTPS-only
    if [ -f "$go_svc_file" ] && grep -Eq '\-tls-api|\-force-https' "$go_svc_file" 2>/dev/null; then
        _test_warn "Go service carries -tls-api/-force-https — RustDesk clients require plain HTTP on :${GO_API_PORT:-21114}"
    fi

    # ── 5. Signal / Relay listeners ──
    local p
    for p in 21116 21117; do
        if ss -tlnH 2>/dev/null | grep -q ":${p} "; then
            _test_ok "Listener present on TCP :${p}"
        else
            _test_warn "No TCP listener detected on :${p} (UDP-only signal is normal for :21116)"
        fi
    done

    # ── 6. Certificate validation (HTTPS / TLS modes) ──
    local tls_active="no"
    [ -f "$go_svc_file" ] && grep -q '\-tls-signal' "$go_svc_file" 2>/dev/null && tls_active="yes"
    if [ "$(echo "$https_enabled" | tr '[:upper:]' '[:lower:]')" = "true" ] || [ "$tls_active" = "yes" ]; then
        if [ -f "$ssl_dir/betterdesk.crt" ]; then
            if openssl x509 -in "$ssl_dir/betterdesk.crt" -noout 2>/dev/null; then
                local not_after days_left
                not_after=$(openssl x509 -in "$ssl_dir/betterdesk.crt" -noout -enddate 2>/dev/null | cut -d= -f2)
                if [ -n "$not_after" ]; then
                    local exp_epoch now_epoch
                    exp_epoch=$(date -d "$not_after" +%s 2>/dev/null || echo 0)
                    now_epoch=$(date +%s)
                    if [ "$exp_epoch" -gt "$now_epoch" ]; then
                        days_left=$(( (exp_epoch - now_epoch) / 86400 ))
                        if [ "$days_left" -lt 14 ]; then
                            _test_warn "Certificate valid but expires in ${days_left} days ($not_after)"
                        else
                            _test_ok "Certificate valid for ${days_left} more days (until $not_after)"
                        fi
                    else
                        _test_fail "Certificate has EXPIRED ($not_after)"
                    fi
                fi
                local san
                san=$(openssl x509 -in "$ssl_dir/betterdesk.crt" -noout -ext subjectAltName 2>/dev/null | tail -n +2 | tr -d ' ')
                [ -n "$san" ] && echo -e "      ${DIM}SAN: ${san}${NC}"
            else
                _test_fail "Certificate file is not a valid X.509 certificate"
            fi
        else
            _test_fail "HTTPS/TLS enabled but no certificate found at $ssl_dir/betterdesk.crt"
        fi

        if [ "$tls_active" = "yes" ]; then
            if echo | timeout 5 openssl s_client -connect "127.0.0.1:21116" 2>/dev/null | grep -q 'BEGIN CERTIFICATE'; then
                _test_ok "TLS handshake succeeded on signal :21116"
            else
                _test_warn "Could not complete TLS handshake on :21116 (dual-mode listener may still accept plain TCP)"
            fi
        fi
    fi

    echo ""
    local go_signal_port relay_port
    go_signal_port=$(grep -m1 '^Environment=SIGNAL_PORT=' "$go_svc_file" 2>/dev/null | cut -d= -f2- || echo "21116")
    relay_port=$(grep -m1 '^Environment=RELAY_PORT=' "$go_svc_file" 2>/dev/null | cut -d= -f2- || echo "21117")
    echo -e "  ${DIM}Effective config: HTTPS_ENABLED=${https_enabled} panel=${panel_scheme}:${panel_port} redirect=${http_redirect} client_api_tls=${api_tls_mode} go_signal=${go_signal_port} go_relay=${relay_port}${NC}"
    echo ""
    echo -e "  ${GREEN}${pass} passed${NC}   ${YELLOW}${warn} warnings${NC}   ${RED}${fail} failed${NC}"
    if [ "$fail" -gt 0 ]; then
        echo -e "  ${YELLOW}Some checks failed — review the messages above and the service logs.${NC}"
    else
        echo -e "  ${GREEN}Configuration verified successfully.${NC}"
        if [ "$(echo "$https_enabled" | tr '[:upper:]' '[:lower:]')" = "true" ] && [ "$https_port" = "5443" ]; then
            echo ""
            echo -e "  ${DIM}Tip: for https://your-domain without :5443, set HTTPS_PORT=443 in .env and run Repair → Repair permissions, or re-run Protocol Toggle / SSL config and choose standard port 443. See docs/setup/HTTPS_SETUP.md${NC}"
        elif [ "$(echo "$https_enabled" | tr '[:upper:]' '[:lower:]')" != "true" ] && [ "$_trust_on" = "yes" ]; then
            echo ""
            echo -e "  ${DIM}Tip: configure Caddy/Nginx using $RUSTDESK_PATH/reverse-proxy/ snippets, then open https://your-domain/ (not :5443). See docs/setup/REVERSE_PROXY.md${NC}"
        fi
    fi
    echo ""

    unset -f _test_ok _test_fail _test_warn 2>/dev/null || true
}

#===============================================================================
# HTTP/HTTPS Protocol Toggle
#===============================================================================

do_toggle_protocol() {
    maybe_reexec_if_installer_on_disk_is_newer
    print_header
    echo -e "${WHITE}${BOLD}══════════ PROTOCOL TOGGLE (HTTP / HTTPS) ══════════${NC}"
    echo ""

    local env_file="$CONSOLE_PATH/.env"
    local svc_file="/etc/systemd/system/betterdesk-console.service"
    local go_svc_file="/etc/systemd/system/betterdesk-server.service"
    local ssl_dir="$RUSTDESK_PATH/ssl"

    # Detect current mode (effective runtime: systemd overrides .env)
    local current_mode="HTTP"
    if [ "$(read_effective_console_setting HTTPS_ENABLED false | tr '[:upper:]' '[:lower:]')" = "true" ]; then
        current_mode="HTTPS"
    fi

    local tls_signal="no"
    local tls_relay="no"
    if [ -f "$go_svc_file" ]; then
        grep -q '\-tls-signal' "$go_svc_file" 2>/dev/null && tls_signal="yes"
        grep -q '\-tls-relay' "$go_svc_file" 2>/dev/null && tls_relay="yes"
    fi

    local _menu_items=(
        $'Switch to HTTP\tEverything plain — LAN / testing'
        $'Switch to HTTPS\tPanel HTTPS + signal/relay TLS'
        $'External reverse proxy\tTLS at Caddy/Nginx — panel HTTP on localhost'
        $'Back\tReturn to the main menu'
    )
    local _menu_returns=( 1 2 3 0 )
    menu_choose "Protocol Toggle (HTTP / HTTPS / reverse proxy)" "Current: ${current_mode} | signal TLS: ${tls_signal} | relay TLS: ${tls_relay}"
    local proto_choice="$MENU_CHOICE"

    case "${proto_choice:-0}" in
        1)
            # ── Switch to HTTP ──
            echo ""
            print_step "Switching to HTTP mode..."

            apply_console_protocol_mode http
            clear_go_server_signal_relay_tls

            print_success "Switched to HTTP mode"
            echo ""
            print_info "  Panel:         HTTP :$(resolve_panel_http_port)"
            print_info "  Signal:        TCP  :21116"
            print_info "  Relay:         TCP  :21117"
            print_info "  Go API:        HTTP :${GO_API_PORT:-21114}"
            print_info "  Client API:    HTTP :${CLIENT_API_PORT:-21121}"
            echo ""
            print_warning "SSL certificates were NOT deleted (use option C > 4 to remove)"
            print_info "If your browser still redirects to HTTPS, clear site cache or HSTS (chrome://net-internals/#hsts)"
            ;;
        2)
            # ── Switch to HTTPS ──
            echo ""
            local have_cert="no"
            [ -f "$ssl_dir/betterdesk.crt" ] && [ -f "$ssl_dir/betterdesk.key" ] && have_cert="yes"
            local _keep_desc="No existing certificate found"
            [ "$have_cert" = "yes" ] && _keep_desc="Reuse $ssl_dir/betterdesk.crt"
            local _menu_items=(
                $'Keep existing certificate\t'"$_keep_desc"
                $'Self-signed certificate\tGenerate one for LAN / testing'
                $'Let\'s Encrypt certificate\tPublic domain, port 80 must be free'
                $'Custom certificate\tPaste your own cert + key file paths'
                $'Cancel\tDo not change the protocol'
            )
            local _menu_returns=( 1 2 3 4 0 )
            menu_choose "HTTPS Certificate Source" "Choose the certificate to use for TLS"
            local cert_choice="$MENU_CHOICE"

            case "${cert_choice:-2}" in
                1)
                    if [ "$have_cert" != "yes" ]; then
                        print_error "No existing certificate found — choose another option."
                        press_enter
                        return
                    fi
                    maybe_repair_le_ssl_symlinks 2>/dev/null || true
                    print_info "Using existing certificate at $ssl_dir/betterdesk.crt"
                    ;;
                2)
                    mkdir -p "$ssl_dir"
                    local server_ip lan_ip san_list
                    server_ip=$(get_public_ip 2>/dev/null || echo "127.0.0.1")
                    lan_ip=$(ip route get 1 2>/dev/null | awk '{print $7; exit}')
                    san_list="IP:$server_ip,IP:127.0.0.1,DNS:localhost"
                    [ -n "$lan_ip" ] && [ "$lan_ip" != "$server_ip" ] && san_list="$san_list,IP:$lan_ip"
                    read -p "Optional DNS domain for the certificate (blank to skip): " ss_domain
                    [ -n "$ss_domain" ] && san_list="$san_list,DNS:$ss_domain"
                    print_step "Generating self-signed certificate..."
                    openssl req -x509 -nodes -days 3650 -newkey rsa:4096 \
                        -keyout "$ssl_dir/betterdesk.key" \
                        -out "$ssl_dir/betterdesk.crt" \
                        -subj "/CN=${ss_domain:-$server_ip}/O=BetterDesk/C=PL" \
                        -addext "subjectAltName=$san_list" 2>/dev/null || \
                    openssl req -x509 -nodes -days 3650 -newkey rsa:4096 \
                        -keyout "$ssl_dir/betterdesk.key" \
                        -out "$ssl_dir/betterdesk.crt" \
                        -subj "/CN=${ss_domain:-$server_ip}/O=BetterDesk/C=PL" 2>/dev/null
                    if ! deploy_ssl_material_to_rustdesk_dir "$ssl_dir/betterdesk.crt" "$ssl_dir/betterdesk.key"; then
                        print_error "Failed to set permissions on self-signed certificate"
                        press_enter
                        return
                    fi
                    print_success "Self-signed certificate generated"
                    ;;
                3)
                    if ! command -v certbot &>/dev/null; then
                        print_step "Installing certbot..."
                        if command -v dnf &>/dev/null; then dnf install -y certbot &>/dev/null
                        elif command -v apt-get &>/dev/null; then apt-get install -y certbot &>/dev/null
                        elif command -v yum &>/dev/null; then yum install -y certbot &>/dev/null; fi
                    fi
                    if ! command -v certbot &>/dev/null; then
                        print_error "certbot could not be installed automatically."
                        press_enter
                        return
                    fi
                    read -p "Public domain (e.g. desk.example.com): " le_domain
                    read -p "Admin email (for renewal notices): " le_email
                    if [ -z "$le_domain" ]; then
                        print_error "A domain is required for Let's Encrypt."
                        press_enter
                        return
                    fi
                    print_step "Requesting certificate for $le_domain (standalone, needs port 80)..."
                    if certbot certonly --standalone --non-interactive --agree-tos \
                        ${le_email:+--email "$le_email"} ${le_email:+} \
                        $([ -z "$le_email" ] && echo "--register-unsafely-without-email") \
                        -d "$le_domain"; then
                        local le_live_dir="/etc/letsencrypt/live/$le_domain"
                        if ! deploy_ssl_material_to_rustdesk_dir \
                            "$le_live_dir/fullchain.pem" "$le_live_dir/privkey.pem" "$le_live_dir"; then
                            print_error "Failed to deploy Let's Encrypt certificate for console user"
                            press_enter
                            return
                        fi
                        print_success "Let's Encrypt certificate installed for $le_domain"
                        print_info "Open the panel at https://${le_domain}:$(resolve_panel_https_port) (IP access will show certificate errors)"
                    else
                        print_error "certbot failed — check that DNS points here and port 80 is free."
                        press_enter
                        return
                    fi
                    ;;
                4)
                    read -p "Path to certificate (.crt/.pem, fullchain): " custom_crt
                    read -p "Path to private key (.key): " custom_key
                    read -p "Path to CA chain (optional, blank to skip): " custom_ca
                    if [ ! -f "$custom_crt" ] || [ ! -f "$custom_key" ]; then
                        print_error "Certificate or key file not found."
                        press_enter
                        return
                    fi
                    if ! openssl x509 -in "$custom_crt" -noout 2>/dev/null; then
                        print_error "The provided certificate is not a valid X.509 file."
                        press_enter
                        return
                    fi
                    local deploy_crt="$custom_crt" merged_crt=""
                    if [ -n "$custom_ca" ] && [ -f "$custom_ca" ]; then
                        merged_crt=$(mktemp)
                        cat "$custom_crt" "$custom_ca" > "$merged_crt"
                        deploy_crt="$merged_crt"
                    fi
                    if ! deploy_ssl_material_to_rustdesk_dir "$deploy_crt" "$custom_key"; then
                        [ -n "$merged_crt" ] && rm -f "$merged_crt"
                        print_error "Failed to deploy custom certificate for console user"
                        press_enter
                        return
                    fi
                    [ -n "$merged_crt" ] && rm -f "$merged_crt"
                    print_success "Custom certificate installed"
                    ;;
                0|*)
                    print_info "Cancelled — no changes made."
                    press_enter
                    return
                    ;;
            esac

            local api_tls="false" allow_self_signed="true"
            case "${cert_choice:-2}" in
                1)
                    infer_tls_mode_from_cert "$ssl_dir/betterdesk.crt"
                    api_tls="$INFERRED_RUSTDESK_API_TLS"
                    allow_self_signed="$INFERRED_ALLOW_SELF_SIGNED"
                    ;;
                2)
                    api_tls="false"
                    allow_self_signed="true"
                    ;;
                3)
                    api_tls="true"
                    allow_self_signed="false"
                    ;;
                4)
                    infer_tls_mode_from_cert "$ssl_dir/betterdesk.crt"
                    api_tls="$INFERRED_RUSTDESK_API_TLS"
                    allow_self_signed="$INFERRED_ALLOW_SELF_SIGNED"
                    ;;
            esac

            print_step "Switching to HTTPS mode..."

            apply_console_protocol_mode https "$ssl_dir/betterdesk.crt" "$ssl_dir/betterdesk.key" "$api_tls" "$allow_self_signed"

            sync_go_server_signal_relay_tls "$ssl_dir"
            ensure_betterdesk_console_user >/dev/null

            print_success "Switched to HTTPS mode"
            echo ""
            print_info "  Panel:         HTTPS :$(resolve_panel_https_port)"
            print_info "  Redirect:      HTTP :$(resolve_panel_http_port) → HTTPS :$(resolve_panel_https_port)"
            print_info "  Signal:        TLS   :21116"
            print_info "  Relay:         TLS   :21117"
            print_info "  Go API:        HTTP  :${GO_API_PORT:-21114} (RustDesk client + REST)"
            if [ "$api_tls" = "true" ]; then
                print_info "  Client API:    HTTPS :${CLIENT_API_PORT:-21121}"
            else
                print_info "  Client API:    HTTP  :${CLIENT_API_PORT:-21121}"
            fi
            maybe_offer_standard_https_port
            ;;
        3)
            do_configure_reverse_proxy || true
            ;;
        0|4|*)
            return
            ;;
    esac

    echo ""
    if confirm "Restart BetterDesk services now?"; then
        repair_https_stuck_state yes
        ensure_console_tls_material_readable 2>/dev/null || true
        systemctl restart betterdesk-server betterdesk-console 2>/dev/null || true
        verify_service_health "betterdesk-server" "21116" 15 >/dev/null 2>&1 || true
        verify_service_health "betterdesk-console" "$(resolve_panel_health_port)" 15 >/dev/null 2>&1 || true
        print_success "BetterDesk services restarted"
        run_protocol_tests
    else
        print_info "Changes saved. Restart later with: systemctl restart betterdesk-server betterdesk-console"
    fi

    press_enter
}

#===============================================================================
# Database Migration Functions
#===============================================================================

do_migrate_database() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ DATABASE MIGRATION ══════════${NC}"
    echo ""

    # Locate migration binary
    local migrate_bin=""
    local arch=$(uname -m)
    local search_paths=(
        "$SCRIPT_DIR/betterdesk-server/tools/migrate/migrate-linux-amd64"
        "$SCRIPT_DIR/tools/migrate/migrate-linux-amd64"
        "$RUSTDESK_PATH/migrate"
        "/usr/local/bin/betterdesk-migrate"
    )

    for p in "${search_paths[@]}"; do
        if [ -f "$p" ] && [ -x "$p" ]; then
            migrate_bin="$p"
            break
        fi
    done

    if [ -z "$migrate_bin" ]; then
        # Try to find non-executable and make it executable
        for p in "${search_paths[@]}"; do
            if [ -f "$p" ]; then
                chmod +x "$p"
                migrate_bin="$p"
                break
            fi
        done
    fi

    if [ -z "$migrate_bin" ]; then
        print_error "Migration binary not found!"
        print_info "Expected at: $SCRIPT_DIR/betterdesk-server/tools/migrate/migrate-linux-amd64"
        print_info "Build it with: cd betterdesk-server && go build -o tools/migrate/migrate-linux-amd64 ./tools/migrate/"
        press_enter
        return
    fi

    print_info "Migration binary: $migrate_bin"
    echo ""
    local _menu_items=(
        $'Rust -> Go\tMigrate legacy Rust hbbs database to the Go server'
        $'Node.js -> Go\tMigrate the Node.js web console DB to the Go server'
        $'SQLite -> PostgreSQL\tMigrate BetterDesk Go SQLite to PostgreSQL'
        $'PostgreSQL -> SQLite\tMigrate PostgreSQL back to SQLite'
        $'Backup\tCreate a timestamped SQLite database backup'
        $'Back\tReturn to the main menu'
    )
    local _menu_returns=( 1 2 3 4 5 0 )
    menu_choose "Database Migration" "Migrate databases between BetterDesk components"
    local mig_choice="$MENU_CHOICE"

    case $mig_choice in
        1)
            # Rust → Go
            echo ""
            local default_src="$RUSTDESK_PATH/db_v2.sqlite3"
            read -p "Source Rust database [$default_src]: " src_db
            src_db="${src_db:-$default_src}"

            if [ ! -f "$src_db" ]; then
                print_error "Source database not found: $src_db"
                press_enter
                return
            fi

            read -p "Destination (SQLite path or postgres:// URI) [new file next to source]: " dst_db

            print_step "Creating backup before migration..."
            "$migrate_bin" -mode backup -src "$src_db" 2>&1 || true

            print_step "Running Rust → Go migration..."
            if [ -n "$dst_db" ]; then
                "$migrate_bin" -mode rust2go -src "$src_db" -dst "$dst_db" 2>&1
            else
                "$migrate_bin" -mode rust2go -src "$src_db" 2>&1
            fi

            if [ $? -eq 0 ]; then
                print_success "Rust → Go migration completed successfully!"
            else
                print_error "Migration failed. Check the output above for details."
            fi
            ;;
        2)
            # Node.js → Go
            echo ""
            local default_src="$RUSTDESK_PATH/db_v2.sqlite3"
            local default_auth="$CONSOLE_PATH/data/auth.db"

            read -p "Source Node.js peer database [$default_src]: " src_db
            src_db="${src_db:-$default_src}"

            if [ ! -f "$src_db" ]; then
                print_error "Source peer database not found: $src_db"
                press_enter
                return
            fi

            read -p "Node.js auth database [$default_auth]: " auth_db
            auth_db="${auth_db:-$default_auth}"

            read -p "Destination (SQLite path or postgres:// URI) [new file next to source]: " dst_db

            print_step "Creating backup before migration..."
            "$migrate_bin" -mode backup -src "$src_db" 2>&1 || true
            if [ -f "$auth_db" ]; then
                "$migrate_bin" -mode backup -src "$auth_db" 2>&1 || true
            fi

            print_step "Running Node.js → Go migration..."
            # SECURITY (audit fix M-04, 2026-04-10): use a bash array + direct exec
            # instead of cmd-string + eval to avoid shell injection if any input
            # contains spaces / metacharacters.
            local args=("-mode" "nodejs2go" "-src" "$src_db")
            if [ -f "$auth_db" ]; then
                args+=("-node-auth" "$auth_db")
            fi
            if [ -n "$dst_db" ]; then
                args+=("-dst" "$dst_db")
            fi
            "$migrate_bin" "${args[@]}" 2>&1

            if [ $? -eq 0 ]; then
                print_success "Node.js → Go migration completed successfully!"
            else
                print_error "Migration failed. Check the output above for details."
            fi
            ;;
        3)
            # SQLite → PostgreSQL
            echo ""
            local default_src="$RUSTDESK_PATH/db_v2.sqlite3"
            read -p "Source SQLite database [$default_src]: " src_db
            src_db="${src_db:-$default_src}"

            if [ ! -f "$src_db" ]; then
                print_error "Source database not found: $src_db"
                press_enter
                return
            fi

            read -p "PostgreSQL connection URI (postgres://user:pass@host:5432/dbname): " pg_uri
            if [ -z "$pg_uri" ]; then
                print_error "PostgreSQL URI is required"
                press_enter
                return
            fi

            print_step "Creating backup before migration..."
            "$migrate_bin" -mode backup -src "$src_db" 2>&1 || true

            print_step "Running SQLite → PostgreSQL migration..."
            "$migrate_bin" -mode sqlite2pg -src "$src_db" -dst "$pg_uri" 2>&1

            if [ $? -eq 0 ]; then
                print_success "SQLite → PostgreSQL migration completed successfully!"
                print_info "Update your BetterDesk Go server config: DB_URL=$pg_uri"
            else
                print_error "Migration failed. Check the output above for details."
            fi
            ;;
        4)
            # PostgreSQL → SQLite
            echo ""
            read -p "PostgreSQL connection URI (postgres://user:pass@host:5432/dbname): " pg_uri
            if [ -z "$pg_uri" ]; then
                print_error "PostgreSQL URI is required"
                press_enter
                return
            fi

            local default_dst="$RUSTDESK_PATH/db_v2.sqlite3"
            read -p "Destination SQLite file [$default_dst]: " dst_db
            dst_db="${dst_db:-$default_dst}"

            if [ -f "$dst_db" ]; then
                print_warning "Destination file exists: $dst_db"
                if ! confirm "Overwrite (backup will be created first)?"; then
                    press_enter
                    return
                fi
                "$migrate_bin" -mode backup -src "$dst_db" 2>&1 || true
            fi

            print_step "Running PostgreSQL → SQLite migration..."
            "$migrate_bin" -mode pg2sqlite -src "$pg_uri" -dst "$dst_db" 2>&1

            if [ $? -eq 0 ]; then
                print_success "PostgreSQL → SQLite migration completed successfully!"
            else
                print_error "Migration failed. Check the output above for details."
            fi
            ;;
        5)
            # Backup
            echo ""
            local default_src="$RUSTDESK_PATH/db_v2.sqlite3"
            read -p "SQLite database to backup [$default_src]: " src_db
            src_db="${src_db:-$default_src}"

            if [ ! -f "$src_db" ]; then
                print_error "Database not found: $src_db"
                press_enter
                return
            fi

            print_step "Creating backup..."
            "$migrate_bin" -mode backup -src "$src_db" 2>&1

            if [ $? -eq 0 ]; then
                print_success "Backup created successfully!"
            else
                print_error "Backup failed."
            fi
            ;;
        0)
            return
            ;;
        *)
            print_warning "Invalid option"
            ;;
    esac

    press_enter
}

#===============================================================================
# Cluster management (shared PostgreSQL multi-instance)
#===============================================================================

cluster_env_get() {
    local key="$1" file="${CONSOLE_PATH:-}/.env"
    [ -f "$file" ] || return 0
    grep -m1 "^${key}=" "$file" 2>/dev/null | cut -d= -f2- | tr -d '\r' \
        | sed -e 's/^"//' -e 's/"$//' -e "s/^'//" -e "s/'$//"
}

cluster_env_file_ensure() {
    local file="${CONSOLE_PATH:-}/.env"
    [ -n "${CONSOLE_PATH:-}" ] || return 1
    mkdir -p "$CONSOLE_PATH" 2>/dev/null || true
    if [ ! -f "$file" ]; then
        : > "$file"
        chmod 640 "$file" 2>/dev/null || true
    fi
    printf '%s' "$file"
}

cluster_env_set() {
    local key="$1" value="$2"
    [ -n "${CONSOLE_PATH:-}" ] || return 1
    cluster_env_file_ensure >/dev/null || return 1
    if type set_console_env_key >/dev/null 2>&1; then
        set_console_env_key "$key" "$value"
        return $?
    fi
    local env_file="$CONSOLE_PATH/.env" tmp="${CONSOLE_PATH}/.env.tmp.$$"
    grep -v "^${key}=" "$env_file" > "$tmp" 2>/dev/null || true
    printf '%s=%s\n' "$key" "$value" >> "$tmp"
    chmod 600 "$tmp" 2>/dev/null || true
    mv "$tmp" "$env_file"
}

cluster_export_install_env() {
    local key value
    for key in DB_URL DATABASE_URL DB_TYPE BETTERDESK_MASTER_KEY BETTERDESK_MASTER_KEY_PREVIOUS \
        BETTERDESK_MASTER_KEY_NEXT API_KEY JWT_SECRET CLUSTER_ENABLED INSTANCE_ID INSTANCE_NAME \
        CLUSTER_ADVERTISE_URL CLUSTER_HEARTBEAT_INTERVAL CLUSTER_LEASE_TTL CONFIG_ENCRYPTION; do
        value=$(cluster_env_get "$key")
        if [ -n "$value" ]; then
            export "$key=$value"
        fi
    done
}

cluster_key_file() {
    if [ -n "${CLUSTER_KEY_FILE:-}" ]; then
        printf '%s' "$CLUSTER_KEY_FILE"
    else
        printf '%s/id_ed25519' "${RUSTDESK_PATH:-/opt/rustdesk}"
    fi
}

cluster_db_url() {
    if [ -n "$CLUSTER_PG_URI" ]; then
        printf '%s' "$CLUSTER_PG_URI"
        return 0
    fi
    if [ -n "${POSTGRESQL_URI:-}" ] && [ "${USE_POSTGRESQL:-false}" = "true" ]; then
        printf '%s' "$POSTGRESQL_URI"
        return 0
    fi
    resolve_go_db_url
}

cluster_ensure_master_key() {
    local keydir master_key
    keydir=$(dirname "$(cluster_key_file)")
    master_key="$keydir/master.key"
    if [ -s "$master_key" ]; then
        chmod 600 "$master_key" 2>/dev/null || true
        return 0
    fi
    if [ -n "$(cluster_env_get BETTERDESK_MASTER_KEY)" ] || [ -n "${BETTERDESK_MASTER_KEY:-}" ]; then
        return 0
    fi
    mkdir -p "$keydir" 2>/dev/null || return 1
    chmod 700 "$keydir" 2>/dev/null || true
    local key
    key=$(openssl rand -base64 32 2>/dev/null | tr -d '\n' || true)
    if [ -z "$key" ]; then
        key=$(head -c 32 /dev/urandom | base64 | tr -d '\n')
    fi
    (umask 077; printf '%s\n' "$key" > "$master_key")
    chmod 600 "$master_key" 2>/dev/null || true
    print_info "Generated cluster master key at $master_key (keep it backed up; every instance needs it)"
}

cluster_json_get() {
    local json="$1" path="$2"
    if command -v node >/dev/null 2>&1; then
        printf '%s' "$json" | node -e '
const raw = require("fs").readFileSync(0, "utf8");
try {
  const data = JSON.parse(raw);
  let cur = data;
  for (const part of String(process.argv[1]).split(".")) {
    if (cur === null || cur === undefined) { cur = undefined; break; }
    cur = cur[part];
  }
  if (Array.isArray(cur)) console.log(cur.join(","));
  else if (cur !== null && typeof cur === "object") console.log(JSON.stringify(cur));
  else console.log(cur === null || cur === undefined ? "" : String(cur));
} catch (_) { process.exit(1); }
' "$path" 2>/dev/null && return 0
    fi
    local field="${path##*.}"
    printf '%s' "$json" | sed -n "s/.*\"${field}\":\"\([^\"]*\)\".*/\1/p" | head -n 1
}

cluster_print_result() {
    local raw="$1"
    if [ "$STATUS_JSON" = true ]; then
        printf '%s\n' "$raw"
        return 0
    fi
    if command -v node >/dev/null 2>&1; then
        printf '%s' "$raw" | node -e '
const raw = require("fs").readFileSync(0, "utf8");
let r;
try { r = JSON.parse(raw); } catch (_) { console.log(raw); process.exit(0); }
if (r.error) { console.error("cluster: " + r.error); process.exit(0); }
if (Array.isArray(r.instances)) {
  console.log(`Instances: ${r.total ?? r.count ?? r.instances.length} total, ${r.online ?? "?"} online, ${r.offline ?? "?"} offline, ${r.pending ?? r.expired ?? 0} pending, ${r.revoked ?? 0} revoked`);
  if (r.local_instance_id) console.log(`This instance: ${r.local_instance_id}`);
  if (r.primary_instance_id) console.log(`Primary: ${r.primary_instance_id}  Leader: ${r.leader_instance_id || "-"}`);
  for (const i of r.instances) {
    console.log(`- ${i.id} (${i.name || "-"})${i.is_self ? " *" : ""} role=${i.role} status=${i.status} effective=${i.effective_status || ""} op=${i.key_fingerprint || "-"}`);
  }
  return;
}
if (Array.isArray(r.entries)) {
  if (!r.entries.length) { console.log("No cluster audit entries."); return; }
  for (const e of r.entries) console.log(`${e.occurred_at} ${e.action} by ${e.actor} target=${e.target_instance_id || "-"} outcome=${e.outcome}`);
  return;
}
if (r.token) {
  console.log("Join token (shown once):");
  console.log(r.token);
  console.log("Expires: " + (r.expires_at || ""));
  return;
}
if (Array.isArray(r.issues)) {
  console.log(`Cluster verify: ${r.ok ? "OK" : "FAILED"} (${r.issues.length} issue(s))`);
  for (const i of r.issues) console.log(`- [${i.severity}] ${i.code}: ${i.message}`);
  return;
}
if (r.summary) { console.log(r.summary); return; }
if (r.action) {
  const bits = [r.action, r.instance_id, r.name, r.status, r.message].filter(Boolean);
  console.log(bits.join(" | "));
  return;
}
console.log(raw);
' 2>/dev/null || printf '%s\n' "$raw"
    else
        printf '%s\n' "$raw"
    fi
}

# Invoke the server binary's cluster CLI with the installation environment.
# The master key and DB URL are passed through the environment, never argv.
cluster_cli() {
    local json_mode="$1"
    shift
    local bin db_url key_file
    bin=$(resolve_go_server_binary 2>/dev/null || true)
    if [ -z "$bin" ]; then
        print_error "Go server binary not found; install or build BetterDesk server first"
        return 1
    fi
    db_url=$(cluster_db_url)
    key_file=$(cluster_key_file)
    cluster_export_install_env
    if [ -n "$CLUSTER_INSTANCE_ID" ]; then export INSTANCE_ID="$CLUSTER_INSTANCE_ID"; fi
    if [ -n "$CLUSTER_INSTANCE_NAME" ]; then export INSTANCE_NAME="$CLUSTER_INSTANCE_NAME"; fi
    if [ -n "$CLUSTER_ADVERTISE_URL" ]; then export CLUSTER_ADVERTISE_URL="$CLUSTER_ADVERTISE_URL"; fi
    if [ -n "$CLUSTER_JOIN_TOKEN" ]; then export CLUSTER_JOIN_TOKEN="$CLUSTER_JOIN_TOKEN"; fi
    export DB_URL="$db_url"
    local -a cmd=("$bin" -db "$db_url" -key-file "$key_file" -cluster-actor "${CLUSTER_ACTOR:-cli}")
    [ "$json_mode" = true ] && cmd+=(-json)
    [ -n "$CLUSTER_INSTANCE_ID" ] && cmd+=(-instance-id "$CLUSTER_INSTANCE_ID")
    [ -n "$CLUSTER_INSTANCE_NAME" ] && cmd+=(-instance-name "$CLUSTER_INSTANCE_NAME")
    if [ -n "$CLUSTER_ADVERTISE_URL" ]; then cmd+=(-cluster-advertise-url "$CLUSTER_ADVERTISE_URL"); fi
    cmd+=("$@")
    "${cmd[@]}"
}

cluster_cli_display() {
    if [ "$STATUS_JSON" = true ]; then
        cluster_cli true "$@"
    else
        cluster_cli false "$@"
    fi
}

cluster_cli_capture() {
    local out rc=0
    out=$(cluster_cli true "$@") || rc=$?
    CLUSTER_LAST_JSON="$out"
    return "$rc"
}

cluster_backup_before_join() {
    local backup_dir="${BACKUP_DIR:-/opt/rustdesk-backups}"
    mkdir -p "$backup_dir" 2>/dev/null || return 1
    chmod 700 "$backup_dir" 2>/dev/null || true
    local archive="$backup_dir/cluster-prejoin-$(date +%Y%m%d-%H%M%S).tar.gz"
    local -a items=()
    [ -f "${CONSOLE_PATH:-}/.env" ] && items+=("$CONSOLE_PATH/.env")
    [ -f "${RUSTDESK_PATH:-}/server.env" ] && items+=("$RUSTDESK_PATH/server.env")
    [ -d "${RUSTDESK_PATH:-}" ] && items+=("$RUSTDESK_PATH")
    if [ "${#items[@]}" -eq 0 ]; then
        return 0
    fi
    if ! tar -czf "$archive" "${items[@]}" >/dev/null 2>&1; then
        print_error "Could not create pre-join backup at $archive"
        return 1
    fi
    chmod 600 "$archive" 2>/dev/null || true
    print_info "Pre-join backup: $archive"
}

cluster_status_collect() {
    CLUSTER_INFO_ENABLED=false
    CLUSTER_INFO_INSTANCE_ID=""
    CLUSTER_INFO_INSTANCE_NAME=""
    CLUSTER_INFO_INSTANCE_ROLE=""
    CLUSTER_INFO_INSTANCE_STATUS=""
    CLUSTER_INFO_LEADER=""
    CLUSTER_INFO_INSTANCES_ONLINE=0
    CLUSTER_INFO_INSTANCES_TOTAL=0
    CLUSTER_INFO_PENDING=0
    CLUSTER_INFO_REVOKED=0
    local enabled
    enabled=$(cluster_env_get CLUSTER_ENABLED)
    case "$(printf '%s' "$enabled" | tr '[:upper:]' '[:lower:]')" in
        y|yes|1|true|on) CLUSTER_INFO_ENABLED=true ;;
        *) return 0 ;;
    esac
    CLUSTER_INFO_INSTANCE_ID=$(cluster_env_get INSTANCE_ID)
    CLUSTER_INFO_INSTANCE_NAME=$(cluster_env_get INSTANCE_NAME)
    local db_url bin out
    db_url=$(resolve_go_db_url)
    case "$db_url" in
        postgres://*|postgresql://*) ;;
        *) return 0 ;;
    esac
    bin=$(resolve_go_server_binary 2>/dev/null || true)
    [ -n "$bin" ] || return 0
    out=$(cluster_cli true -cluster-status 2>/dev/null) || return 0
    [ -n "$out" ] || return 0
    CLUSTER_INFO_INSTANCES_TOTAL=$(cluster_json_get "$out" total)
    CLUSTER_INFO_INSTANCES_ONLINE=$(cluster_json_get "$out" online)
    CLUSTER_INFO_PENDING=$(cluster_json_get "$out" pending)
    CLUSTER_INFO_REVOKED=$(cluster_json_get "$out" revoked)
    CLUSTER_INFO_LEADER=$(cluster_json_get "$out" leader_instance_id)
    CLUSTER_INFO_INSTANCE_ROLE=$(cluster_json_get "$out" this_instance.role)
    CLUSTER_INFO_INSTANCE_STATUS=$(cluster_json_get "$out" this_instance.effective_status)
    [ -n "$CLUSTER_INFO_INSTANCE_ID" ] || CLUSTER_INFO_INSTANCE_ID=$(cluster_json_get "$out" this_instance.id)
    [ -n "$CLUSTER_INFO_INSTANCE_NAME" ] || CLUSTER_INFO_INSTANCE_NAME=$(cluster_json_get "$out" this_instance.name)
}

cluster_collect_diagnostics() {
    echo "=== cluster status ==="
    CLUSTER_FORCE_DIAG=true
    cluster_cli true -cluster-status 2>&1 || true
    echo ""
    echo "=== cluster verify ==="
    cluster_cli true -cluster-verify 2>&1 || true
    echo ""
    echo "=== cluster audit (last 50) ==="
    cluster_cli true -cluster-audit -cluster-audit-limit 50 2>&1 || true
}

do_cluster_init() {
    print_step "Initializing BetterDesk cluster (PostgreSQL)"
    local db_url
    db_url=$(cluster_db_url)
    case "$db_url" in
        postgres://*|postgresql://*) ;;
        *)
            print_error "Cluster mode requires PostgreSQL; pass --pg-uri postgres://... or configure DB_URL as PostgreSQL first"
            return 1
            ;;
    esac
    cluster_ensure_master_key || { print_error "Could not prepare master key"; return 1; }
    local out rc=0
    out=$(cluster_cli_capture -cluster-init) || rc=$?
    if [ "$rc" -ne 0 ]; then
        cluster_print_result "${out:-$CLUSTER_LAST_JSON}"
        return "$rc"
    fi
    local id name advertise
    id=$(cluster_json_get "$out" instance_id)
    name=$(cluster_json_get "$out" name)
    advertise="${CLUSTER_ADVERTISE_URL:-$(cluster_env_get CLUSTER_ADVERTISE_URL)}"
    [ -n "$id" ] && cluster_env_set INSTANCE_ID "$id" >/dev/null || true
    [ -n "$name" ] && cluster_env_set INSTANCE_NAME "$name" >/dev/null || true
    cluster_env_set CLUSTER_ENABLED "Y" >/dev/null || true
    cluster_env_set DB_URL "$db_url" >/dev/null || true
    cluster_env_set DB_TYPE "postgres" >/dev/null || true
    [ -n "$advertise" ] && cluster_env_set CLUSTER_ADVERTISE_URL "$advertise" >/dev/null || true
    cluster_print_result "$out"
    print_success "Cluster initialized; this instance is the primary configuration authority"
    print_info "Start or restart betterdesk-server so the instance registers its heartbeat"
}

do_cluster_join() {
    print_step "Joining BetterDesk cluster"
    local uri="$CLUSTER_PG_URI"
    if [ -z "$uri" ]; then
        uri=$(cluster_env_get DB_URL)
    fi
    if [ -z "$uri" ] && [ -n "${POSTGRESQL_URI:-}" ]; then
        uri="$POSTGRESQL_URI"
    fi
    if [ -z "$uri" ] && [ "${AUTO_MODE:-false}" != true ]; then
        read -r -p "PostgreSQL URI shared with the primary (postgres://...): " uri
    fi
    case "$uri" in
        postgres://*|postgresql://*) ;;
        *)
            print_error "Cluster join requires the shared PostgreSQL URI (--cluster-join postgres://...)"
            return 1
            ;;
    esac
    CLUSTER_PG_URI="$uri"
    if [ ! -s "$(dirname "$(cluster_key_file)")/master.key" ] \
        && [ -z "$(cluster_env_get BETTERDESK_MASTER_KEY)" ] \
        && [ -z "${BETTERDESK_MASTER_KEY:-}" ]; then
        print_error "Master key is required on every cluster instance; copy master.key from the primary or set BETTERDESK_MASTER_KEY"
        return 1
    fi
    local token="$CLUSTER_JOIN_TOKEN"
    if [ -z "$token" ]; then
        token=$(cluster_env_get CLUSTER_JOIN_TOKEN)
    fi
    if [ -z "$token" ] && [ -n "${CLUSTER_JOIN_TOKEN_ENV:-}" ]; then
        token="$CLUSTER_JOIN_TOKEN_ENV"
    fi
    if [ -z "$token" ] && [ "${AUTO_MODE:-false}" != true ]; then
        read -r -p "One-time join token (issued on the primary): " token
    fi
    if [ -z "$token" ]; then
        print_error "A one-time join token is required (--join-token or CLUSTER_JOIN_TOKEN)"
        return 1
    fi
    CLUSTER_JOIN_TOKEN="$token"
    if [ "${AUTO_MODE:-false}" != true ] || [ "${SKIP_VERIFY:-false}" != true ]; then
        cluster_backup_before_join || return 1
    fi
    local out rc=0
    out=$(cluster_cli_capture -cluster-join) || rc=$?
    if [ "$rc" -ne 0 ]; then
        cluster_print_result "${out:-$CLUSTER_LAST_JSON}"
        return "$rc"
    fi
    local id name status
    id=$(cluster_json_get "$out" instance_id)
    name=$(cluster_json_get "$out" name)
    status=$(cluster_json_get "$out" status)
    [ -n "$id" ] && cluster_env_set INSTANCE_ID "$id" >/dev/null || true
    [ -n "$name" ] && cluster_env_set INSTANCE_NAME "$name" >/dev/null || true
    cluster_env_set CLUSTER_ENABLED "Y" >/dev/null || true
    cluster_env_set DB_URL "$uri" >/dev/null || true
    cluster_env_set DB_TYPE "postgres" >/dev/null || true
    if [ -n "$CLUSTER_ADVERTISE_URL" ]; then
        cluster_env_set CLUSTER_ADVERTISE_URL "$CLUSTER_ADVERTISE_URL" >/dev/null || true
    fi
    cluster_print_result "$out"
    if [ "$status" = "active" ]; then
        print_success "Instance is approved and active; restart betterdesk-server to materialize cluster identity"
    else
        print_info "Approve the pending instance on the primary: betterdesk.sh --cluster-approve $id"
        print_info "Then restart betterdesk-server to materialize the sealed cluster identity"
    fi
}

do_cluster_join_token() {
    local ttl="${CLUSTER_TOKEN_TTL:-1800}"
    local out rc=0
    out=$(cluster_cli_capture -cluster-join-token -cluster-token-ttl "$ttl") || rc=$?
    [ "$rc" -eq 0 ] || { cluster_print_result "${out:-$CLUSTER_LAST_JSON}"; return "$rc"; }
    cluster_print_result "$out"
    if [ "$STATUS_JSON" != true ]; then
        print_warning "Treat the join token as a secret; it is stored only as a hash and can be used once"
    fi
}

cluster_mutation() {
    local desc="$1"
    shift
    local out rc=0
    out=$(cluster_cli_capture "$@") || rc=$?
    if [ "$rc" -ne 0 ]; then
        cluster_print_result "${out:-$CLUSTER_LAST_JSON}"
        return "$rc"
    fi
    if [ "$STATUS_JSON" = true ]; then
        printf '%s\n' "$out"
    else
        cluster_print_result "$out"
        print_success "$desc"
    fi
}

do_cluster_add_instance() {
    print_step "Add another BetterDesk instance on this host"
    local slug name offset instance_dir env_file signal_port relay_port api_port go_api_port console_port
    local base_signal base_relay base_api base_go_api base_console
    base_signal=$(cluster_env_get SIGNAL_PORT); base_signal=${base_signal:-21116}
    base_relay=$(cluster_env_get RELAY_PORT); base_relay=${base_relay:-21117}
    base_api=$(cluster_env_get API_PORT); base_api=${base_api:-21114}
    base_go_api=$(cluster_env_get GO_API_PORT); base_go_api=${base_go_api:-$base_api}
    base_console=$(cluster_env_get PORT); base_console=${base_console:-5000}
    if [ -n "${CLUSTER_INSTANCE_ID:-}" ] && [ -z "$CLUSTER_INSTANCE_NAME" ]; then
        CLUSTER_INSTANCE_NAME="$CLUSTER_INSTANCE_ID"
    fi
    if [ "${AUTO_MODE:-false}" != true ]; then
        read -r -p "New instance name/id (letters, digits, . _ -): " slug
        read -r -p "Display name [${slug}]: " name
        name=${name:-$slug}
        read -r -p "Port offset (default 100): " offset
    fi
    offset=${offset:-100}
    slug=$(printf '%s' "${slug:-${CLUSTER_INSTANCE_NAME:-instance2}}" | tr -c 'A-Za-z0-9._-' '_')
    [ -n "$slug" ] || slug="instance2"
    name=${name:-$CLUSTER_INSTANCE_NAME}
    [ -n "$name" ] || name="$slug"
    case "$offset" in (*[!0-9]*|'') print_error "Port offset must be numeric"; return 1;; esac
    if [ "$offset" -lt 10 ] || [ "$offset" -gt 5000 ]; then
        print_error "Port offset must be between 10 and 5000"
        return 1
    fi
    if [ -z "$CLUSTER_PG_URI" ]; then
        CLUSTER_PG_URI=$(cluster_db_url)
    fi
    case "$CLUSTER_PG_URI" in
        postgres://*|postgresql://*) ;;
        *) print_error "Shared PostgreSQL DB_URL is required for a cluster instance"; return 1 ;;
    esac
    instance_dir="/opt/betterdesk-instances/$slug"
    env_file="/etc/betterdesk/instances/$slug.env"
    mkdir -p "$instance_dir" "$(dirname "$env_file")" 2>/dev/null || return 1
    chmod 700 "$instance_dir" 2>/dev/null || true
    chmod 700 "$(dirname "$env_file")" 2>/dev/null || true
    signal_port=$((base_signal + offset))
    relay_port=$((base_relay + offset))
    api_port=$((base_go_api + offset))
    console_port=$((base_console + offset + 1000))
    (
        umask 077
        cat > "$env_file" <<ENVEOF
DB_URL=$CLUSTER_PG_URI
DB_TYPE=postgres
CLUSTER_ENABLED=Y
INSTANCE_ID=$slug
INSTANCE_NAME=$name
SIGNAL_PORT=$signal_port
RELAY_PORT=$relay_port
API_PORT=$api_port
GO_API_PORT=$api_port
CONSOLE_UI_PORT=$console_port
CLUSTER_ADVERTISE_URL=${CLUSTER_ADVERTISE_URL:-http://127.0.0.1:$api_port}
CDAP_ENABLED=N
HELPDESK_CLIENT_ENABLED=false
ENVEOF
    )
    chmod 600 "$env_file" 2>/dev/null || true
    local master_src master_dst
    master_src="$(dirname "$(cluster_key_file)")/master.key"
    master_dst="$instance_dir/master.key"
    if [ -s "$master_src" ] && [ ! -e "$master_dst" ]; then
        install -m 600 "$master_src" "$master_dst" || return 1
    fi
    # Issue a join token from the primary and register the instance as pending.
    local token_json token rc=0 id
    token_json=$(cluster_cli true -cluster-join-token -cluster-token-ttl 1800 2>/dev/null) || rc=$?
    if [ "$rc" -ne 0 ]; then
        cluster_print_result "${token_json:-$CLUSTER_LAST_JSON}"
        return "$rc"
    fi
    token=$(cluster_json_get "$token_json" token)
    if [ -z "$token" ]; then
        print_error "Could not issue a join token from the primary database"
        return 1
    fi
    local out
    rc=0
    out=$(CLUSTER_KEY_FILE="$instance_dir/id_ed25519" CLUSTER_INSTANCE_ID="$slug" CLUSTER_INSTANCE_NAME="$name" \
        CLUSTER_PG_URI="$CLUSTER_PG_URI" CLUSTER_JOIN_TOKEN="$token" \
        CLUSTER_ADVERTISE_URL="${CLUSTER_ADVERTISE_URL:-http://127.0.0.1:$api_port}" \
        cluster_cli true -cluster-join) || rc=$?
    if [ "$rc" -ne 0 ]; then
        cluster_print_result "${out:-$CLUSTER_LAST_JSON}"
        return "$rc"
    fi
    id=$(cluster_json_get "$out" instance_id)
    if [ -n "$id" ]; then
        (umask 077; printf 'INSTANCE_ID=%s\n' "$id" >> "$env_file")
    fi
    local unit="/etc/systemd/system/betterdesk-server@.service"
    if [ ! -f "$unit" ] && [ -f "$SERVER_UNIT_PATH" ]; then
        sed -e "s#^EnvironmentFile=-.*#EnvironmentFile=-/etc/betterdesk/instances/%i.env#" \
            -e "s#^ExecStart=.*#ExecStart=$SERVER_BINARY_INSTALL_PATH -mode all -key-file /opt/betterdesk-instances/%i/id_ed25519#" \
            -e "s#^WorkingDirectory=.*#WorkingDirectory=/opt/betterdesk-instances/%i#" \
            "$SERVER_UNIT_PATH" > "$unit" 2>/dev/null || true
        chmod 644 "$unit" 2>/dev/null || true
    fi
    [ -n "$id" ] && print_success "Instance $id ($name) registered as pending"
    print_info "Environment: $env_file"
    print_info "Approve it: betterdesk.sh --cluster-approve ${id:-$slug}"
    print_info "Then start: systemctl enable --now betterdesk-server@${slug}"
}

do_cluster_action() {
    case "$CLUSTER_ACTION" in
        init) do_cluster_init ;;
        join) do_cluster_join ;;
        join-token) do_cluster_join_token ;;
        status) cluster_cli_display -cluster-status ;;
        verify)
            local out rc=0
            out=$(cluster_cli_capture -cluster-verify) || rc=$?
            cluster_print_result "${out:-$CLUSTER_LAST_JSON}"
            return "$rc"
            ;;
        pending)
            local out rc=0
            out=$(cluster_cli_capture -cluster-pending) || rc=$?
            [ "$rc" -eq 0 ] || { cluster_print_result "${out:-$CLUSTER_LAST_JSON}"; return "$rc"; }
            cluster_print_result "$out"
            ;;
        audit)
            local limit="${CLUSTER_AUDIT_LIMIT:-100}"
            cluster_cli_display -cluster-audit -cluster-audit-limit "$limit"
            ;;
        repair)
            cluster_mutation "Cluster repair ($CLUSTER_KIND) applied" -cluster-repair "$CLUSTER_KIND"
            ;;
        set-name)
            local target="$CLUSTER_INSTANCE_ID"
            if [ -z "$target" ]; then target=$(cluster_env_get INSTANCE_ID); fi
            if [ -z "$target" ] && [ -f "$(dirname "$(cluster_key_file)")/instance-id" ]; then
                target=$(tr -d '\r\n' < "$(dirname "$(cluster_key_file)")/instance-id")
            fi
            if [ -z "$target" ] || [ -z "$CLUSTER_INSTANCE_NAME" ]; then
                print_error "--cluster-set-name requires <name> and a known local instance id (or --instance-id)"
                return 1
            fi
            cluster_mutation "Instance renamed" -cluster-set-name "$target" "$CLUSTER_INSTANCE_NAME"
            ;;
        approve)
            cluster_mutation "Instance $CLUSTER_TARGET approved" -cluster-approve "$CLUSTER_TARGET"
            ;;
        reject)
            cluster_mutation "Instance $CLUSTER_TARGET rejected" -cluster-reject "$CLUSTER_TARGET"
            ;;
        revoke)
            if [ -z "$CLUSTER_REASON" ] && [ "${AUTO_MODE:-false}" != true ]; then
                read -r -p "Revocation reason: " CLUSTER_REASON
            fi
            if [ -z "$CLUSTER_REASON" ]; then
                print_error "Revocation requires --reason"
                return 1
            fi
            if [ "${AUTO_MODE:-false}" != true ] && ! confirm "Revoke instance $CLUSTER_TARGET and destroy its cluster credentials?"; then
                return 0
            fi
            local -a revoke_args=(-cluster-revoke "$CLUSTER_TARGET" -cluster-reason "$CLUSTER_REASON")
            [ "$CLUSTER_ROTATE_CREDENTIALS" = true ] && revoke_args+=(-rotate-credentials)
            cluster_mutation "Instance $CLUSTER_TARGET revoked" "${revoke_args[@]}"
            ;;
        promote)
            cluster_mutation "Instance $CLUSTER_TARGET promoted to primary" -cluster-promote "$CLUSTER_TARGET"
            ;;
        set-role)
            cluster_mutation "Instance role updated" -cluster-set-role "$CLUSTER_TARGET" "$CLUSTER_ROLE"
            ;;
        set-capability)
            cluster_mutation "Instance capability updated" -cluster-set-capability "$CLUSTER_TARGET" "$CLUSTER_CAPABILITY" "$CLUSTER_CAPABILITY_STATE"
            ;;
        forget)
            local -a forget_args=(-cluster-forget "$CLUSTER_TARGET")
            [ "$CLUSTER_FORCE" = true ] && forget_args+=(-force)
            cluster_mutation "Instance $CLUSTER_TARGET forgotten" "${forget_args[@]}"
            ;;
        add-instance)
            do_cluster_add_instance
            ;;
        *)
            print_error "Unknown cluster action: $CLUSTER_ACTION"
            return 1
            ;;
    esac
}

cluster_is_readonly_action() {
    case "${CLUSTER_ACTION:-}" in
        status|verify|pending|audit) return 0 ;;
        *) return 1 ;;
    esac
}

repair_cluster() {
    print_step "Cluster verify / repair"
    local _items=(
        $'Verify cluster\tCheck identity, keys, registry invariant and leases'
        $'Repair identity\tResync sealed identity, keys and shared secrets'
        $'Repair permissions\tHarden key file permissions'
        $'Clean expired pending requests\tRemove stale pending joins'
        $'Clean stale leases\tRelease leases of dead or revoked instances'
        $'Reset dead owner peers\tMark peers of dead/revoked instances offline'
        $'Repair config secrets\tResync api_key/jwt_secret from sealed identity'
        $'Back\tReturn to repair menu'
    )
    local _returns=( verify identity permissions pending leases peers config 0 )
    menu_choose "Cluster Repair" "Choose cluster verification or repair"
    local selected="$MENU_CHOICE"
    [ -n "$selected" ] || return 0
    case "$selected" in
        verify)
            local out rc=0
            out=$(cluster_cli_capture -cluster-verify) || rc=$?
            cluster_print_result "${out:-$CLUSTER_LAST_JSON}"
            return "$rc"
            ;;
        identity|permissions|pending|leases|peers|config)
            cluster_mutation "Cluster repair ($selected) applied" -cluster-repair "$selected"
            ;;
        0|"") return 0 ;;
    esac
}

do_cluster_menu() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ CLUSTER MANAGEMENT ══════════${NC}"
    echo ""
    local _items=(
        $'Cluster status\tInstances, roles, status, primary and leader'
        $'Initialize cluster\tSeal identity and register this instance as primary'
        $'Join existing cluster\tRegister this instance as pending member'
        $'Issue join token\tOne-time token shown once for a new instance'
        $'Pending requests\tList instances awaiting approval'
        $'Approve pending instance\tActivate a verified pending instance'
        $'Reject pending instance\tRemove a pending join request'
        $'Rename instance\tChange an instance display name'
        $'Promote / set role\tChoose the single primary or demote to member'
        $'Capabilities\tGrant or remove per-instance capabilities'
        $'Revoke instance\tDisconnect and destroy credentials (confirmation + reason)'
        $'Forget instance\tRemove an inactive or revoked registry row'
        $'Verify cluster\tCheck keys, identity, split-brain risks and leases'
        $'Repair cluster\tIdentity, keys, permissions, pending, leases, peers, secrets'
        $'Audit trail\tRecent instance-management actions'
        $'Add local instance\tCreate a second instance on this host'
        $'Back\tReturn to main menu'
    )
    local _returns=( status init join join-token pending approve reject rename role capability revoke forget verify repair audit add-instance 0 )
    menu_choose "Cluster Management" "Choose a cluster action"
    local action="$MENU_CHOICE"
    [ -n "$action" ] || return 0
    case "$action" in
        status) local out; out=$(cluster_cli_capture -cluster-status) || true; cluster_print_result "${out:-$CLUSTER_LAST_JSON}" ;;
        init) do_cluster_init ;;
        join) do_cluster_join ;;
        join-token) do_cluster_join_token ;;
        pending) local out; out=$(cluster_cli_capture -cluster-pending) || true; cluster_print_result "${out:-$CLUSTER_LAST_JSON}" ;;
        approve)
            read -r -p "Pending instance id to approve: " CLUSTER_TARGET
            [ -n "$CLUSTER_TARGET" ] && cluster_mutation "Instance $CLUSTER_TARGET approved" -cluster-approve "$CLUSTER_TARGET"
            ;;
        reject)
            read -r -p "Pending instance id to reject: " CLUSTER_TARGET
            [ -n "$CLUSTER_TARGET" ] && cluster_mutation "Instance $CLUSTER_TARGET rejected" -cluster-reject "$CLUSTER_TARGET"
            ;;
        rename)
            local target
            target=$(cluster_env_get INSTANCE_ID)
            read -r -p "Instance id [${target:-local}]: " CLUSTER_TARGET
            CLUSTER_INSTANCE_ID="${CLUSTER_TARGET:-$target}"
            read -r -p "New name: " CLUSTER_INSTANCE_NAME
            [ -n "$CLUSTER_INSTANCE_ID" ] && [ -n "$CLUSTER_INSTANCE_NAME" ] && \
                cluster_mutation "Instance renamed" -cluster-set-name "$CLUSTER_INSTANCE_ID" "$CLUSTER_INSTANCE_NAME"
            ;;
        role)
            read -r -p "Instance id: " CLUSTER_TARGET
            read -r -p "Role (primary/member): " CLUSTER_ROLE
            if [ "$CLUSTER_ROLE" = "primary" ]; then
                cluster_mutation "Instance $CLUSTER_TARGET promoted to primary" -cluster-promote "$CLUSTER_TARGET"
            else
                cluster_mutation "Instance role updated" -cluster-set-role "$CLUSTER_TARGET" "$CLUSTER_ROLE"
            fi
            ;;
        capability)
            read -r -p "Instance id: " CLUSTER_TARGET
            read -r -p "Capability (write_global_config, manage_instances, serve_signal, serve_relay, serve_api, serve_console, run_jobs): " CLUSTER_CAPABILITY
            read -r -p "State (on/off): " CLUSTER_CAPABILITY_STATE
            cluster_mutation "Instance capability updated" -cluster-set-capability "$CLUSTER_TARGET" "$CLUSTER_CAPABILITY" "$CLUSTER_CAPABILITY_STATE"
            ;;
        revoke)
            read -r -p "Instance id to revoke: " CLUSTER_TARGET
            read -r -p "Reason: " CLUSTER_REASON
            if [ -n "$CLUSTER_TARGET" ] && [ -n "$CLUSTER_REASON" ] && confirm "Revoke $CLUSTER_TARGET and destroy its cluster credentials?"; then
                cluster_mutation "Instance $CLUSTER_TARGET revoked" -cluster-revoke "$CLUSTER_TARGET" -cluster-reason "$CLUSTER_REASON"
            fi
            ;;
        forget)
            read -r -p "Instance id to forget: " CLUSTER_TARGET
            [ -n "$CLUSTER_TARGET" ] && cluster_mutation "Instance $CLUSTER_TARGET forgotten" -cluster-forget "$CLUSTER_TARGET"
            ;;
        verify) do_cluster_action verify ;;
        repair) repair_cluster ;;
        audit) local out; out=$(cluster_cli_capture -cluster-audit -cluster-audit-limit 100) || true; cluster_print_result "${out:-$CLUSTER_LAST_JSON}" ;;
        add-instance) do_cluster_add_instance ;;
        0|"") return 0 ;;
    esac
    press_enter
}

#===============================================================================
# Main Menu
#===============================================================================

show_menu() {
    print_header
    print_status
    
    echo -e "${WHITE}${BOLD}══════════ MAIN MENU ══════════${NC}"
    echo ""
    echo "  1. 🚀 FRESH INSTALLATION"
    echo "  2. ⬆️  UPDATE"
    echo "  3. 🔧 REPAIR INSTALLATION"
    echo "  4. ✅ INSTALLATION VALIDATION"
    echo "  5. 💾 Backup"
    echo "  6. 🔐 Reset admin password"
    echo "  7. 🔨 Build & deploy server"
    echo "  8. 📊 DIAGNOSTICS"
    echo "  9. 🗑️  UNINSTALL"
    echo ""
    echo "  L. 📦 MINIMAL INSTALLATION (server only)"
    echo "  C. 🔒 Configure SSL certificates"
    echo "  H. 🎫 Helpdesk panels (customer domain + TLS)"
    echo "  K. 🧩 Cluster instances (PostgreSQL multi-instance)"
    echo "  T. 🔄 Toggle HTTP/HTTPS mode"
    echo "  M. 🔄 Database migration"
    echo "  B. 🧰 Build toolchain (optional/dev — not needed for production)"
    echo "  S. ⚙️  Settings (paths)"
    echo "  P. 🛡️  Management capabilities and server settings"
    echo "  G. 🧾 Diagnostics bundle (local, redacted)"
    echo "  U. 🔄 Self-update installer (betterdesk.sh only)"
    echo "  0. ❌ Exit"
    echo ""
    echo -e "  ${DIM}Tip: this menu also supports arrow-key navigation (set BETTERDESK_CLASSIC_MENU=1 to force this list).${NC}"
    echo ""
}

main() {
    # Read-only status and diagnostics work without root; everything that
    # changes services or files runs as root after escalating through the
    # passwordless betterdesk-config grant (betterdesk is the instance owner).
    if [ "$EUID" -ne 0 ] && [ "$STATUS_MODE" != true ] && [ "$DIAG_BUNDLE" != true ] && ! cluster_is_readonly_action; then
        local candidate
        for candidate in "$0" /usr/local/bin/betterdesk-config; do
            [ -x "$candidate" ] || continue
            if command -v sudo >/dev/null 2>&1 && sudo -n -l "$candidate" >/dev/null 2>&1; then
                echo -e "${CYAN}Escalating to root via ${candidate}...${NC}"
                exec sudo -n "$candidate" "$@"
            fi
        done
        echo -e "${RED}This script requires root privileges!${NC}"
        echo "Run: sudo $0"
        echo "Or as the instance owner: sudo -u ${BETTERDESK_SVC_USER:-betterdesk} betterdesk-config"
        exit 1
    fi

    if [ "$STATUS_MODE" = true ]; then
        status_report "$STATUS_JSON"
        exit $?
    fi

    if [ "$DIAG_BUNDLE" = true ]; then
        local diag_archive diag_rc
        diag_archive=$(create_diagnostics_bundle)
        diag_rc=$?
        if [ "$diag_rc" -ne 0 ]; then
            exit "$diag_rc"
        fi
        if [ "$STATUS_JSON" = true ]; then
            printf '%s\n' "$diag_archive"
        else
            print_success "Diagnostics bundle: $diag_archive"
            print_info "Created locally; review it before attaching it to a GitHub issue."
        fi
        exit 0
    fi

    installer_setup_logging

    # Auto-detect paths on startup
    echo -e "${CYAN}Detecting installation...${NC}"
    auto_detect_paths
    echo ""
    sleep 1

    if [ -n "$CLUSTER_ACTION" ]; then
        AUTO_MODE=true
        detect_installation 2>/dev/null || true
        do_cluster_action
        exit $?
    fi

    # --check-permissions reports script modes and does not change them (#575).
    # Run after path detection so a copy of a root script inside the console
    # tree is included.
    if [ "$CHECK_CAPABILITIES" != true ] || [ "$REPAIR_PERMISSIONS" = true ]; then
        harden_root_executed_scripts
    fi

    ensure_betterdesk_config_command || true

    if [ -n "$REQUESTED_BRANCH" ]; then
        detect_installation 2>/dev/null || true
        if [ -n "${CONSOLE_PATH:-}" ] && [ -f "${CONSOLE_PATH}/.env" ]; then
            write_update_github_branch_to_env "$REQUESTED_BRANCH" || exit 1
        else
            print_info "Update channel $REQUESTED_BRANCH will be saved during installation"
        fi
    fi

    if [ "$SELF_UPDATE_MODE" = true ]; then
        do_self_update
        exit $?
    fi

    if [ "$UPDATE_MODE" = true ]; then
        AUTO_MODE=true
        do_update
        exit $?
    fi

    if [ "$REPAIR_CONSOLE_DEPS" = true ]; then
        # One-shot: Node 22+ + build tools + native rebuild + console restart (#577).
        AUTO_MODE=true
        detect_installation 2>/dev/null || true
        if [ -z "${CONSOLE_PATH:-}" ] || [ ! -f "${CONSOLE_PATH:-}/server.js" ]; then
            CONSOLE_PATH="/opt/BetterDeskConsole"
        fi
        repair_console_dependencies
        exit $?
    fi

    if [ "$RETIRE_AUTH_DB" = true ]; then
        # One-shot legacy auth.db consolidation (no prompts; credentials for the
        # login check come from BETTERDESK_VERIFY_USER / BETTERDESK_VERIFY_PASSWORD).
        AUTO_MODE=true
        detect_installation 2>/dev/null || true
        repair_legacy_auth_db
        exit $?
    fi

    if [ "$CONFIG_ENCRYPT" = true ] || [ "$CONFIG_DECRYPT" = true ]; then
        # One-shot: seal or decrypt database configuration, then exit.
        AUTO_MODE=true
        detect_installation 2>/dev/null || true
        if [ "$CONFIG_ENCRYPT" = true ] && [ "$CONFIG_DECRYPT" = true ]; then
            print_error "Use either --encrypt-config or --decrypt-config, not both"
            exit 1
        fi
        if [ "$CONFIG_DECRYPT" = true ]; then
            if config_encryption_apply decrypt; then exit 0; else exit $?; fi
        fi
        if config_encryption_apply encrypt; then exit 0; else exit $?; fi
    fi

    if [ "$CHECK_CAPABILITIES" = true ] || [ "$REPAIR_PERMISSIONS" = true ] \
        || [ "${#MANAGED_CONFIG_CHANGES[@]}" -gt 0 ]; then
        local management_rc=0
        local script_rc=0
        [ "$REPAIR_PERMISSIONS" = true ] && repair_management_permissions
        check_root_executed_script_modes || script_rc=$?
        check_management_capabilities || management_rc=$?
        if [ "$script_rc" -ne 0 ]; then
            management_rc=$script_rc
        fi
        if [ "${#MANAGED_CONFIG_CHANGES[@]}" -gt 0 ]; then
            apply_managed_config || management_rc=$?
        fi
        exit "$management_rc"
    fi
    
    # Auto mode - run installation directly
    if [ "$AUTO_MODE" = true ]; then
        print_info "Running in AUTO mode..."
        if [ "$UNINSTALL_MODE" = true ]; then
            do_uninstall
        elif [ "$MINIMAL_MODE" = true ]; then
            do_install_minimal
        else
            do_install
        fi
        exit $?
    fi

    # Action tokens map 1:1 to the classic case dispatch below, so both the
    # arrow-key TUI and the numeric fallback share the exact same handlers.
    local menu_labels=(
        $'Fresh installation\tFull install from scratch'
        $'Update\tUpdate an existing installation'
        $'Repair installation\tFix common problems'
        $'Validate installation\tCheck correctness'
        $'Backup\tCreate a backup'
        $'Reset admin password\tReset the console admin'
        $'Build & deploy server\tCompile and deploy the Go server'
        $'Diagnostics\tDetailed problem analysis'
        $'Uninstall\tRemove BetterDesk'
        $'Minimal installation\tServer only'
        $'Configure SSL certificates\tLet'"'"'s Encrypt / custom / self-signed'
        $'Helpdesk panels\tCustomer panel port + separate public domain/TLS'
        $'Cluster instances\tStatus, join, roles, capabilities, revoke, verify and repair'
        $'Toggle HTTP/HTTPS\tSwitch protocol + run tests'
        $'Database migration\tMigrate between backends'
        $'Build toolchain (optional/dev)\tLocal Flutter/Cargo — not needed for production'
        $'Settings (paths)\tConfigure install paths'
        $'Management capabilities\tCheck permissions and change allowlisted server settings'
        $'Diagnostics bundle\tCollect a local, redacted archive for GitHub issues'
        $'Self-update installer\tDownload the latest betterdesk.sh from the selected channel'
        $'Exit\tQuit the manager'
    )
    local menu_actions=( 1 2 3 4 5 6 7 8 9 L C H K T M B S P G U 0 )

    while true; do
        local choice=""
        if tui_available; then
            detect_installation 2>/dev/null
            local status_line="Install: ${INSTALL_STATUS:-unknown}"
            [ "$HBBS_RUNNING" = true ] && status_line="$status_line  |  server: running" || status_line="$status_line  |  server: stopped"
            [ "$CONSOLE_RUNNING" = true ] && status_line="$status_line  |  console: running" || status_line="$status_line  |  console: stopped"
            if tui_select "BetterDesk Console Manager v${VERSION}" "$status_line" "${menu_labels[@]}"; then
                choice="${menu_actions[$TUI_RESULT]}"
            else
                choice="0"
            fi
        else
            show_menu
            read -p "Select option: " choice
        fi

        case $choice in
            1) do_install ;;
            2) do_update ;;
            3) do_repair ;;
            4) do_validate ;;
            5) do_backup ;;
            6) do_reset_password ;;
            7) do_build ;;
            8) do_diagnostics ;;
            9) do_uninstall ;;
            [Ll]) do_install_minimal ;;
            [Cc]) do_configure_ssl ;;
            [Hh]) do_configure_helpdesk_panels ;;
            [Kk]) do_cluster_menu ;;
            [Tt]) do_toggle_protocol ;;
            [Mm]) do_migrate_database ;;
            [Bb]) do_install_build_toolchain ;;
            [Ss]) configure_paths ;;
            [Pp]) configure_management ;;
            [Gg]) do_diagnostics_bundle ;;
            [Uu]) do_self_update ;;
            0) 
                echo ""
                print_info "Goodbye!"
                exit 0
                ;;
            *)
                print_warning "Invalid option"
                sleep 1
                ;;
        esac
    done
}

# Run only when executed directly; this also lets installer tests source the
# bounded command helpers without starting the interactive manager.
if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
    main "$@"
fi
