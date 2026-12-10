#!/usr/bin/env bash
set -euo pipefail

SCRIPT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

fail() {
    printf 'FAIL: %s\n' "$*" >&2
    exit 1
}

test_bounded_go_commands() (
    export GO_COMMAND_HEARTBEAT_INTERVAL=1
    export GO_COMMAND_KILL_AFTER=1
    set --
    # shellcheck disable=SC1091
    source "$SCRIPT_ROOT/betterdesk.sh"

    if ! _run_go_command_bounded "successful test command" 5 sh -c 'exit 0'; then
        fail "successful bounded command returned non-zero"
    fi

    if _run_go_command_bounded "failed test command" 5 sh -c 'exit 7'; then
        fail "failed bounded command returned success"
    else
        status=$?
    fi
    [ "$status" -eq 7 ] || fail "expected exit code 7, got ${status}"

    if _run_go_command_bounded "timed test command" 1 sh -c 'sleep 10'; then
        fail "timed bounded command returned success"
    else
        status=$?
    fi
    [ "$status" -eq 124 ] || fail "expected timeout code 124, got ${status}"
)

test_dirty_native_clone() (
    local temp_dir fake_bin install_dir repo_dir
    temp_dir=$(mktemp -d)
    trap 'rm -rf "$temp_dir"' EXIT
    fake_bin="$temp_dir/bin"
    install_dir="$temp_dir/install"
    repo_dir="$install_dir/source"
    mkdir -p "$fake_bin" "$repo_dir/.git" "$repo_dir/betterdesk-server/data"
    printf 'local edit\n' > "$repo_dir/betterdesk.sh"
    printf 'runtime state\n' > "$repo_dir/betterdesk-server/data/state.txt"

    cat > "$fake_bin/git" <<'FAKE_GIT'
#!/usr/bin/env bash
set -euo pipefail

if [ "${1:-}" = "-C" ]; then
    shift 2
    case "${1:-}" in
        remote|fetch)
            exit 0
            ;;
        status)
            printf ' M betterdesk.sh\n'
            exit 0
            ;;
        checkout)
            printf 'error: local changes would be overwritten\n' >&2
            exit 1
            ;;
        rev-parse)
            printf 'abc123\n'
            exit 0
            ;;
    esac
fi

if [ "${1:-}" = "clone" ]; then
    if [ "${FAKE_GIT_FAIL_CLONE:-0}" = "1" ]; then
        printf 'simulated clone failure\n' >&2
        exit 1
    fi
    destination="${!#}"
    mkdir -p "$destination/.git" "$destination/betterdesk-server"
    printf '#!/usr/bin/env bash\nexit 0\n' > "$destination/betterdesk.sh"
    exit 0
fi

printf 'unexpected fake git invocation: %s\n' "$*" >&2
exit 1
FAKE_GIT
    chmod +x "$fake_bin/git"
    cat > "$fake_bin/id" <<'FAKE_ID'
#!/usr/bin/env bash
if [ "${1:-}" = "-u" ]; then
    printf '0\n'
    exit 0
fi
exec /usr/bin/id "$@"
FAKE_ID
    chmod +x "$fake_bin/id"

    export PATH="$fake_bin:$PATH"
    export INSTALL_DIR="$install_dir"
    export RELAY_SERVERS="127.0.0.1:21117"
    export BETTERDESK_REPO="example/BetterDesk"
    export BETTERDESK_BRANCH="dev"
    set --
    # shellcheck disable=SC1091
    source "$SCRIPT_ROOT/install.sh"

    install_native_mode

    [ -d "$repo_dir/.git" ] || fail "fresh clone was not installed"
    [ -f "$repo_dir/betterdesk-server/data/state.txt" ] \
        || fail "runtime Go data was not preserved"
    compgen -G "$install_dir/source.backup.*" > /dev/null \
        || fail "dirty source backup was not preserved"
    backup_dir=""
    for path in "$install_dir"/source.backup.*; do
        if [ -e "$path" ]; then
            backup_dir="$path"
            break
        fi
    done
    [ -f "$backup_dir/betterdesk.sh" ] || fail "original dirty source was not backed up"

    if (
        export FAKE_GIT_FAIL_CLONE=1
        set --
        # shellcheck disable=SC1091
        source "$SCRIPT_ROOT/install.sh"
        install_native_mode
    ); then
        fail "failed clone returned success"
    fi
    [ -d "$repo_dir/.git" ] || fail "original source was not restored after clone failure"

    local piped_output
    if ! piped_output=$(cat "$SCRIPT_ROOT/install.sh" | bash -s -- --native); then
        fail "piped native installer invocation failed: ${piped_output}"
    fi
    [[ "$piped_output" == *"Native installation finished."* ]] \
        || fail "piped native installer did not reach main: ${piped_output}"
)

