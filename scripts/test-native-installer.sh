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
            if [ "${2:-}" = "--detach" ]; then exit 0; fi
            printf 'error: local changes would be overwritten\n' >&2
            exit 1
            ;;
        rev-parse)
            printf 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n'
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
    cat > "$fake_bin/curl" <<'FAKE_CURL'
#!/usr/bin/env bash
printf '{"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}\n'
FAKE_CURL
    chmod +x "$fake_bin/curl"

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
    if ! piped_output=$(cat "$SCRIPT_ROOT/install.sh" | bash -s -- --native --auto); then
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

# A drop-in `ExecStart=` supersedes the unit file. Rewriting only the main unit
# would leave the data-dir binary in charge, which is exactly the layout found on
# betterdesk-test (#568).
test_go_server_execstart_dropin() (
    local dir unit server_bin dropin
    dir=$(mktemp -d)
    trap 'rm -rf "$dir"' EXIT
    unit="$dir/betterdesk-server.service"
    server_bin="$dir/usr-local-bin/betterdesk-server"
    dropin="$unit.d/security-runtime.conf"

    export RUSTDESK_PATH="$dir/opt/rustdesk"
    export SERVER_BINARY_INSTALL_PATH="$server_bin"
    export SERVER_UNIT_PATH="$unit"
    mkdir -p "$RUSTDESK_PATH" "$unit.d"
    set --
    # shellcheck disable=SC1091
    source "$SCRIPT_ROOT/betterdesk.sh"

    cat > "$unit" <<UNIT
[Service]
User=betterdesk
ExecStart=$RUSTDESK_PATH/betterdesk-server -mode all
UNIT
    cat > "$dropin" <<DROPIN
[Service]
# Credentials stay out of /proc/<pid>/cmdline.
ExecStart=
ExecStart=$RUSTDESK_PATH/betterdesk-server -mode all -api-port 21114
DROPIN

    resolved=$(unit_go_server_exec_path "$unit")
    [ "$resolved" = "$RUSTDESK_PATH/betterdesk-server" ] \
        || fail "drop-in ExecStart resolved to $resolved, expected the data-dir path"

    migrate_go_server_execstart_path "$unit" "$server_bin" >/dev/null 2>&1 \
        || fail "drop-in migration did not report a rewrite"

    [ "$(unit_go_server_exec_path "$unit")" = "$server_bin" ] \
        || fail "drop-in still runs $(unit_go_server_exec_path "$unit")"
    grep -qF "ExecStart=${server_bin} -mode all -api-port 21114" "$dropin" \
        || fail "drop-in arguments were not preserved: $(grep '^ExecStart=' "$dropin" | tail -1)"
    # The main unit is rewritten too, so a later drop-in removal cannot resurrect
    # the data-dir path.
    grep -qF "ExecStart=${server_bin} -mode all" "$unit" \
        || fail "main unit still points at the data directory"
)

# A flat install can leave a stale /opt/VERSION that the panel never writes
# (betterdesk-test: /opt/VERSION = 3.0.0-alpha, console VERSION = 3.6.40). The
# console reports its own tree's VERSION, so the script must read the same one or
# the version check raises a false alarm (#568).
test_product_version_source() (
    local dir
    dir=$(mktemp -d)
    trap 'rm -rf "$dir"' EXIT
    export CONSOLE_PATH="$dir/console"
    export SCRIPT_DIR="$dir/installer"
    mkdir -p "$CONSOLE_PATH" "$SCRIPT_DIR"
    printf '3.0.0-alpha\n' > "$SCRIPT_DIR/VERSION"
    printf '3.6.40\n' > "$CONSOLE_PATH/VERSION"
    set --
    # shellcheck disable=SC1091
    source "$SCRIPT_ROOT/betterdesk.sh"

    resolved=$(resolve_product_version)
    [ "$resolved" = "3.6.40" ] \
        || fail "resolve_product_version returned $resolved, expected the console VERSION 3.6.40"

    # Without a usable console VERSION the installer's own constant is the fallback.
    printf 'garbage\n' > "$CONSOLE_PATH/VERSION"
    resolved=$(resolve_product_version)
    [ "$resolved" = "$VERSION" ] \
        || fail "fallback returned $resolved, expected the script VERSION $VERSION"
)

