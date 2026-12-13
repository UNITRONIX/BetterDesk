#!/usr/bin/env bash
# Unit checks for scripts/installer-lib.sh. Runs on Linux CI and on the
# Windows/MSYS workstation; no network access is required.
set -euo pipefail

SCRIPT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=scripts/installer-lib.sh
source "$SCRIPT_ROOT/scripts/installer-lib.sh"

fail() {
    printf 'FAIL: %s\n' "$*" >&2
    exit 1
}

temp_dir=$(mktemp -d)
trap 'rm -rf "$temp_dir"' EXIT

test_status_json() {
    local out
    out=$(installer_status_json script=betterdesk.sh revision=r1 installed=true \
        problem.one "problem.with \"quotes\"")
    [[ "$out" == *'"schema":"betterdesk.installer.status.v1"'* ]] || fail "schema missing: $out"
    [[ "$out" == *'"script":"betterdesk.sh"'* ]] || fail "script field missing: $out"
    [[ "$out" == *'"problems":["one","with \"quotes\""]'* ]] || fail "problems array: $out"
    out=$(installer_status_json problem.one)
    [[ "$out" == *'"problems":["one"]'* ]] || fail "single problem still needs an array: $out"
    out=$(installer_status_json problem.one problem.two)
    [[ "$out" == *'"problems":["one","two"]'* ]] || fail "two problems: $out"
    [ "$(installer_json_escape 'a\b"c')" = 'a\\b\"c' ] || fail "json_escape"
}

test_clone_and_verify() {
    local repo="$temp_dir/repo" clone="$temp_dir/clone" clone2="$temp_dir/clone2" sha
    git init -q "$repo"
    git -C "$repo" config user.email test@example.invalid
    git -C "$repo" config user.name "Test"
    printf 'one\n' > "$repo/file.txt"
    git -C "$repo" add file.txt
    git -C "$repo" commit -qm one
    git -C "$repo" branch -M main

    clone_branch "$repo" main "$clone" || fail "clone_branch failed"
    [ -f "$clone/file.txt" ] || fail "clone is missing files"
    sha=$(verify_clone_sha "$clone") || fail "verify_clone_sha (no expected) failed"
    [ "${#sha}" -eq 40 ] || fail "unexpected sha: $sha"
    verify_clone_sha "$clone" "$sha" >/dev/null || fail "expected SHA was not accepted"
    if verify_clone_sha "$clone" "0000000000000000000000000000000000000000" >/dev/null 2>&1; then
        fail "mismatched SHA was accepted"
    fi

    mkdir -p "$clone2"
    printf 'x\n' > "$clone2/keep"
    if clone_branch "$repo" main "$clone2" >/dev/null 2>&1; then
        fail "clone_branch accepted a non-empty destination"
    fi
    [ -f "$clone2/keep" ] || fail "non-empty destination was modified"
}

test_safe_rm_tree() {
    mkdir -p "$temp_dir/scratch/nested"
    printf 'x\n' > "$temp_dir/scratch/nested/file"
    safe_rm_tree "$temp_dir/scratch" || fail "safe_rm_tree refused a dedicated temp tree"
    [ ! -e "$temp_dir/scratch" ] || fail "safe_rm_tree did not remove the tree"

    local bad
    for bad in "" "." ".." "/" "/tmp" "/etc" "/opt"; do
        if safe_rm_tree "$bad" >/dev/null 2>&1; then
            fail "safe_rm_tree accepted '$bad'"
        fi
    done
}

test_redact_stream() {
    local input out
    input=$(cat <<'IN'
DB_URL=postgres://user:secret@db:5432/betterdesk
DEFAULT_ADMIN_PASSWORD=hunter2
api_key=abcd1234
Authorization: Bearer eyJhbGciOi.xyz.sig
ldap.bind_password=enc:v1:deadbeef:bm9uY2U=:Y2lwaGVy
REMOTE_TARGET_VAULT_KEY=luV1Rz-JO7rS9xQ2w
KEYS_PATH=/opt/betterdesk/keys
-----BEGIN OPENSSH PRIVATE KEY-----
b3BlbnNzaC1rZXktdjEAAAAA
IN
)
    out=$(printf '%s\n' "$input" | redact_stream)
    [[ "$out" != *secret* ]] || fail "postgres password leaked"
    [[ "$out" != *hunter2* ]] || fail "admin password leaked"
    [[ "$out" != *abcd1234* ]] || fail "api key leaked"
    [[ "$out" != *eyJhbGciOi* ]] || fail "bearer token leaked"
    [[ "$out" != *Y2lwaGVy* ]] || fail "sealed value leaked"
    [[ "$out" != *luV1Rz-JO7rS9xQ2w* ]] || fail "vault key leaked"
    [[ "$out" == *'REMOTE_TARGET_VAULT_KEY=[REDACTED]'* ]] || fail "vault key not redacted: $out"
    [[ "$out" == *'KEYS_PATH=/opt/betterdesk/keys'* ]] || fail "non-secret path over-redacted: $out"
    [[ "$out" != *b3BlbnNzaC1rZXktdjEAAAAA* ]] || fail "private key body leaked"
    [[ "$out" == *'DB_URL=postgres://[REDACTED]'* ]] || fail "postgres URL not redacted: $out"
    [[ "$out" == *'DEFAULT_ADMIN_PASSWORD=[REDACTED]'* ]] || fail "password not redacted: $out"
    [[ "$out" == *'ldap.bind_password=[REDACTED]'* ]] || fail "envelope not redacted: $out"
    [ "$(printf 'enc:v1:deadbeef:bm9uY2U=:Y2lwaGVy\n' | redact_stream)" = 'enc:v1:[REDACTED]' ] \
        || fail "bare envelope not redacted"
}

test_self_update() {
    local target="$temp_dir/betterdesk.sh" good="$temp_dir/good.sh" bad="$temp_dir/bad.sh"
    printf '#!/bin/bash\nBETTERDESK_SH_REVISION="old"\n' > "$target"
    chmod +x "$target"
    printf '#!/bin/bash\nBETTERDESK_SH_REVISION="new"\n' > "$good"
    printf '#!/bin/bash\nif then\n' > "$bad"

    installer_self_update "$target" "$good" --branch dev --expect-sha abc123 >/dev/null \
        || fail "self-update rejected a valid script"
    grep -q 'BETTERDESK_SH_REVISION="new"' "$target" || fail "target was not replaced"
    [ -x "$target" ] || fail "target lost its executable bit"
    [ -f "$target.update-meta" ] || fail "update metadata was not written"
    grep -q '^branch=dev$' "$target.update-meta" || fail "branch was not recorded"
    grep -q '^commit=abc123$' "$target.update-meta" || fail "commit was not recorded"

    if installer_self_update "$target" "$bad" >/dev/null 2>&1; then
        fail "self-update accepted a script failing bash -n"
    fi
    grep -q 'BETTERDESK_SH_REVISION="new"' "$target" || fail "failed update modified the target"

    local good_sha
    good_sha=$(installer_file_sha256 "$good")
    if installer_self_update "$target" "$good" --strict-sha \
        "0000000000000000000000000000000000000000000000000000000000000000" >/dev/null 2>&1; then
        fail "strict sha mismatch was accepted"
    fi
    installer_self_update "$target" "$good" --strict-sha "$good_sha" >/dev/null \
        || fail "strict sha match was rejected"
}

# The classic text menu and the arrow-key TUI must expose the same actions, and
# every action needs a dispatch branch. Parsing is static so this runs on CI
# without a terminal.
menu_parity() {
    local file="$1" classic tui action lower upper
    classic=$(awk '/^show_menu\(\) \{/{f=1} f&&/^\}/{f=0} f' "$file" \
        | LC_ALL=C sed -n 's/^[[:space:]]*echo "  \([0-9A-Za-z]\)\..*/\1/p' \
        | tr '[:lower:]' '[:upper:]' | sort -u)
    tui=$(awk '/menu_actions=\(/{f=1} f{print} f&&/\)$/{exit}' "$file" \
        | sed -E 's/.*menu_actions=\( *(.*[^ ]) *\).*/\1/' \
        | tr ' ' '\n' | grep -v '^$' | tr '[:lower:]' '[:upper:]' | sort -u)
    [ -n "$classic" ] || fail "$file: no classic menu entries found"
    [ -n "$tui" ] || fail "$file: no TUI menu actions found"
    [ "$classic" = "$tui" ] || fail "$file: classic menu ($(echo $classic)) != TUI ($(echo $tui))"

    local case_block
    # Several functions show prompts; the main dispatch is the last
    # `case $choice in` block in the file.
    case_block=$(awk '
        /case \$choice in/ { buf=""; f=1 }
        f { buf = buf $0 "\n" }
        f && /^[[:space:]]*esac/ { last = buf; f=0 }
        END { printf "%s", last }
    ' "$file")
    for action in $tui; do
        case "$action" in
            [0-9])
                printf '%s\n' "$case_block" | grep -qE "^[[:space:]]*$action\)" \
                    || fail "$file: action $action has no dispatch branch"
                ;;
            *)
                lower=$(printf '%s' "$action" | tr '[:upper:]' '[:lower:]')
                upper="$action"
                printf '%s\n' "$case_block" | grep -qE "\[$upper$lower\]\)" \
                    || fail "$file: action $action has no dispatch branch"
                ;;
        esac
    done
}

