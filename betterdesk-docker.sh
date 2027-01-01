#!/bin/bash
#===============================================================================
#
#   BetterDesk Console Manager v3.6.127
#   All-in-One Interactive Tool for Docker
#
#   Features:
#     - Fresh installation with Docker Compose
#     - Update containers
#     - Repair/rebuild containers
#     - Validate installation
#     - Backup & restore volumes
#     - Reset admin password
#     - Build custom images
#     - Full diagnostics
#     - Migrate from existing RustDesk Docker
#     - PostgreSQL database support
#     - SQLite to PostgreSQL migration
#     - CDAP (Custom Device API Protocol) support
#
#   Usage: ./betterdesk-docker.sh
#          ./betterdesk-docker.sh --rescue
#          ./betterdesk-docker.sh --diagnose
#          ./betterdesk-docker.sh --repair-permissions
#          ./betterdesk-docker.sh --encrypt-config
#          ./betterdesk-docker.sh --decrypt-config
#
#===============================================================================

set -e

# Version
VERSION="3.6.127"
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
INSTALLER_LIB="$SCRIPT_DIR/scripts/installer-lib.sh"
if [ -f "$INSTALLER_LIB" ]; then
    # shellcheck disable=SC1090
    . "$INSTALLER_LIB"
fi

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
    local rel
    for rel in "${ROOT_EXECUTED_SCRIPT_NAMES[@]}"; do
        if [ -e "$SCRIPT_DIR/$rel" ]; then
            printf '%s\n' "$SCRIPT_DIR/$rel"
        fi
    done
    if [ -e "$LE_CERTBOT_RELOAD_HOOK" ]; then
        printf '%s\n' "$LE_CERTBOT_RELOAD_HOOK"
    fi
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

# Default paths (can be overridden by environment variables)
DATA_DIR="${DATA_DIR:-}"
BACKUP_DIR="${BACKUP_DIR:-/opt/betterdesk-backups}"
COMPOSE_FILE="${COMPOSE_FILE:-$SCRIPT_DIR/docker-compose.yml}"

# Database configuration
USE_POSTGRESQL="${USE_POSTGRESQL:-false}"
DB_TYPE="${DB_TYPE:-sqlite}"
POSTGRESQL_URI="${POSTGRESQL_URI:-}"
POSTGRESQL_USER="${POSTGRESQL_USER:-betterdesk}"
POSTGRESQL_PASS="${POSTGRESQL_PASS:-}"
POSTGRESQL_DB="${POSTGRESQL_DB:-betterdesk}"
POSTGRESQL_HOST="${POSTGRESQL_HOST:-postgres}"  # Container name as host
POSTGRESQL_PORT="${POSTGRESQL_PORT:-5432}"
STORE_ADMIN_CREDENTIALS="${STORE_ADMIN_CREDENTIALS:-false}"

# Relay server configuration
#   auto   - detect public IP (default, best for internet-facing servers)
#   local  - use the host's LAN IP (best for LAN-only deployments)
#   public - force public IP detection
# RELAY_SERVERS env var always overrides this with a fixed value.
RELAY_MODE="${RELAY_MODE:-auto}"
RELAY_SERVERS="${RELAY_SERVERS:-}"

# Optional HTTPS edge (Traefik + Let's Encrypt). Empty = plain HTTP console.
# Persistent values live in $DATA_DIR/https.env so a rebuild keeps the edge.
TRAEFIK_DOMAIN="${TRAEFIK_DOMAIN:-}"
TRAEFIK_ACME_EMAIL="${TRAEFIK_ACME_EMAIL:-}"
TRAEFIK_ACME_CA_SERVER="${TRAEFIK_ACME_CA_SERVER:-}"

# Common data directory paths to search
COMMON_DATA_PATHS=(
    "/opt/betterdesk-data"
    "/var/lib/betterdesk"
    "/opt/rustdesk-data"
    "/var/lib/rustdesk"
    "$HOME/betterdesk-data"
)

# Container names
SERVER_CONTAINER="betterdesk-server"
CONSOLE_CONTAINER="betterdesk-console"
AIO_CONTAINER="betterdesk"
DOCKER_LAYOUT="${DOCKER_LAYOUT:-single}"
# Set by update_docker_from_github; consumed after container rebuild (#192)
LAST_UPDATE_REMOTE_SHA=""
# Legacy aliases for backwards compatibility in detect functions
HBBS_CONTAINER="$SERVER_CONTAINER"
HBBR_CONTAINER="$SERVER_CONTAINER"

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
CYAN='\033[0;36m'
MAGENTA='\033[0;35m'
WHITE='\033[1;37m'
NC='\033[0m'
BOLD='\033[1m'
DIM='\033[2m'

# Logging (per-process: shared second-resolution names collide across users)
LOG_FILE="${TMPDIR:-/tmp}/betterdesk_docker_$(date +%Y%m%d_%H%M%S)_$$.log"
CLI_ACTION=""
CLUSTER_ACTION=""
CLUSTER_TARGET=""
CLUSTER_KIND=""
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
CLUSTER_AUDIT_LIMIT="100"
DOCKER_CLUSTER_LAST_JSON=""
NONINTERACTIVE=false
CHECK_CAPABILITIES=false
REPAIR_PERMISSIONS=false
SELF_UPDATE_MODE=false
UPDATE_MODE=false
REQUESTED_BRANCH=""
STATUS_MODE=false
STATUS_JSON=false
DIAG_BUNDLE=false
DIAG_OUT=""
MANAGED_CONFIG_CHANGES=()

#===============================================================================
# SELinux / Volume Helper Functions
#===============================================================================

# Create directory with proper permissions for Docker volumes
# Handles SELinux context on RHEL-based systems (AlmaLinux, CentOS, Rocky)
create_data_directory() {
    local dir_path="$1"
    
    mkdir -p "$dir_path" || {
        print_error "Failed to create directory: $dir_path"
        return 1
    }
    
    # Set proper ownership (root or current user)
    chmod 755 "$dir_path"
    
    # Handle SELinux on RHEL-based systems
    if command -v getenforce &> /dev/null; then
        if [ "$(getenforce 2>/dev/null)" = "Enforcing" ]; then
            # Apply SVirt sandbox context for Docker
            if command -v chcon &> /dev/null; then
                chcon -Rt svirt_sandbox_file_t "$dir_path" 2>/dev/null || true
                log "SELinux: Applied svirt_sandbox_file_t context to $dir_path"
            fi
        fi
    fi
    
    return 0
}

#===============================================================================
# Helper Functions
#===============================================================================

log() {
    echo "[$(date '+%Y-%m-%d %H:%M:%S')] $1" >> "$LOG_FILE" 2>/dev/null || true
}

print_header() {
    clear 2>/dev/null || true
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
    echo "║              Console Manager v${VERSION} (Docker)                ║"
    echo "╚══════════════════════════════════════════════════════════════════╝"
    echo -e "${NC}"
}

print_success() { echo -e "${GREEN}✓${NC} $1"; log "SUCCESS: $1"; }
print_error() { echo -e "${RED}✗${NC} $1"; log "ERROR: $1"; }
print_warning() { echo -e "${YELLOW}!${NC} $1"; log "WARNING: $1"; }
print_info() { echo -e "${BLUE}ℹ${NC} $1"; log "INFO: $1"; }
print_step() { echo -e "${MAGENTA}▶${NC} $1"; log "STEP: $1"; }

usage() {
    sed -n '4,27p' "$0" | sed 's/^# \?//'
    cat <<'EOF'

Non-interactive rescue options:
  --rescue              Safe repair: permissions, restart containers, health checks
  --diagnose            Read-only diagnostics without interactive prompts
  --repair-permissions  Only repair Docker bind/volume permissions and SELinux context
  --branch main|dev     Persist the update channel (stable or development)
  --update              Update the Docker deployment without the menu
  --self-update         Update only this manager script (betterdesk-docker.sh)
  --status              Report Docker deployment state (read-only)
  --json                With --status: single-line JSON; with --diagnostics-bundle: only the path
  --diagnostics-bundle [--out DIR]  Local redacted archive for GitHub issues
  --encrypt-config      Encrypt configuration and secrets in the primary database
  --decrypt-config      Restore plaintext configuration (rollback)
  --cluster-init        Initialize a PostgreSQL cluster (primary container)
  --cluster-join [PG_URI]  Join an initialized cluster as pending
  --cluster-join-token  Issue a one-time join token
  --cluster-status | --cluster-verify | --cluster-pending | --cluster-audit
  --cluster-approve|--cluster-reject|--cluster-promote|--cluster-revoke <id>
  --cluster-set-role <id> <role> | --cluster-set-capability <id> <cap> on|off
  --cluster-set-name <name> [--instance-id <id>] | --cluster-forget <id>
  --cluster-repair <kind> | --cluster-add-instance
  --join-token TOKEN | --reason REASON | --rotate-credentials
  --help                Show this help
EOF
}

parse_cli_args() {
    while [ $# -gt 0 ]; do
        case "$1" in
            --rescue)
                CLI_ACTION="rescue"
                NONINTERACTIVE=true
                shift
                ;;
            --diagnose|--diagnostics)
                CLI_ACTION="diagnose"
                NONINTERACTIVE=true
                shift
                ;;
            --repair-permissions)
                CLI_ACTION="repair-permissions"
                NONINTERACTIVE=true
                shift
                ;;
            --encrypt-config)
                CLI_ACTION="encrypt-config"
                NONINTERACTIVE=true
                shift
                ;;
            --decrypt-config)
                CLI_ACTION="decrypt-config"
                NONINTERACTIVE=true
                shift
                ;;
            --check-permissions|--check-capabilities)
                CHECK_CAPABILITIES=true
                NONINTERACTIVE=true
                shift
                ;;
            --set-config)
                if [ $# -lt 2 ] || [[ "$2" != *=* ]]; then
                    print_error "--set-config requires KEY=VALUE"
                    exit 1
                fi
                MANAGED_CONFIG_CHANGES+=("$2")
                shift 2
                ;;
            --branch)
                if [ $# -lt 2 ] || [[ "$2" != "main" && "$2" != "dev" ]]; then
                    print_error "--branch requires 'main' (stable) or 'dev'"
                    exit 1
                fi
                REQUESTED_BRANCH="$2"
                UPDATE_GITHUB_BRANCH="$2"
                export UPDATE_GITHUB_BRANCH
                shift 2
                ;;
            --update)
                UPDATE_MODE=true
                NONINTERACTIVE=true
                shift
                ;;
            --self-update)
                SELF_UPDATE_MODE=true
                NONINTERACTIVE=true
                shift
                ;;
            --status)
                STATUS_MODE=true
                NONINTERACTIVE=true
                shift
                ;;
            --json)
                STATUS_JSON=true
                shift
                ;;
            --diagnostics-bundle)
                DIAG_BUNDLE=true
                NONINTERACTIVE=true
                shift
                ;;
            --out)
                if [ $# -lt 2 ] || [ -z "$2" ]; then
                    print_error "--out requires a directory"
                    exit 1
                fi
                DIAG_OUT="$2"
                shift 2
                ;;
            --cluster-init)
                CLUSTER_ACTION="init"
                NONINTERACTIVE=true
                shift
                ;;
            --cluster-join)
                CLUSTER_ACTION="join"
                NONINTERACTIVE=true
                if [ $# -ge 2 ] && [[ "$2" != -* ]]; then CLUSTER_PG_URI="$2"; shift; fi
                shift
                ;;
            --cluster-join-token)
                CLUSTER_ACTION="join-token"
                NONINTERACTIVE=true
                shift
                ;;
            --cluster-status)
                CLUSTER_ACTION="status"
                NONINTERACTIVE=true
                shift
                ;;
            --cluster-verify)
                CLUSTER_ACTION="verify"
                NONINTERACTIVE=true
                shift
                ;;
            --cluster-repair)
                [ $# -ge 2 ] && [ -n "$2" ] || { print_error "--cluster-repair requires a kind"; exit 1; }
                CLUSTER_ACTION="repair"; CLUSTER_KIND="$2"; NONINTERACTIVE=true; shift 2
                ;;
            --cluster-set-name)
                [ $# -ge 2 ] && [ -n "$2" ] || { print_error "--cluster-set-name requires a name"; exit 1; }
                CLUSTER_ACTION="set-name"; CLUSTER_INSTANCE_NAME="$2"; NONINTERACTIVE=true; shift 2
                ;;
            --cluster-forget)
                [ $# -ge 2 ] && [ -n "$2" ] || { print_error "--cluster-forget requires an instance id"; exit 1; }
                CLUSTER_ACTION="forget"; CLUSTER_TARGET="$2"; NONINTERACTIVE=true; shift 2
                ;;
            --cluster-pending)
                CLUSTER_ACTION="pending"; NONINTERACTIVE=true; shift
                ;;
            --cluster-approve|--cluster-reject|--cluster-promote|--cluster-revoke)
                [ $# -ge 2 ] && [ -n "$2" ] || { print_error "$1 requires an instance id"; exit 1; }
                CLUSTER_ACTION="${1#--cluster-}"; CLUSTER_TARGET="$2"; NONINTERACTIVE=true; shift 2
                ;;
            --cluster-set-role)
                [ $# -ge 3 ] || { print_error "--cluster-set-role requires <id> <primary|member>"; exit 1; }
                CLUSTER_ACTION="set-role"; CLUSTER_TARGET="$2"; CLUSTER_ROLE="$3"; NONINTERACTIVE=true; shift 3
                ;;
            --cluster-set-capability)
                [ $# -ge 4 ] || { print_error "--cluster-set-capability requires <id> <cap> on|off"; exit 1; }
                CLUSTER_ACTION="set-capability"; CLUSTER_TARGET="$2"; CLUSTER_CAPABILITY="$3"; CLUSTER_CAPABILITY_STATE="$4"; NONINTERACTIVE=true; shift 4
                ;;
            --cluster-audit)
                CLUSTER_ACTION="audit"; NONINTERACTIVE=true; shift
                ;;
            --cluster-add-instance)
                CLUSTER_ACTION="add-instance"; shift
                ;;
            --cluster-advertise-url)
                CLUSTER_ADVERTISE_URL="$2"; shift 2
                ;;
            --instance-name)
                CLUSTER_INSTANCE_NAME="$2"; shift 2
                ;;
            --instance-id)
                CLUSTER_INSTANCE_ID="$2"; shift 2
                ;;
            --join-token)
                CLUSTER_JOIN_TOKEN="$2"; shift 2
                ;;
            --reason|--cluster-reason)
                CLUSTER_REASON="$2"; shift 2
                ;;
            --cluster-token-ttl)
                CLUSTER_TOKEN_TTL="$2"; shift 2
                ;;
            --cluster-actor)
                CLUSTER_ACTOR="$2"; shift 2
                ;;
            --rotate-credentials)
                CLUSTER_ROTATE_CREDENTIALS=true; shift
                ;;
            --cluster-force)
                CLUSTER_FORCE=true; shift
                ;;
            -h|--help)
                usage
                exit 0
                ;;
            *)
                print_error "Unknown option: $1"
                usage
                exit 1
                ;;
        esac
    done
}

press_enter() {
    if [ "$NONINTERACTIVE" = true ]; then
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
TUI_RESULT=""

tui_available() {
    [ "${BETTERDESK_CLASSIC_MENU:-0}" = "1" ] && return 1
    [ -t 0 ] && [ -t 1 ] || return 1
    return 0
}

_tui_restore() { printf '\033[?25h' 2>/dev/null; stty echo 2>/dev/null; }

# tui_select "Title" "Subtitle" item1 item2 ...
# Each item may embed a description after a literal $'\t' (tab).
# Navigation: Up/Down or k/j to move, Enter/Right to choose, q/Esc/0 to cancel.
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

    printf '\033[?25l'
    trap '_tui_restore' INT TERM

    clear
    while true; do
        # Build the whole frame in a single buffer, then emit it with one write
        # to avoid renderers (notably the VS Code integrated terminal with GPU
        # acceleration) dropping individual glyphs on full-screen redraws.
        local buf=""
        buf+="\033[H"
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
        buf+="\033[J"

        printf '%b' "$buf"

        IFS= read -rsn1 key 2>/dev/null
        if [[ "$key" == $'\033' ]]; then
            rest=""
            read -rsn2 -t 0.05 rest 2>/dev/null || true
            key+="$rest"
        fi

        case "$key" in
            $'\033[A'|'k') sel=$(( (sel - 1 + count) % count )) ;;
            $'\033[B'|'j') sel=$(( (sel + 1) % count )) ;;
            ''|$'\033[C') TUI_RESULT="$sel"; _tui_restore; trap - INT TERM; return 0 ;;
            'q'|'Q'|'0'|$'\033') TUI_RESULT=""; _tui_restore; trap - INT TERM; return 2 ;;
            [1-9])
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

# menu_choose "Title" "Subtitle"
# Caller pre-populates parallel arrays _menu_items (Label\tDescription) and
# _menu_returns. The chosen value lands in MENU_CHOICE; on cancel the last
# entry's value is returned. Arrow-key TUI when available, styled numeric else.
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

# Detect the host's primary LAN/private IPv4 address (for LAN-only deployments).
get_local_ip() {
    local ip
    ip=$(ip -4 route get 1.1.1.1 2>/dev/null | grep -oP 'src \K[0-9.]+' | head -1)
    [ -n "$ip" ] && echo "$ip" && return
    ip=$(ip -4 addr show scope global 2>/dev/null | grep -oP 'inet \K[0-9.]+' | head -1)
    [ -n "$ip" ] && echo "$ip" && return
    ip=$(hostname -I 2>/dev/null | awk '{print $1}')
    [ -n "$ip" ] && echo "$ip" && return
    echo "127.0.0.1"
}

# Resolve the relay server address according to RELAY_MODE / RELAY_SERVERS.
# Prints the address to stdout; warnings/info go to stderr.
#   auto   - detect public IP (default)
#   local  - use the host's LAN IP (LAN-only deployments)
#   public - force public IP detection
# RELAY_SERVERS env var always overrides this with a fixed value.
resolve_relay_ip() {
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
            if [ "$ip" = "127.0.0.1" ] || [[ "$ip" == 10.* ]] || [[ "$ip" == 192.168.* ]] || [[ "$ip" == 172.1[6-9].* ]] || [[ "$ip" == 172.2[0-9].* ]] || [[ "$ip" == 172.3[0-1].* ]]; then
                echo "WARNING: Auto-detected private/loopback IP: $ip" >&2
                echo "WARNING: Remote (internet) clients will NOT connect via relay with this address." >&2
                echo "         For internet access set RELAY_SERVERS=YOUR.PUBLIC.IP, or for LAN-only" >&2
                echo "         deployments set RELAY_MODE=local to silence this warning." >&2
            fi
            ;;
    esac
    echo "$ip"
}

sql_escape_literal() {
    local value="$1"
    printf "%s" "${value//\'/\'\'}"
}

#===============================================================================
# Detection Functions
#===============================================================================

check_docker() {
    if ! command -v docker &> /dev/null; then
        return 1
    fi
    
    if ! docker info &> /dev/null; then
        return 2
    fi
    
    return 0
}

check_docker_compose() {
    if docker compose version &> /dev/null; then
        COMPOSE_CMD="docker compose"
        return 0
    elif docker-compose --version &> /dev/null; then
        COMPOSE_CMD="docker-compose"
        return 0
    fi
    return 1
}

#===============================================================================
# Management capabilities and allowlisted runtime configuration
#===============================================================================

run_compose() {
    local override="$(dirname "$COMPOSE_FILE")/runtime.override.json"
    local files=(-f "$COMPOSE_FILE")
    [ ! -f "$override" ] || files+=(-f "$override")
    $COMPOSE_CMD "${files[@]}" "$@"
}

is_image_deployment() {
    [ -f "$COMPOSE_FILE" ] && grep -q 'image:.*ghcr.io/unitronix/betterdesk' "$COMPOSE_FILE"
}

management_cli_path() {
    if [ -f "$SCRIPT_DIR/web-nodejs/scripts/management-cli.js" ]; then
        printf '%s\n' "$SCRIPT_DIR/web-nodejs/scripts/management-cli.js"
    elif [ -f "$SCRIPT_DIR/scripts/management-cli.js" ]; then
        printf '%s\n' "$SCRIPT_DIR/scripts/management-cli.js"
    else
        return 1
    fi
}