test_installer_artifact_mode() (
    set --
    # shellcheck disable=SC1091
    source "$SCRIPT_ROOT/betterdesk.sh"

    local dir script note mode
    dir=$(mktemp -d)
    trap 'rm -rf "$dir"' EXIT
    script="$dir/betterdesk.sh"
    note="$dir/VERSION"
    printf '#!/bin/bash\nexit 0\n' > "$script"
    printf '1\n' > "$note"
    chmod 0666 "$script" "$note"

    lock_down_installer_artifact "$script"
    lock_down_installer_artifact "$note"
    mode=$(stat -c '%a' "$script")
    [ "$mode" = "755" ] || fail "shell artifact mode is $mode, expected 755"
    mode=$(stat -c '%a' "$note")
    [ "$mode" = "644" ] || fail "non-script artifact mode is $mode, expected 644"

    ln -s "$script" "$dir/alias.sh"
    chmod 0700 "$script"
    lock_down_installer_artifact "$dir/alias.sh"
    mode=$(stat -c '%a' "$script")
    [ "$mode" = "700" ] || fail "symlink artifact follow changed mode to $mode"

    SCRIPT_DIR="$dir"
    LE_CERTBOT_RELOAD_HOOK="$dir/missing-betterdesk-reload.sh"
    chmod 0777 "$script"
    if check_root_executed_script_modes >/dev/null; then
        fail "check accepted a group/world-writable root script"
    fi
    if [ "$EUID" -eq 0 ]; then
        harden_root_executed_scripts
        mode=$(stat -c '%a' "$script")
        [ "$mode" = "755" ] || fail "repair left mode $mode"
        check_root_executed_script_modes >/dev/null \
            || fail "check still fails after repair"
    fi
)

test_go_server_execstart_migration() (
    local dir unit server_bin
    dir=$(mktemp -d)
    trap 'rm -rf "$dir"' EXIT
    unit="$dir/betterdesk-server.service"
    server_bin="$dir/usr-local-bin/betterdesk-server"

    export RUSTDESK_PATH="$dir/opt/rustdesk"
    export SERVER_BINARY_INSTALL_PATH="$server_bin"
    export SERVER_UNIT_PATH="$unit"
    mkdir -p "$RUSTDESK_PATH"
    set --
    # shellcheck disable=SC1091
    source "$SCRIPT_ROOT/betterdesk.sh"

    cat > "$unit" <<UNIT
[Unit]
Description=BetterDesk Go Server

[Service]
User=betterdesk
ExecStart=$RUSTDESK_PATH/betterdesk-server -mode all -db $RUSTDESK_PATH/db_v2.sqlite3
Restart=always

[Install]
WantedBy=multi-user.target
UNIT

    # A unit running from the group-writable data directory must not be a deploy target (#568).
    resolved=$(resolve_go_server_install_path)
    [ "$resolved" = "$server_bin" ] \
        || fail "data-dir ExecStart resolved to $resolved, expected $server_bin"

    if ! migrate_go_server_execstart_path "$unit" "$server_bin"; then
        fail "ExecStart migration did not report a rewrite"
    fi
    grep -q "^ExecStart=${server_bin} -mode all -db ${RUSTDESK_PATH}/db_v2.sqlite3$" "$unit" \
        || fail "ExecStart was not rewritten with its arguments preserved: $(grep '^ExecStart=' "$unit")"
    compgen -G "${unit}.bak.*" > /dev/null || fail "unit backup was not created"

    # Second run is a no-op, and a canonical ExecStart is left alone.
    if migrate_go_server_execstart_path "$unit" "$server_bin"; then
        fail "migration rewrote an already canonical ExecStart"
    fi
    resolved=$(resolve_go_server_install_path)
    [ "$resolved" = "$server_bin" ] \
        || fail "canonical ExecStart resolved to $resolved, expected $server_bin"
)

test_bounded_go_commands
test_dirty_native_clone
test_installer_artifact_mode
test_go_server_execstart_migration
printf 'PASS: native installer regression tests\n'
