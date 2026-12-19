#!/bin/sh
# BetterDesk Helpdesk client configuration helper (Linux and macOS).
#
# Relocates the signed connection config (base64 of [64-byte signature][canonical
# JSON]) out of the plaintext file into the platform secret store, then deletes
# the plaintext copy:
#
#   Linux   secret-tool lookup service betterdesk account config  (libsecret)
#   macOS   security find-generic-password -s BetterDeskClient -a "$USER"
#
# The BetterDesk Client verifies the Ed25519 signature against the key pinned in
# the binary whenever it reads the config back; this helper only protects the
# blob at rest. Run once per installation:
#
#   sh setup.sh <config.b64>
set -eu

CONFIG_PATH="${1:-}"
if [ -z "$CONFIG_PATH" ]; then
    echo "usage: sh setup.sh <config.b64>" >&2
    exit 1
fi
if [ ! -f "$CONFIG_PATH" ]; then
    echo "config file not found: $CONFIG_PATH" >&2
    exit 1
fi

# Strip trailing CR/LF so the stored blob matches the signed bytes exactly.
PAYLOAD=$(tr -d '\r\n' < "$CONFIG_PATH")
if [ -z "$PAYLOAD" ]; then
    echo "config file is empty" >&2
    exit 1
fi

OS=$(uname -s)
case "$OS" in
    Darwin)
        if ! command -v security >/dev/null 2>&1; then
            echo "keyring_unavailable: the macOS keychain tool 'security' is required" >&2
            exit 2
        fi
        security delete-generic-password -s BetterDeskClient -a "$(whoami)" >/dev/null 2>&1 || true
        security add-generic-password \
            -s BetterDeskClient \
            -a "$(whoami)" \
            -l "BetterDesk client configuration" \
            -w "$PAYLOAD" \
            -U
        ;;
    Linux)
        if ! command -v secret-tool >/dev/null 2>&1; then
            echo "keyring_unavailable: secret-tool (libsecret) is required on Linux" >&2
            exit 2
        fi
        printf '%s' "$PAYLOAD" | secret-tool store \
            --label='BetterDesk client configuration' \
            service betterdesk \
            account config
        ;;
    *)
        echo "unsupported platform: $OS (use setup.ps1 on Windows)" >&2
        exit 1
        ;;
esac

rm -f "$CONFIG_PATH"
echo "BetterDesk client configuration stored in the platform secret store."