# Git Bash renders F:/repo as /f/repo; docker.exe only understands the native
# form for host paths in docker cp (and fails with "GetFileAttributesEx F:\f").
DOCKER_HOST_OS=$(uname -s 2>/dev/null || echo Unknown)
docker_host_path() {
    case "$DOCKER_HOST_OS" in
        MINGW*|MSYS*|CYGWIN*)
            case "$1" in
                /[a-zA-Z]/*)
                    printf '%s:%s\n' "$(printf '%s' "${1:1:1}" | tr '[:lower:]' '[:upper:]')" "${1:2}"
                    ;;
                *) printf '%s\n' "$1" ;;
            esac
            ;;
        *) printf '%s\n' "$1" ;;
    esac
}

# The inverse for host POSIX tools: Git Bash tar reads "C:/path" as the remote
# host "C:", so drive-letter paths must be rewritten to /c/path before they
# reach tar or another coreutils binary.
posix_host_path() {
    case "$DOCKER_HOST_OS" in
        MINGW*|MSYS*|CYGWIN*)
            case "$1" in
                [a-zA-Z]:/*)
                    printf '/%s%s\n' "$(printf '%s' "${1:0:1}" | tr '[:upper:]' '[:lower:]')" "${1:2}"
                    ;;
                *) printf '%s\n' "$1" ;;
            esac
            ;;
        *) printf '%s\n' "$1" ;;
    esac
}

check_management_capabilities() {
    print_step "Checking Docker management capabilities..."
    local failures=0
    check_docker || { print_error "Docker daemon is unavailable"; failures=$((failures + 1)); }
    check_docker_compose || { print_error "Docker Compose is unavailable"; failures=$((failures + 1)); }
    [ -f "$COMPOSE_FILE" ] || { print_error "Compose file is missing: $COMPOSE_FILE"; failures=$((failures + 1)); }
    if ! is_image_deployment && { [ ! -d "$DATA_DIR" ] || [ ! -w "$DATA_DIR" ]; }; then
        print_error "Data directory is not writable: $DATA_DIR"
        failures=$((failures + 1))
    fi
    local backup_parent="$BACKUP_DIR"
    while [ ! -d "$backup_parent" ]; do backup_parent=$(dirname "$backup_parent"); done
    [ -w "$backup_parent" ] || {
        print_error "Backup directory is not writable: $BACKUP_DIR"
        failures=$((failures + 1))
    }
    if [ -f "$COMPOSE_FILE" ] && check_docker_compose; then
        run_compose config >/dev/null 2>&1 || {
            print_error "Docker Compose configuration is invalid"
            failures=$((failures + 1))
        }
    fi
    if [ "$failures" -eq 0 ]; then
        print_success "Docker management capabilities are ready"
        return 0
    fi
    print_warning "$failures Docker management capability check(s) failed"
    return 1
}

repair_management_permissions() {
    print_step "Repairing Docker management permissions..."
    create_data_directory "$DATA_DIR" || return 1
    create_data_directory "$BACKUP_DIR" || return 1
    if [ -f "$COMPOSE_FILE" ]; then
        chmod 0644 "$COMPOSE_FILE" 2>/dev/null || true
    fi
    if [ -f "$(docker_update_env_file 2>/dev/null || true)" ]; then
        chmod 0600 "$(docker_update_env_file)" 2>/dev/null || true
    fi
    check_management_capabilities
}

apply_managed_config() {
    local cli container directory override temporary backup previous='{}' change separator='' payload
    cli=$(management_cli_path) || { print_error "Management configuration tool is missing"; return 1; }
    [ "${#MANAGED_CONFIG_CHANGES[@]}" -gt 0 ] || return 1
    container=$(resolve_panel_container)
    directory=$(dirname "$COMPOSE_FILE")
    override="$directory/runtime.override.json"
    [ ! -L "$override" ] || { print_error "Refusing a symlinked runtime override"; return 1; }
    if [ -f "$override" ]; then previous=$(<"$override"); fi
    local panel_service=console server_service=server
    if run_compose config --services | grep -qx betterdesk; then
        panel_service=betterdesk
        server_service=betterdesk
    fi
    payload='{"changes":['
    for change in "${MANAGED_CONFIG_CHANGES[@]}"; do
        payload+="$separator\"$(installer_json_escape "$change")\""
        separator=,
    done
    payload+='],"previous":'"$previous"',"panelService":"'"$panel_service"'","serverService":"'"$server_service"'"}'
    docker exec "$container" mkdir -p /tmp/betterdesk-installer-toolkit/scripts /tmp/betterdesk-installer-toolkit/lib || return 1
    local cli_host cli_root
    cli_host=$(docker_host_path "$cli")
    cli_root=$(dirname "$cli_host")
    docker cp "$cli_host" "$container:/tmp/betterdesk-installer-toolkit/scripts/management-cli.js" || return 1
    docker cp "$cli_root/../lib/managementCapabilities.js" "$container:/tmp/betterdesk-installer-toolkit/lib/managementCapabilities.js" || return 1
    docker cp "$cli_root/../.env.example" "$container:/tmp/betterdesk-installer-toolkit/.env.example" || return 1
    temporary=$(mktemp "$directory/.runtime-override.XXXXXX") || return 1
    if ! printf '%s' "$payload" | docker exec -i -e BETTERDESK_CONSOLE_PATH=/app \
        -e BETTERDESK_ENV_EXAMPLE=/tmp/betterdesk-installer-toolkit/.env.example "$container" \
        node /tmp/betterdesk-installer-toolkit/scripts/management-cli.js compose-config > "$temporary"; then
        rm -f "$temporary"
        return 1
    fi
    chmod 0600 "$temporary"
    backup="$override.bak.$(date +%Y%m%d%H%M%S).$$"
    if [ -f "$override" ]; then cp -p "$override" "$backup" || return 1; fi
    mv -f "$temporary" "$override" || return 1
    if run_compose config --quiet && run_compose up -d && start_containers; then
        print_success "Configuration applied and services verified"
        return 0
    fi
    if [ -f "$backup" ]; then mv -f "$backup" "$override"; else rm -f "$override"; fi
    run_compose up -d && start_containers || print_error "Rollback restart failed; inspect this Compose project"
    print_error "Configuration failed verification; the previous override was restored"
    return 1
}

# Auto-detect data directory
auto_detect_docker_paths() {
    local found=false
    
    # If DATA_DIR is already set (via env var), validate it
    if [ -n "$DATA_DIR" ]; then
        if [ -d "$DATA_DIR" ]; then
            print_info "Using configured data path: $DATA_DIR"
            found=true
        else
            print_warning "Configured DATA_DIR ($DATA_DIR) is invalid or empty"
            DATA_DIR=""
        fi
    fi
    
    # Auto-detect if not found
    if [ -z "$DATA_DIR" ]; then
        for path in "${COMMON_DATA_PATHS[@]}"; do
            if [ -d "$path" ] && [ -f "$path/db_v2.sqlite3" ]; then
                DATA_DIR="$path"
                print_success "Detected data directory: $DATA_DIR"
                found=true
                break
            fi
        done
    fi
    
    # If still not found, use default for new installations
    if [ -z "$DATA_DIR" ]; then
        DATA_DIR="/opt/betterdesk-data"
        print_info "No data found. Default path: $DATA_DIR"
    fi
    
    # Check docker-compose.yml
    if [ -n "$COMPOSE_FILE" ] && [ -f "$COMPOSE_FILE" ]; then
        print_info "Using compose file: $COMPOSE_FILE"
    else
        # Try to find docker-compose.yml
        if [ -f "$SCRIPT_DIR/docker-compose.yml" ]; then
            COMPOSE_FILE="$SCRIPT_DIR/docker-compose.yml"
        elif [ -f "./docker-compose.yml" ]; then
            COMPOSE_FILE="./docker-compose.yml"
        fi
    fi
    
    return 0
}

# Interactive path configuration for Docker
configure_docker_paths() {
    local subtitle="data: ${DATA_DIR:-unset} | backup: ${BACKUP_DIR:-unset}"
    local _menu_items=(
        $'Auto-detect data directory\tProbe for an existing deployment'
        $'Set data directory\tEnter the data path manually'
        $'Set backup directory\tEnter the backup path manually'
        $'Set docker-compose.yml path\tPoint at a specific compose file'
        $'Reset to defaults\tRestore the default paths'
        $'Back\tReturn to the main menu'
    )
    local _menu_returns=( 1 2 3 4 5 0 )
    menu_choose "Docker Path Configuration" "$subtitle"
    local choice="$MENU_CHOICE"
    
    case $choice in
        1)
            DATA_DIR=""
            auto_detect_docker_paths
            press_enter
            configure_docker_paths
            ;;
        2)
            echo ""
            echo -n "Enter data directory path (e.g., /opt/betterdesk-data): "
            read -r new_path
            if [ -n "$new_path" ]; then
                if [ -d "$new_path" ]; then
                    DATA_DIR="$new_path"
                    print_success "Data directory set to: $DATA_DIR"
                else
                    print_warning "Directory does not exist: $new_path"
                    if confirm "Create this directory?"; then
                        mkdir -p "$new_path"
                        DATA_DIR="$new_path"
                        print_success "Created and set data directory: $DATA_DIR"
                    fi
                fi
            fi
            press_enter
            configure_docker_paths
            ;;
        3)
            echo ""
            echo -n "Enter backup directory path: "
            read -r new_path
            if [ -n "$new_path" ]; then
                if [ -d "$new_path" ]; then
                    BACKUP_DIR="$new_path"
                    print_success "Backup directory set to: $BACKUP_DIR"
                else
                    print_warning "Directory does not exist: $new_path"
                    if confirm "Create this directory?"; then
                        mkdir -p "$new_path"
                        BACKUP_DIR="$new_path"
                        print_success "Created and set backup directory: $BACKUP_DIR"
                    fi
                fi
            fi
            press_enter
            configure_docker_paths
            ;;
        4)
            echo ""
            echo -n "Enter docker-compose.yml path: "
            read -r new_path
            if [ -n "$new_path" ]; then
                if [ -f "$new_path" ]; then
                    COMPOSE_FILE="$new_path"
                    print_success "Compose file set to: $COMPOSE_FILE"
                else
                    print_error "File does not exist: $new_path"
                fi
            fi
            press_enter
            configure_docker_paths
            ;;
        5)
            DATA_DIR="/opt/betterdesk-data"
            BACKUP_DIR="/opt/betterdesk-backups"
            COMPOSE_FILE="$SCRIPT_DIR/docker-compose.yml"
            print_success "Paths reset to defaults"
            press_enter
            configure_docker_paths
            ;;
        0|"")
            return
            ;;
        *)
            print_error "Invalid option"
            press_enter
            configure_docker_paths
            ;;
    esac
}

detect_installation() {
    INSTALL_STATUS="none"
    SERVER_RUNNING=false
    HBBS_RUNNING=false
    HBBR_RUNNING=false
    CONSOLE_RUNNING=false
    AIO_RUNNING=false
    IMAGES_BUILT=false
    DATA_EXISTS=false

    if docker ps --format '{{.Names}}' | grep -q "^${AIO_CONTAINER}$"; then
        AIO_RUNNING=true
        SERVER_RUNNING=true
        CONSOLE_RUNNING=true
        DOCKER_LAYOUT="single"
    fi

    # Check if images exist (split or all-in-one)
    if docker images | grep -qE "betterdesk-server|betterdesk-console|ghcr.io/unitronix/betterdesk|betterdesk:local"; then
        IMAGES_BUILT=true
        INSTALL_STATUS="partial"
    fi
    
    # Check data directory
    if [ -d "$DATA_DIR" ]; then
        DATA_EXISTS=true
    fi
    
    # Check split containers
    if docker ps --format '{{.Names}}' | grep -q "$SERVER_CONTAINER"; then
        SERVER_RUNNING=true
        HBBS_RUNNING=true   # Alias for legacy checks
        HBBR_RUNNING=true   # Go server includes relay
        DOCKER_LAYOUT="split"
    fi
    
    if docker ps --format '{{.Names}}' | grep -q "$CONSOLE_CONTAINER"; then
        CONSOLE_RUNNING=true
        DOCKER_LAYOUT="split"
    fi
    
    if [ "$AIO_RUNNING" = true ] && [ "$DATA_EXISTS" = true ]; then
        INSTALL_STATUS="complete"
    elif [ "$IMAGES_BUILT" = true ] && [ "$DATA_EXISTS" = true ] && \
       [ "$SERVER_RUNNING" = true ] && [ "$CONSOLE_RUNNING" = true ]; then
        INSTALL_STATUS="complete"
    fi
}

print_status() {
    detect_installation
    
    echo ""
    echo -e "${WHITE}${BOLD}═══ Status Docker ═══${NC}"
    echo ""
    
    # Docker status
    if check_docker; then
        echo -e "  Docker:         ${GREEN}✓ Installed and running${NC}"
    else
        echo -e "  Docker:         ${RED}✗ Not running${NC}"
    fi
    
    if check_docker_compose; then
        echo -e "  Docker Compose: ${GREEN}✓ Available${NC}"
    else
        echo -e "  Docker Compose: ${RED}✗ Not found${NC}"
    fi
    
    echo ""
    echo -e "${WHITE}${BOLD}═══ Image Status ═══${NC}"
    echo ""
    
    for image in "betterdesk" "betterdesk-server" "betterdesk-console"; do
        if docker images --format '{{.Repository}}' | grep -qE "^${image}$|^ghcr.io/unitronix/${image}$"; then
            local size=$(docker images --format '{{.Size}}' "$image:latest" 2>/dev/null)
            echo -e "  $image: ${GREEN}✓ Built${NC} ($size)"
        else
            echo -e "  $image: ${RED}✗ Not found${NC}"
        fi
    done
    
    echo ""
    echo -e "${WHITE}${BOLD}═══ Container Status ═══${NC}"
    echo ""
    
    if [ "$AIO_RUNNING" = true ]; then
        echo -e "  All-in-One:     ${GREEN}● Running${NC}  (server + console)"
    elif [ "$SERVER_RUNNING" = true ]; then
        echo -e "  Server (Go):    ${GREEN}● Running${NC}  (signal + relay + API)"
    else
        echo -e "  Server (Go):    ${RED}○ Stopped${NC}"
    fi
    
    if [ "$AIO_RUNNING" = true ]; then
        echo -e "  Web Console:    ${GREEN}● Running${NC}  (inside all-in-one)"
    elif [ "$CONSOLE_RUNNING" = true ]; then
        echo -e "  Web Console:    ${GREEN}● Running${NC}"
    else
        echo -e "  Web Console:    ${RED}○ Stopped${NC}"
    fi
    
    echo ""
    echo -e "${WHITE}${BOLD}═══ Configured Paths ═══${NC}"
    echo ""
    echo -e "  Data directory:   ${CYAN}$DATA_DIR${NC}"
    echo -e "  Backup directory: ${CYAN}$BACKUP_DIR${NC}"
    echo -e "  Compose file:     ${CYAN}$COMPOSE_FILE${NC}"
    
    echo ""
    echo -e "${WHITE}${BOLD}═══ Data Status ═══${NC}"
    echo ""
    
    if [ "$DATA_EXISTS" = true ]; then
        echo -e "  Database: ${GREEN}✓ Found in $DATA_DIR${NC}"
    else
        echo -e "  Database: ${YELLOW}! Not found${NC}"
    fi
    
    echo ""
}

#===============================================================================
# Installation Functions
#===============================================================================

install_docker() {
    print_step "Installing Docker..."
    
    if command -v apt-get &> /dev/null; then
        apt-get update -qq
        apt-get install -y -qq docker.io docker-compose-plugin
    elif command -v dnf &> /dev/null; then
        dnf install -y -q docker docker-compose-plugin
    elif command -v yum &> /dev/null; then
        yum install -y -q docker docker-compose-plugin
    else
        print_error "Unsupported system. Install Docker manually."
        return 1
    fi
    
    systemctl enable docker
    systemctl start docker
    
    print_success "Docker installed"
}

choose_docker_layout() {
    if [ "$AUTO_MODE" = true ]; then
        print_info "Using ${DOCKER_LAYOUT} container layout (auto mode)"
        return
    fi

    echo ""
    local _menu_items=(
        $'Single container\tOfficial all-in-one image (recommended)'
        $'Split containers\tLegacy server + console images'
    )
    local _menu_returns=( 1 2 )
    menu_choose "Select Docker Layout" "Single container is easier to update (one image pull)"
    local layout_choice="$MENU_CHOICE"

    case "$layout_choice" in
        2)
            DOCKER_LAYOUT="split"
            print_info "Split container layout selected (legacy)"
            ;;
        *)
            DOCKER_LAYOUT="single"
            print_info "Single container layout selected (recommended)"
            ;;
    esac
}

choose_database_type() {
    if [ "$AUTO_MODE" = true ]; then
        if [ "$USE_POSTGRESQL" = true ]; then
            print_info "Using PostgreSQL (auto mode)"
            DB_TYPE="postgresql"
        else
            print_info "Using SQLite (auto mode default; at most 50 devices)"
            DB_TYPE="sqlite"
        fi
        return
    fi
    
    echo ""
    local _menu_items=(
        $'SQLite\tDefault, simple, up to 50 devices'
        $'PostgreSQL\tRequired above 50 devices; recommended for production'
    )
    local _menu_returns=( 1 2 )
    menu_choose "Select Database Type" "SQLite is limited to 50 devices; PostgreSQL is required above that"
    local db_choice="$MENU_CHOICE"
    
    case "$db_choice" in
        2)
            DB_TYPE="postgresql"
            print_info "PostgreSQL selected"
            
            # Get PostgreSQL credentials
            echo ""
            read -rsp "PostgreSQL password (Enter to generate a random password): " pg_pass
            echo ""
            POSTGRESQL_PASS="${pg_pass:-$(openssl rand -hex 16)}"
            ;;
        *)
            DB_TYPE="sqlite"
            print_info "SQLite selected"
            ;;
    esac
}

preserve_compose_database_config() {
    # Keep existing database mode/credentials when regenerating compose file
    # during update/repair so we do not accidentally switch backends.
    DB_TYPE="sqlite"

    if [ -f "$COMPOSE_FILE" ]; then
        if grep -qE '^\s*-\s*DB_TYPE=postgresql|^\s*POSTGRES_USER:' "$COMPOSE_FILE"; then
            DB_TYPE="postgresql"

            local detected_user detected_pass detected_db detected_uri
            detected_user=$(grep -E '^\s*POSTGRES_USER:' "$COMPOSE_FILE" | head -1 | sed -E 's/^\s*POSTGRES_USER:\s*//')
            detected_pass=$(grep -E '^\s*POSTGRES_PASSWORD:' "$COMPOSE_FILE" | head -1 | sed -E 's/^\s*POSTGRES_PASSWORD:\s*//')
            detected_db=$(grep -E '^\s*POSTGRES_DB:' "$COMPOSE_FILE" | head -1 | sed -E 's/^\s*POSTGRES_DB:\s*//')
            detected_uri=$(grep -E '^\s*-\s*DATABASE_URL=postgres' "$COMPOSE_FILE" | head -1 | sed -E 's/^\s*-\s*DATABASE_URL=//')

            [ -n "$detected_user" ] && POSTGRESQL_USER="$detected_user"
            [ -n "$detected_pass" ] && POSTGRESQL_PASS="$detected_pass"
            [ -n "$detected_db" ] && POSTGRESQL_DB="$detected_db"
            [ -n "$detected_uri" ] && POSTGRESQL_URI="$detected_uri"
        fi
    elif [ "$USE_POSTGRESQL" = "true" ]; then
        DB_TYPE="postgresql"
    fi

    if [ "$DB_TYPE" = "postgresql" ]; then
        print_info "Preserved database mode: PostgreSQL"
    else
        print_info "Preserved database mode: SQLite"
    fi
}

# Value for SQLITE_AUTH_DB_MODE in generated compose files, or empty to keep
# auto mode. PostgreSQL always consolidates; fresh SQLite stacks (no
# console_data volume yet) start consolidated; existing stacks keep their
# current mode, and an explicit choice in the previous compose file is kept.
compose_sqlite_auth_mode() {
    if [ "$DB_TYPE" = "postgresql" ]; then
        echo "consolidated"
        return 0
    fi
    if [ -f "$COMPOSE_FILE" ]; then
        local preserved
        preserved=$(grep -E '^[[:space:]]*-[[:space:]]*SQLITE_AUTH_DB_MODE=(consolidated|legacy)[[:space:]]*$' "$COMPOSE_FILE" | head -1 \
            | sed -E 's/^[[:space:]]*-[[:space:]]*SQLITE_AUTH_DB_MODE=//' | tr -d '[:space:]')
        if [ -n "$preserved" ]; then
            echo "$preserved"
            return 0
        fi
    fi
    if docker volume ls --format '{{.Name}}' 2>/dev/null | grep -qE '_console_data$'; then
        echo ""
        return 0
    fi
    echo "consolidated"
}

create_compose_file_single() {
        print_step "Creating docker-compose.yml (single container)..."
        load_https_edge_config

        local admin_password signal_rate_limit server_ip
        admin_password="${DOCKER_ADMIN_PASSWORD:-}"
        if [ -z "$admin_password" ]; then
            if [ -n "$ADMIN_PASSWORD" ]; then
                admin_password="$ADMIN_PASSWORD"
            else
                admin_password=$(openssl rand -hex 16)
            fi
        fi
        DOCKER_ADMIN_PASSWORD="$admin_password"
        server_ip=$(resolve_relay_ip)
        signal_rate_limit="${SIGNAL_RATE_LIMIT_PER_IP:-20}"

        local auth_mode
        auth_mode=$(compose_sqlite_auth_mode)

        local database_url=""
        if [ "$DB_TYPE" = "postgresql" ]; then
            [[ "$POSTGRESQL_PASS" =~ ^[A-Za-z0-9_.-]+$ ]] || {
                print_error "PostgreSQL password must contain only letters, numbers, dots, underscores or hyphens"
                return 1
            }
            database_url="postgres://${POSTGRESQL_USER}:${POSTGRESQL_PASS}@postgres:5432/${POSTGRESQL_DB}?sslmode=disable"
        fi
        cat > "$COMPOSE_FILE" << EOF
services:
EOF
        if [ "$DB_TYPE" = "postgresql" ]; then
            cat >> "$COMPOSE_FILE" << EOF
    postgres:
        image: postgres:16-alpine
        environment:
            POSTGRES_USER: "$POSTGRESQL_USER"
            POSTGRES_PASSWORD: "$POSTGRESQL_PASS"
            POSTGRES_DB: "$POSTGRESQL_DB"
        volumes:
            - postgres_data:/var/lib/postgresql/data
        healthcheck:
            test: ["CMD-SHELL", "pg_isready -U $POSTGRESQL_USER -d $POSTGRESQL_DB"]
            interval: 5s
            timeout: 5s
            retries: 20
        restart: unless-stopped
        networks:
            - betterdesk
EOF
        fi
        cat >> "$COMPOSE_FILE" << EOF
    betterdesk:
        container_name: $AIO_CONTAINER
        build:
            context: .
            dockerfile: docker/Dockerfile
        image: betterdesk:local
        pull_policy: never
        ports:
            - "${CONSOLE_BIND_IP:-127.0.0.1}:5000:5000"
            - "21115:21115"
            - "21116:21116"
            - "21116:21116/udp"
            - "21117:21117"
            - "21118:21118"
            - "21119:21119"
            - "21121:21121"
        security_opt:
            - no-new-privileges:true
        cap_drop:
            - ALL
        cap_add:
            - SETUID
            - SETGID
            - CHOWN
            - FOWNER
        volumes:
            - $DATA_DIR:/opt/rustdesk
            - console_data:/app/data
        environment:
            - NODE_ENV=production
            - PORT=5000
            - HOST=0.0.0.0
            - API_HOST=0.0.0.0
            - API_ENABLED=false
            - ENCRYPTED_ONLY=1
            - SERVER_BACKEND=betterdesk
            - HBBS_API_URL=http://127.0.0.1:21121/api
            - BETTERDESK_API_URL=http://127.0.0.1:21121/api
            - RUSTDESK_PATH=/opt/rustdesk
            - DATA_DIR=/app/data
            - DB_PATH=/opt/rustdesk/db_v2.sqlite3
            - DB_TYPE=$DB_TYPE
            - DATABASE_URL=$database_url
            - DB_URL=$database_url
            - PUB_KEY_PATH=/opt/rustdesk/id_ed25519.pub
            - API_KEY_PATH=/opt/rustdesk/.api_key
            - DOCKER=true
            - BETTERDESK_UPDATE_MODE=image
            - BETTERDESK_DOCKER_LAYOUT=single
            - RELAY_SERVERS=$server_ip
            - SIGNAL_RATE_LIMIT_PER_IP=$signal_rate_limit
            - AUTH_DB_PATH=/app/data/auth.db
            - INIT_ADMIN_USER=admin
            - INIT_ADMIN_PASS=$admin_password
            - DEFAULT_ADMIN_USERNAME=admin
            - DEFAULT_ADMIN_PASSWORD=$admin_password
            - PANEL_TRUST_SECRET=\${PANEL_TRUST_SECRET:-}
EOF

        if [ -n "$auth_mode" ]; then
            cat >> "$COMPOSE_FILE" << EOF
            - SQLITE_AUTH_DB_MODE=$auth_mode
EOF
        fi

        cat >> "$COMPOSE_FILE" << EOF
        healthcheck:
            test: ["CMD-SHELL", "curl -sf http://localhost:21121/api/health && curl -sf http://localhost:5000/health"]
            interval: 30s
            timeout: 10s
            retries: 3
            start_period: 45s
        restart: unless-stopped
        networks:
            - betterdesk
EOF

        append_traefik_labels
        append_traefik_service

        cat >> "$COMPOSE_FILE" << EOF

networks:
    betterdesk:
        driver: bridge
EOF

        printf '\nvolumes:\n    console_data:\n' >> "$COMPOSE_FILE"
        if [ "$DB_TYPE" = "postgresql" ]; then
            printf '    postgres_data:\n' >> "$COMPOSE_FILE"
        fi
        append_traefik_volume
        chmod 0600 "$COMPOSE_FILE"
        run_compose config --quiet || return 1

        print_success "docker-compose.yml created (single container)"
}

# ------------------------------------------------------------------------------
# Optional HTTPS edge (Traefik + Let's Encrypt)
#
# Enabled by TRAEFIK_DOMAIN + TRAEFIK_ACME_EMAIL (menu: Configure SSL/TLS →
# Let's Encrypt). The console keeps serving plain HTTP on the internal Docker
# network; Traefik terminates TLS with an automatically renewed certificate.
# ------------------------------------------------------------------------------
https_edge_enabled() {
    [ -n "${TRAEFIK_DOMAIN:-}" ] && [ -n "${TRAEFIK_ACME_EMAIL:-}" ]
}

# Reload the persisted HTTPS edge settings (written by configure_traefik_letsencrypt)
# so rebuilding the compose file does not silently drop the certificate setup.
load_https_edge_config() {
    https_edge_enabled && return 0
    local f="${DATA_DIR}/https.env"
    [ -f "$f" ] || return 0
    local key value
    while IFS='=' read -r key value; do
        case "$key" in
            ''|\#*) continue ;;
            TRAEFIK_DOMAIN) TRAEFIK_DOMAIN="$value" ;;
            TRAEFIK_ACME_EMAIL) TRAEFIK_ACME_EMAIL="$value" ;;
            TRAEFIK_ACME_CA_SERVER) TRAEFIK_ACME_CA_SERVER="$value" ;;
        esac
    done < "$f"
}

# Emit `labels:` for a console service. Called while the heredoc for that
# service is still open, so 8-space indentation keeps it inside the service.
append_traefik_labels() {
    https_edge_enabled || return 0
    cat >> "$COMPOSE_FILE" << EOF
        labels:
            - "traefik.enable=true"
            - "traefik.http.routers.bd-console.rule=Host(\`$TRAEFIK_DOMAIN\`) && PathPrefix(\`/api\`)"
            - "traefik.http.routers.bd-console.entrypoints=web"
            - "traefik.http.routers.bd-console-secure.rule=Host(\`$TRAEFIK_DOMAIN\`) && PathPrefix(\`/api\`)"
            - "traefik.http.routers.bd-console-secure.entrypoints=websecure"
            - "traefik.http.routers.bd-console-secure.tls=true"
            - "traefik.http.routers.bd-console-secure.tls.certresolver=letsencrypt"
            - "traefik.http.services.bd-console.loadbalancer.server.port=21121"
            - "traefik.docker.network=betterdesk"
EOF
}