# Fresh installs pin the consolidated auth mode; updates must never add the key
# to existing .env files (that would silently switch legacy installs over).
test_consolidated_auth_env() (
    local temp_dir
    temp_dir=$(mktemp -d)
    trap 'rm -rf "$temp_dir"' EXIT
    export RUSTDESK_PATH="$temp_dir/rustdesk"
    export CONSOLE_PATH="$temp_dir/console"
    mkdir -p "$RUSTDESK_PATH" "$CONSOLE_PATH/data"
    set --
    # shellcheck disable=SC1091
    source "$SCRIPT_ROOT/betterdesk.sh"

    merge_console_env true >/dev/null || fail "fresh merge_console_env failed"
    grep -q '^SQLITE_AUTH_DB_MODE=consolidated$' "$CONSOLE_PATH/.env" \
        || fail "fresh install .env is missing SQLITE_AUTH_DB_MODE=consolidated"

    sed -i '/^SQLITE_AUTH_DB_MODE=/d' "$CONSOLE_PATH/.env"
    merge_console_env false >/dev/null || fail "update merge_console_env failed"
    if grep -q '^SQLITE_AUTH_DB_MODE=' "$CONSOLE_PATH/.env"; then
        fail "update merge_console_env must not add SQLITE_AUTH_DB_MODE"
    fi
)

test_retire_legacy_auth_db() (
    local temp_dir
    temp_dir=$(mktemp -d)
    trap 'rm -rf "$temp_dir"' EXIT
    export RUSTDESK_PATH="$temp_dir/rustdesk"
    export CONSOLE_PATH="$temp_dir/console"
    mkdir -p "$RUSTDESK_PATH" "$CONSOLE_PATH/data"
    printf 'db' > "$CONSOLE_PATH/data/auth.db"
    printf 'wal' > "$CONSOLE_PATH/data/auth.db-wal"
    set --
    # shellcheck disable=SC1091
    source "$SCRIPT_ROOT/betterdesk.sh"

    if panel_auth_is_consolidated; then
        fail "auth.db presence must resolve to legacy mode"
    fi

    # An explicit consolidated override wins over the leftover file.
    printf 'SQLITE_AUTH_DB_MODE=consolidated\n' > "$CONSOLE_PATH/.env"
    panel_auth_is_consolidated || fail "explicit consolidated mode was ignored"
    printf 'SQLITE_AUTH_DB_MODE=legacy\n' > "$CONSOLE_PATH/.env"
    if panel_auth_is_consolidated; then
        fail "explicit legacy mode was ignored"
    fi
    rm -f "$CONSOLE_PATH/.env"

    [ "$(resolve_legacy_auth_db)" = "$CONSOLE_PATH/data/auth.db" ] \
        || fail "resolve_legacy_auth_db did not find console data/auth.db"

    retire_legacy_auth_db "$CONSOLE_PATH/data/auth.db" || fail "retire_legacy_auth_db failed"
    [ ! -f "$CONSOLE_PATH/data/auth.db" ] || fail "auth.db still present after retire"
    [ -f "$CONSOLE_PATH/data/auth.db.retired" ] || fail "auth.db.retired missing"
    [ -f "$CONSOLE_PATH/data/auth.db.retired-wal" ] || fail "auth.db.retired-wal missing"
    [ -z "$(resolve_legacy_auth_db)" ] || fail "resolve_legacy_auth_db still reports a legacy auth.db"
    panel_auth_is_consolidated || fail "retired auth.db must resolve to consolidated mode"
)

# Fresh installs write the admin through the Go binary before services start.
test_create_admin_user_go_first() (
    local temp_dir
    temp_dir=$(mktemp -d)
    trap 'rm -rf "$temp_dir"' EXIT
    export RUSTDESK_PATH="$temp_dir/rustdesk"
    export CONSOLE_PATH="$temp_dir/console"
    mkdir -p "$RUSTDESK_PATH" "$CONSOLE_PATH/data"
    printf '// stub\n' > "$CONSOLE_PATH/server.js"
    set --
    # shellcheck disable=SC1091
    source "$SCRIPT_ROOT/betterdesk.sh"

    PANEL_FRESH_INSTALL=true
    ADMIN_PASSWORD=installer-pass
    set_admin_password_via_go() {
        printf '%s|%s' "$1" "$2" > "$temp_dir/go-call"
        return 0
    }
    create_admin_user >/dev/null

    [ "$(cat "$temp_dir/go-call")" = "installer-pass|admin" ] \
        || fail "fresh install did not store the admin via the Go binary"

    # Updates must not touch the admin again (issue #158).
    rm -f "$temp_dir/go-call"
    PANEL_FRESH_INSTALL=false
    create_admin_user >/dev/null
    [ ! -f "$temp_dir/go-call" ] || fail "update path reset the admin password"
)

