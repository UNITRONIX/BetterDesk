# shellcheck shell=bash
# Shared helpers for the BetterDesk managers (betterdesk.sh, betterdesk-docker.sh).
# Keep this file free of side effects: it only defines functions so tests can
# source it directly (see scripts/test-installer-lib.sh).
#
# Functions:
#   installer_file_sha256 FILE
#   installer_json_escape STRING
#   installer_status_json KEY=VALUE ...
#   clone_branch URL BRANCH DEST
#   verify_clone_sha DIR [EXPECTED_SHA]
#   safe_rm_tree PATH
#   redact_stream [FILE]
#   installer_self_update TARGET SOURCE [--branch B] [--expect-sha SHA]
#                            [--syntax bash|none] [--strict-sha SHA256]

INSTALLER_LIB_REVISION="20261220-installer-safety"

installer_preflight() {
    local path="$1" required_mb="${2:-2048}" parent="$1" available
    case "$path" in
        /*) ;;
        *) printf 'Use an absolute, dedicated installation directory\n' >&2; return 1 ;;
    esac
    case "$path" in /|/bin|/boot|/dev|/etc|/home|/lib|/lib64|/opt|/proc|/root|/run|/sbin|/srv|/sys|/usr|/var|/tmp|/mnt|/media)
        printf 'Refusing a system directory as the installation path: %s\n' "$path" >&2; return 1 ;;
    esac
    while [ ! -d "$parent" ]; do
        parent=$(dirname "$parent")
    done
    [ -w "$parent" ] || { printf 'Installation path is not writable: %s\n' "$parent" >&2; return 1; }
    available=$(df -Pm "$parent" | awk 'NR == 2 { print $4 }')
    [[ "$available" =~ ^[0-9]+$ ]] && [ "$available" -ge "$required_mb" ] || {
        printf 'At least %s MB of free space is required at %s\n' "$required_mb" "$parent" >&2
        return 1
    }
}

installer_sqlite_backup() {
    local source="$1" target="$2"
    [ -f "$source" ] || return 0
    command -v python3 >/dev/null 2>&1 || { printf 'python3 is required for a consistent SQLite backup\n' >&2; return 1; }
    python3 - "$source" "$target" <<'PY'
import sqlite3, sys
from urllib.parse import quote
source = sqlite3.connect('file:' + quote(sys.argv[1], safe='/') + '?mode=ro', uri=True, timeout=30)
target = sqlite3.connect(sys.argv[2])
try:
    source.backup(target)
    if target.execute('PRAGMA integrity_check').fetchone()[0] != 'ok':
        raise RuntimeError('SQLite backup integrity check failed')
finally:
    target.close()
    source.close()
PY
}

installer_backup_manifest() {
    local directory="$1"
    (cd "$directory" && find . -type f ! -name SHA256SUMS -print0 | sort -z | xargs -0 sha256sum > SHA256SUMS)
    (cd "$directory" && sha256sum --check --quiet SHA256SUMS)
}

installer_finalize_update() {
    local directory="$1" sha="$2"
    [[ "$sha" =~ ^[0-9a-fA-F]{40}$ ]] || { printf 'Cannot finalize an update without a verified commit SHA\n' >&2; return 1; }
    mkdir -p "$directory"
    printf '%s\n' "$sha" > "$directory/.update_sha.tmp"
    mv -f "$directory/.update_sha.tmp" "$directory/.update_sha"
    printf '%s\n' "$sha" > "$directory/.agent_source_sha"
    rm -f "$directory/.last_update_result.json"
}

installer_file_sha256() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | cut -d' ' -f1
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | cut -d' ' -f1
    else
        return 1
    fi
}

installer_json_escape() {
    local s="$1"
    s=${s//\\/\\\\}
    s=${s//\"/\\\"}
    s=${s//$'\n'/\\n}
    s=${s//$'\r'/\\r}
    s=${s//$'\t'/\\t}
    printf '%s' "$s"
}

# Emit a single-line JSON object describing manager/installation state.
# Accepts KEY=VALUE pairs; keys starting with "problem." are collected into a
# "problems" array, any other key becomes a top-level string field.
installer_status_json() {
    local -a problems=()
    local -a fields=()
    local pair key value escaped
    for pair in "$@"; do
        if [[ "$pair" == problem.* && "$pair" != *=* ]]; then
            problems+=("\"$(installer_json_escape "${pair#problem.}")\"")
            continue
        fi
        key="${pair%%=*}"
        value="${pair#*=}"
        [ "$key" != "$pair" ] || continue
        escaped=$(installer_json_escape "$value")
        case "$key" in
            problem.*)
                problems+=("\"$escaped\"")
                ;;
            *)
                fields+=("\"$(installer_json_escape "$key")\":\"$escaped\"")
                ;;
        esac
    done
    printf '{"schema":"betterdesk.installer.status.v1"'
    local field
    for field in "${fields[@]}"; do
        printf ',%s' "$field"
    done
    printf ',"problems":[%s]}\n' "$(IFS=,; printf '%s' "${problems[*]}")"
}

# Shallow clone of a single branch into DEST. DEST must not exist or be empty.
# umask 022 and core.sharedRepository=false keep the 100644 -> 0666 problem
# from #575 out of the checkout.
clone_branch() {
    local url="$1" branch="$2" dest="$3"
    if [ -z "$url" ] || [ -z "$branch" ] || [ -z "$dest" ]; then
        printf 'clone_branch: url, branch and destination are required\n' >&2
        return 2
    fi
    if [ -e "$dest" ] && [ -n "$(ls -A "$dest" 2>/dev/null)" ]; then
        printf 'clone_branch: destination %s is not empty\n' "$dest" >&2
        return 1
    fi
    command -v git >/dev/null 2>&1 || {
        printf 'clone_branch: git is not available\n' >&2
        return 1
    }
    (
        umask 022
        git -c core.sharedRepository=false clone --depth 1 --single-branch \
            --branch "$branch" "$url" "$dest" >/dev/null 2>&1
    ) || {
        rm -rf -- "$dest" 2>/dev/null || true
        printf 'clone_branch: failed to clone %s (%s)\n' "$url" "$branch" >&2
        return 1
    }
    return 0
}

# Print HEAD of DIR and, when EXPECTED_SHA is given, require it to match.
verify_clone_sha() {
    local dir="$1" expected="${2:-}" head
    if [ ! -d "$dir/.git" ]; then
        printf 'verify_clone_sha: %s is not a git checkout\n' "$dir" >&2
        return 2
    fi
    head=$(git -C "$dir" rev-parse HEAD 2>/dev/null) || return 1
    if [ -n "$expected" ]; then
        local want
        want=$(printf '%s' "$expected" | tr '[:upper:]' '[:lower:]')
        if [ "$(printf '%s' "$head" | tr '[:upper:]' '[:lower:]')" != "$want" ]; then
            printf 'verify_clone_sha: HEAD %s does not match expected %s\n' "$head" "$expected" >&2
            return 1
        fi
    fi
    printf '%s\n' "$head"
    return 0
}

# rm -rf for dedicated scratch trees only. Refuses system-critical roots, the
# current directory, mount points and paths with fewer than two components.
safe_rm_tree() {
    local path="$1" resolved
    case "$path" in
        ''|'/'|'.'|'..')
            printf 'safe_rm_tree: refusing to remove %q\n' "$path" >&2
            return 1
            ;;
    esac
    if command -v realpath >/dev/null 2>&1; then
        resolved=$(realpath -m -- "$path" 2>/dev/null || true)
    else
        resolved=$(cd "$(dirname "$path")" 2>/dev/null && printf '%s/%s' "$(pwd -P)" "$(basename "$path")")
    fi
    [ -n "$resolved" ] || resolved="$path"
    case "$resolved" in
        /|/bin|/boot|/dev|/etc|/home|/lib|/lib64|/opt|/proc|/root|/run|/sbin|/srv|/sys|/usr|/var|/tmp|/mnt|/media)
            printf 'safe_rm_tree: refusing to remove protected path %s\n' "$resolved" >&2
            return 1
            ;;
    esac
    local slashes="${resolved//[!\/]/}"
    if [ "${#slashes}" -lt 2 ]; then
        printf 'safe_rm_tree: refusing shallow path %s\n' "$resolved" >&2
        return 1
    fi
    if command -v mountpoint >/dev/null 2>&1 && mountpoint -q "$resolved" 2>/dev/null; then
        printf 'safe_rm_tree: %s is a mount point\n' "$resolved" >&2
        return 1
    fi
    [ -e "$resolved" ] || [ -L "$resolved" ] || return 0
    rm -rf -- "$resolved"
}

# Mask secrets in logs and diagnostics bundles. Reads FILE or stdin.
redact_stream() {
    local input=()
    [ $# -gt 0 ] && input=("$1")
    sed -E \
        -e 's/([A-Za-z0-9_]*[Pp][Aa][Ss][Ss][Ww][Oo][Rr][Dd][A-Za-z0-9_]*[=:])[[:space:]]*[^[:space:]]+/\1[REDACTED]/g' \
        -e 's/([A-Za-z0-9_]*[Ss][Ee][Cc][Rr][Ee][Tt][A-Za-z0-9_]*[=:])[[:space:]]*[^[:space:]]+/\1[REDACTED]/g' \
        -e 's/([A-Za-z0-9_]*[Tt][Oo][Kk][Ee][Nn][A-Za-z0-9_]*[=:])[[:space:]]*[^[:space:]]+/\1[REDACTED]/g' \
        -e 's/([A-Za-z0-9_]*[Aa][Pp][Ii]_?[Kk][Ee][Yy][=:])[[:space:]]*[^[:space:]]+/\1[REDACTED]/g' \
        -e 's/([A-Za-z0-9_]*[Kk][Ee][Yy][=:])[[:space:]]*[^[:space:]]+/\1[REDACTED]/g' \
        -e 's#(postgres(ql)?://)[^[:space:]]+#\1[REDACTED]#g' \
        -e 's/([Bb]earer[[:space:]]+)[A-Za-z0-9._~+/-]+/\1[REDACTED]/g' \
        -e 's/enc:v1:[A-Za-z0-9_=-]+:[A-Za-z0-9_=-]+:[A-Za-z0-9_=-]+/enc:v1:[REDACTED]/g' \
        -e 's/(-----BEGIN [A-Z ]*PRIVATE KEY-----).*/\1 [REDACTED]/g' \
        -e '/-----BEGIN [A-Z ]*PRIVATE KEY-----/,/-----END [A-Z ]*PRIVATE KEY-----/s|^[A-Za-z0-9+/=]{20,}$|[REDACTED]|' \
        -e 's/([?&](token|key|secret|password)=)[^&[:space:]]+/\1[REDACTED]/g' \
        "${input[@]}"
}