append_traefik_service() {
    https_edge_enabled || return 0
    cat >> "$COMPOSE_FILE" << EOF

    traefik:
        container_name: betterdesk-traefik
        image: traefik:v3.1
        restart: unless-stopped
        ports:
            - "${TRAEFIK_HTTP_PORT:-80}:80"
            - "${TRAEFIK_HTTPS_PORT:-443}:443"
        command:
            - --entrypoints.web.address=:80
            - --entrypoints.websecure.address=:443
            - --providers.docker=true
            - --providers.docker.exposedbydefault=false
            - --providers.docker.network=betterdesk
            - --certificatesresolvers.letsencrypt.acme.email=$TRAEFIK_ACME_EMAIL
            - --certificatesresolvers.letsencrypt.acme.storage=/acme/acme.json
            - --certificatesresolvers.letsencrypt.acme.httpchallenge=true
            - --certificatesresolvers.letsencrypt.acme.httpchallenge.entrypoint=web
            - --certificatesresolvers.letsencrypt.acme.caserver=${TRAEFIK_ACME_CA_SERVER:-https://acme-v02.api.letsencrypt.org/directory}
            - --log.level=INFO
        volumes:
            - /var/run/docker.sock:/var/run/docker.sock:ro
            - traefik_acme:/acme
        security_opt:
            - no-new-privileges:true
        networks:
            - betterdesk
EOF
}

append_traefik_volume() {
    https_edge_enabled || return 0
    printf '    traefik_acme:\n' >> "$COMPOSE_FILE"
}

create_compose_file() {
        if [ "$DOCKER_LAYOUT" = "single" ]; then
            create_compose_file_single
            return
        fi

        print_step "Creating docker-compose.yml..."
        load_https_edge_config

        local auth_mode
        auth_mode=$(compose_sqlite_auth_mode)

        # Start composing docker-compose.yml
        cat > "$COMPOSE_FILE" << EOF
version: '3.8'

services:
EOF

        # Add PostgreSQL service if selected
        if [ "$DB_TYPE" = "postgresql" ]; then
                cat >> "$COMPOSE_FILE" << EOF
    postgres:
        container_name: betterdesk-postgres
        image: postgres:16-alpine
        environment:
            POSTGRES_USER: $POSTGRESQL_USER
            POSTGRES_PASSWORD: $POSTGRESQL_PASS
            POSTGRES_DB: $POSTGRESQL_DB
        volumes:
            - postgres_data:/var/lib/postgresql/data
        healthcheck:
            test: ["CMD-SHELL", "pg_isready -U $POSTGRESQL_USER -d $POSTGRESQL_DB"]
            interval: 10s
            timeout: 5s
            retries: 5
        restart: unless-stopped
        networks:
            - betterdesk

EOF
        fi

        # Generate or preserve shared API key for Node.js <-> Go server communication
        local api_key
        if [ -f "$DATA_DIR/.api_key" ] && [ -s "$DATA_DIR/.api_key" ]; then
            api_key=$(cat "$DATA_DIR/.api_key")
            print_info "Preserved existing API key"
        else
            api_key=$(openssl rand -hex 32)
            echo "$api_key" > "$DATA_DIR/.api_key"
            chmod 600 "$DATA_DIR/.api_key"
            print_info "Generated API key for console <-> server communication"
        fi

        # Generate or preserve admin password (shared between Go server and Node.js console)
        local admin_password
        if [ -f "$DATA_DIR/.admin_credentials" ] && [ -s "$DATA_DIR/.admin_credentials" ]; then
            # Support both old format (admin:pass) and new format (Admin Password: pass)
            admin_password=$(grep -m1 '^Admin Password:' "$DATA_DIR/.admin_credentials" 2>/dev/null | sed 's/^Admin Password:[[:space:]]*//')
            if [ -z "$admin_password" ]; then
                admin_password=$(cut -d: -f2 "$DATA_DIR/.admin_credentials" 2>/dev/null)
            fi
        fi
        if [ -z "$admin_password" ]; then
            # Respect user-provided ADMIN_PASSWORD env var if set
            if [ -n "$ADMIN_PASSWORD" ]; then
                admin_password="$ADMIN_PASSWORD"
                print_info "Using custom admin password from ADMIN_PASSWORD env var"
            else
                # SECURITY (audit fix M-05, 2026-04-10): full hex entropy
                admin_password=$(openssl rand -hex 16)
            fi
            # Only clean auth.db on FRESH install (no existing credentials)
            if docker volume inspect "${PROJECT_NAME:-betterdesk}_console_data" >/dev/null 2>&1; then
                print_info "Cleaning old auth database from console_data volume..."
                docker run --rm -v "${PROJECT_NAME:-betterdesk}_console_data:/data" alpine \
                        sh -c "rm -f /data/auth.db /data/auth.db-wal /data/auth.db-shm" 2>/dev/null || true
            fi
        else
            print_info "Preserved existing admin password"
        fi
        DOCKER_ADMIN_PASSWORD="$admin_password"

        # Get relay server address according to RELAY_MODE / RELAY_SERVERS
        local server_ip
        server_ip=$(resolve_relay_ip)

        local signal_rate_limit="${SIGNAL_RATE_LIMIT_PER_IP:-20}"
        if ! [[ "$signal_rate_limit" =~ ^[0-9]+$ ]]; then
            print_warning "Invalid SIGNAL_RATE_LIMIT_PER_IP='$signal_rate_limit'; using 20"
            signal_rate_limit="20"
        fi

        # Add BetterDesk server (Go single binary - signal + relay + API)
        cat >> "$COMPOSE_FILE" << EOF
    server:
        container_name: $SERVER_CONTAINER
        build:
            context: .
            dockerfile: docker/Dockerfile.server
        pull_policy: never
        command: ["/usr/local/bin/betterdesk-server", "-mode", "all", "-api-port", "21121", "-key-file", "/opt/rustdesk/id_ed25519"]
        ports:
            - "21121:21121"
            - "21115:21115"
            - "21116:21116"
            - "21116:21116/udp"
            - "21117:21117"
            - "21118:21118"
            - "21119:21119"
        volumes:
            - $DATA_DIR:/opt/rustdesk
EOF

        if [ "$DB_TYPE" != "postgresql" ]; then
                cat >> "$COMPOSE_FILE" << EOF
            - console_data:/app/data:ro
EOF
        fi

        cat >> "$COMPOSE_FILE" << EOF
        environment:
            - RELAY_SERVERS=$server_ip
            - INIT_ADMIN_PASS=$admin_password
            - SIGNAL_RATE_LIMIT_PER_IP=$signal_rate_limit
EOF

        if [ -n "$auth_mode" ]; then
                cat >> "$COMPOSE_FILE" << EOF
            - SQLITE_AUTH_DB_MODE=$auth_mode
EOF
        fi

        if [ "$DB_TYPE" != "postgresql" ]; then
                cat >> "$COMPOSE_FILE" << EOF
            - AUTH_DB_PATH=/app/data/auth.db
EOF
        fi

        if [ "$DB_TYPE" = "postgresql" ]; then
                cat >> "$COMPOSE_FILE" << EOF
            - DB_URL=postgres://$POSTGRESQL_USER:$POSTGRESQL_PASS@postgres:5432/$POSTGRESQL_DB?sslmode=disable
        depends_on:
            postgres:
                condition: service_healthy
EOF
        fi

        cat >> "$COMPOSE_FILE" << EOF
        healthcheck:
            test: ["CMD", "curl", "-sf", "http://localhost:21121/api/health"]
            interval: 30s
            timeout: 10s
            retries: 3
            start_period: 15s
        restart: unless-stopped
        networks:
            - betterdesk

    console:
        container_name: $CONSOLE_CONTAINER
        build:
            context: .
            dockerfile: docker/Dockerfile.console
        pull_policy: never
        ports:
            - "${CONSOLE_BIND_IP:-127.0.0.1}:5000:5000"
        volumes:
            - $DATA_DIR:/opt/rustdesk
            - console_data:/app/data
        environment:
            - NODE_ENV=production
            - PORT=5000
            - HOST=0.0.0.0
            - API_HOST=0.0.0.0
            - API_ENABLED=false
            - RUSTDESK_PATH=/opt/rustdesk
            - HBBS_API_URL=http://$SERVER_CONTAINER:21121/api
            - BETTERDESK_API_URL=http://$SERVER_CONTAINER:21121/api
            - SERVER_BACKEND=betterdesk
            - DATA_DIR=/app/data
            - DB_PATH=/opt/rustdesk/db_v2.sqlite3
            - PUB_KEY_PATH=/opt/rustdesk/id_ed25519.pub
            - API_KEY_PATH=/opt/rustdesk/.api_key
            - KEYS_PATH=/opt/rustdesk
            - DEFAULT_ADMIN_PASSWORD=$admin_password
            - FORCE_PASSWORD_UPDATE=true
            - WS_HBBS_HOST=$SERVER_CONTAINER
            - WS_HBBS_PORT=21116
            - WS_HBBR_HOST=$SERVER_CONTAINER
            - WS_HBBR_PORT=21117
            - DOCKER=true
EOF

        if [ -n "$auth_mode" ]; then
                cat >> "$COMPOSE_FILE" << EOF
            - SQLITE_AUTH_DB_MODE=$auth_mode
EOF
        fi

        if [ "$DB_TYPE" = "postgresql" ]; then
                cat >> "$COMPOSE_FILE" << EOF
            - DB_TYPE=postgresql
            - DATABASE_URL=postgres://$POSTGRESQL_USER:$POSTGRESQL_PASS@postgres:5432/$POSTGRESQL_DB?sslmode=disable
        depends_on:
            postgres:
                condition: service_healthy
            server:
                condition: service_healthy
EOF
        else
                cat >> "$COMPOSE_FILE" << EOF
        depends_on:
            server:
                condition: service_started
EOF
        fi

        cat >> "$COMPOSE_FILE" << EOF
        healthcheck:
            test: ["CMD", "curl", "-sf", "http://localhost:5000/health"]
            interval: 30s
            timeout: 10s
            retries: 3
            start_period: 30s
        restart: unless-stopped
        networks:
            - betterdesk
EOF

        append_traefik_labels
        append_traefik_service

        cat >> "$COMPOSE_FILE" << EOF

networks:
    betterdesk:
        driver: bridge
EOF

        # Add volumes
        if [ "$DB_TYPE" = "postgresql" ]; then
                cat >> "$COMPOSE_FILE" << EOF

volumes:
    console_data:
    postgres_data:
EOF
        else
                cat >> "$COMPOSE_FILE" << EOF

volumes:
    console_data:
EOF
        fi

        append_traefik_volume
        chmod 0600 "$COMPOSE_FILE"
        run_compose config --quiet || return 1

        print_success "docker-compose.yml created"
}

build_images() {
    if is_image_deployment; then
        print_step "Pulling the configured official images..."
        run_compose pull
        return $?
    fi
    print_step "Building Docker images..."
    
    cd "$SCRIPT_DIR"
    
    run_compose build --no-cache
    
    print_success "Images built"
}

start_containers() {
    print_step "Starting containers..."
    
    cd "$SCRIPT_DIR"
    
    run_compose up -d
    
    sleep 5
    
    # Inject shared API key into Go server database for Node.js <-> Go communication
    local api_key_file="$DATA_DIR/.api_key"
    if [ -f "$api_key_file" ]; then
        local api_key
        api_key=$(cat "$api_key_file")
        local api_key_sql
        api_key_sql=$(sql_escape_literal "$api_key")
        # Use sqlite3 inside the server container to insert the API key
        local exec_container="$SERVER_CONTAINER"
        if [ "$DOCKER_LAYOUT" = "single" ] || docker ps --format '{{.Names}}' | grep -q "^${AIO_CONTAINER}$"; then
            exec_container="$AIO_CONTAINER"
        fi
        docker exec "$exec_container" sh -c "
            if command -v sqlite3 >/dev/null 2>&1; then
                sqlite3 /opt/rustdesk/db_v2.sqlite3 \"INSERT OR REPLACE INTO server_config (key, value) VALUES ('api_key', '$api_key_sql');\" 2>/dev/null
            fi
        " 2>/dev/null || true
        # Also try from host if sqlite3 is available
        if [ -f "$DATA_DIR/db_v2.sqlite3" ] && command -v sqlite3 &>/dev/null; then
            sqlite3 "$DATA_DIR/db_v2.sqlite3" "INSERT OR REPLACE INTO server_config (key, value) VALUES ('api_key', '$api_key_sql');" 2>/dev/null || true
        fi
        print_info "API key synced to Go server database"
    fi
    
    detect_installation
    
    if [ "$AIO_RUNNING" = true ]; then
        print_success "All-in-one container running"
    elif [ "$SERVER_RUNNING" = true ] && [ "$CONSOLE_RUNNING" = true ]; then
        print_success "All containers running"
    else
        print_error "Required BetterDesk containers are not running"
        return 1
    fi

    local api_port="21114"
    local console_service=console server_service=server
    if [ "$DOCKER_LAYOUT" = "single" ] || [ "$AIO_RUNNING" = true ]; then
        api_port="21121"
        console_service=betterdesk
        server_service=betterdesk
    fi
    # Compose may publish these container ports on other host ports (operators
    # remap them). In the all-in-one layout probe from inside the container —
    # the AIO image ships curl, so the check survives host-side remaps and the
    # loopback-only console binding. Split layouts keep host probes using the
    # published ports when compose reports them.
    local mapped_console mapped_api
    mapped_console=$(run_compose port "$console_service" 5000 2>/dev/null | head -n1 | sed 's/.*://' || true)
    mapped_api=$(run_compose port "$server_service" "$api_port" 2>/dev/null | head -n1 | sed 's/.*://' || true)
    if [ "$DOCKER_LAYOUT" = "single" ] || [ "$AIO_RUNNING" = true ]; then
        console_probe() { docker exec "$AIO_CONTAINER" curl -fsS --max-time 3 http://127.0.0.1:5000/health >/dev/null 2>&1; }
        api_probe() { docker exec "$AIO_CONTAINER" curl -fsS --max-time 3 "http://127.0.0.1:${api_port}/api/health" >/dev/null 2>&1; }
    else
        console_probe() { curl -fsS --max-time 3 "http://127.0.0.1:${mapped_console:-5000}/health" >/dev/null 2>&1; }
        api_probe() { curl -fsS --max-time 3 "http://127.0.0.1:${mapped_api:-$api_port}/api/health" >/dev/null 2>&1; }
    fi
    local health_deadline=60
    while [ "$health_deadline" -gt 0 ]; do
        if api_probe && console_probe; then
            print_success "API and web console health checks passed"
            return 0
        fi
        sleep 2
        health_deadline=$((health_deadline - 2))
    done

    print_error "BetterDesk containers started but health checks failed"
    print_info "Inspect logs with: $COMPOSE_CMD -f $COMPOSE_FILE logs --tail=100"
    return 1
}

stop_containers() {
    print_step "Stopping containers..."
    
    cd "$SCRIPT_DIR"
    
    run_compose down 2>/dev/null || true
    
    print_success "Containers stopped"
}

# Resolve the container that runs the Node.js panel (single AIO vs split console).
resolve_panel_container() {
    if [ "$DOCKER_LAYOUT" = "single" ] || docker ps --format '{{.Names}}' 2>/dev/null | grep -q "^${AIO_CONTAINER}$"; then
        echo "$AIO_CONTAINER"
        return 0
    fi
    echo "$CONSOLE_CONTAINER"
}

# True when panel users live in the primary database (mirrors the console's
# SQLITE_AUTH_DB_MODE resolution: explicit env, PostgreSQL, else auth.db checks).
docker_panel_auth_is_consolidated() {
    local panel_container mode db_type
    panel_container=$(resolve_panel_container)
    mode=$(docker exec "$panel_container" printenv SQLITE_AUTH_DB_MODE 2>/dev/null | tr -d '\r' | tr '[:upper:]' '[:lower:]')
    case "$mode" in
        consolidated) return 0 ;;
        legacy) return 1 ;;
    esac
    db_type=$(docker exec "$panel_container" printenv DB_TYPE 2>/dev/null | tr -d '\r' | tr '[:upper:]' '[:lower:]')
    case "$db_type" in
        postgres|postgresql) return 0 ;;
    esac
    if docker exec "$panel_container" test -f /app/data/auth.db 2>/dev/null; then
        return 1
    fi
    return 0
}

# Primary database DSN as seen inside the Go server container.
docker_go_db_url() {
    local target_container db_url
    if [ "$DOCKER_LAYOUT" = "single" ]; then
        target_container="$AIO_CONTAINER"
    else
        target_container="$SERVER_CONTAINER"
    fi
    db_url=$(docker exec "$target_container" printenv DB_URL 2>/dev/null | tr -d '\r')
    if [ -z "$db_url" ]; then
        db_url=$(docker exec "$target_container" printenv DATABASE_URL 2>/dev/null | tr -d '\r')
    fi
    if [ -z "$db_url" ]; then
        db_url="/opt/rustdesk/db_v2.sqlite3"
    fi
    echo "$db_url"
}

# Create or reset the console admin through the Go binary inside its container.
set_admin_password_via_go_docker() {
    local password="$1" username="${2:-admin}"
    local target_container db_url
    if [ "$DOCKER_LAYOUT" = "single" ]; then
        target_container="$AIO_CONTAINER"
    else
        target_container="$SERVER_CONTAINER"
    fi
    db_url=$(docker_go_db_url)
    printf '%s\n' "$password" | docker exec -i -u betterdesk -e BETTERDESK_ADMIN_USER="$username" \
        "$target_container" /usr/local/bin/betterdesk-server -ensure-console-admin -db "$db_url"
}

create_admin_user() {
    print_step "Creating admin user..."
    
    # Use the password generated during compose file creation
    local admin_password="${DOCKER_ADMIN_PASSWORD}"
    if [ -z "$admin_password" ]; then
        # M-05: full hex entropy
        admin_password=$(openssl rand -hex 16)
    fi
    
    # Wait for database to be created
    sleep 3
    
    # Node.js console auto-creates admin user on startup if no users exist
    # We use the reset-password script to set a secure password
    # Arguments: <password> [username] — password first, then optional username
    local target_container
    target_container=$(resolve_panel_container)

    local admin_set=false
    if docker_panel_auth_is_consolidated; then
        if set_admin_password_via_go_docker "$admin_password" admin; then
            admin_set=true
            print_success "Admin user stored in the primary database"
        else
            print_warning "Go server reset failed — falling back to reset-password.js"
        fi
    fi

    if [ "$admin_set" = false ] && ! docker exec -u betterdesk "$target_container" \
        node /app/scripts/reset-password.js "$admin_password" admin 2>/dev/null; then
        print_error "Could not set the admin password safely"
        print_info "The installation is incomplete; inspect container logs before retrying"
        return 1
    fi

    echo ""
    echo -e "${GREEN}╔════════════════════════════════════════════════════════╗${NC}"
    echo -e "${GREEN}║            PANEL LOGIN CREDENTIALS                     ║${NC}"
    echo -e "${GREEN}╠════════════════════════════════════════════════════════╣${NC}"
    echo -e "${GREEN}║  Login:    ${WHITE}admin${GREEN}                                     ║${NC}"
    echo -e "${GREEN}║  Password: ${WHITE}${admin_password}${GREEN}                         ║${NC}"
    echo -e "${GREEN}╚════════════════════════════════════════════════════════╝${NC}"
    echo ""
    
    # Save credentials
    mkdir -p "$DATA_DIR"
    if [ "$STORE_ADMIN_CREDENTIALS" = "true" ]; then
        cat > "$DATA_DIR/.admin_credentials" << CREDEOF
Admin Username: admin
Admin Password: $admin_password
Generated by: BetterDesk Docker installer
Timestamp: $(date -u +%Y-%m-%dT%H:%M:%SZ)
CREDEOF
        chmod 600 "$DATA_DIR/.admin_credentials"
        print_info "Credentials saved in: $DATA_DIR/.admin_credentials"
    else
        print_warning "Credentials are not persisted by default (security hardening)."
    fi
}

do_install() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ FRESH DOCKER INSTALLATION ══════════${NC}"
    echo ""
    
    # Check Docker
    if ! check_docker; then
        print_warning "Docker is not installed or not running"
        if confirm "Do you want to install Docker?"; then
            install_docker
        else
            press_enter
            return
        fi
    fi
    
    if ! check_docker_compose; then
        print_error "Docker Compose is not available!"
        return 1
    fi
    installer_preflight "$(dirname "$COMPOSE_FILE")" 2048 || return 1
    if is_image_deployment; then
        print_error "Use Update or the remote installer to maintain this image deployment"
        return 1
    fi
    
    detect_installation
    choose_install_channel_docker

    if [ "$INSTALL_STATUS" = "complete" ]; then
        print_warning "BetterDesk Docker is already installed!"
        if ! confirm "Do you want to reinstall?"; then
            return
        fi
        do_backup_silent
        stop_containers
    fi
    
    # Choose Docker layout (single recommended)
    choose_docker_layout

    # Choose database type (SQLite or PostgreSQL)
    choose_database_type
    
    # Create data directory with proper permissions (handles SELinux)
    print_step "Creating data directories..."
    create_data_directory "$DATA_DIR" || {
        print_error "Failed to create data directory: $DATA_DIR"
        print_info "If you're on SELinux-enabled system (AlmaLinux, RHEL, CentOS):"
        print_info "  sudo setenforce 0  # Temporarily disable"
        print_info "  # Or: sudo chcon -Rt svirt_sandbox_file_t $DATA_DIR"
        press_enter
        return
    }
    create_data_directory "$BACKUP_DIR" || true
    
    # Always recreate compose file to include database configuration
    create_compose_file
    
    build_images
    start_containers
    create_admin_user

    # Configure firewall rules
    print_step "Configuring firewall rules..."
    configure_firewall_rules

    echo ""
    print_success "Docker installation completed successfully!"
    echo ""
    
    local server_ip
    server_ip=$(get_public_ip)
    local public_key=""
    if [ -f "$DATA_DIR/id_ed25519.pub" ]; then
        public_key=$(cat "$DATA_DIR/id_ed25519.pub" 2>/dev/null)
    fi

    local db_type_info="SQLite"
    if [ "$DB_TYPE" = "postgresql" ]; then
        db_type_info="PostgreSQL (Docker container)"
    fi
    
    echo -e "${CYAN}╔════════════════════════════════════════════════════════════╗${NC}"
    echo -e "${CYAN}║              INSTALLATION INFO                             ║${NC}"
    echo -e "${CYAN}╠════════════════════════════════════════════════════════════╣${NC}"
    echo -e "${CYAN}║  Web Panel:     ${WHITE}http://$server_ip:5000${NC}"
    echo -e "${CYAN}║  Server ID:     ${WHITE}$server_ip${NC}"
    echo -e "${CYAN}║  Database:      ${WHITE}$db_type_info${NC}"
    echo -e "${CYAN}║  Data:          ${WHITE}$DATA_DIR${NC}"
    if [ -n "$public_key" ]; then
    echo -e "${CYAN}║  Key:           ${WHITE}${public_key:0:20}...${NC}"
    fi
    echo -e "${CYAN}╠════════════════════════════════════════════════════════════╣${NC}"
    echo -e "${CYAN}║  ${WHITE}Required ports: 21115-21117 (TCP+UDP), 5000, 21121${NC}"
    echo -e "${CYAN}╠════════════════════════════════════════════════════════════╣${NC}"
    echo -e "${CYAN}║  ${YELLOW}RustDesk Client configuration:${NC}"
    echo -e "${CYAN}║    ID Server:    ${WHITE}$server_ip${NC}"
    echo -e "${CYAN}║    Relay Server: ${WHITE}$server_ip${NC}"
    echo -e "${CYAN}║    Key:          ${WHITE}${public_key:-<generated on first start>}${NC}"
    echo -e "${CYAN}╚════════════════════════════════════════════════════════════╝${NC}"
    
    # Offer HTTPS Enterprise configuration for fresh installs
    echo ""
    print_info "🔒 Enterprise TLS enables full HTTPS on ALL ports (panel, signal, relay, API)"
    print_info "   Recommended for production. Requires RustDesk client >= 1.3.x"
    echo ""
    if confirm "Would you like to configure HTTPS Enterprise now? (Option 5 in SSL menu)"; then
        do_configure_ssl
    fi
    
    press_enter
}

#===============================================================================
# Update Functions
#===============================================================================

# GitHub repository configuration for online updates
UPDATE_GITHUB_OWNER="${UPDATE_GITHUB_OWNER:-UNITRONIX}"
UPDATE_GITHUB_REPO="${UPDATE_GITHUB_REPO:-BetterDesk}"
UPDATE_GITHUB_BRANCH="${UPDATE_GITHUB_BRANCH:-main}"

docker_update_env_file() {
    if [ -f "$SCRIPT_DIR/web-nodejs/.env" ]; then
        echo "$SCRIPT_DIR/web-nodejs/.env"
    elif [ -f "$SCRIPT_DIR/.env" ]; then
        echo "$SCRIPT_DIR/.env"
    else
        echo "$SCRIPT_DIR/web-nodejs/.env"
    fi
}

# Resolve container app UID/GID (PUID/PGID). Prefer process env, then compose .env, else 10001.
resolve_docker_puid_pgid() {
    local env_file val
    DOCKER_PUID="${PUID:-}"
    DOCKER_PGID="${PGID:-}"
    env_file=$(docker_update_env_file)
    if [ -z "$DOCKER_PUID" ] && [ -f "$SCRIPT_DIR/.env" ]; then
        val=$(grep -E '^PUID=' "$SCRIPT_DIR/.env" 2>/dev/null | tail -1 | cut -d= -f2- | tr -d '\r"')
        [ -n "$val" ] && DOCKER_PUID="$val"
    fi
    if [ -z "$DOCKER_PGID" ] && [ -f "$SCRIPT_DIR/.env" ]; then
        val=$(grep -E '^PGID=' "$SCRIPT_DIR/.env" 2>/dev/null | tail -1 | cut -d= -f2- | tr -d '\r"')
        [ -n "$val" ] && DOCKER_PGID="$val"
    fi
    if [ -z "$DOCKER_PUID" ] && [ -f "$env_file" ]; then
        val=$(grep -E '^PUID=' "$env_file" 2>/dev/null | tail -1 | cut -d= -f2- | tr -d '\r"')
        [ -n "$val" ] && DOCKER_PUID="$val"
    fi
    if [ -z "$DOCKER_PGID" ] && [ -f "$env_file" ]; then
        val=$(grep -E '^PGID=' "$env_file" 2>/dev/null | tail -1 | cut -d= -f2- | tr -d '\r"')
        [ -n "$val" ] && DOCKER_PGID="$val"
    fi
    DOCKER_PUID="${DOCKER_PUID:-10001}"
    DOCKER_PGID="${DOCKER_PGID:-10001}"
    export DOCKER_PUID DOCKER_PGID
}

read_update_github_branch_from_env() {
    local env_file
    env_file=$(docker_update_env_file)
    if [ -f "$env_file" ]; then
        local val
        val=$(grep -E '^UPDATE_GITHUB_BRANCH=' "$env_file" 2>/dev/null | tail -1 | cut -d= -f2- | tr -d '\r"')
        if [ -n "$val" ]; then
            UPDATE_GITHUB_BRANCH="$val"
            export UPDATE_GITHUB_BRANCH
        fi
    fi
}

write_update_github_branch_to_env() {
    local branch="$1"
    local env_file
    env_file=$(docker_update_env_file)
    local env_dir
    env_dir=$(dirname "$env_file")
    mkdir -p "$env_dir"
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
}

choose_install_channel_docker() {
    if [ "$NONINTERACTIVE" = true ] || [ -n "$REQUESTED_BRANCH" ]; then
        return 0
    fi
    read_update_github_branch_from_env
    print_info "Update channel: $UPDATE_GITHUB_BRANCH (main = stable, dev = development)"
    local answer
    read -rp "Keep this channel? [1=main stable, 2=dev, Enter=keep] " answer
    case "$answer" in
        1) REQUESTED_BRANCH="main" ;;
        2)
            print_warning "Development channel may include unstable changes"
            REQUESTED_BRANCH="dev"
            ;;
        *) return 0 ;;
    esac
    write_update_github_branch_to_env "$REQUESTED_BRANCH" >/dev/null || true
}

switch_update_channel() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ UPDATE CHANNEL ══════════${NC}"
    echo ""
    detect_installation
    if [ "$INSTALL_STATUS" = "none" ]; then
        print_error "BetterDesk Docker is not installed!"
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
    menu_choose "Update Channel" "Stable is recommended for production deployments"
    case "${MENU_CHOICE:-main}" in
        0) return ;;
        dev)
            print_warning "Development channel may include unstable changes."
            write_update_github_branch_to_env "dev"
            ;;
        *)
            write_update_github_branch_to_env "main"
            ;;
    esac
    print_info "Use Online update from GitHub to pull from the selected branch."
    press_enter
}