menu_parity_ps() {
    local file="$1" classic tui action
    classic=$(tr -d '\r' < "$file" \
        | awk '/^function Show-Menu \{/{f=1} f&&/^\}/{f=0} f' \
        | LC_ALL=C sed -n 's/.*Write-Host "  \([0-9A-Za-z]\)\..*/\1/p' \
        | tr '[:lower:]' '[:upper:]' | sort -u)
    tui=$(tr -d '\r' < "$file" \
        | awk '/\$menuActions = @\(/{f=1} f{print} f&&/\)$/{exit}' \
        | sed -E 's/.*@\((.*)\).*/\1/' | tr ',' '\n' \
        | tr -d ' "' | grep -v '^$' | tr '[:lower:]' '[:upper:]' | sort -u)
    [ -n "$classic" ] || fail "$file: no classic menu entries found"
    [ -n "$tui" ] || fail "$file: no TUI menu actions found"
    [ "$classic" = "$tui" ] || fail "$file: classic menu ($(echo $classic)) != TUI ($(echo $tui))"
    for action in $tui; do
        grep -qE "\"$action\" \{" "$file" \
            || fail "$file: action $action has no dispatch branch"
    done
}

test_menu_parity() {
    menu_parity "$SCRIPT_ROOT/betterdesk.sh"
    menu_parity "$SCRIPT_ROOT/betterdesk-docker.sh"
    menu_parity_ps "$SCRIPT_ROOT/betterdesk.ps1"
}