# Encrypt/decrypt flows must dry-run first, back up DB + master.key + .env,
# stop services, and restart them; a failed dry run must not touch anything.
test_config_encryption_apply() (
    local temp_dir fake_bin calls
    temp_dir=$(mktemp -d)
    trap 'rm -rf "$temp_dir"' EXIT
    fake_bin="$temp_dir/bin"
    calls="$temp_dir/calls.log"
    mkdir -p "$fake_bin" "$temp_dir/rustdesk" "$temp_dir/console" "$temp_dir/backups"
    : > "$calls"

    cat > "$fake_bin/betterdesk-server" <<'FAKE_SERVER'
#!/usr/bin/env bash
set -euo pipefail
echo "$*" >> "$CALLS_LOG"
if [ "${FAKE_SERVER_FAIL_DRY:-0}" = "1" ] && [[ " $* " == *" -dry-run "* ]]; then
    echo "simulated dry-run failure" >&2
    exit 1
fi
key_file=""
prev=""
for arg in "$@"; do
    case "$arg" in
        -key-file) prev="key-file" ;;
        *) if [ "$prev" = "key-file" ]; then key_file="$arg"; prev=""; fi ;;
    esac
done
if [ "${FAKE_SERVER_CREATE_KEY:-1}" = "1" ] && [[ " $* " != *" -dry-run "* ]] && [ -n "$key_file" ]; then
    printf 'fake-master-key\n' > "$(dirname "$key_file")/master.key"
fi
printf '{"action":"encrypt","status":"ok","values":2}\n'
exit 0
FAKE_SERVER
    chmod +x "$fake_bin/betterdesk-server"

    export RUSTDESK_PATH="$temp_dir/rustdesk"
    export CONSOLE_PATH="$temp_dir/console"
    export BACKUP_DIR="$temp_dir/backups"
    export SERVER_BINARY_INSTALL_PATH="$fake_bin/betterdesk-server"
    export CALLS_LOG="$calls"
    printf 'id' > "$RUSTDESK_PATH/id_ed25519"
    printf 'db' > "$RUSTDESK_PATH/db_v2.sqlite3"
    printf 'PORT=80\n' > "$CONSOLE_PATH/.env"
    set --
    # shellcheck disable=SC1091
    source "$SCRIPT_ROOT/betterdesk.sh"

    AUTO_MODE=true
    graceful_stop_services() { echo "stop" >> "$CALLS_LOG"; }
    start_services_with_verification() { echo "start" >> "$CALLS_LOG"; return 0; }
    config_crypto_verify_login() { echo "verify" >> "$CALLS_LOG"; }

    config_encryption_apply encrypt >/dev/null || fail "encrypt flow returned non-zero"

    grep -q -- "-encrypt-config -dry-run" "$calls" || fail "dry run was not invoked"
    grep -q -- "-key-file $RUSTDESK_PATH/id_ed25519" "$calls" || fail "key file was not passed"
    grep -q "stop" "$calls" || fail "services were not stopped"
    grep -q "start" "$calls" || fail "services were not restarted"
    grep -q "verify" "$calls" || fail "login verification was not requested"

    backup_dir=$(ls -d "$temp_dir"/backups/config-encryption_* | head -1)
    [ -f "$backup_dir/db_v2.sqlite3" ] || fail "SQLite database was not backed up"
    [ -f "$backup_dir/env.backup" ] || fail ".env was not backed up"
    [ -f "$backup_dir/master.key" ] || fail "master.key was not preserved in the backup"

    # A failing dry run must abort before stopping services or backing up.
    rm -rf "$temp_dir"/backups/config-encryption_*
    : > "$calls"
    export FAKE_SERVER_FAIL_DRY=1
    if config_encryption_apply decrypt >/dev/null 2>&1; then
        fail "failed dry run returned success"
    fi
    if grep -q "stop" "$calls"; then
        fail "services were stopped despite a failed dry run"
    fi
    compgen -G "$temp_dir/backups/config-encryption_*" > /dev/null \
        && fail "backup was created despite a failed dry run"
    return 0
)

test_bounded_go_commands
test_dirty_native_clone
test_installer_artifact_mode
test_go_server_execstart_migration
test_go_server_execstart_dropin
test_product_version_source
test_consolidated_auth_env
test_retire_legacy_auth_db
test_create_admin_user_go_first
test_config_encryption_apply
printf 'PASS: native installer regression tests\n'