# Pull latest project files from GitHub before rebuilding Docker images.
# This ensures the docker/Dockerfiles, compose files, and source code (Go server,
# Node.js console) are up-to-date before docker compose build.
update_docker_from_github() {
    local clone_dir="/tmp/betterdesk-docker-update-$$"
    rm -rf "$clone_dir"

    read_update_github_branch_from_env

    # A 100644 blob is checked out as 0666 when umask is 000 or when
    # core.sharedRepository forces world write (#575).
    local saved_umask download_ok
    saved_umask=$(umask)
    umask 022
    download_ok=0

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
        local archive_sha
        archive_sha=$(docker_remote_branch_sha) || return 1
        [[ "$archive_sha" =~ ^[0-9a-fA-F]{40}$ ]] || return 1
        local tarball_url="https://github.com/${UPDATE_GITHUB_OWNER}/${UPDATE_GITHUB_REPO}/archive/${archive_sha}.tar.gz"
        local tarball_path="/tmp/betterdesk-docker-update-$$.tar.gz"
        print_info "git not available, downloading tarball..."
        if curl -fsSL --connect-timeout 15 --max-time 120 -o "$tarball_path" "$tarball_url"; then
            mkdir -p "$clone_dir"
            if tar -xzf "$(posix_host_path "$tarball_path")" -C "$(posix_host_path "$clone_dir")" --strip-components=1; then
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

    # Validate
    if [ ! -f "$clone_dir/betterdesk-server/go.mod" ] || [ ! -f "$clone_dir/web-nodejs/server.js" ]; then
        print_error "Downloaded source is incomplete or invalid"
        rm -rf "$clone_dir"
        return 1
    fi

    local remote_sha
    if [ -d "$clone_dir/.git" ]; then
        remote_sha=$(verify_clone_sha "$clone_dir") || return 1
    else
        remote_sha="$archive_sha"
    fi
    [[ "$remote_sha" =~ ^[0-9a-fA-F]{40}$ ]] || { print_error "Cannot verify the downloaded source commit"; return 1; }
    local remote_version=""
    if [ -f "$clone_dir/VERSION" ]; then
        remote_version=$(cat "$clone_dir/VERSION" | tr -d '[:space:]')
        print_info "Remote version: $remote_version"
    fi

    # Update project files that Docker build needs
    print_step "Updating project files..."
    local files_updated=0

    # Update Go server source
    if [ -d "$SCRIPT_DIR/betterdesk-server" ]; then
        rm -rf "$SCRIPT_DIR/betterdesk-server.pre-update" 2>/dev/null || true
        mv "$SCRIPT_DIR/betterdesk-server" "$SCRIPT_DIR/betterdesk-server.pre-update" 2>/dev/null || true
    fi
    # Copy *contents* into a guaranteed dir. Copying the directory itself would
    # nest the new tree inside an existing betterdesk-server/ if the rename
    # above failed (e.g. a locked file), leaving inconsistent source that breaks
    # the Docker build with "undefined" Go errors (issue #158).
    mkdir -p "$SCRIPT_DIR/betterdesk-server"
    cp -rf "$clone_dir/betterdesk-server/." "$SCRIPT_DIR/betterdesk-server/"
    files_updated=$((files_updated + 1))

    # Update Node.js console source
    if [ -d "$SCRIPT_DIR/web-nodejs" ]; then
        # Preserve data/ and node_modules/ if they exist locally
        local preserve_dirs=("data" "node_modules")
        for pd in "${preserve_dirs[@]}"; do
            if [ -d "$SCRIPT_DIR/web-nodejs/$pd" ]; then
                mv "$SCRIPT_DIR/web-nodejs/$pd" "/tmp/betterdesk-docker-preserve-$$-$pd" 2>/dev/null || true
            fi
        done
        rm -rf "$SCRIPT_DIR/web-nodejs.pre-update" 2>/dev/null || true
        mv "$SCRIPT_DIR/web-nodejs" "$SCRIPT_DIR/web-nodejs.pre-update" 2>/dev/null || true
    fi
    # Copy *contents* into a guaranteed dir (see issue #158 note above).
    mkdir -p "$SCRIPT_DIR/web-nodejs"
    cp -rf "$clone_dir/web-nodejs/." "$SCRIPT_DIR/web-nodejs/"
    # Restore preserved directories
    for pd in "${preserve_dirs[@]}"; do
        if [ -d "/tmp/betterdesk-docker-preserve-$$-$pd" ]; then
            mv "/tmp/betterdesk-docker-preserve-$$-$pd" "$SCRIPT_DIR/web-nodejs/$pd" 2>/dev/null || true
        fi
    done
    rm -rf "$SCRIPT_DIR/web-nodejs.pre-update" 2>/dev/null || true
    rm -rf "$SCRIPT_DIR/betterdesk-server.pre-update" 2>/dev/null || true
    files_updated=$((files_updated + 1))

    # Update docker/Dockerfiles and compose files
    for df in docker/Dockerfile docker/Dockerfile.server docker/Dockerfile.console \
              docker/docker-entrypoint.sh docker-compose.yml docker-compose.single.yml \
              docker/compose/docker-compose.quick.yml docker/compose/docker-compose.quick.single.yml \
              docker/compose/docker-compose.quick.macvlan.yml docker/compose/docker-compose.quick.single.macvlan.yml \
              docker/entrypoint.sh docker/supervisord.conf docker/server-entrypoint.sh docker/console-entrypoint.sh \
              betterdesk-docker.sh betterdesk.sh betterdesk.ps1 scripts/installer-lib.sh VERSION; do
        if [ -f "$clone_dir/$df" ]; then
            if [ "$SCRIPT_DIR/$df" = "$COMPOSE_FILE" ] && [ -f "$COMPOSE_FILE" ]; then
                print_info "Preserving the operator's active Compose file"
                continue
            fi
            mkdir -p "$(dirname "$SCRIPT_DIR/$df")"
            cp "$clone_dir/$df" "$SCRIPT_DIR/$df"
            lock_down_installer_artifact "$SCRIPT_DIR/$df"
            files_updated=$((files_updated + 1))
        fi
    done

    print_success "$files_updated project components updated from GitHub"

    LAST_UPDATE_REMOTE_SHA="$remote_sha"
    print_info "Commit tracking will advance after container health verification"

    rm -rf "$clone_dir"
    return 0
}

# Push SHA baseline into the running console volume after container rebuild (#192).
sync_console_update_tracking_in_container() {
    local remote_sha="${1:-}"
    [ -n "$remote_sha" ] || return 0
    [[ "$remote_sha" =~ ^[0-9a-fA-F]{40}$ ]] || return 1
    local container
    container=$(resolve_panel_container)
    docker exec "$container" sh -c \
        'mkdir -p /app/data && printf "%s\n" "$1" > /app/data/.update_sha && printf "%s\n" "$1" > /app/data/.agent_source_sha && rm -f /app/data/.last_update_result.json' sh "$remote_sha" || return 1
    installer_finalize_update "$SCRIPT_DIR/web-nodejs/data" "$remote_sha"
}

update_image_deployment() {
    local sha version env_file temporary backup had_env=false override
    read_update_github_branch_from_env
    sha=$(docker_remote_branch_sha) || return 1
    [[ "$sha" =~ ^[0-9a-fA-F]{40}$ ]] || return 1
    version=$(curl -fsSL --connect-timeout 15 --max-time 60 --proto '=https' --tlsv1.2 \
        "https://raw.githubusercontent.com/${UPDATE_GITHUB_OWNER}/${UPDATE_GITHUB_REPO}/${sha}/VERSION" | tr -d '\r\n') || return 1
    [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { print_error "Invalid remote image version"; return 1; }
    env_file="$(dirname "$COMPOSE_FILE")/.env"
    override="$(dirname "$COMPOSE_FILE")/runtime.override.json"
    [ ! -L "$env_file" ] || { print_error "Refusing a symlinked image configuration"; return 1; }
    if [ -f "$override" ] && grep -q '"image"[[:space:]]*:' "$override"; then
        print_error "An explicit image override is present; update that pin manually"
        return 1
    fi
    do_backup_silent || return 1
    temporary=$(mktemp "$(dirname "$COMPOSE_FILE")/.image-update.XXXXXX") || return 1
    backup="$env_file.bak.$(date +%Y%m%d%H%M%S).$$"
    if [ -f "$env_file" ]; then
        had_env=true
        cp -p "$env_file" "$backup" || return 1
        awk -v tag="$version" 'BEGIN {found=0} /^BETTERDESK_IMAGE_TAG=/ {print "BETTERDESK_IMAGE_TAG=" tag; found=1; next} {print} END {if (!found) print "BETTERDESK_IMAGE_TAG=" tag}' "$env_file" > "$temporary"
    else
        printf 'BETTERDESK_IMAGE_TAG=%s\n' "$version" > "$temporary"
    fi
    chmod 0600 "$temporary"
    mv -f "$temporary" "$env_file" || return 1
    print_step "Updating official images to $version (channel $UPDATE_GITHUB_BRANCH)..."
    if run_compose config --quiet && run_compose pull && run_compose up -d && start_containers; then
        print_success "Image update completed and services verified"
        return 0
    fi
    if [ "$had_env" = true ]; then mv -f "$backup" "$env_file"; else rm -f "$env_file"; fi
    run_compose up -d && start_containers || print_error "Previous image restart failed; use the verified backup"
    print_error "Image update failed; the previous image configuration was restored"
    return 1
}

do_update() {
    if is_image_deployment; then
        update_image_deployment
        return $?
    fi
    print_header
    echo -e "${WHITE}${BOLD}══════════ DOCKER UPDATE ══════════${NC}"
    echo ""
    
    detect_installation
    check_management_capabilities || print_warning "Docker update may need the management repair action first"
    
    if [ "$INSTALL_STATUS" = "none" ]; then
        print_error "BetterDesk Docker is not installed!"
        print_info "Use 'Fresh Installation' option"
        press_enter
        return
    fi
    
    local _menu_items=(
        $'Online update from GitHub\tDownload latest code + rebuild images'
        $'Local rebuild\tRebuild images from current local files'
        $'Switch update channel\tChoose stable (main) or development (dev) branch'
        $'Back\tReturn to the main menu'
    )
    local _menu_returns=( 1 2 3 0 )
    menu_choose "Update Method" "Online GitHub update is recommended"
    local update_method="${MENU_CHOICE:-1}"

    case "$update_method" in
        0) return ;;
        3)
            switch_update_channel
            return
            ;;
        2)
            # Legacy local rebuild
            print_info "Creating backup before update..."
            do_backup_silent
            preserve_compose_database_config
            create_compose_file
            stop_containers
            build_images
            start_containers
            print_success "Local update completed!"
            press_enter
            return
            ;;
    esac

    # ---- GitHub Pull + Docker Rebuild ----
    print_info "Creating backup before update..."
    do_backup_silent

    if ! update_docker_from_github; then
        print_error "GitHub download failed. Try option 2 (local rebuild) instead."
        press_enter
        return
    fi

    preserve_compose_database_config
    print_info "Regenerating docker-compose.yml with latest template..."
    create_compose_file
    
    stop_containers
    build_images
    start_containers
    sync_console_update_tracking_in_container "${LAST_UPDATE_REMOTE_SHA:-}"
    
    print_success "Docker update completed!"
    press_enter
}

#===============================================================================
# Repair Functions
#===============================================================================

#===============================================================================
# Encrypted configuration (AES-256-GCM)
#===============================================================================

# The container that runs the Go server: AIO image or the split server service.
config_crypto_server_container() {
    if [ "$DOCKER_LAYOUT" = "single" ] || \
        docker ps --format '{{.Names}}' 2>/dev/null | grep -q "^${AIO_CONTAINER}$"; then
        echo "$AIO_CONTAINER"
        return 0
    fi
    echo "$SERVER_CONTAINER"
}

# Database DSN configured for the server container (empty = SQLite default).
config_crypto_container_db_url() {
    local container="$1" value
    value=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$container" 2>/dev/null \
        | grep -m1 '^DB_URL=' | cut -d= -f2- || true)
    if [ -z "$value" ]; then
        value=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$container" 2>/dev/null \
            | grep -m1 '^DATABASE_URL=' | cut -d= -f2- || true)
    fi
    printf '%s' "$value"
}

# Run the server binary one-shot from the same image and data volume.
# CONFIG_CRYPTO_BACKUP_MOUNT, when set, is mounted at /backup for -backup-dir.
config_crypto_run_cli() {
    local container="$1"
    shift
    local image db_url net
    image=$(docker inspect -f '{{.Config.Image}}' "$container" 2>/dev/null || true)
    if [ -z "$image" ]; then
        print_error "Cannot resolve the server image for $container" >&2
        return 1
    fi
    local run_args=(--rm --entrypoint /usr/local/bin/betterdesk-server -v "$DATA_DIR:/opt/rustdesk")
    db_url=$(config_crypto_container_db_url "$container")
    if [ -n "$db_url" ]; then
        run_args+=(-e "DB_URL=$db_url" -e "DATABASE_URL=$db_url")
    fi
    net=$(docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}}{{"\n"}}{{end}}' "$container" 2>/dev/null | sed -n 1p || true)
    if [ -n "$net" ]; then
        run_args+=(--network "$net")
    fi
    if [ -n "${CONFIG_CRYPTO_BACKUP_MOUNT:-}" ]; then
        run_args+=(-v "$CONFIG_CRYPTO_BACKUP_MOUNT:/backup")
    fi
    docker run "${run_args[@]}" "$image" -mode all -api-port 21121 \
        -key-file /opt/rustdesk/id_ed25519 "$@"
}

# Copy the data volume (SQLite database, master.key) and the server .env into a
# fresh backup directory before any change. Progress goes to stderr.
config_crypto_backup_docker() {
    local dir="$BACKUP_DIR/config-encryption_$(date +%Y%m%d_%H%M%S)"
    mkdir -p "$dir" || return 1
    local container db_url env_file
    container=$(config_crypto_server_container)
    db_url=$(config_crypto_container_db_url "$container")
    case "$db_url" in
        postgres://*|postgresql://*)
            print_warning "PostgreSQL: dump it inside the postgres container (backup skipped)" >&2
            ;;
        *)
            if [ -f "$DATA_DIR/db_v2.sqlite3" ]; then
                cp "$DATA_DIR/db_v2.sqlite3" "$dir/" 2>/dev/null || true
                cp "$DATA_DIR/db_v2.sqlite3-wal" "$dir/" 2>/dev/null || true
                cp "$DATA_DIR/db_v2.sqlite3-shm" "$dir/" 2>/dev/null || true
                print_info "  - SQLite database" >&2
            fi
            ;;
    esac
    if [ -f "$DATA_DIR/master.key" ]; then
        cp "$DATA_DIR/master.key" "$dir/" 2>/dev/null || return 1
        chmod 600 "$dir/master.key" 2>/dev/null || true
        print_info "  - master.key" >&2
    fi
    env_file=$(docker_update_env_file)
    if [ -f "$env_file" ]; then
        cp "$env_file" "$dir/env.backup" 2>/dev/null || true
        chmod 600 "$dir/env.backup" 2>/dev/null || true
        print_info "  - server .env" >&2
    fi
    echo "$dir"
}

config_crypto_verify_login_docker() {
    local attempts=5 api_rc=2 password="${BETTERDESK_VERIFY_PASSWORD:-}"
    print_step "Verifying admin login against the restarted API..."
    if [ -z "$password" ] && [ "$NONINTERACTIVE" != true ] && [ -t 0 ]; then
        read -r -s -p "Admin password for login verification (Enter to skip): " password
        echo ""
    fi
    if [ -z "$password" ]; then
        print_warning "Login verification skipped (set BETTERDESK_VERIFY_PASSWORD to automate it)"
        return 0
    fi
    if ! command -v python3 &>/dev/null; then
        print_warning "python3 is not installed — login verification skipped"
        return 0
    fi
    local payload
    payload=$(printf '%s\nadmin' "$password" | python3 -c '
import json, sys
password = sys.stdin.readline().rstrip("\n")
username = sys.stdin.readline().rstrip("\n")
print(json.dumps({"username": username, "password": password}))
' 2>/dev/null) || return 0
    while [ "$attempts" -gt 0 ]; do
        local code
        code=$(printf '%s' "$payload" | curl -s -o /dev/null -w '%{http_code}' --max-time 10 \
            -H 'Content-Type: application/json' --data-binary @- \
            "http://127.0.0.1:21121/api/auth/login" 2>/dev/null || true)
        if [ "$code" = "200" ]; then
            api_rc=0
            break
        fi
        [ "$code" = "401" ] && api_rc=1 || api_rc=2
        attempts=$((attempts - 1))
        sleep 2
    done
    if [ "$api_rc" -eq 0 ]; then
        print_success "Admin login verified"
    else
        print_warning "Admin login was not verified — check the console admin password and container logs"
    fi
    return 0
}

# Seal (encrypt) or restore plaintext (decrypt) configuration in the primary
# database. The server container is stopped for the rewrite so SQLite locks are
# released; the one-shot container reuses the same image and data volume.
config_encryption_apply_docker() {
    local action="$1"
    detect_installation
    local container
    container=$(config_crypto_server_container)

    local action_flag
    case "$action" in
        encrypt) action_flag=-encrypt-config ;;
        decrypt) action_flag=-decrypt-config ;;
        *) print_error "Unknown action: $action"; return 1 ;;
    esac

    print_step "Encrypted configuration: $action"
    local dry_out dry_rc=0
    dry_out=$(config_crypto_run_cli "$container" "$action_flag" -dry-run 2>&1) || dry_rc=$?
    if [ "$dry_rc" -ne 0 ]; then
        print_error "Dry run failed: $dry_out"
        return 1
    fi
    print_info "$dry_out"

    if [ "$NONINTERACTIVE" != true ]; then
        if ! confirm "Apply '$action' to the configuration in the primary database now?"; then
            print_info "Cancelled"
            return 1
        fi
    fi

    local backup_dir
    if ! backup_dir=$(config_crypto_backup_docker); then
        print_error "Backup failed — aborting without changes"
        return 1
    fi
    print_success "Backup: $backup_dir"

    print_step "Stopping $container..."
    docker stop "$container" >/dev/null 2>&1 || true

    local out rc=0
    out=$(CONFIG_CRYPTO_BACKUP_MOUNT="$backup_dir" \
        config_crypto_run_cli "$container" "$action_flag" -backup-dir /backup 2>&1) || rc=$?
    if [ "$rc" -ne 0 ]; then
        print_error "Configuration encryption failed: $out"
        docker start "$container" >/dev/null 2>&1 || true
        return 1
    fi
    print_success "$out"

    # The first encryption creates master.key; keep it with the backup.
    if [ -f "$DATA_DIR/master.key" ]; then
        cp "$DATA_DIR/master.key" "$backup_dir/" 2>/dev/null || true
        chmod 600 "$backup_dir/master.key" 2>/dev/null || true
    fi

    print_step "Starting $container..."
    if ! docker start "$container" >/dev/null 2>&1; then
        print_error "Container failed to start after the configuration change"
        print_warning "Restore the data volume and master.key from $backup_dir, then rerun Repair"
        return 1
    fi
    sleep 5
    config_crypto_verify_login_docker
    return 0
}

repair_config_encryption_docker() {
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
        1) config_encryption_apply_docker encrypt ;;
        2) config_encryption_apply_docker decrypt ;;
        *) return 0 ;;
    esac
}

do_repair() {
    detect_installation
    check_management_capabilities || print_warning "Docker repair capability check reported blockers"
    
    local _menu_items=(
        $'Rebuild images\tRecreate the Docker images'
        $'Restart containers\tStop and start the stack'
        $'Repair database\tRun database repair routines'
        $'Repair permissions\tFix Docker bind/volume ownership and SELinux context'
        $'Clean Docker\tPrune images and volumes'
        $'Full repair\tDo everything above'
        $'Encrypted configuration\tSeal or restore configuration secrets'
        $'Repair + update\tRun all repairs, then update from the selected GitHub channel'
        $'Cluster verify / repair\tIdentity, split keys, leases, pending requests and secrets'
        $'Back\tReturn to the main menu'
    )
    local _menu_returns=( 1 2 3 4 5 6 7 8 9 0 )
    menu_choose "Docker Repair" "Choose what to repair"
    local repair_choice="$MENU_CHOICE"
    
    case $repair_choice in
        1)
            if is_image_deployment; then
                build_images && restart_containers_safe && start_containers || return 1
            else
                do_backup_silent || return 1
                build_images && start_containers || return 1
            fi
            ;;
        2)
            stop_containers
            start_containers
            ;;
        3)
            repair_database_docker
            ;;
        4)
            repair_docker_permissions
            ;;
        5)
            if confirm "Remove only unused images labelled for this Compose project?"; then
                local project
                project=$(run_compose config --format json | docker exec -i "$(resolve_panel_container)" node -e 'let s="";process.stdin.on("data",d=>s+=d);process.stdin.on("end",()=>console.log(JSON.parse(s).name));') || return 1
                [ -n "$project" ] || return 1
                docker image prune -f --filter "label=com.docker.compose.project=$project" || return 1
                print_success "Unused images for this Compose project cleaned"
            fi
            ;;
        6)
            repair_docker_full
            ;;
        7)
            repair_config_encryption_docker
            ;;
        8)
            if confirm "Run all repairs, then update from GitHub?"; then
                repair_docker_full && do_update
            fi
            ;;
        9) repair_docker_cluster ;;
        0) return ;;
    esac
    
    press_enter
}

repair_docker_full() {
    do_backup_silent || return 1
    if is_image_deployment; then
        build_images && restart_containers_safe && start_containers || return 1
        print_success "Image deployment repaired and services verified"
        return 0
    fi
    run_compose config --quiet || return 1
    build_images || return 1
    start_containers || return 1
    repair_database_docker || return 1
    repair_docker_permissions || return 1
    print_success "Full repair completed!"
}

repair_database_docker() {
    print_step "Repair database..."
    
    # Node.js console auto-initializes tables on startup.
    # Restarting the console container triggers full table check.
    local container
    container=$(resolve_panel_container)
    docker restart "$container" 2>/dev/null || {
        print_error "Panel container restart failed"
        return 1
    }
    
    sleep 5
    
    # Verify via health endpoint
    if docker exec "$container" curl -sf http://localhost:5000/health >/dev/null 2>&1; then
        print_success "Database repaired (console restarted, tables verified)"
    else
        print_error "Console restarted but health check failed"
        return 1
    fi
}

repair_named_volume_permissions() {
    local volume="$1"
    [ -n "$volume" ] || return 0

    if ! docker volume inspect "$volume" >/dev/null 2>&1; then
        return 0
    fi

    resolve_docker_puid_pgid
    print_info "Repairing Docker volume permissions: $volume (uid=${DOCKER_PUID} gid=${DOCKER_PGID})"
    docker run --rm -v "$volume:/target" -e "PUID=${DOCKER_PUID}" -e "PGID=${DOCKER_PGID}" alpine:3.22 sh -c '
        set -e
        mkdir -p /target
        chown -R "${PUID}:${PGID}" /target
        chmod -R u+rwX,g+rwX /target
    ' >/dev/null 2>&1 || {
        print_warning "Could not repair volume $volume (Docker may need to pull alpine:3.22)"
        return 1
    }
}

repair_docker_permissions() {
    print_step "Repairing Docker data permissions..."

    auto_detect_docker_paths
    resolve_docker_puid_pgid

    if [ -n "$DATA_DIR" ] && ! is_image_deployment; then
        create_data_directory "$DATA_DIR" || {
            print_error "Failed to repair data directory: $DATA_DIR"
            return 1
        }

        # Containers drop to PUID/PGID (default 10001). Keep secrets readable to the
        # container user without making them world-readable.
        chown -R "${DOCKER_PUID}:${DOCKER_PGID}" "$DATA_DIR" 2>/dev/null || true
        chmod 755 "$DATA_DIR" 2>/dev/null || true
        for secret in ".api_key" ".admin_credentials" "id_ed25519"; do
            if [ -f "$DATA_DIR/$secret" ]; then
                chmod 600 "$DATA_DIR/$secret" 2>/dev/null || true
            fi
        done
        if [ -f "$DATA_DIR/id_ed25519.pub" ]; then
            chmod 644 "$DATA_DIR/id_ed25519.pub" 2>/dev/null || true
        fi
        print_success "Host data directory permissions repaired: $DATA_DIR (uid=${DOCKER_PUID} gid=${DOCKER_PGID})"
    fi

    local repaired_volumes=0
    local volume
    while IFS= read -r volume; do
        [ -n "$volume" ] || continue
        if repair_named_volume_permissions "$volume"; then
            repaired_volumes=$((repaired_volumes + 1))
        fi
    done < <(run_compose ps -a -q | xargs -r docker inspect --format '{{range .Mounts}}{{if eq .Type "volume"}}{{.Name}}{{"\n"}}{{end}}{{end}}' | sort -u)

    if [ "$repaired_volumes" -gt 0 ]; then
        print_success "Repaired $repaired_volumes Docker volume(s)"
    else
        print_info "No BetterDesk named Docker volumes found to repair"
    fi
}

run_compose_safe() {
    local action="$1"
    local compose_dir compose_name

    if [ ! -f "$COMPOSE_FILE" ]; then
        print_warning "Compose file not found: $COMPOSE_FILE"
        return 1
    fi

    compose_dir="$(cd "$(dirname "$COMPOSE_FILE")" && pwd)"
    compose_name="$(basename "$COMPOSE_FILE")"
    (cd "$compose_dir" && $COMPOSE_CMD -f "$compose_name" "$action")
}

restart_containers_safe() {
    print_step "Restarting BetterDesk containers safely..."

    if [ ! -f "$COMPOSE_FILE" ]; then
        print_warning "Compose file not found; trying docker restart for known containers"
        docker restart "$SERVER_CONTAINER" "$CONSOLE_CONTAINER" >/dev/null 2>&1 || {
            print_warning "Could not restart known containers"
            return 1
        }
        return 0
    fi

    local compose_dir compose_name
    compose_dir="$(cd "$(dirname "$COMPOSE_FILE")" && pwd)"
    compose_name="$(basename "$COMPOSE_FILE")"
    (cd "$compose_dir" && $COMPOSE_CMD -f "$compose_name" up -d) || {
        print_warning "docker compose up -d failed"
        return 1
    }
}

check_local_http() {
    local label="$1"
    local url="$2"

    printf "  %-28s " "$label:"
    if curl -sfo /dev/null --connect-timeout 3 "$url" 2>/dev/null; then
        echo -e "${GREEN}OK${NC} ($url)"
        return 0
    fi
    echo -e "${YELLOW}UNREACHABLE${NC} ($url)"
    return 1
}

print_rescue_diagnostics() {
    echo -e "${WHITE}${BOLD}══════════ DOCKER RESCUE DIAGNOSTICS ══════════${NC}"
    echo ""

    auto_detect_docker_paths

    if ! command -v docker >/dev/null 2>&1; then
        print_warning "Docker CLI is not installed or not in PATH"
        echo "  Compose file: $COMPOSE_FILE"
        echo "  DATA_DIR: $DATA_DIR"
        echo "  Next step: install Docker, then rerun --rescue"
        return 0
    fi

    if ! check_docker; then
        print_warning "Docker daemon is not running or not accessible"
        echo "  Compose file: $COMPOSE_FILE"
        echo "  DATA_DIR: $DATA_DIR"
        echo "  Next step: start Docker, then rerun --rescue"
        return 0
    fi

    detect_installation
    print_status

    echo ""
    echo -e "${WHITE}${BOLD}═══ Compose and volumes ═══${NC}"
    echo "  Compose file: $COMPOSE_FILE"
    if [ -f "$COMPOSE_FILE" ]; then
        echo -e "  Compose file exists: ${GREEN}yes${NC}"
    else
        echo -e "  Compose file exists: ${YELLOW}no${NC}"
    fi
    echo "  DATA_DIR: $DATA_DIR"
    if [ -d "$DATA_DIR" ]; then
        echo -e "  DATA_DIR writable: $(test -w "$DATA_DIR" && echo "${GREEN}yes${NC}" || echo "${YELLOW}no${NC}")"
    fi
    echo "  Docker volumes:"
    docker volume ls --format '    - {{.Name}}' 2>/dev/null | grep -E 'betterdesk|console' || echo "    none detected"

    echo ""
    echo -e "${WHITE}${BOLD}═══ Container logs (last 15 lines) ═══${NC}"
    for container in "$SERVER_CONTAINER" "$CONSOLE_CONTAINER"; do
        echo ""
        echo -e "${CYAN}--- $container ---${NC}"
        docker logs --tail 15 "$container" 2>&1 || echo "Container does not exist"
    done

    echo ""
    echo -e "${WHITE}${BOLD}═══ Local health checks ═══${NC}"
    check_local_http "Go API 21114" "http://127.0.0.1:21114/api/health" || true
    check_local_http "Go API 21121" "http://127.0.0.1:21121/api/health" || true
    check_local_http "Web console" "http://127.0.0.1:5000/health" || true

    echo ""
    echo -e "${WHITE}${BOLD}═══ Port listeners ═══${NC}"
    for port in 21114 21115 21116 21117 21121 5000; do
        printf "  Port %-5s " "$port"
        if ss -tulnp 2>/dev/null | grep -q ":${port} "; then
            echo -e "${GREEN}LISTENING${NC}"
        else
            echo -e "${YELLOW}NOT LISTENING${NC}"
        fi
    done
}

