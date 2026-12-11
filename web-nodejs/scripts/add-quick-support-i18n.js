'use strict';

/**
 * One-off: add Quick Support keys to every locale file.
 *
 * English gets the real strings; other locales get the same English text as a
 * temporary fallback so no key is missing (i18n parity check stays green) while
 * translations are prepared. Run once; re-running is a no-op.
 */

const fs = require('fs');
const path = require('path');

const LANG_DIR = path.join(__dirname, '..', 'lang');

const NAV = { quick_support: 'Quick Support' };

const BLOCK = {
    title: 'Quick Support',
    subtitle: 'Create a support agent for this server. Every agent inherits this server and updates itself.',
    create_title: 'New agent',
    group_identity: 'Identity',
    name: 'Agent name',
    name_placeholder: 'ACME Support',
    name_hint: 'Shown to the person asking for help and used in the download page title.',
    client_version: 'Client version',
    client_version_hint: 'BetterDesk client release tag, for example support-v1.5.2. This is the client version, not the console version.',
    group_connection: 'Connection',
    server_host: 'Server address',
    server_host_hint: 'Public hostname or IP the agent connects to.',
    relay_host: 'Relay address',
    relay_placeholder: 'Leave empty to use the server address',
    api_port: 'API port',
    use_https: 'Use HTTPS',
    public_key: 'Server public key',
    public_key_hint: 'Filled automatically from this console when empty',
    public_key_auto: 'Leave empty to use this console server key.',
    group_session: 'Session',
    approve_mode: 'Approval mode',
    verification_method: 'Verification method',
    option_default: 'Server default',
    create_button: 'Build agent',
    use_defaults: 'Fill from this panel',
    creating: 'Creating agent…',
    created: 'Agent created',
    refresh: 'Refresh',
    list_title: 'Agents',
    list_hint: 'Agents created on this server. Download page works without a panel login.',
    list_empty: 'No agents yet',
    download_page: 'Download page',
    enable: 'Enable',
    disable: 'Disable',
    no_builds: 'No packages built yet',
    signing_blocked: 'Signing is not ready',
    signing_generic: 'Profiles signed by this console would be rejected by the client, so agent creation is disabled.',
    signing_signing_seed_missing: 'Set the custom-client signing seed for this console before creating agents.',
    signing_signing_seed_invalid: 'The configured signing seed is not a valid 32-byte key.',
    signing_signing_seed_key_mismatch: 'The signing seed does not match the public key embedded in released clients. Agents signed with it would stay full clients, so creation is blocked.',
    signing_signing_seed_write_failed: 'The signing seed could not be stored.',
    signing_failed: 'The agent profile could not be signed.',
    signing_not_ready: 'Signing is not ready.',
    errors: {
        name_required: 'Enter an agent name',
        client_tag_required: 'Enter a client version',
        client_tag_invalid: 'Use a client release tag such as support-v1.5.2',
        connection_invalid: 'Check the connection settings',
        agent_id_invalid: 'The agent identifier is not valid',
        agent_id_taken: 'An agent with this identifier already exists',
        not_found: 'Agent not found',
        signing_seed_missing: 'The signing seed is not configured',
        signing_seed_invalid: 'The signing seed is not valid',
        signing_seed_key_mismatch: 'The signing seed does not match the published client key',
        profile_signature_not_verified: 'The signed profile did not verify',
        signing_failed: 'Signing failed',
        server_host_required: 'Enter the server address',
        server_host_invalid: 'The server address is not valid',
        relay_host_required: 'Enter the relay address',
        api_port_invalid: 'The API port must be between 1 and 65535',
        public_key_required: 'Enter the server public key',
    },
};

function readJson(file) {
    return JSON.parse(fs.readFileSync(file, 'utf8'));
}

function writeJson(file, data) {
    fs.writeFileSync(file, `${JSON.stringify(data, null, 2)}\n`, 'utf8');
}

function main() {
    const files = fs.readdirSync(LANG_DIR).filter((name) => name.endsWith('.json'));
    let touched = 0;

    for (const name of files) {
        const file = path.join(LANG_DIR, name);
        const data = readJson(file);

        data.nav = data.nav || {};
        if (data.nav.quick_support === undefined) {
            data.nav.quick_support = NAV.quick_support;
        }

        if (!data.quick_support) {
            data.quick_support = JSON.parse(JSON.stringify(BLOCK));
        } else {
            // Merge so a later run only fills what is missing.
            for (const [key, value] of Object.entries(BLOCK)) {
                if (key === 'errors') {
                    data.quick_support.errors = data.quick_support.errors || {};
                    for (const [code, message] of Object.entries(value)) {
                        if (data.quick_support.errors[code] === undefined) {
                            data.quick_support.errors[code] = message;
                        }
                    }
                } else if (data.quick_support[key] === undefined) {
                    data.quick_support[key] = value;
                }
            }
        }

        writeJson(file, data);
        touched += 1;
    }

    console.log(`updated ${touched} locale files`);
}

main();