# The channel chosen at install time has to reach the console .env; each link
# in that chain is checked because a missing one silently falls back to main.
test_channel_persistence() {
    grep -q 'BETTERDESK_UPDATE_BRANCH="\$BETTERDESK_BRANCH"' "$SCRIPT_ROOT/install.sh" \
        || fail "install.sh does not pass the cloned branch to betterdesk.sh"
    grep -q 'BD_SUBST_UPDATE_GITHUB_BRANCH' "$SCRIPT_ROOT/betterdesk.sh" \
        || fail "betterdesk.sh does not substitute UPDATE_GITHUB_BRANCH"
    grep -q "'UPDATE_GITHUB_BRANCH'" "$SCRIPT_ROOT/web-nodejs/scripts/write-installer-env-subst.js" \
        || fail "write-installer-env-subst.js does not forward UPDATE_GITHUB_BRANCH"
}

test_status_json
test_clone_and_verify
test_safe_rm_tree
test_redact_stream
test_self_update
test_menu_parity
test_channel_persistence

# Read-only CLI entry points run without root, so CI can exercise them too.
test_status_cli() {
    local json
    json=$(bash "$SCRIPT_ROOT/betterdesk.sh" --status --json 2>/dev/null) \
        || fail "betterdesk.sh --status --json failed"
    case "$json" in
        \{*'"schema":"betterdesk.installer.status.v1"'*\}*) ;;
        *) fail "--status --json did not emit the status schema: $json" ;;
    esac
    local key
    for key in manager version branch install_status master_key problems; do
        [[ "$json" == *"\"$key\":"* ]] || fail "--status --json is missing '$key': $json"
    done
    [[ "$json" == *'"problems":['* ]] || fail "problems is not an array: $json"
}

test_diagnostics_bundle() {
    local out="$temp_dir/diag" archive listing
    archive=$(bash "$SCRIPT_ROOT/betterdesk.sh" --diagnostics-bundle --out "$out" --json 2>/dev/null) \
        || fail "betterdesk.sh --diagnostics-bundle failed"
    [ -f "$archive" ] || fail "bundle archive is missing: $archive"
    case "$archive" in
        "$out"/*.tar.gz) ;;
        *) fail "bundle archive was written outside --out: $archive" ;;
    esac
    listing=$(tar -tzf "$archive") || fail "bundle archive is unreadable"
    local entry
    for entry in README.txt status.json system.txt services.txt paths.txt; do
        [[ "$listing" == *"$entry"* ]] || fail "bundle is missing $entry"
    done
    [[ "$listing" != *units.raw* ]] || fail "unredacted unit file leaked into the bundle"
    # The README is the only guaranteed statement about local-only handling.
    tar -xzOf "$archive" ./README.txt | grep -q 'not uploaded anywhere' \
        || fail "bundle README does not state that nothing is uploaded"
}

test_status_cli
test_diagnostics_bundle
printf 'PASS: installer library tests\n'