do_safe_rescue() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ SAFE DOCKER RESCUE ══════════${NC}"
    echo ""

    check_docker || {
        print_error "Docker is not installed or the daemon is not running"
        return 1
    }
    check_docker_compose || {
        print_error "Docker Compose is not available"
        return 1
    }

    repair_docker_permissions || return 1
    restart_containers_safe || return 1
    sleep 3
    start_containers || return 1

    echo ""
    print_rescue_diagnostics
    echo ""
    print_success "Safe rescue completed. No data or volumes were deleted."
}

#===============================================================================
# Validation Functions
#===============================================================================

do_validate() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ DOCKER VALIDATION ══════════${NC}"
    echo ""
    
    local errors=0
    local warnings=0
    
    # Check Docker
    echo -e "${WHITE}Checking Docker...${NC}"
    echo ""
    
    echo -n "  Docker daemon: "
    if check_docker; then
        echo -e "${GREEN}✓ Running${NC}"
    else
        echo -e "${RED}✗ Not running${NC}"
        errors=$((errors + 1))
    fi
    
    echo -n "  Docker Compose: "
    if check_docker_compose; then
        echo -e "${GREEN}✓ Available${NC}"
    else
        echo -e "${RED}✗ Not found${NC}"
        errors=$((errors + 1))
    fi
    
    # Check images
    echo ""
    echo -e "${WHITE}Checking images...${NC}"
    echo ""
    
    for image in "betterdesk-server" "betterdesk-console"; do
        echo -n "  $image: "
        if docker images --format '{{.Repository}}' | grep -q "^$image$"; then
            echo -e "${GREEN}✓ Built${NC}"
        else
            echo -e "${RED}✗ Not found${NC}"
            errors=$((errors + 1))
        fi
    done
    
    # Check containers
    echo ""
    echo -e "${WHITE}Checking containers...${NC}"
    echo ""
    
    detect_installation
    
    echo -n "  Server (Go): "
    if [ "$SERVER_RUNNING" = true ]; then
        echo -e "${GREEN}● Running${NC}"
    else
        echo -e "${RED}○ Stopped${NC}"
        errors=$((errors + 1))
    fi
    
    echo -n "  Console: "
    if [ "$CONSOLE_RUNNING" = true ]; then
        echo -e "${GREEN}● Running${NC}"
    else
        echo -e "${RED}○ Stopped${NC}"
        errors=$((errors + 1))
    fi
    
    # Check data
    echo ""
    echo -e "${WHITE}Checking data...${NC}"
    echo ""
    
    echo -n "  Data directory: "
    if [ -d "$DATA_DIR" ]; then
        echo -e "${GREEN}✓ Exists${NC}"
    else
        echo -e "${RED}✗ Not found${NC}"
        errors=$((errors + 1))
    fi
    
    echo -n "  Database: "
    if [ -f "$DATA_DIR/db_v2.sqlite3" ]; then
        echo -e "${GREEN}✓ Exists${NC}"
    else
        echo -e "${YELLOW}! Will be created on first start${NC}"
        warnings=$((warnings + 1))
    fi
    
    # Check ports
    echo ""
    echo -e "${WHITE}Checking ports...${NC}"
    echo ""
    
    for port in 21115 21116 21117 5000 21121; do
        echo -n "  Port $port: "
        if ss -tlnp 2>/dev/null | grep -q ":$port " || netstat -tlnp 2>/dev/null | grep -q ":$port "; then
            echo -e "${GREEN}● Listening${NC}"
        else
            echo -e "${YELLOW}○ Free${NC}"
            warnings=$((warnings + 1))
        fi
    done
    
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
        echo -e "${CYAN}Use 'Repair' option to fix problems${NC}"
    fi
    
    press_enter
}

#===============================================================================
# Backup Functions
#===============================================================================

do_backup() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ DOCKER BACKUP ══════════${NC}"
    echo ""
    
    do_backup_silent
    
    print_success "Backup completed!"
    press_enter
}

do_backup_silent() (
    set -e
    umask 077
    local backup_name="betterdesk_docker_backup_$(date +%Y%m%d_%H%M%S)_$$"
    local backup_path="$BACKUP_DIR/$backup_name" running all_containers volumes volume
    [ -f "$COMPOSE_FILE" ] || { print_error "Compose file is missing; refusing an incomplete backup"; exit 1; }
    docker image inspect alpine:3.22 >/dev/null 2>&1 || docker pull alpine:3.22 >/dev/null
    running=$(run_compose ps -q)
    all_containers=$(run_compose ps -a -q)
    [ -n "$all_containers" ] || { print_error "No containers found for this Compose project"; exit 1; }
    volumes=$(docker inspect --format '{{range .Mounts}}{{if eq .Type "volume"}}{{.Name}}{{"\n"}}{{end}}{{end}}' $all_containers | sort -u)
    mkdir -p "$backup_path/volumes"
    chmod 0700 "$backup_path"
    trap 'rc=$?; if [ -n "$running" ]; then docker start $running >/dev/null || rc=1; fi; exit "$rc"' EXIT
    print_step "Stopping this Compose project briefly for a consistent backup..."
    run_compose stop --timeout 30
    docker inspect --format '{{json .Mounts}}' $all_containers > "$backup_path/mounts.jsonl"
    local bind_source bind_index=0
    while IFS= read -r bind_source; do
        [ -n "$bind_source" ] || continue
        bind_index=$((bind_index + 1))
        mkdir -p "$backup_path/binds"
        printf '%s\n' "$bind_source" > "$backup_path/binds/bind-$bind_index.source"
        docker run --rm --network none --mount "type=bind,source=$bind_source,target=/data,readonly" \
            alpine:3.22 tar -C /data -czf - . > "$backup_path/binds/bind-$bind_index.tar.gz"
        tar -tzf "$(posix_host_path "$backup_path/binds/bind-$bind_index.tar.gz")" >/dev/null
    done < <(docker inspect --format '{{range .Mounts}}{{if eq .Type "bind"}}{{if or (eq .Destination "/opt/rustdesk") (eq .Destination "/app/data")}}{{.Source}}{{"\n"}}{{end}}{{end}}{{end}}' $all_containers | sort -u)
    cp "$COMPOSE_FILE" "$backup_path/docker-compose.yml"
    local file directory
    directory=$(dirname "$COMPOSE_FILE")
    for file in .env runtime.override.json; do
        [ ! -f "$directory/$file" ] || cp "$directory/$file" "$backup_path/$file"
    done
    while IFS= read -r volume; do
        [ -n "$volume" ] || continue
        docker run --rm --network none --mount "type=volume,source=$volume,target=/data,readonly" \
            alpine:3.22 tar -C /data -czf - . > "$backup_path/volumes/$volume.tar.gz"
        tar -tzf "$(posix_host_path "$backup_path/volumes/$volume.tar.gz")" >/dev/null
    done <<< "$volumes"
    installer_backup_manifest "$backup_path"
    tar -czf "$(posix_host_path "$BACKUP_DIR/$backup_name.tar.gz")" -C "$(posix_host_path "$BACKUP_DIR")" "$backup_name"
    tar -tzf "$(posix_host_path "$BACKUP_DIR/$backup_name.tar.gz")" >/dev/null
    safe_rm_tree "$backup_path"
    print_success "Backup saved and verified: $BACKUP_DIR/$backup_name.tar.gz"
)

#===============================================================================
# Password Reset Functions
#===============================================================================

do_reset_password() {
    detect_installation
    
    if [ "$CONSOLE_RUNNING" != true ]; then
        print_error "Console container is not running!"
        press_enter
        return
    fi
    
    local _menu_items=(
        $'Generate random password\tCreate a new strong password'
        $'Set custom password\tType the password yourself'
        $'Back\tReturn to the main menu'
    )
    local _menu_returns=( 1 2 0 )
    menu_choose "Admin Password Reset" "Console container: running"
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
    
    # Update password using reset-password.js (supports both SQLite and PostgreSQL)
    # Arguments: <password> [username] — password first, then optional username
    # Single-container layout uses "betterdesk", not "betterdesk-console" (#299).
    local panel_container
    panel_container=$(resolve_panel_container)
    # Run as betterdesk: auth.db is mode 0600 / owned by PUID (default 10001); root lacks CAP_DAC_OVERRIDE (#299).
    local admin_set=false
    if docker_panel_auth_is_consolidated; then
        if set_admin_password_via_go_docker "$new_password" admin; then
            admin_set=true
            print_success "Password updated in the primary database"
        else
            print_warning "Go server reset failed, trying reset-password.js..."
        fi
    fi

    if [ "$admin_set" = false ] && ! docker exec -u betterdesk "$panel_container" \
        node /app/scripts/reset-password.js "$new_password" admin 2>/dev/null; then
        if docker_panel_auth_is_consolidated; then
            print_warning "Could not reset the password automatically."
            print_info "Panel users live in the primary database — make sure the server container is running and retry."
        else
            print_warning "reset-password.js failed, trying inline fallback..."
            docker exec -u betterdesk -e RESET_ADMIN_PASSWORD="$new_password" "$panel_container" node -e "
const bcrypt = require('bcrypt');
const Database = require('better-sqlite3');
const path = require('path');

const dataDir = process.env.DATA_DIR || '/app/data';
const dbPath = path.join(dataDir, 'auth.db');
const resetPassword = process.env.RESET_ADMIN_PASSWORD || '';

const db = new Database(dbPath);
const hash = bcrypt.hashSync(resetPassword, 10);

const update = db.prepare('UPDATE users SET password_hash = ? WHERE username = ?');
const result = update.run(hash, 'admin');

if (result.changes === 0) {
    const insert = db.prepare('INSERT INTO users (username, password_hash, role, is_active, created_at) VALUES (?, ?, ?, 1, datetime(\"now\"))');
    insert.run('admin', hash, 'admin');
    console.log('Admin user created');
} else {
    console.log('Password updated');
}
db.close();
"
        fi
    fi

    echo ""
    echo -e "${GREEN}╔════════════════════════════════════════════════════════╗${NC}"
    echo -e "${GREEN}║              NEW LOGIN CREDENTIALS                      ║${NC}"
    echo -e "${GREEN}╠════════════════════════════════════════════════════════╣${NC}"
    echo -e "${GREEN}║  Login:    ${WHITE}admin${GREEN}                                     ║${NC}"
    echo -e "${GREEN}║  Password: ${WHITE}${new_password}${GREEN}                         ║${NC}"
    echo -e "${GREEN}╚════════════════════════════════════════════════════════╝${NC}"
    
    # Save credentials
    if [ "$STORE_ADMIN_CREDENTIALS" = "true" ]; then
        cat > "$DATA_DIR/.admin_credentials" << CREDEOF
Admin Username: admin
Admin Password: $new_password
Generated by: BetterDesk Docker password reset
Timestamp: $(date -u +%Y-%m-%dT%H:%M:%SZ)
CREDEOF
        chmod 600 "$DATA_DIR/.admin_credentials"
    fi
    
    press_enter
}

#===============================================================================
# Build Functions
#===============================================================================

do_build() {
    local _menu_items=(
        $'Rebuild all images\tServer + console containers'
        $'Rebuild server (Go)\tOnly the Go server image'
        $'Rebuild console (Node.js)\tOnly the console image'
        $'Back\tReturn to the main menu'
    )
    local _menu_returns=( 1 2 3 0 )
    menu_choose "Build Images" "Rebuild Docker images"
    local build_choice="$MENU_CHOICE"
    
    cd "$SCRIPT_DIR"
    
    case $build_choice in
        1)
            print_step "Building all images..."
            run_compose build --no-cache
            ;;
        2)
            print_step "Building Server (Go)..."
            run_compose build --no-cache server
            ;;
        3)
            print_step "Building Console (Node.js)..."
            run_compose build --no-cache console
            ;;
        0)
            return
            ;;
    esac
    
    print_success "Build completed!"
    
    if confirm "Do you want to restart containers?"; then
        stop_containers
        start_containers
    fi
    
    press_enter
}

#===============================================================================
# Firewall Functions
#===============================================================================