# Replace TARGET with SOURCE after validating it. SOURCE is a file path or an
# http(s)/file URL. The replacement is written beside TARGET and moved into
# place atomically; metadata about the update lands in TARGET.update-meta.
#
# --expect-sha records the remote commit SHA resolved by the caller. It is not
# used to hash the file: raw.githubusercontent.com serves content, not a
# digest. Callers resolve the branch SHA before and after the download and
# abort when it moved, which is what makes the recorded SHA trustworthy.
installer_self_update() {
    local target="$1" source="$2"
    shift 2
    local branch="" expect_sha="" syntax="bash" strict_sha=""
    while [ $# -gt 0 ]; do
        case "$1" in
            --branch) branch="${2:-}"; shift 2 ;;
            --expect-sha) expect_sha="${2:-}"; shift 2 ;;
            --syntax) syntax="${2:-bash}"; shift 2 ;;
            --strict-sha) strict_sha="${2:-}"; shift 2 ;;
            *) printf 'installer_self_update: unknown option %s\n' "$1" >&2; return 2 ;;
        esac
    done
    if [ ! -f "$target" ]; then
        printf 'installer_self_update: target %s does not exist\n' "$target" >&2
        return 1
    fi
    local dir tmp
    dir=$(cd "$(dirname "$target")" && pwd) || return 1
    tmp=$(mktemp "$dir/.betterdesk-self-update.XXXXXX") || return 1
    # shellcheck disable=SC2064
    trap "rm -f -- '$tmp'" RETURN

    case "$source" in
        *://*)
            local curl_bin
            curl_bin=$(command -v curl 2>/dev/null || true)
            if [ -z "$curl_bin" ]; then
                printf 'installer_self_update: curl is required for %s\n' "$source" >&2
                return 1
            fi
            if ! "$curl_bin" -fsSL --connect-timeout 15 --max-time 120 -o "$tmp" "$source"; then
                printf 'installer_self_update: download failed: %s\n' "$source" >&2
                return 1
            fi
            ;;
        *)
            if ! cp -- "$source" "$tmp"; then
                printf 'installer_self_update: cannot read %s\n' "$source" >&2
                return 1
            fi
            ;;
    esac

    if [ ! -s "$tmp" ]; then
        printf 'installer_self_update: downloaded file is empty\n' >&2
        return 1
    fi
    if [ "$syntax" = "bash" ]; then
        if ! bash -n "$tmp" 2>/dev/null; then
            printf 'installer_self_update: downloaded script failed bash -n\n' >&2
            return 1
        fi
    fi
    local file_sha=""
    file_sha=$(installer_file_sha256 "$tmp" 2>/dev/null || true)
    if [ -n "$strict_sha" ] && [ "$file_sha" != "$(printf '%s' "$strict_sha" | tr '[:upper:]' '[:lower:]')" ]; then
        printf 'installer_self_update: sha256 mismatch (got %s)\n' "${file_sha:-unknown}" >&2
        return 1
    fi

    # Keep the original mode so a 0755 manager stays executable and a 0644
    # copy stays non-executable; ownership is restored when running as root.
    if command -v chmod >/dev/null 2>&1 && command -v stat >/dev/null 2>&1; then
        chmod "$(stat -c '%a' "$target" 2>/dev/null || printf '755')" "$tmp" 2>/dev/null || true
    fi
    if [ "$(id -u 2>/dev/null || printf 1)" = "0" ]; then
        chown root:root "$tmp" 2>/dev/null || true
    fi
    if ! mv -f -- "$tmp" "$target"; then
        printf 'installer_self_update: cannot replace %s\n' "$target" >&2
        return 1
    fi
    trap - RETURN

    local meta="$target.update-meta"
    {
        printf 'branch=%s\n' "$branch"
        printf 'commit=%s\n' "$expect_sha"
        printf 'sha256=%s\n' "$file_sha"
        printf 'updated_at=%s\n' "$(date -u '+%Y-%m-%dT%H:%M:%SZ')"
    } > "$meta" 2>/dev/null || true

    printf 'updated=%s branch=%s commit=%s sha256=%s\n' \
        "$target" "${branch:-unknown}" "${expect_sha:-unknown}" "${file_sha:-unknown}"
    return 0
}