configure_firewall_rules() {
    local required_ports="21115 21116 21117 5000 21121"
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
    echo -e "${WHITE}${BOLD}══════════ DOCKER DIAGNOSTICS ══════════${NC}"
    echo ""

    detect_installation
    print_status

    echo ""
    echo -e "${WHITE}${BOLD}═══ Container logs (last 15 lines) ═══${NC}"
    echo ""

    for container in "$SERVER_CONTAINER" "$CONSOLE_CONTAINER"; do
        echo -e "${CYAN}--- $container ---${NC}"
        docker logs --tail 15 "$container" 2>&1 || echo "Container does not exist"
        echo ""
    done

    echo -e "${WHITE}${BOLD}═══ Resource usage ═══${NC}"
    echo ""

    docker stats --no-stream --format "table {{.Name}}\t{{.CPUPerc}}\t{{.MemUsage}}" 2>/dev/null | grep -E "NAME|betterdesk" || echo "No running containers found"

    echo ""
    echo -e "${WHITE}${BOLD}═══ Database statistics ═══${NC}"
    echo ""

    if [ "$CONSOLE_RUNNING" = true ]; then
        docker exec "$CONSOLE_CONTAINER" sh -c '
            STATS=$(curl -sf http://localhost:5000/health 2>/dev/null)
            if [ -n "$STATS" ]; then
                echo "  Console: healthy"
            else
                echo "  Console: health check failed"
            fi
        '
        if [ "$SERVER_RUNNING" = true ]; then
            docker exec "$SERVER_CONTAINER" sh -c '
                RESP=$(curl -sf http://localhost:21121/api/peers 2>/dev/null)
                if [ -n "$RESP" ]; then
                    echo "  Server API: responding"
                else
                    echo "  Server API: not responding"
                fi
            ' 2>/dev/null || echo "  Server API: container not accessible"
        fi
    else
        echo "  Console container is not running"
    fi

    # --- Port diagnostics ---
    echo ""
    echo -e "${WHITE}${BOLD}═══ Port diagnostics ═══${NC}"
    echo ""

    local port_issues=0
    local port_defs=(
        "21115:TCP:betterdesk-server:NAT Test"
        "21116:TCP:betterdesk-server:ID Server (TCP)"
        "21116:UDP:betterdesk-server:ID Server (UDP)"
        "21117:TCP:betterdesk-server:Relay Server"
        "5000:TCP:betterdesk-console:Web Console"
        "21121:TCP:betterdesk-server:HTTP API (client + REST, WAN)"
    )

    for entry in "${port_defs[@]}"; do
        IFS=':' read -r port proto expected desc <<< "$entry"

        local proc_info=""
        if [ "$proto" = "TCP" ]; then
            proc_info=$(ss -tlnp 2>/dev/null | grep ":${port} " | head -1)
            [ -z "$proc_info" ] && proc_info=$(netstat -tlnp 2>/dev/null | grep ":${port} " | head -1)
        else
            proc_info=$(ss -ulnp 2>/dev/null | grep ":${port} " | head -1)
            [ -z "$proc_info" ] && proc_info=$(netstat -ulnp 2>/dev/null | grep ":${port} " | head -1)
        fi

        printf "  Port %s/%s (%-18s): " "$port" "$proto" "$desc"

        if [ -n "$proc_info" ]; then
            local process_name=$(echo "$proc_info" | grep -oP 'users:\(\("\K[^"]+' 2>/dev/null || \
                                echo "$proc_info" | awk '{print $NF}')
            if echo "$process_name" | grep -qiE "docker|$expected"; then
                echo -e "${GREEN}OK${NC}"
            else
                echo -e "${RED}CONFLICT - used by $process_name${NC}"
                port_issues=$((port_issues + 1))
            fi
        else
            echo -e "${YELLOW}NOT LISTENING${NC}"
        fi
    done

    if [ $port_issues -gt 0 ]; then
        echo ""
        print_warning "$port_issues port conflict(s) detected!"
        echo -e "  ${YELLOW}Tip: Stop conflicting processes or change Docker port mappings${NC}"
    fi

    # --- Firewall diagnostics ---
    echo ""
    echo -e "${WHITE}${BOLD}═══ Firewall status ═══${NC}"
    echo ""

    local fw_type="none"
    local missing_rules=0
    local required_ports="21115 21116 21117 5000 21121"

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

    printf "  Server API (21121):  "
    if curl -sfo /dev/null --connect-timeout 3 "http://127.0.0.1:21121/api/server-info" 2>/dev/null; then
        echo -e "${GREEN}OK${NC}"
    else
        echo -e "${RED}UNREACHABLE${NC}"
    fi

    printf "  Web Console (5000):  "
    if curl -sfo /dev/null --connect-timeout 3 "http://127.0.0.1:5000/health" 2>/dev/null; then
        echo -e "${GREEN}OK${NC}"
    else
        echo -e "${RED}UNREACHABLE${NC}"
    fi

    # --- Diagnostics sub-menu ---
    echo ""
    local _menu_items=(
        $'Configure firewall rules\tAuto-create any missing rules'
        $'Test port connectivity\tProbe ports from outside'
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

#===============================================================================
# Uninstall Functions
#===============================================================================

do_uninstall() {
    print_header
    echo -e "${RED}${BOLD}══════════ UNINSTALL DOCKER ══════════${NC}"
    echo ""
    
    print_warning "This operation will remove BetterDesk Docker!"
    echo ""
    
    if ! confirm "Are you sure you want to continue?"; then
        return
    fi
    
    if confirm "Create backup before uninstall?"; then
        do_backup_silent
    fi
    
    print_step "Stopping containers..."
    cd "$SCRIPT_DIR"
    if confirm "Remove Docker volumes (this deletes named-volume data)?"; then
        run_compose down -v 2>/dev/null || true
        print_info "Docker volumes removed"
    else
        run_compose down 2>/dev/null || true
        print_info "Docker volumes preserved"
    fi
    
    if confirm "Remove Docker images?"; then
        docker rmi betterdesk-server betterdesk-console 2>/dev/null || true
        print_info "Images removed"
    fi
    
    if confirm "Remove data ($DATA_DIR)?"; then
        rm -rf "$DATA_DIR"
        print_info "Removed: $DATA_DIR"
    fi
    
    print_success "BetterDesk Docker has been uninstalled"
    press_enter
}

#===============================================================================
# Migration Functions
#===============================================================================

# Detect existing standard RustDesk Docker installation
detect_existing_rustdesk() {
    EXISTING_FOUND=false
    EXISTING_CONTAINERS=()
    EXISTING_DATA_DIR=""
    EXISTING_COMPOSE_FILE=""
    EXISTING_KEY_FILE=""
    EXISTING_DB_FILE=""
    
    print_step "Scanning for existing RustDesk Docker installations..."
    echo ""
    
    # 1. Search for RustDesk containers (common naming patterns)
    local container_patterns=("hbbs" "hbbr" "rustdesk" "s6")
    local found_containers=()
    
    for pattern in "${container_patterns[@]}"; do
        while IFS= read -r line; do
            [ -z "$line" ] && continue
            # Skip BetterDesk containers
            if [[ "$line" == *"betterdesk"* ]]; then
                continue
            fi
            found_containers+=("$line")
        done < <(docker ps -a --format '{{.Names}}' 2>/dev/null | grep -i "$pattern" || true)
    done
    
    # Deduplicate
    local unique_containers=()
    for c in "${found_containers[@]}"; do
        local is_dup=false
        for u in "${unique_containers[@]}"; do
            if [ "$c" = "$u" ]; then
                is_dup=true
                break
            fi
        done
        if [ "$is_dup" = false ]; then
            unique_containers+=("$c")
        fi
    done
    EXISTING_CONTAINERS=("${unique_containers[@]}")
    
    if [ ${#EXISTING_CONTAINERS[@]} -gt 0 ]; then
        print_info "Found RustDesk containers:"
        for c in "${EXISTING_CONTAINERS[@]}"; do
            local status
            status=$(docker inspect --format '{{.State.Status}}' "$c" 2>/dev/null || echo "unknown")
            echo -e "    ${CYAN}•${NC} $c (${status})"
        done
        echo ""
    fi
    
    # 2. Try to find data directory from container mounts
    for c in "${EXISTING_CONTAINERS[@]}"; do
        local mounts
        mounts=$(docker inspect --format '{{range .Mounts}}{{.Source}}:{{.Destination}} {{end}}' "$c" 2>/dev/null || true)
        
        for mount in $mounts; do
            local src="${mount%%:*}"
            local dst="${mount##*:}"
            
            # Look for RustDesk data mounts (typically /root or /data or /opt/rustdesk)
            if [[ "$dst" == "/root" ]] || [[ "$dst" == "/data" ]] || [[ "$dst" == "/opt/rustdesk" ]]; then
                if [ -d "$src" ]; then
                    # Check for key files
                    if [ -f "$src/id_ed25519" ] || [ -f "$src/id_ed25519.pub" ] || [ -f "$src/db_v2.sqlite3" ]; then
                        EXISTING_DATA_DIR="$src"
                        break 2
                    fi
                fi
            fi
        done
    done
    
    # 3. If no data dir from mounts, search common locations
    if [ -z "$EXISTING_DATA_DIR" ]; then
        local search_paths=(
            "./data"
            "./rustdesk-data"
            "/opt/rustdesk"
            "/opt/rustdesk-data"
            "$HOME/rustdesk"
            "$HOME/data"
        )
        
        for path in "${search_paths[@]}"; do
            if [ -d "$path" ] && [ -f "$path/id_ed25519" ]; then
                EXISTING_DATA_DIR="$path"
                break
            fi
        done
    fi
    
    # 4. Search for existing docker-compose files
    local compose_search_paths=(
        "."
        "$HOME"
        "/opt/rustdesk"
        "/opt"
    )
    
    for base in "${compose_search_paths[@]}"; do
        for fname in "docker-compose.yml" "docker-compose.yaml" "compose.yml" "compose.yaml"; do
            local candidate="$base/$fname"
            if [ -f "$candidate" ] && grep -qi "rustdesk\|hbbs\|hbbr" "$candidate" 2>/dev/null; then
                # Skip BetterDesk's own compose file
                if grep -qi "betterdesk" "$candidate" 2>/dev/null; then
                    continue
                fi
                EXISTING_COMPOSE_FILE="$candidate"
                break 2
            fi
        done
    done
    
    # 5. Verify found data
    if [ -n "$EXISTING_DATA_DIR" ]; then
        [ -f "$EXISTING_DATA_DIR/id_ed25519" ] && EXISTING_KEY_FILE="$EXISTING_DATA_DIR/id_ed25519"
        [ -f "$EXISTING_DATA_DIR/db_v2.sqlite3" ] && EXISTING_DB_FILE="$EXISTING_DATA_DIR/db_v2.sqlite3"
    fi
    
    # Determine if we found anything useful
    if [ ${#EXISTING_CONTAINERS[@]} -gt 0 ] || [ -n "$EXISTING_DATA_DIR" ]; then
        EXISTING_FOUND=true
    fi
}

do_migrate() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ MIGRATE FROM EXISTING RUSTDESK ══════════${NC}"
    echo ""
    echo -e "${CYAN}This wizard will migrate your existing RustDesk Docker installation${NC}"
    echo -e "${CYAN}to BetterDesk Console with enhanced features and web management.${NC}"
    echo ""
    
    # Check Docker
    if ! check_docker; then
        print_error "Docker is not available!"
        press_enter
        return
    fi
    
    if ! check_docker_compose; then
        print_error "Docker Compose is not available!"
        press_enter
        return
    fi
    
    # Detect existing installation
    detect_existing_rustdesk
    
    if [ "$EXISTING_FOUND" = false ]; then
        echo ""
        print_warning "No existing RustDesk Docker installation detected automatically."
        echo ""
        echo "You can specify the data directory manually."
        echo -e "${CYAN}The data directory should contain files like: id_ed25519, id_ed25519.pub, db_v2.sqlite3${NC}"
        echo ""
        
        read -p "Enter path to existing RustDesk data directory (or press Enter to cancel): " manual_path
        
        if [ -z "$manual_path" ]; then
            press_enter
            return
        fi
        
        if [ ! -d "$manual_path" ]; then
            print_error "Directory not found: $manual_path"
            press_enter
            return
        fi
        
        EXISTING_DATA_DIR="$manual_path"
        [ -f "$EXISTING_DATA_DIR/id_ed25519" ] && EXISTING_KEY_FILE="$EXISTING_DATA_DIR/id_ed25519"
        [ -f "$EXISTING_DATA_DIR/db_v2.sqlite3" ] && EXISTING_DB_FILE="$EXISTING_DATA_DIR/db_v2.sqlite3"
    fi
    
    # Show migration summary
    echo ""
    echo -e "${WHITE}${BOLD}═══ Migration Summary ═══${NC}"
    echo ""
    
    if [ ${#EXISTING_CONTAINERS[@]} -gt 0 ]; then
        echo -e "  ${CYAN}Containers found:${NC}"
        for c in "${EXISTING_CONTAINERS[@]}"; do
            echo "    • $c"
        done
    fi
    
    if [ -n "$EXISTING_DATA_DIR" ]; then
        echo -e "  ${CYAN}Data directory:${NC}  $EXISTING_DATA_DIR"
    fi
    
    if [ -n "$EXISTING_COMPOSE_FILE" ]; then
        echo -e "  ${CYAN}Compose file:${NC}    $EXISTING_COMPOSE_FILE"
    fi
    
    echo ""
    echo -e "  ${CYAN}Key files found:${NC}"
    
    local key_found=false
    if [ -n "$EXISTING_KEY_FILE" ]; then
        echo -e "    ${GREEN}✓${NC} id_ed25519 (encryption key)"
        key_found=true
    else
        echo -e "    ${RED}✗${NC} id_ed25519 (not found)"
    fi
    
    if [ -f "$EXISTING_DATA_DIR/id_ed25519.pub" ]; then
        echo -e "    ${GREEN}✓${NC} id_ed25519.pub (public key)"
    else
        echo -e "    ${YELLOW}!${NC} id_ed25519.pub (not found - will be regenerated)"
    fi
    
    if [ -n "$EXISTING_DB_FILE" ]; then
        local peer_count
        peer_count=$(sqlite3 "$EXISTING_DB_FILE" "SELECT COUNT(*) FROM peers;" 2>/dev/null || \
                     sqlite3 "$EXISTING_DB_FILE" "SELECT COUNT(*) FROM peer;" 2>/dev/null || echo "?")
        echo -e "    ${GREEN}✓${NC} db_v2.sqlite3 (${peer_count} devices)"
    else
        echo -e "    ${YELLOW}!${NC} db_v2.sqlite3 (not found - new DB will be created)"
    fi
    
    echo ""
    
    if [ "$key_found" = false ]; then
        print_warning "No encryption key found! Without the key, existing clients"
        print_warning "will need to be reconfigured. Continue anyway?"
        echo ""
    fi
    
    echo -e "${YELLOW}${BOLD}IMPORTANT:${NC} This will:"
    echo "  1. Create a backup of existing data"
    echo "  2. Stop existing RustDesk containers (if found)"
    echo "  3. Copy data to BetterDesk data directory"
    echo "  4. Build and start BetterDesk containers"
    echo "  5. Create a web admin account"
    echo ""
    echo -e "${CYAN}Your existing RustDesk data will NOT be deleted.${NC}"
    echo ""
    
    if ! confirm "Do you want to proceed with the migration?"; then
        press_enter
        return
    fi
    
    echo ""
    
    # === Step 1: Backup existing data ===
    print_step "[1/6] Backing up existing data..."
    
    local migration_backup="$BACKUP_DIR/pre_migration_$(date +%Y%m%d_%H%M%S)"
    mkdir -p "$migration_backup"
    
    if [ -n "$EXISTING_DATA_DIR" ] && [ -d "$EXISTING_DATA_DIR" ]; then
        cp -r "$EXISTING_DATA_DIR"/* "$migration_backup/" 2>/dev/null || true
        print_success "  Backup saved to: $migration_backup"
    fi
    
    if [ -n "$EXISTING_COMPOSE_FILE" ] && [ -f "$EXISTING_COMPOSE_FILE" ]; then
        cp "$EXISTING_COMPOSE_FILE" "$migration_backup/old_docker-compose.yml" 2>/dev/null || true
        print_info "  Old compose file backed up"
    fi
    
    # === Step 2: Stop existing containers ===
    print_step "[2/6] Stopping existing RustDesk containers..."
    
    if [ ${#EXISTING_CONTAINERS[@]} -gt 0 ]; then
        for c in "${EXISTING_CONTAINERS[@]}"; do
            docker stop "$c" 2>/dev/null && print_info "  Stopped: $c" || true
        done
    else
        print_info "  No containers to stop"
    fi
    
    # === Step 3: Prepare BetterDesk data directory ===
    print_step "[3/6] Preparing BetterDesk data directory..."
    
    if [ -z "$DATA_DIR" ]; then
        DATA_DIR="/opt/betterdesk-data"
    fi
    
    # Create directories with proper permissions (handles SELinux)
    create_data_directory "$DATA_DIR" || {
        print_error "Failed to create data directory: $DATA_DIR"
        print_info "If you're on SELinux-enabled system (AlmaLinux, RHEL, CentOS):"
        print_info "  sudo setenforce 0  # Temporarily disable"
        print_info "  # Or: sudo chcon -Rt svirt_sandbox_file_t $DATA_DIR"
        return
    }
    create_data_directory "$BACKUP_DIR" || true
    
    # Copy key files
    if [ -n "$EXISTING_DATA_DIR" ] && [ "$EXISTING_DATA_DIR" != "$DATA_DIR" ]; then
        # Copy encryption keys (critical)
        for keyfile in id_ed25519 id_ed25519.pub; do
            if [ -f "$EXISTING_DATA_DIR/$keyfile" ]; then
                cp "$EXISTING_DATA_DIR/$keyfile" "$DATA_DIR/"
                print_success "  Copied: $keyfile"
            fi
        done
        
        # Copy database
        if [ -f "$EXISTING_DATA_DIR/db_v2.sqlite3" ]; then
            cp "$EXISTING_DATA_DIR/db_v2.sqlite3" "$DATA_DIR/"
            print_success "  Copied: db_v2.sqlite3"
        fi
        
        # Copy any other relevant files (.api_key etc.)
        for extra in .api_key; do
            if [ -f "$EXISTING_DATA_DIR/$extra" ]; then
                cp "$EXISTING_DATA_DIR/$extra" "$DATA_DIR/"
                print_info "  Copied: $extra"
            fi
        done
    elif [ "$EXISTING_DATA_DIR" = "$DATA_DIR" ]; then
        print_info "  Data already in target directory: $DATA_DIR"
    else
        print_warning "  No source data to copy"
    fi
    
    # === Step 4: Create BetterDesk compose file ===
    print_step "[4/6] Creating BetterDesk Docker Compose configuration..."
    
    if [ ! -f "$COMPOSE_FILE" ]; then
        create_compose_file
    else
        print_info "  Compose file already exists: $COMPOSE_FILE"
    fi
    
    # === Step 5: Build and start ===
    print_step "[5/6] Building BetterDesk Docker images..."
    
    build_images
    start_containers
    
    # === Step 6: Create admin user ===
    print_step "[6/6] Setting up BetterDesk web console..."
    
    create_admin_user
    
    # === Migration complete ===
    echo ""
    echo -e "${GREEN}╔══════════════════════════════════════════════════════════════════╗${NC}"
    echo -e "${GREEN}║                  MIGRATION COMPLETED SUCCESSFULLY               ║${NC}"
    echo -e "${GREEN}╠══════════════════════════════════════════════════════════════════╣${NC}"
    
    local server_ip
    server_ip=$(get_public_ip)
    
    echo -e "${GREEN}║                                                                  ║${NC}"
    echo -e "${GREEN}║  Web Panel:     ${WHITE}http://$server_ip:5000${GREEN}                           ║${NC}"
    echo -e "${GREEN}║  Data Dir:      ${WHITE}$DATA_DIR${GREEN}                              ║${NC}"
    echo -e "${GREEN}║  Backup:        ${WHITE}$migration_backup${GREEN}       ║${NC}"
    echo -e "${GREEN}║                                                                  ║${NC}"
    echo -e "${GREEN}╚══════════════════════════════════════════════════════════════════╝${NC}"
    echo ""
    
    if [ -n "$EXISTING_KEY_FILE" ]; then
        print_success "Encryption key preserved - existing clients will continue to work!"
    else
        print_warning "No key was migrated - existing clients may need reconfiguration."
    fi
    
    echo ""
    print_info "Your old data is preserved in: $migration_backup"
    print_info "Old containers are stopped but not removed."
    echo ""
    echo -e "${CYAN}To remove old containers later, run:${NC}"
    for c in "${EXISTING_CONTAINERS[@]}"; do
        echo "  docker rm $c"
    done
    
    echo ""
    press_enter
}

#===============================================================================
# SQLite to PostgreSQL Migration
#===============================================================================

do_migrate_postgresql() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ SQLite → PostgreSQL MIGRATION ══════════${NC}"
    echo ""
    
    # Check if containers are running
    detect_installation
    
    if [ "$INSTALL_STATUS" = "none" ]; then
        print_error "BetterDesk Docker is not installed!"
        press_enter
        return
    fi
    
    # Check if SQLite database exists
    local sqlite_db="$DATA_DIR/db_v2.sqlite3"
    if [ ! -f "$sqlite_db" ]; then
        print_error "SQLite database not found: $sqlite_db"
        press_enter
        return
    fi
    
    print_info "Found SQLite database: $sqlite_db"
    
    # Get device count
    local device_count
    # Go server uses 'peers' table; legacy Rust uses 'peer'
    device_count=$(docker exec "$CONSOLE_CONTAINER" sqlite3 "$sqlite_db" "SELECT COUNT(*) FROM peers;" 2>/dev/null || \
                   docker exec "$CONSOLE_CONTAINER" sqlite3 "$sqlite_db" "SELECT COUNT(*) FROM peer;" 2>/dev/null || echo "0")
    print_info "Devices in database: $device_count"
    echo ""
    
    if ! confirm "Migrate to PostgreSQL? This will modify docker-compose.yml"; then
        return
    fi
    
    # Get PostgreSQL password
    echo ""
    read -p "PostgreSQL password for 'betterdesk' user [betterdesk123]: " pg_pass
    POSTGRESQL_PASS="${pg_pass:-betterdesk123}"
    
    # Backup current setup
    print_step "Creating backup..."
    do_backup_silent
    
    # Stop containers
    print_step "Stopping containers..."
    stop_containers
    
    # Set database type
    DB_TYPE="postgresql"
    
    # Recreate compose file with PostgreSQL
    create_compose_file
    
    # Build and start with PostgreSQL
    print_step "Starting containers with PostgreSQL..."
    build_images
    start_containers
    
    # Wait for PostgreSQL to be ready
    print_step "Waiting for PostgreSQL to be ready..."
    sleep 10
    
    # Check if migration tool is available
    local migrate_tool=""
    local arch=$(uname -m)
    case "$arch" in
        x86_64) migrate_tool="./betterdesk-server/tools/migrate/migrate-linux-amd64" ;;
        aarch64|arm64) migrate_tool="./betterdesk-server/tools/migrate/migrate-linux-arm64" ;;
    esac
    
    if [ ! -f "$migrate_tool" ]; then
        print_warning "Migration tool not found: $migrate_tool"
        print_info "You can migrate manually using:"
        echo "  $migrate_tool sqlite2pg --sqlite \"$sqlite_db\" --pg \"postgres://$POSTGRESQL_USER:$POSTGRESQL_PASS@localhost:5432/$POSTGRESQL_DB?sslmode=disable\""
        echo ""
        print_info "PostgreSQL container is running. You can connect to it with:"
        echo "  docker exec -it betterdesk-postgres psql -U $POSTGRESQL_USER -d $POSTGRESQL_DB"
        press_enter
        return
    fi
    
    # Run migration
    print_step "Migrating data from SQLite to PostgreSQL..."
    chmod +x "$migrate_tool"
    
    # PostgreSQL is inside Docker, so we need to use host network or port mapping
    # Default docker-compose doesn't expose PostgreSQL port, so we connect via Docker network
    # For migration, we need to temporarily expose PostgreSQL or copy data
    
    # Copy SQLite database to migrate tool location
    cp "$sqlite_db" "/tmp/betterdesk_migrate.sqlite3"
    
    # Since PostgreSQL is inside Docker, we need to connect via localhost:5432 if exposed
    # or use docker exec. Let's use docker exec approach:
    
    print_step "Creating PostgreSQL schema..."
    docker exec betterdesk-postgres psql -U "$POSTGRESQL_USER" -d "$POSTGRESQL_DB" << 'EOSQL'
CREATE TABLE IF NOT EXISTS peers (
    guid TEXT PRIMARY KEY,
    id TEXT UNIQUE NOT NULL,
    uuid TEXT,
    pk BYTEA,
    created_at TIMESTAMPTZ DEFAULT NOW(),
    last_online TIMESTAMPTZ,
    info TEXT,
    hostname TEXT,
    username TEXT,
    os TEXT,
    version TEXT,
    cpu TEXT,
    memory TEXT,
    is_banned BOOLEAN DEFAULT FALSE,
    ban_reason TEXT,
    banned_at TIMESTAMPTZ,
    banned_until TIMESTAMPTZ,
    deleted BOOLEAN DEFAULT FALSE
);

CREATE TABLE IF NOT EXISTS users (
    id BIGSERIAL PRIMARY KEY,
    username TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    role TEXT DEFAULT 'viewer',
    totp_secret TEXT,
    totp_enabled BOOLEAN DEFAULT FALSE,
    is_active BOOLEAN DEFAULT TRUE,
    created_at TIMESTAMPTZ DEFAULT NOW(),
    last_login TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS address_books (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL,
    ab_name TEXT NOT NULL,
    ab_data TEXT,
    created_at TIMESTAMPTZ DEFAULT NOW(),
    updated_at TIMESTAMPTZ DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS api_keys (
    id BIGSERIAL PRIMARY KEY,
    name TEXT NOT NULL,
    key_hash TEXT NOT NULL,
    permissions TEXT,
    created_at TIMESTAMPTZ DEFAULT NOW(),
    last_used TIMESTAMPTZ,
    is_active BOOLEAN DEFAULT TRUE
);

CREATE TABLE IF NOT EXISTS server_config (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at TIMESTAMPTZ DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS peer_tags (
    peer_guid TEXT NOT NULL,
    tag TEXT NOT NULL,
    PRIMARY KEY (peer_guid, tag)
);

CREATE TABLE IF NOT EXISTS id_history (
    id BIGSERIAL PRIMARY KEY,
    peer_guid TEXT NOT NULL,
    old_id TEXT NOT NULL,
    new_id TEXT NOT NULL,
    changed_at TIMESTAMPTZ DEFAULT NOW(),
    changed_by TEXT
);

CREATE TABLE IF NOT EXISTS audit_log (
    id BIGSERIAL PRIMARY KEY,
    user_id INTEGER,
    action TEXT NOT NULL,
    details TEXT,
    ip_address TEXT,
    created_at TIMESTAMPTZ DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_peers_id ON peers(id);
CREATE INDEX IF NOT EXISTS idx_peers_last_online ON peers(last_online);
CREATE INDEX IF NOT EXISTS idx_audit_log_created ON audit_log(created_at);
CREATE INDEX IF NOT EXISTS idx_audit_log_action ON audit_log(action, created_at);
EOSQL

    print_success "PostgreSQL schema created"
    
    # Export data from SQLite and import to PostgreSQL
    print_step "Migrating peer data..."
    
    # Extract data from SQLite (try 'peers' table first, fall back to 'peer' for legacy Rust)
    docker exec "$CONSOLE_CONTAINER" sqlite3 "/opt/rustdesk/db_v2.sqlite3" -csv \
        "SELECT guid, id, uuid, pk, created_at, last_online, info, hostname, username, os, version, cpu, memory, is_banned, ban_reason, banned_at, banned_until, coalesce(deleted, 0) FROM peers;" \
        > /tmp/peers_export.csv 2>/dev/null || \
    docker exec "$CONSOLE_CONTAINER" sqlite3 "/opt/rustdesk/db_v2.sqlite3" -csv \
        "SELECT guid, id, uuid, pk, created_at, last_online, info, hostname, username, os, version, cpu, memory, is_banned, ban_reason, banned_at, banned_until, coalesce(deleted, 0) FROM peer;" \
        > /tmp/peers_export.csv 2>/dev/null || true
    
    if [ -f /tmp/peers_export.csv ] && [ -s /tmp/peers_export.csv ]; then
        # Copy to PostgreSQL container
        docker cp /tmp/peers_export.csv betterdesk-postgres:/tmp/peers_export.csv
        
        # Import with proper type conversion
        docker exec betterdesk-postgres psql -U "$POSTGRESQL_USER" -d "$POSTGRESQL_DB" << 'EOSQL'
CREATE TEMP TABLE peers_import (
    guid TEXT, id TEXT, uuid TEXT, pk TEXT, created_at TEXT, last_online TEXT,
    info TEXT, hostname TEXT, username TEXT, os TEXT, version TEXT, cpu TEXT, memory TEXT,
    is_banned TEXT, ban_reason TEXT, banned_at TEXT, banned_until TEXT, deleted TEXT
);
\copy peers_import FROM '/tmp/peers_export.csv' WITH (FORMAT csv);
INSERT INTO peers (guid, id, uuid, pk, created_at, last_online, info, hostname, username, os, version, cpu, memory, is_banned, ban_reason, banned_at, banned_until, deleted)
SELECT 
    guid, id, uuid, decode(pk, 'hex'), 
    CASE WHEN created_at != '' THEN created_at::timestamptz ELSE NOW() END,
    CASE WHEN last_online != '' THEN last_online::timestamptz END,
    info, hostname, username, os, version, cpu, memory,
    CASE WHEN is_banned = '1' THEN TRUE ELSE FALSE END,
    ban_reason,
    CASE WHEN banned_at != '' THEN banned_at::timestamptz END,
    CASE WHEN banned_until != '' THEN banned_until::timestamptz END,
    CASE WHEN deleted = '1' THEN TRUE ELSE FALSE END
FROM peers_import
ON CONFLICT (id) DO NOTHING;
DROP TABLE peers_import;
EOSQL
        
        rm -f /tmp/peers_export.csv
        print_success "Peer data migrated"
    else
        print_warning "No peer data to migrate or export failed"
    fi
    
    # Migrate users if they exist
    print_step "Migrating users..."
    docker exec "$CONSOLE_CONTAINER" sqlite3 "/opt/rustdesk/db_v2.sqlite3" -csv \
        "SELECT username, password_hash, role, coalesce(is_active, 1), created_at, last_login FROM users;" \
        > /tmp/users_export.csv 2>/dev/null || true
    
    if [ -f /tmp/users_export.csv ] && [ -s /tmp/users_export.csv ]; then
        docker cp /tmp/users_export.csv betterdesk-postgres:/tmp/users_export.csv
        
        docker exec betterdesk-postgres psql -U "$POSTGRESQL_USER" -d "$POSTGRESQL_DB" << 'EOSQL'
CREATE TEMP TABLE users_import (
    username TEXT, password_hash TEXT, role TEXT, is_active TEXT, created_at TEXT, last_login TEXT
);
\copy users_import FROM '/tmp/users_export.csv' WITH (FORMAT csv);
INSERT INTO users (username, password_hash, role, is_active, created_at, last_login)
SELECT 
    username, password_hash, role,
    CASE WHEN is_active = '1' THEN TRUE ELSE FALSE END,
    CASE WHEN created_at != '' THEN created_at::timestamptz ELSE NOW() END,
    CASE WHEN last_login != '' THEN last_login::timestamptz END
FROM users_import
ON CONFLICT (username) DO NOTHING;
DROP TABLE users_import;
EOSQL
        
        rm -f /tmp/users_export.csv
        print_success "Users migrated"
    fi
    
    # Verify migration
    print_step "Verifying migration..."
    local pg_count
    pg_count=$(docker exec betterdesk-postgres psql -U "$POSTGRESQL_USER" -d "$POSTGRESQL_DB" -t -c "SELECT COUNT(*) FROM peers;" | tr -d ' ')
    
    echo ""
    echo -e "${GREEN}╔══════════════════════════════════════════════════════════════════╗${NC}"
    echo -e "${GREEN}║           SQLite → PostgreSQL MIGRATION COMPLETE                 ║${NC}"
    echo -e "${GREEN}╠══════════════════════════════════════════════════════════════════╣${NC}"
    echo -e "${GREEN}║  SQLite devices:     ${WHITE}$device_count${GREEN}                                       ║${NC}"
    echo -e "${GREEN}║  PostgreSQL devices: ${WHITE}$pg_count${GREEN}                                       ║${NC}"
    echo -e "${GREEN}║  Database URL:       ${WHITE}postgres://$POSTGRESQL_USER:***@postgres:5432/$POSTGRESQL_DB${GREEN}  ║${NC}"
    echo -e "${GREEN}╚══════════════════════════════════════════════════════════════════╝${NC}"
    echo ""
    
    print_info "Containers have been reconfigured to use PostgreSQL"
    print_info "SQLite database preserved at: $sqlite_db"
    
    press_enter
}

#===============================================================================
# SSL/TLS Configuration
#===============================================================================

configure_traefik_letsencrypt() {
    echo ""
    print_step "Let's Encrypt via Traefik"
    echo ""
    print_info "A small Traefik container in front of the console obtains and renews"
    print_info "the certificate automatically (HTTP-01 challenge)."
    echo ""
    print_warning "The DNS name must already point at this host and ports 80/443"
    print_warning "must be reachable from the Internet."
    echo ""

    local domain email staging
    read -r -p "Public host name (e.g. desk.example.com): " domain
    domain="${domain//[[:space:]]/}"
    if [ -z "$domain" ]; then
        print_error "A host name is required"
        press_enter
        return
    fi
    if [[ "$domain" == *"://"* || "$domain" == */* || "$domain" == *:* ]]; then
        print_error "Enter a bare host name without scheme, path or port"
        press_enter
        return
    fi

    read -r -p "Let's Encrypt account e-mail: " email
    email="${email//[[:space:]]/}"
    if [ -z "$email" ]; then
        print_error "An e-mail address is required for Let's Encrypt"
        press_enter
        return
    fi

    read -r -p "Use the Let's Encrypt staging CA first? [y/N]: " staging
    TRAEFIK_DOMAIN="$domain"
    TRAEFIK_ACME_EMAIL="$email"
    if [[ "$staging" =~ ^[Yy]$ ]]; then
        TRAEFIK_ACME_CA_SERVER="https://acme-staging-v02.api.letsencrypt.org/directory"
        print_info "Using the staging CA — the browser will show an untrusted certificate"
        print_info "until you run this again without staging"
    else
        TRAEFIK_ACME_CA_SERVER="https://acme-v02.api.letsencrypt.org/directory"
    fi

    # Remember the choice so an update/recreate keeps the HTTPS edge.
    mkdir -p "$DATA_DIR"
    local env_file="$DATA_DIR/https.env"
    cat > "$env_file" <<EOF
# Written by betterdesk-docker.sh — consumed when docker-compose.yml is rebuilt
TRAEFIK_DOMAIN=$TRAEFIK_DOMAIN
TRAEFIK_ACME_EMAIL=$TRAEFIK_ACME_EMAIL
TRAEFIK_ACME_CA_SERVER=$TRAEFIK_ACME_CA_SERVER
EOF
    chmod 0600 "$env_file" 2>/dev/null || true

    print_step "Rebuilding docker-compose.yml with the HTTPS edge..."
    create_compose_file

    print_step "Applying the new configuration..."
    if run_compose up -d; then
        print_success "Traefik started — the certificate is requested on first request"
        echo ""
        print_info "Panel:   https://${TRAEFIK_DOMAIN}"
        print_info "Staging certificate? Re-run this option without staging afterwards."
        print_info "Logs:    $COMPOSE_CMD -f $COMPOSE_FILE logs -f traefik"
    else
        print_error "docker compose up failed — inspect the output above"
    fi
    press_enter
}

do_configure_ssl() {
    detect_installation    
    if [ "$INSTALL_STATUS" = "none" ]; then
        print_error "BetterDesk Docker is not installed!"
        print_info "Use 'Fresh Installation' first (option 1)"
        press_enter
        return
    fi
    
    local ssl_dir="$DATA_DIR/ssl"
    local env_file="$DATA_DIR/.env"
    
    local _menu_items=(
        $'Let'"'"'s Encrypt\tACME certificate with auto-renewal'
        $'Custom certificate\tProvide your own cert + key files'
        $'Self-signed certificate\tQuick HTTPS for testing'
        $'Disable SSL\tRevert the panel back to HTTP'
        $'Enterprise TLS\tFull HTTPS: panel + signal + relay'
        $'Back\tReturn to the main menu'
    )
    local _menu_returns=( 1 2 3 4 5 0 )
    menu_choose "SSL Certificate Configuration" "Enables HTTPS for the admin panel"
    local ssl_choice="${MENU_CHOICE:-3}"
    
    case "$ssl_choice" in
        0) return ;;
        1)
            configure_traefik_letsencrypt
            ;;
        2)
            # Custom certificate
            echo ""
            read -p "Path to certificate file (PEM): " cert_path
            read -p "Path to private key file (PEM): " key_path
            read -p "Path to CA bundle (optional, press Enter to skip): " ca_path
            
            if [ ! -f "$cert_path" ]; then
                print_error "Certificate file not found: $cert_path"
                press_enter
                return
            fi
            if [ ! -f "$key_path" ]; then
                print_error "Key file not found: $key_path"
                press_enter
                return
            fi
            
            mkdir -p "$ssl_dir"
            cp "$cert_path" "$ssl_dir/betterdesk.crt"
            cp "$key_path" "$ssl_dir/betterdesk.key"
            [ -n "$ca_path" ] && [ -f "$ca_path" ] && cp "$ca_path" "$ssl_dir/ca.crt"
            
            chmod 600 "$ssl_dir/betterdesk.key"
            
            configure_docker_ssl "$ssl_dir" false
            print_success "Custom SSL certificate configured"
            ;;
        3)
            # Self-signed with full SANs
            mkdir -p "$ssl_dir"
            
            echo ""
            read -p "Enter domain name (optional, press Enter to skip): " cert_domain
            
            # Detect IPs
            local server_ip
            server_ip=$(get_public_ip)
            local lan_ip
            lan_ip=$(ip -4 addr show scope global | grep -oP '(?<=inet\s)\d+(\.\d+){3}' | head -1 2>/dev/null || \
                     hostname -I 2>/dev/null | awk '{print $1}' || echo "")
            
            # Build SAN list
            local san_list="IP:$server_ip,IP:127.0.0.1,DNS:localhost"
            [ -n "$lan_ip" ] && [ "$lan_ip" != "$server_ip" ] && san_list="$san_list,IP:$lan_ip"
            [ -n "$cert_domain" ] && san_list="DNS:$cert_domain,$san_list"
            
            local cn="${cert_domain:-$server_ip}"
            
            print_step "Generating self-signed certificate..."
            print_info "SANs: $san_list"
            
            openssl req -x509 -nodes -days 3650 -newkey rsa:2048 \
                -keyout "$ssl_dir/betterdesk.key" \
                -out "$ssl_dir/betterdesk.crt" \
                -subj "/CN=$cn/O=BetterDesk/C=PL" \
                -addext "subjectAltName=$san_list" 2>&1 || {
                # Fallback for older openssl
                openssl req -x509 -nodes -days 3650 -newkey rsa:2048 \
                    -keyout "$ssl_dir/betterdesk.key" \
                    -out "$ssl_dir/betterdesk.crt" \
                    -subj "/CN=$cn/O=BetterDesk/C=PL" 2>&1
            }
            
            chmod 600 "$ssl_dir/betterdesk.key"
            chmod 644 "$ssl_dir/betterdesk.crt"
            
            configure_docker_ssl "$ssl_dir" false
            
            print_success "Self-signed certificate generated (valid 10 years)"
            print_info "Certificate: $ssl_dir/betterdesk.crt"
            [ -n "$lan_ip" ] && [ "$lan_ip" != "$server_ip" ] && print_info "LAN IP included: $lan_ip"
            print_warning "Browsers will show security warning. Use Let's Encrypt for public servers."
            ;;
        4)
            # Disable SSL
            configure_docker_ssl "" disable
            print_success "SSL disabled. Running in HTTP mode."
            ;;
        5)
            # Enterprise TLS - full HTTPS on ALL channels including API
            print_header
            echo -e "${YELLOW}${BOLD}══════════ ENTERPRISE TLS CONFIGURATION ══════════${NC}"
            echo ""
            print_warning "⚠️  IMPORTANT: Enterprise TLS enables HTTPS on ALL ports including API."
            print_warning "    This requires RustDesk client >= 1.3.x for full compatibility."
            print_warning "    Legacy clients may have connectivity issues."
            echo ""
            
            mkdir -p "$ssl_dir"
            
            read -p "Enter domain name (optional, press Enter to skip): " cert_domain
            
            # Detect IPs
            local server_ip
            server_ip=$(get_public_ip)
            local lan_ip
            lan_ip=$(ip -4 addr show scope global | grep -oP '(?<=inet\s)\d+(\.\d+){3}' | head -1 2>/dev/null || \
                     hostname -I 2>/dev/null | awk '{print $1}' || echo "")
            
            # Build comprehensive SAN list
            local san_list="IP:$server_ip,IP:127.0.0.1,DNS:localhost"
            [ -n "$lan_ip" ] && [ "$lan_ip" != "$server_ip" ] && san_list="$san_list,IP:$lan_ip"
            [ -n "$cert_domain" ] && san_list="DNS:$cert_domain,$san_list"
            
            local cn="${cert_domain:-$server_ip}"
            
            print_step "Generating Enterprise certificate..."
            print_info "SANs: $san_list"
            
            openssl req -x509 -nodes -days 3650 -newkey rsa:4096 \
                -keyout "$ssl_dir/betterdesk.key" \
                -out "$ssl_dir/betterdesk.crt" \
                -subj "/CN=$cn/O=BetterDesk Enterprise/C=PL" \
                -addext "subjectAltName=$san_list" 2>&1 || {
                openssl req -x509 -nodes -days 3650 -newkey rsa:4096 \
                    -keyout "$ssl_dir/betterdesk.key" \
                    -out "$ssl_dir/betterdesk.crt" \
                    -subj "/CN=$cn/O=BetterDesk Enterprise/C=PL" 2>&1
            }
            
            chmod 600 "$ssl_dir/betterdesk.key"
            chmod 644 "$ssl_dir/betterdesk.crt"
            
            configure_docker_ssl "$ssl_dir" enterprise
            
            print_success "Enterprise TLS configured successfully!"
            echo ""
            print_info "Certificate: $ssl_dir/betterdesk.crt"
            print_info "Valid: 10 years (RSA 4096-bit)"
            [ -n "$lan_ip" ] && [ "$lan_ip" != "$server_ip" ] && print_info "LAN IP: $lan_ip"
            echo ""
            print_warning "All connections now use TLS:"
            print_info "  • Panel HTTPS: :5443"
            print_info "  • Signal TLS: :21116"
            print_info "  • Relay TLS: :21117"
            print_info "  • API HTTPS: :21121"
            echo ""
            print_warning "For browsers/clients, you may need to import $ssl_dir/betterdesk.crt as trusted CA"
            ;;
        *)
            print_warning "Invalid option"
            press_enter
            return
            ;;
    esac
    
    echo ""
    if confirm "Restart Docker containers to apply SSL changes?"; then
        stop_containers
        start_containers
        print_success "Docker containers restarted with new SSL configuration"
    fi
    
    press_enter
}

# Helper function to configure SSL in docker-compose
configure_docker_ssl() {
    local ssl_dir="$1"
    local mode="${2:-standard}"  # standard, enterprise, disable
    
    if [ "$mode" = "disable" ]; then
        # Remove SSL configuration from docker-compose
        if [ -f "$COMPOSE_FILE" ]; then
            # Remove TLS flags from server service
            sed -i 's/ -tls-cert [^ ]*//g' "$COMPOSE_FILE"
            sed -i 's/ -tls-key [^ ]*//g' "$COMPOSE_FILE"
            sed -i 's/ -tls-signal//g' "$COMPOSE_FILE"
            sed -i 's/ -tls-relay//g' "$COMPOSE_FILE"
            sed -i 's/ -tls-api//g' "$COMPOSE_FILE"
            
            # Update console environment
            sed -i 's/HTTPS_ENABLED=true/HTTPS_ENABLED=false/' "$COMPOSE_FILE"
            sed -i '/SSL_CERT_PATH/d' "$COMPOSE_FILE"
            sed -i '/SSL_KEY_PATH/d' "$COMPOSE_FILE"
            sed -i '/ALLOW_SELF_SIGNED_CERTS/d' "$COMPOSE_FILE"
            sed -i '/ENTERPRISE_TLS/d' "$COMPOSE_FILE"
        fi
        return
    fi
    
    # For standard and enterprise modes, regenerate compose file with SSL settings
    # Store SSL configuration for compose file generation
    export SSL_ENABLED=true
    export SSL_DIR="$ssl_dir"
    
    if [ "$mode" = "enterprise" ]; then
        export ENTERPRISE_TLS=true
    else
        export ENTERPRISE_TLS=false
    fi
    
    # Regenerate docker-compose.yml with SSL settings
    create_compose_file
}

#===============================================================================
# Installer self-management
#===============================================================================

# Register the manager as a callable command (symlink keeps one copy in charge).
ensure_betterdesk_docker_command() {
    [ "$(id -u 2>/dev/null || printf 1)" = "0" ] || return 0
    local source="$SCRIPT_DIR/betterdesk-docker.sh"
    local link="/usr/local/bin/betterdesk-docker"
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
    print_success "Installed command: betterdesk-docker -> $source"
    return 0
}

docker_remote_branch_sha() {
    local sha=""
    if command -v git >/dev/null 2>&1; then
        sha=$(git ls-remote \
            "https://github.com/${UPDATE_GITHUB_OWNER}/${UPDATE_GITHUB_REPO}.git" \
            "refs/heads/${UPDATE_GITHUB_BRANCH}" 2>/dev/null | awk 'NR == 1 { print $1; exit }' || true)
    fi
    if ! [[ "$sha" =~ ^[0-9a-fA-F]{40}$ ]] && command -v curl >/dev/null 2>&1; then
        sha=$(curl -fsSL --connect-timeout 15 --max-time 30 \
            -H "Accept: application/vnd.github+json" \
            "https://api.github.com/repos/${UPDATE_GITHUB_OWNER}/${UPDATE_GITHUB_REPO}/commits?sha=${UPDATE_GITHUB_BRANCH}&per_page=1" \
            2>/dev/null | awk -F'"' '/"sha"[[:space:]]*:/ { print $4; exit }' || true)
    fi
    [[ "$sha" =~ ^[0-9a-fA-F]{40}$ ]] && printf '%s\n' "$sha"
}

do_self_update_docker() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ INSTALLER SELF-UPDATE (DOCKER) ══════════${NC}"
    echo ""
    if [ ! -f "$INSTALLER_LIB" ]; then
        print_error "scripts/installer-lib.sh is missing — cannot self-update"
        press_enter
        return 1
    fi
    read_update_github_branch_from_env
    local branch="${REQUESTED_BRANCH:-${UPDATE_GITHUB_BRANCH:-main}}"
    local self="$SCRIPT_DIR/betterdesk-docker.sh"
    local url sha_before sha_after ref
    print_info "Channel: $branch"

    sha_before=$(docker_remote_branch_sha || true)
    [ -n "$sha_before" ] && print_info "Remote commit: $sha_before"
    # Pin the download to the resolved commit so a branch move cannot switch
    # the file between the SHA check and the download.
    ref="${sha_before:-$branch}"
    url="https://raw.githubusercontent.com/${UPDATE_GITHUB_OWNER}/${UPDATE_GITHUB_REPO}/${ref}/betterdesk-docker.sh"
    print_info "Source: $url"
    if ! installer_self_update "$self" "$url" --branch "$branch" --expect-sha "$sha_before"; then
        print_error "Self-update failed; the current script was left in place"
        press_enter
        return 1
    fi
    sha_after=$(docker_remote_branch_sha || true)
    if [ -n "$sha_before" ] && [ -n "$sha_after" ] && [ "$sha_before" != "$sha_after" ]; then
        print_warning "Branch moved during download ($sha_before -> $sha_after); run self-update again"
        press_enter
        return 1
    fi
    if [ -n "$REQUESTED_BRANCH" ]; then
        write_update_github_branch_to_env "$REQUESTED_BRANCH" >/dev/null || true
    fi
    print_success "Installer updated ($branch)"
    if [ "${BETTERDESK_REEXECED:-}" = "1" ] || [ "$NONINTERACTIVE" = true ] || [ ! -t 0 ]; then
        return 0
    fi
    print_info "Reloading the updated manager..."
    sleep 1
    exec env BETTERDESK_REEXECED=1 bash "$self"
}

# Non-interactive GitHub update: same steps as the first item of the Update
# menu, minus the prompts.
update_docker_one_shot() {
    if is_image_deployment; then
        update_image_deployment
        return $?
    fi
    print_header
    echo -e "${WHITE}${BOLD}══════════ DOCKER UPDATE ══════════${NC}"
    echo ""
    detect_installation
    if [ "$INSTALL_STATUS" = "none" ]; then
        print_error "BetterDesk Docker is not installed!"
        return 1
    fi
    read_update_github_branch_from_env
    print_info "Channel: $UPDATE_GITHUB_BRANCH"
    print_info "Creating backup before update..."
    do_backup_silent
    if ! update_docker_from_github; then
        print_error "GitHub download failed"
        return 1
    fi
    preserve_compose_database_config
    create_compose_file
    stop_containers
    build_images
    start_containers
    sync_console_update_tracking_in_container "${LAST_UPDATE_REMOTE_SHA:-}"
    print_success "Docker update completed!"
    return 0
}

#===============================================================================
# Main Menu
#===============================================================================

#===============================================================================
# Read-only status and local diagnostics bundle
#===============================================================================

docker_compose_available() {
    docker compose version >/dev/null 2>&1 || docker-compose --version >/dev/null 2>&1
}

docker_running_containers() {
    local cmd="${COMPOSE_CMD:-docker compose}" count
    [ -f "$COMPOSE_FILE" ] || { printf '0'; return 0; }
    count=$($cmd -f "$COMPOSE_FILE" ps --status running -q 2>/dev/null | grep -c . || true)
    printf '%s' "${count:-0}"
}

docker_status_report() {
    local want_json="${1:-false}"
    auto_detect_docker_paths >/dev/null 2>&1 || true
    detect_installation >/dev/null 2>&1 || true
    read_update_github_branch_from_env >/dev/null 2>&1 || true
    if [ -z "${COMPOSE_CMD:-}" ] && docker_compose_available; then
        docker compose version >/dev/null 2>&1 && COMPOSE_CMD="docker compose" || COMPOSE_CMD="docker-compose"
    fi

    local docker_ok=false compose_ok=false compose_file_state compose_db containers branch
    docker info >/dev/null 2>&1 && docker_ok=true
    docker_compose_available && compose_ok=true
    [ -f "$COMPOSE_FILE" ] && compose_file_state="$COMPOSE_FILE" || compose_file_state="missing"
    if [ -f "$COMPOSE_FILE" ] && grep -qE '^\s*-\s*DB_TYPE=postgresql|^\s*POSTGRES_USER:' "$COMPOSE_FILE" 2>/dev/null; then
        compose_db="postgresql"
    else
        compose_db="sqlite"
    fi
    containers=$(docker_running_containers)
    branch="${UPDATE_GITHUB_BRANCH:-main}"

    local -a problems=()
    [ "$INSTALL_STATUS" = "none" ] && problems+=("installation is none")
    [ "$INSTALL_STATUS" = "partial" ] && problems+=("installation is partial")
    [ "$docker_ok" = false ] && problems+=("docker is not available")
    [ "$compose_ok" = false ] && problems+=("docker compose is not available")
    [ "$compose_file_state" = "missing" ] && problems+=("compose file is missing")
    [ -d "$DATA_DIR" ] || problems+=("data directory is missing")
    if [ "$INSTALL_STATUS" = "complete" ] && [ "${containers:-0}" = "0" ]; then
        problems+=("no containers are running")
    fi

    if [ "$want_json" = true ]; then
        local cluster_enabled=false cluster_instance_id cluster_instance_name cluster_role cluster_status cluster_leader cluster_online=0 cluster_total=0 cluster_pending=0 cluster_revoked=0
        if [ -f "$(docker_cluster_env_file)" ] || docker exec "$(docker_cluster_container)" printenv CLUSTER_ENABLED 2>/dev/null | grep -qiE '^(y|yes|1|true|on)$'; then
            cluster_enabled=true
            local cjson=""
            cjson=$(docker_cluster_cli true -cluster-status 2>/dev/null) || true
            if [ -n "$cjson" ]; then
                cluster_total=$(docker_cluster_json_get "$cjson" total)
                cluster_online=$(docker_cluster_json_get "$cjson" online)
                cluster_pending=$(docker_cluster_json_get "$cjson" pending)
                cluster_revoked=$(docker_cluster_json_get "$cjson" revoked)
                cluster_leader=$(docker_cluster_json_get "$cjson" leader_instance_id)
                cluster_role=$(docker_cluster_json_get "$cjson" this_instance.role)
                cluster_status=$(docker_cluster_json_get "$cjson" this_instance.effective_status)
                cluster_instance_id=$(docker_cluster_json_get "$cjson" this_instance.id)
                cluster_instance_name=$(docker_cluster_json_get "$cjson" this_instance.name)
            fi
        fi
        local -a args=(
            "manager=betterdesk-docker.sh"
            "version=$VERSION"
            "branch=$branch"
            "install_status=$INSTALL_STATUS"
            "docker=$docker_ok"
            "compose=$compose_ok"
            "compose_file=$compose_file_state"
            "containers_running=$containers"
            "database=$compose_db"
            "data_dir=$DATA_DIR"
            "cluster_enabled=$cluster_enabled"
            "instance_id=${cluster_instance_id:-}"
            "instance_name=${cluster_instance_name:-}"
            "instance_role=${cluster_role:-}"
            "instance_status=${cluster_status:-}"
            "leader=${cluster_leader:-}"
            "instances_online=${cluster_online:-0}"
            "instances_total=${cluster_total:-0}"
            "pending_instances=${cluster_pending:-0}"
            "revoked_instances=${cluster_revoked:-0}"
        )
        local p
        for p in "${problems[@]}"; do args+=("problem.$p"); done
        installer_status_json "${args[@]}"
        return 0
    fi

    if [ "${#problems[@]}" -eq 0 ]; then
        print_success "Docker deployment is healthy"
    else
        print_warning "Problems detected:"
        local p
        for p in "${problems[@]}"; do echo "  - $p"; done
    fi
    echo ""
    echo -e "${WHITE}${BOLD}═══ Docker status ═══${NC}"
    echo "  Manager:          betterdesk-docker.sh v${VERSION}"
    echo "  Branch:           $branch"
    echo "  Installation:     $INSTALL_STATUS"
    echo "  Docker:           $docker_ok"
    echo "  Docker Compose:   $compose_ok (${COMPOSE_CMD:-unavailable})"
    echo "  Compose file:     $compose_file_state"
    echo "  Containers:       $containers running"
    echo "  Database:         $compose_db"
    echo "  Data directory:   $DATA_DIR"
    return 0
}

docker_diag_file() {
    local file="$1"
    shift
    if declare -F redact_stream >/dev/null 2>&1; then
        { "$@" 2>&1 || true; } | redact_stream > "$file" 2>/dev/null || true
    else
        { "$@" 2>&1 || true; } > "$file" 2>/dev/null || true
    fi
}

create_docker_diagnostics_bundle() {
    local out_dir="${DIAG_OUT:-}"
    auto_detect_docker_paths >/dev/null 2>&1 || true
    detect_installation >/dev/null 2>&1 || true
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

    local work archive ts cmd
    work=$(mktemp -d "${TMPDIR:-/tmp}/betterdesk-diag.XXXXXX") || return 1
    ts=$(date +%Y%m%d-%H%M%S)
    archive="$out_dir/betterdesk-docker-diagnostics-$ts.tar.gz"
    cmd="${COMPOSE_CMD:-docker compose}"

    {
        echo "BetterDesk Docker diagnostics bundle"
        echo "Created: $(date -u '+%Y-%m-%dT%H:%M:%SZ')"
        echo ""
        echo "This archive is created locally and is not uploaded anywhere."
        echo "Review it before attaching it to a GitHub issue; secrets are"
        echo "redacted by pattern, not by proof."
    } > "$work/README.txt"

    docker_status_report true > "$work/status.json"

    docker_diag_file "$work/system.txt" bash -c '
        date -u
        uname -a
        ([ -f /etc/os-release ] && cat /etc/os-release) 2>/dev/null
        for tool in docker tar curl git; do
            command -v "$tool" >/dev/null 2>&1 && printf "%s: %s\n" "$tool" "$(command -v "$tool")"
        done
        (docker version) 2>/dev/null
        (docker compose version || docker-compose --version) 2>/dev/null
        df -h "'"$DATA_DIR"'" 2>/dev/null
    '

    docker_diag_file "$work/paths.txt" bash -c '
        echo "=== '"$DATA_DIR"' ==="
        ls -la "'"$DATA_DIR"'" 2>&1 | head -n 60
        echo "=== '"$COMPOSE_FILE"' ==="
        ls -la "'"$COMPOSE_FILE"'" 2>&1
        cat "'"$DATA_DIR"'/.update_sha" 2>/dev/null
    '

    docker_diag_file "$work/containers.txt" bash -c '
        docker ps -a --format "table {{.Names}}\t{{.Image}}\t{{.Status}}" 2>&1
        echo "=== images ==="
        docker images 2>&1 | grep -E "betterdesk|ghcr.io/unitronix" || true
        echo "=== compose ps ==="
        '"$cmd"' -f "'"$COMPOSE_FILE"'" ps 2>&1 || true
    '

    if [ -f "$COMPOSE_FILE" ]; then
        docker_diag_file "$work/compose.txt" cat "$COMPOSE_FILE"
    fi
    if [ -d "$DATA_DIR" ]; then
        local env_file
        for env_file in "$DATA_DIR"/*.env; do
            [ -f "$env_file" ] || continue
            { echo "=== $env_file ==="; redact_stream "$env_file" 2>/dev/null || cat "$env_file"; } >> "$work/env.txt"
        done
    fi

    docker_diag_file "$work/cluster.txt" docker_cluster_collect_diagnostics

    docker_diag_file "$work/logs.txt" bash -c '
        '"$cmd"' -f "'"$COMPOSE_FILE"'" logs --tail=200 --no-color 2>&1 || docker logs --tail 200 "${AIO_CONTAINER:-betterdesk}" 2>&1 || true
    '

    docker_diag_file "$work/versions.txt" bash -c '
        cat "'"$SCRIPT_DIR"'/web-nodejs/VERSION" "'"$SCRIPT_DIR"'/VERSION" 2>/dev/null
        cat "'"$DATA_DIR"'/.update_sha" 2>/dev/null
        cat "'"$SCRIPT_DIR"'/betterdesk-docker.sh.update-meta" 2>/dev/null
    '

    if ! tar -czf "$(posix_host_path "$archive")" -C "$(posix_host_path "$work")" . 2>/dev/null; then
        safe_rm_tree "$work" 2>/dev/null || rm -rf "$work" 2>/dev/null || true
        print_error "Failed to create $archive"
        return 1
    fi
    chmod 600 "$archive" 2>/dev/null || true
    safe_rm_tree "$work" 2>/dev/null || rm -rf "$work" 2>/dev/null || true
    printf '%s\n' "$archive"
    return 0
}

do_diagnostics_bundle() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ DIAGNOSTICS BUNDLE (Docker) ══════════${NC}"
    echo ""
    print_info "Collecting a local archive with status, container state and redacted configuration."
    echo ""

    local archive rc
    archive=$(create_docker_diagnostics_bundle)
    rc=$?
    if [ "$rc" -ne 0 ]; then
        print_error "Could not create the diagnostics bundle (exit $rc)."
        press_enter
        return "$rc"
    fi
    print_success "Diagnostics bundle: $archive"
    print_info "The archive was created locally and never uploaded automatically."
    print_info "Review it before attaching it to a GitHub issue."
    press_enter
}

#===============================================================================
# Cluster management (Docker, shared PostgreSQL)
#===============================================================================

docker_cluster_container() {
    local name
    for name in "$SERVER_CONTAINER" "$AIO_CONTAINER"; do
        if docker ps --format '{{.Names}}' 2>/dev/null | grep -qx "$name"; then
            printf '%s' "$name"
            return 0
        fi
    done
    return 0
}

docker_cluster_env_file() {
    printf '%s/cluster.env' "${DATA_DIR:-/opt/betterdesk-data}"
}

docker_cluster_ensure_master_key() {
    local container="$1" master env_key
    master=$(docker exec "$container" sh -c 'cat /opt/rustdesk/master.key 2>/dev/null || true' 2>/dev/null | tr -d '\r\n')
    if [ -n "$master" ]; then
        export BETTERDESK_MASTER_KEY="$master"
        return 0
    fi
    env_key=$(docker exec "$container" printenv BETTERDESK_MASTER_KEY 2>/dev/null | tr -d '\r\n' || true)
    if [ -n "$env_key" ]; then
        export BETTERDESK_MASTER_KEY="$env_key"
        return 0
    fi
    local key
    key=$(openssl rand -base64 32 2>/dev/null | tr -d '\r\n' || true)
    if [ -z "$key" ]; then key=$(head -c 32 /dev/urandom | base64 | tr -d '\r\n'); fi
    printf '%s\n' "$key" | docker exec -i -u root "$container" sh -c 'mkdir -p /opt/rustdesk && umask 077 && cat > /opt/rustdesk/master.key && chown betterdesk:betterdesk /opt/rustdesk/master.key 2>/dev/null || true && chmod 600 /opt/rustdesk/master.key' || return 1
    export BETTERDESK_MASTER_KEY="$key"
    print_info "Generated cluster master key inside container volume /opt/rustdesk/master.key"
}

docker_cluster_json_get() {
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
  console.log(cur === null || cur === undefined ? "" : String(cur));
} catch (_) { process.exit(1); }
' "$path" 2>/dev/null && return 0
    fi
    local field="${path##*.}"
    printf '%s' "$json" | sed -n "s/.*\"${field}\":\"\([^\"]*\)\".*/\1/p" | head -n 1
}

docker_cluster_print_result() {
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
  console.log(`Instances: ${r.total} total, ${r.online} online, ${r.offline} offline, ${r.pending} pending, ${r.revoked} revoked`);
  for (const i of r.instances) console.log(`- ${i.id} (${i.name || "-"})${i.is_self ? " *" : ""} role=${i.role} status=${i.status} effective=${i.effective_status || ""}`);
  return;
}
if (Array.isArray(r.entries)) {
  if (!r.entries.length) { console.log("No cluster audit entries."); return; }
  for (const e of r.entries) console.log(`${e.occurred_at} ${e.action} by ${e.actor} target=${e.target_instance_id || "-"} outcome=${e.outcome}`);
  return;
}
if (r.token) { console.log("Join token (shown once):"); console.log(r.token); console.log("Expires: " + (r.expires_at || "")); return; }
if (Array.isArray(r.issues)) {
  console.log(`Cluster verify: ${r.ok ? "OK" : "FAILED"} (${r.issues.length} issue(s))`);
  for (const i of r.issues) console.log(`- [${i.severity}] ${i.code}: ${i.message}`);
  return;
}
if (r.summary) { console.log(r.summary); return; }
if (r.action) { console.log([r.action, r.instance_id, r.name, r.status, r.message].filter(Boolean).join(" | ")); return; }
console.log(raw);
' 2>/dev/null || printf '%s\n' "$raw"
    else
        printf '%s\n' "$raw"
    fi
}

# Run the Go cluster CLI inside the running BetterDesk server container.
docker_cluster_cli() {
    local json_mode="$1"
    shift
    local container
    container=$(docker_cluster_container)
    if [ -z "$container" ]; then
        print_error "No running BetterDesk server container found (expected $SERVER_CONTAINER or $AIO_CONTAINER)"
        return 1
    fi
    local -a exec_args=(docker exec -i -e CLUSTER_ENABLED=Y)
    if [ -n "$CLUSTER_PG_URI" ]; then
        export DB_URL="$CLUSTER_PG_URI"
        exec_args+=(-e DB_URL="$CLUSTER_PG_URI")
    fi
    if [ -n "$CLUSTER_INSTANCE_ID" ]; then exec_args+=(-e INSTANCE_ID="$CLUSTER_INSTANCE_ID"); fi
    if [ -n "$CLUSTER_INSTANCE_NAME" ]; then exec_args+=(-e INSTANCE_NAME="$CLUSTER_INSTANCE_NAME"); fi
    if [ -n "$CLUSTER_ADVERTISE_URL" ]; then exec_args+=(-e CLUSTER_ADVERTISE_URL="$CLUSTER_ADVERTISE_URL"); fi
    if [ -n "$CLUSTER_JOIN_TOKEN" ]; then
        export CLUSTER_JOIN_TOKEN
        exec_args+=(-e CLUSTER_JOIN_TOKEN)
    fi
    if [ -n "${BETTERDESK_MASTER_KEY:-}" ]; then
        export BETTERDESK_MASTER_KEY
        exec_args+=(-e BETTERDESK_MASTER_KEY)
    fi
    local -a cmd=(/usr/local/bin/betterdesk-server -key-file /opt/rustdesk/id_ed25519 -cluster-actor "${CLUSTER_ACTOR:-cli}")
    [ "$json_mode" = true ] && cmd+=(-json)
    [ -n "$CLUSTER_INSTANCE_ID" ] && cmd+=(-instance-id "$CLUSTER_INSTANCE_ID")
    [ -n "$CLUSTER_INSTANCE_NAME" ] && cmd+=(-instance-name "$CLUSTER_INSTANCE_NAME")
    if [ -n "$CLUSTER_ADVERTISE_URL" ]; then cmd+=(-cluster-advertise-url "$CLUSTER_ADVERTISE_URL"); fi
    cmd+=("$@")
    "${exec_args[@]}" "$container" "${cmd[@]}"
}

docker_cluster_persist_env() {
    local file
    file=$(docker_cluster_env_file)
    mkdir -p "$(dirname "$file")" 2>/dev/null || true
    (umask 077; {
        [ -n "$CLUSTER_PG_URI" ] && printf 'DB_URL=%s\n' "$CLUSTER_PG_URI"
        [ -n "$CLUSTER_INSTANCE_ID" ] && printf 'INSTANCE_ID=%s\n' "$CLUSTER_INSTANCE_ID"
        [ -n "$CLUSTER_INSTANCE_NAME" ] && printf 'INSTANCE_NAME=%s\n' "$CLUSTER_INSTANCE_NAME"
        [ -n "$CLUSTER_ADVERTISE_URL" ] && printf 'CLUSTER_ADVERTISE_URL=%s\n' "$CLUSTER_ADVERTISE_URL"
        printf 'CLUSTER_ENABLED=Y\n'
    } > "$file")
    chmod 600 "$file" 2>/dev/null || true
    # Also mirror the cluster settings into compose when the standard layout is used.
    if [ -f "$COMPOSE_FILE" ] && [ -n "$CLUSTER_PG_URI" ]; then
        local tmp="${COMPOSE_FILE}.cluster.$$"
        awk -v uri="$CLUSTER_PG_URI" -v iid="$CLUSTER_INSTANCE_ID" -v iname="$CLUSTER_INSTANCE_NAME" -v adv="$CLUSTER_ADVERTISE_URL" '
            /^[[:space:]]*- DB_URL=/ { print "            - DB_URL=" uri; next }
            /^[[:space:]]*- DATABASE_URL=/ { print "            - DATABASE_URL=" uri; next }
            /^[[:space:]]*- DB_TYPE=/ {
                print "            - DB_TYPE=postgres"
                print "            - CLUSTER_ENABLED=Y"
                if (iid != "") print "            - INSTANCE_ID=" iid
                if (iname != "") print "            - INSTANCE_NAME=" iname
                if (adv != "") print "            - CLUSTER_ADVERTISE_URL=" adv
                next
            }
            { print }
        ' "$COMPOSE_FILE" > "$tmp" && mv "$tmp" "$COMPOSE_FILE" || rm -f "$tmp"
        chmod 600 "$COMPOSE_FILE" 2>/dev/null || true
    fi
}

docker_cluster_backup_before_join() {
    local dir="${BACKUP_DIR:-/opt/betterdesk-backups}"
    mkdir -p "$dir" 2>/dev/null || return 1
    chmod 700 "$dir" 2>/dev/null || true
    local archive="$dir/docker-cluster-prejoin-$(date +%Y%m%d-%H%M%S).tar.gz"
    local -a items=()
    [ -f "$COMPOSE_FILE" ] && items+=("$COMPOSE_FILE")
    [ -d "$DATA_DIR" ] && items+=("$DATA_DIR")
    [ "${#items[@]}" -eq 0 ] && return 0
    if ! tar -czf "$archive" "${items[@]}" >/dev/null 2>&1; then
        print_error "Could not create Docker pre-join backup at $archive"
        return 1
    fi
    chmod 600 "$archive" 2>/dev/null || true
    print_info "Pre-join backup: $archive"
}

docker_cluster_collect_diagnostics() {
    local container
    container=$(docker_cluster_container)
    if [ -z "$container" ]; then
        echo "No running BetterDesk server container found"
        return 0
    fi
    echo "=== cluster status ==="
    docker_cluster_cli true -cluster-status 2>&1 || true
    echo ""
    echo "=== cluster verify ==="
    docker_cluster_cli true -cluster-verify 2>&1 || true
    echo ""
    echo "=== cluster audit (last 50) ==="
    docker_cluster_cli true -cluster-audit -cluster-audit-limit 50 2>&1 || true
}

docker_cluster_issue_token() {
    local ttl="${CLUSTER_TOKEN_TTL:-1800}" out rc=0
    out=$(docker_cluster_cli true -cluster-join-token -cluster-token-ttl "$ttl") || rc=$?
    [ "$rc" -eq 0 ] || { docker_cluster_print_result "$out"; return "$rc"; }
    DOCKER_CLUSTER_LAST_JSON="$out"
    docker_cluster_print_result "$out"
}

do_docker_cluster_init() {
    print_step "Initializing BetterDesk cluster (PostgreSQL)"
    local uri="$CLUSTER_PG_URI"
    if [ -z "$uri" ]; then uri=$(docker_cluster_current_db_url); fi
    case "$uri" in
        postgres://*|postgresql://*) ;;
        *)
            print_error "Cluster mode requires PostgreSQL; use --cluster-init --pg-uri postgres://..."
            return 1
            ;;
    esac
    CLUSTER_PG_URI="$uri"
    local container; container=$(docker_cluster_container)
    [ -n "$container" ] || { print_error "No running BetterDesk server container found"; return 1; }
    docker_cluster_ensure_master_key "$container" || return 1
    local out rc=0
    out=$(docker_cluster_cli true -cluster-init) || rc=$?
    if [ "$rc" -ne 0 ]; then docker_cluster_print_result "$out"; return "$rc"; fi
    CLUSTER_INSTANCE_ID=$(docker_cluster_json_get "$out" instance_id)
    CLUSTER_INSTANCE_NAME=$(docker_cluster_json_get "$out" name)
    docker_cluster_persist_env
    docker_cluster_print_result "$out"
    print_success "Cluster initialized; this container is the primary configuration authority"
    print_info "Recreate the stack to persist environment: ${COMPOSE_CMD:-docker compose} -f $COMPOSE_FILE up -d"
}

do_docker_cluster_join() {
    print_step "Joining BetterDesk cluster"
    local uri="$CLUSTER_PG_URI"
    [ -n "$uri" ] || uri="$POSTGRESQL_URI"
    if [ -z "$uri" ]; then uri=$(docker_cluster_current_db_url); fi
    if [ "$uri" = "sqlite" ] || [ "$uri" = "" ]; then
        if [ "$NONINTERACTIVE" != true ]; then
            read -r -p "Shared PostgreSQL URI (postgres://...): " uri
        fi
    fi
    case "$uri" in
        postgres://*|postgresql://*) ;;
        *) print_error "Cluster join requires the shared PostgreSQL URI (--cluster-join postgres://...)"; return 1 ;;
    esac
    CLUSTER_PG_URI="$uri"
    local token="${CLUSTER_JOIN_TOKEN:-}"
    if [ -z "$token" ] && [ "$NONINTERACTIVE" != true ]; then
        read -r -p "One-time join token (issued on the primary): " token
    fi
    if [ -z "$token" ]; then print_error "A join token is required (--join-token)"; return 1; fi
    CLUSTER_JOIN_TOKEN="$token"
    local container; container=$(docker_cluster_container)
    if [ -n "$container" ]; then
        docker_cluster_ensure_master_key "$container" || return 1
    fi
    docker_cluster_backup_before_join || return 1
    local out rc=0
    out=$(docker_cluster_cli true -cluster-join) || rc=$?
    if [ "$rc" -ne 0 ]; then docker_cluster_print_result "$out"; return "$rc"; fi
    local id name status
    id=$(docker_cluster_json_get "$out" instance_id)
    name=$(docker_cluster_json_get "$out" name)
    status=$(docker_cluster_json_get "$out" status)
    [ -n "$id" ] && CLUSTER_INSTANCE_ID="$id"
    [ -n "$name" ] && CLUSTER_INSTANCE_NAME="$name"
    docker_cluster_persist_env
    docker_cluster_print_result "$out"
    if [ "$status" = "active" ]; then
        print_info "Restart the container so cluster identity is materialized: ${COMPOSE_CMD:-docker compose} -f $COMPOSE_FILE restart"
    else
        print_info "Approve the pending instance on the primary, then recreate/restart the container"
    fi
}

docker_cluster_current_db_url() {
    local container
    container=$(docker_cluster_container)
    if [ -z "$container" ]; then
        if [ -f "$COMPOSE_FILE" ]; then
            grep -qE '^\s*-\s*DB_TYPE=postgresql|^\s*POSTGRES_USER:' "$COMPOSE_FILE" 2>/dev/null && {
                sed -n 's/^[[:space:]]*-[[:space:]]*DB_URL=//p' "$COMPOSE_FILE" | head -n 1
                return 0
            }
        fi
        printf 'sqlite'
        return 0
    fi
    local url
    url=$(docker exec "$container" printenv DB_URL 2>/dev/null | tr -d '\r\n' || true)
    [ -n "$url" ] || url=$(docker exec "$container" printenv DATABASE_URL 2>/dev/null | tr -d '\r\n' || true)
    [ -n "$url" ] || url="sqlite"
    printf '%s' "$url"
}

docker_cluster_mutation() {
    local desc="$1"; shift
    local out rc=0
    out=$(docker_cluster_cli true "$@") || rc=$?
    if [ "$rc" -ne 0 ]; then docker_cluster_print_result "$out"; return "$rc"; fi
    if [ "$STATUS_JSON" = true ]; then printf '%s\n' "$out"; else docker_cluster_print_result "$out"; print_success "$desc"; fi
}

do_docker_cluster_add_instance() {
    print_step "Add another BetterDesk Docker instance on this host"
    local container existing_image network slug name offset
    container=$(docker_cluster_container)
    if [ -z "$container" ]; then
        print_error "Start the existing BetterDesk container first so the image, network and credentials are available"
        return 1
    fi
    existing_image=$(docker inspect -f '{{.Config.Image}}' "$container" 2>/dev/null || true)
    network=$(docker inspect -f '{{range $k,$v := .NetworkSettings.Networks}}{{$k}}{{end}}' "$container" 2>/dev/null || true)
    [ -n "$existing_image" ] || { print_error "Could not determine container image"; return 1; }
    read -r -p "New instance name/id (letters, digits, . _ -): " slug
    [ -n "$slug" ] || return 0
    slug=$(printf '%s' "$slug" | tr -c 'A-Za-z0-9._-' '_')
    read -r -p "Display name [$slug]: " name
    name=${name:-$slug}
    read -r -p "Port offset (default 100): " offset
    offset=${offset:-100}
    case "$offset" in (*[!0-9]*|'') print_error "Port offset must be numeric"; return 1;; esac
    if [ "$offset" -lt 10 ] || [ "$offset" -gt 5000 ]; then print_error "Port offset must be between 10 and 5000"; return 1; fi
    local uri="$CLUSTER_PG_URI"
    [ -n "$uri" ] || uri=$(docker_cluster_current_db_url)
    case "$uri" in postgres://*|postgresql://*) ;; *) print_error "Shared PostgreSQL DB_URL is required for a cluster instance"; return 1 ;; esac
    local key_volume="betterdesk-${slug}_keys" data_volume="betterdesk-${slug}_data"
    local compose_dir; compose_dir=$(dirname "$COMPOSE_FILE")
    local new_compose="$compose_dir/docker-compose.cluster-${slug}.yml"
    local api_port=$((21114 + offset)) signal_port=$((21116 + offset)) relay_port=$((21117 + offset)) console_port=$((5000 + offset + 1000))
    cat > "$new_compose" <<EOF
# Additional BetterDesk cluster instance generated by betterdesk-docker.sh
# Shared database: external PostgreSQL (URI in .env.cluster-${slug}; keep it 0600).
services:
  betterdesk-${slug}:
    container_name: betterdesk-${slug}
    image: ${existing_image}
    pull_policy: never
    env_file:
      - .env.cluster-${slug}
    ports:
      - "127.0.0.1:${console_port}:5000"
      - "${signal_port}:21116"
      - "${signal_port}:21116/udp"
      - "${relay_port}:21117"
      - "${api_port}:${api_port}"
    security_opt:
      - no-new-privileges:true
    volumes:
      - ${key_volume}:/opt/rustdesk
      - ${data_volume}:/app/data
    restart: unless-stopped
volumes:
  ${key_volume}:
  ${data_volume}:
EOF
    local secret_file="$compose_dir/.env.cluster-${slug}"
    docker_cluster_ensure_master_key "$container" || return 1
    (
        umask 077
        cat > "$secret_file" <<EOF
DB_URL=${uri}
DB_TYPE=postgres
CLUSTER_ENABLED=Y
INSTANCE_ID=${slug}
INSTANCE_NAME=${name}
CLUSTER_ADVERTISE_URL=${CLUSTER_ADVERTISE_URL:-http://127.0.0.1:${api_port}}
API_PORT=${api_port}
SIGNAL_PORT=${signal_port}
RELAY_PORT=${relay_port}
BETTERDESK_MASTER_KEY=${BETTERDESK_MASTER_KEY:-}
CDAP_ENABLED=N
HELPDESK_CLIENT_ENABLED=false
EOF
    )
    chmod 600 "$secret_file" 2>/dev/null || true
    if command -v docker >/dev/null 2>&1; then
        ${COMPOSE_CMD:-docker compose} -f "$new_compose" --env-file "$secret_file" config --quiet 2>/dev/null || print_warning "Could not validate $new_compose (compose v2 may require env_file paths relative to the compose directory)"
    fi
    local token_json token rc=0
    token_json=$(docker_cluster_cli true -cluster-join-token -cluster-token-ttl 1800) || rc=$?
    if [ "$rc" -ne 0 ]; then docker_cluster_print_result "$token_json"; return "$rc"; fi
    token=$(docker_cluster_json_get "$token_json" token)
    if [ -z "$token" ]; then print_error "Could not issue a join token from the primary"; return 1; fi
    local -a run_args=(docker run --rm --entrypoint /usr/local/bin/betterdesk-server
        -e "DB_URL=${uri}" -e "CLUSTER_ENABLED=Y" -e "CLUSTER_JOIN_TOKEN=${token}"
        -e "INSTANCE_ID=${slug}" -e "INSTANCE_NAME=${name}"
        -e "CLUSTER_ADVERTISE_URL=${CLUSTER_ADVERTISE_URL:-http://127.0.0.1:${api_port}}"
        -e "BETTERDESK_MASTER_KEY=${BETTERDESK_MASTER_KEY:-}"
        -v "${key_volume}:/opt/rustdesk")
    if [ -n "$network" ] && [ "$network" != "<no value>" ]; then run_args+=(--network "$network"); fi
    run_args+=("$existing_image" -mode all -key-file /opt/rustdesk/id_ed25519 -cluster-join)
    local out run_rc=0
    out=$("${run_args[@]}" 2>&1) || run_rc=$?
    if [ "$run_rc" -ne 0 ]; then
        print_error "Join container failed: $out"
        return "$run_rc"
    fi
    print_success "Instance $slug registered as pending"
    print_info "Compose file: $new_compose"
    print_info "Approve it: $0 --cluster-approve $slug"
    print_info "Start it: ${COMPOSE_CMD:-docker compose} -f $new_compose up -d"
}

do_docker_cluster_action() {
    case "$CLUSTER_ACTION" in
        init) do_docker_cluster_init ;;
        join) do_docker_cluster_join ;;
        join-token) docker_cluster_issue_token ;;
        status) docker_cluster_cli "$STATUS_JSON" -cluster-status || return 1 ;;
        verify)
            local out rc=0
            out=$(docker_cluster_cli true -cluster-verify) || rc=$?
            docker_cluster_print_result "$out"
            return "$rc"
            ;;
        pending)
            local out rc=0
            out=$(docker_cluster_cli true -cluster-pending) || rc=$?
            docker_cluster_print_result "$out"
            return "$rc"
            ;;
        audit)
            local out rc=0
            out=$(docker_cluster_cli true -cluster-audit -cluster-audit-limit "${CLUSTER_AUDIT_LIMIT:-100}") || rc=$?
            docker_cluster_print_result "$out"
            return "$rc"
            ;;
        repair) docker_cluster_mutation "Cluster repair ($CLUSTER_KIND) applied" -cluster-repair "$CLUSTER_KIND" ;;
        set-name)
            local target="${CLUSTER_INSTANCE_ID:-$CLUSTER_TARGET}"
            if [ -z "$target" ]; then target=$(docker exec "$(docker_cluster_container)" printenv INSTANCE_ID 2>/dev/null | tr -d '\r\n' || true); fi
            if [ -z "$target" ] || [ -z "$CLUSTER_INSTANCE_NAME" ]; then print_error "--cluster-set-name requires <name> and a known instance id"; return 1; fi
            docker_cluster_mutation "Instance renamed" -cluster-set-name "$target" "$CLUSTER_INSTANCE_NAME"
            ;;
        approve) docker_cluster_mutation "Instance $CLUSTER_TARGET approved" -cluster-approve "$CLUSTER_TARGET" ;;
        reject) docker_cluster_mutation "Instance $CLUSTER_TARGET rejected" -cluster-reject "$CLUSTER_TARGET" ;;
        revoke)
            if [ -z "$CLUSTER_REASON" ] && [ "$NONINTERACTIVE" != true ]; then read -r -p "Revocation reason: " CLUSTER_REASON; fi
            [ -n "$CLUSTER_REASON" ] || { print_error "Revocation requires --reason"; return 1; }
            if [ "$NONINTERACTIVE" != true ] && ! confirm "Revoke instance $CLUSTER_TARGET and destroy its cluster credentials?"; then return 0; fi
            local -a rargs=(-cluster-revoke "$CLUSTER_TARGET" -cluster-reason "$CLUSTER_REASON")
            [ "$CLUSTER_ROTATE_CREDENTIALS" = true ] && rargs+=(-rotate-credentials)
            docker_cluster_mutation "Instance $CLUSTER_TARGET revoked" "${rargs[@]}"
            ;;
        promote) docker_cluster_mutation "Instance $CLUSTER_TARGET promoted to primary" -cluster-promote "$CLUSTER_TARGET" ;;
        set-role) docker_cluster_mutation "Instance role updated" -cluster-set-role "$CLUSTER_TARGET" "$CLUSTER_ROLE" ;;
        set-capability) docker_cluster_mutation "Instance capability updated" -cluster-set-capability "$CLUSTER_TARGET" "$CLUSTER_CAPABILITY" "$CLUSTER_CAPABILITY_STATE" ;;
        forget)
            local -a fargs=(-cluster-forget "$CLUSTER_TARGET")
            [ "$CLUSTER_FORCE" = true ] && fargs+=(-force)
            docker_cluster_mutation "Instance $CLUSTER_TARGET forgotten" "${fargs[@]}"
            ;;
        add-instance) do_docker_cluster_add_instance ;;
        *) print_error "Unknown cluster action: $CLUSTER_ACTION"; return 1 ;;
    esac
}

repair_docker_cluster() {
    print_step "Cluster verify / repair (Docker)"
    local kind
    read -r -p "Kind (verify, identity, permissions, pending, leases, peers, config): " kind
    [ -n "$kind" ] || return 0
    if [ "$kind" = "verify" ]; then
        local out rc=0; out=$(docker_cluster_cli true -cluster-verify) || rc=$?; docker_cluster_print_result "$out"; return "$rc"
    fi
    case "$kind" in
        identity|permissions|pending|leases|peers|config)
            docker_cluster_mutation "Cluster repair ($kind) applied" -cluster-repair "$kind"
            ;;
        *) print_error "Unknown cluster repair kind: $kind"; return 1 ;;
    esac
}

do_docker_cluster_menu() {
    print_header
    echo -e "${WHITE}${BOLD}══════════ CLUSTER MANAGEMENT (Docker) ══════════${NC}"
    echo ""
    echo "  1. Cluster status"
    echo "  2. Initialize cluster (primary)"
    echo "  3. Join existing cluster (pending)"
    echo "  4. Issue join token"
    echo "  5. Pending requests"
    echo "  6. Approve pending instance"
    echo "  7. Reject pending instance"
    echo "  8. Rename instance"
    echo "  9. Promote / set role"
    echo " 10. Capabilities"
    echo " 11. Revoke instance"
    echo " 12. Forget instance"
    echo " 13. Verify cluster"
    echo " 14. Repair cluster"
    echo " 15. Audit trail"
    echo " 16. Add instance compose"
    echo "  0. Back"
    echo ""
    read -r -p "Select cluster option: " pick
    case "$pick" in
        1) do_docker_cluster_action status ;;
        2) do_docker_cluster_init ;;
        3) do_docker_cluster_join ;;
        4) docker_cluster_issue_token ;;
        5) do_docker_cluster_action pending ;;
        6) read -r -p "Pending instance id to approve: " CLUSTER_TARGET; [ -n "$CLUSTER_TARGET" ] && do_docker_cluster_action approve ;;
        7) read -r -p "Pending instance id to reject: " CLUSTER_TARGET; [ -n "$CLUSTER_TARGET" ] && do_docker_cluster_action reject ;;
        8) read -r -p "Instance id: " CLUSTER_TARGET; CLUSTER_INSTANCE_ID="$CLUSTER_TARGET"; read -r -p "New name: " CLUSTER_INSTANCE_NAME; do_docker_cluster_action set-name ;;
        9) read -r -p "Instance id: " CLUSTER_TARGET; read -r -p "Role (primary/member): " CLUSTER_ROLE; \
            if [ "$CLUSTER_ROLE" = "primary" ]; then do_docker_cluster_action promote; else do_docker_cluster_action set-role; fi ;;
        10) read -r -p "Instance id: " CLUSTER_TARGET; read -r -p "Capability: " CLUSTER_CAPABILITY; read -r -p "State (on/off): " CLUSTER_CAPABILITY_STATE; do_docker_cluster_action set-capability ;;
        11) read -r -p "Instance id to revoke: " CLUSTER_TARGET; read -r -p "Reason: " CLUSTER_REASON; \
            if [ -n "$CLUSTER_TARGET" ] && [ -n "$CLUSTER_REASON" ] && confirm "Revoke $CLUSTER_TARGET and destroy its cluster credentials?"; then do_docker_cluster_action revoke; fi ;;
        12) read -r -p "Instance id to forget: " CLUSTER_TARGET; [ -n "$CLUSTER_TARGET" ] && do_docker_cluster_action forget ;;
        13) do_docker_cluster_action verify ;;
        14) repair_docker_cluster ;;
        15) do_docker_cluster_action audit ;;
        16) do_docker_cluster_add_instance ;;
        0|"") return ;;
        *) print_warning "Invalid option" ;;
    esac
    press_enter
}

show_menu() {
    print_header
    print_status
    
    echo -e "${WHITE}${BOLD}══════════ MAIN MENU (Docker) ══════════${NC}"
    echo ""
    echo "  1. 🚀 Fresh Installation"
    echo "  2. ⬆️  Update"
    echo "  3. 🔧 Repair"
    echo "  4. ✅ Validation"
    echo "  5. 💾 Backup"
    echo "  6. 🔐 Reset admin password"
    echo "  7. 🔨 Build images"
    echo "  8. 📊 Diagnostics"
    echo "  9. 🗑️  UNINSTALL"
    echo ""
    echo "  C. 🔒 Configure SSL/TLS"
    echo "  M. 🔄 Migrate from existing RustDesk"
    echo "  P. 🐘 Migrate SQLite → PostgreSQL"
    echo "  S. ⚙️  Settings (paths)"
    echo "  A. 🛡️  Management capabilities and server settings"
    echo "  K. 🧩 Cluster instances (PostgreSQL multi-instance)"
    echo "  G. 🧾 Diagnostics bundle (local, redacted)"
    echo "  U. 🔄 Self-update installer (betterdesk-docker.sh only)"
    echo "  0. ❌ Exit"
    echo ""
}

main() {
    # Check root for some operations
    if [ "$EUID" -ne 0 ]; then
        if [ "$STATUS_MODE" != true ] && [ "$DIAG_BUNDLE" != true ]; then
            print_warning "Some operations may require root privileges (sudo)"
        fi
    elif [ "$STATUS_MODE" != true ] && [ "$DIAG_BUNDLE" != true ] && [ "$CLI_ACTION" != diagnose ] \
        && { [ "$CHECK_CAPABILITIES" != true ] || [ "$CLI_ACTION" = "repair-permissions" ]; }; then
        # --check-permissions reports script modes and does not change them (#575).
        harden_root_executed_scripts
    fi
    
    # Check docker compose. Diagnostics can still return useful evidence without
    # Compose, but repair actions need it for safe stack restarts.
    if ! check_docker_compose; then
        if [ "$STATUS_MODE" = true ] || [ "$DIAG_BUNDLE" = true ]; then
            COMPOSE_CMD="docker compose"
        elif [ "$CLI_ACTION" = "diagnose" ] || [ "$CHECK_CAPABILITIES" = true ]; then
            print_warning "Docker Compose is not available; diagnostics will be partial"
            COMPOSE_CMD="docker compose"
        else
            print_error "Docker Compose is not available!"
            exit 1
        fi
    fi

    if [ "$STATUS_MODE" = true ]; then
        docker_status_report "$STATUS_JSON"
        exit $?
    fi

    if [ "$DIAG_BUNDLE" = true ]; then
        local diag_archive diag_rc
        diag_archive=$(create_docker_diagnostics_bundle)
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
    
    # Auto-detect paths on startup
    echo -e "${CYAN}Detecting installation...${NC}"
    auto_detect_docker_paths
    echo ""

    if [ "$NONINTERACTIVE" != true ]; then
        sleep 1
    fi

    ensure_betterdesk_docker_command || true

    if [ -n "$CLUSTER_ACTION" ]; then
        do_docker_cluster_action
        exit $?
    fi

    if [ -n "$REQUESTED_BRANCH" ]; then
        detect_installation 2>/dev/null || true
        write_update_github_branch_to_env "$REQUESTED_BRANCH" || exit 1
    fi

    if [ "$SELF_UPDATE_MODE" = true ]; then
        do_self_update_docker
        exit $?
    fi

    if [ "$UPDATE_MODE" = true ]; then
        update_docker_one_shot
        exit $?
    fi

    case "$CLI_ACTION" in
        rescue)
            do_safe_rescue
            exit $?
            ;;
        diagnose)
            print_rescue_diagnostics
            exit $?
            ;;
        repair-permissions)
            repair_docker_permissions
            repair_management_permissions
            check_root_executed_script_modes || exit $?
            exit 0
            ;;
        encrypt-config|decrypt-config)
            config_encryption_apply_docker "${CLI_ACTION%%-*}"
            exit $?
            ;;
    esac

    if [ "$CHECK_CAPABILITIES" = true ] || [ "${#MANAGED_CONFIG_CHANGES[@]}" -gt 0 ]; then
        local management_rc=0
        local script_rc=0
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
    
    # Action tokens map 1:1 to the classic case dispatch below, so both the
    # arrow-key TUI and the numeric fallback share the exact same handlers.
    local menu_labels=(
        $'Fresh installation\tFull Docker install from scratch'
        $'Update\tUpdate an existing installation'
        $'Repair\tFix common problems'
        $'Validate\tCheck correctness'
        $'Backup\tCreate a backup'
        $'Reset admin password\tReset the console admin'
        $'Build images\tRebuild Docker images'
        $'Diagnostics\tDetailed problem analysis'
        $'Uninstall\tRemove BetterDesk'
        $'Configure SSL/TLS\tEnable HTTPS for the panel'
        $'Migrate from RustDesk\tImport an existing RustDesk deployment'
        $'SQLite -> PostgreSQL\tMigrate the database backend'
        $'Settings (paths)\tConfigure install paths'
        $'Management capabilities\tCheck permissions and change allowlisted server settings'
        $'Cluster instances\tStatus, join, roles, capabilities, revoke, verify and repair'
        $'Diagnostics bundle\tCollect a local, redacted archive for GitHub issues'
        $'Self-update installer\tDownload the latest betterdesk-docker.sh from the selected channel'
        $'Exit\tQuit the manager'
    )
    local menu_actions=( 1 2 3 4 5 6 7 8 9 C M P S A K G U 0 )

    while true; do
        local choice=""
        if tui_available; then
            local status_line="Docker Compose manager v${VERSION}"
            [ -n "$DATA_DIR" ] && status_line="$status_line  |  data: ${DATA_DIR}"
            if tui_select "BetterDesk Console Manager (Docker)" "$status_line" "${menu_labels[@]}"; then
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
            [Cc]) do_configure_ssl ;;
            [Mm]) do_migrate ;;
            [Pp]) do_migrate_postgresql ;;
            [Ss]) configure_docker_paths ;;
            [Aa])
                check_management_capabilities || true
                repair_management_permissions
                press_enter
                ;;
            [Kk]) do_docker_cluster_menu ;;
            [Uu]) do_self_update_docker ;;
            [Gg]) do_diagnostics_bundle ;;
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

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
    parse_cli_args "$@"
    main "$@"
fi
