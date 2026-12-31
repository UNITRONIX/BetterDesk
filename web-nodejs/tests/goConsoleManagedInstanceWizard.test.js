'use strict';

const path = require('path');

const goWeb = path.join(__dirname, '..', '..', 'betterdesk-server', 'web');
const M = require(path.join(goWeb, 'assets', 'js', 'managed_instance.js'));
const W = require(path.join(goWeb, 'assets', 'js', 'wizard.js'));

function baremetalCaps(overrides) {
    return Object.assign({
        environment: 'baremetal',
        operations: {
            read_config: true, write_config: true, write_tls: true,
            restore: true, restart: true, pull: false
        },
        reasons: {},
        services: ['betterdesk-console', 'betterdesk-server'],
        restart_supported: true,
        config: {
            path: '/opt/BetterDeskConsole/.env',
            exists: true,
            values: {
                PUBLIC_SERVER_ID: 'old.example.com',
                SIGNAL_PORT: '21116',
                RELAY_PORT: '21117',
                PORT: '5000',
                HTTPS_ENABLED: 'false',
                SSL_CERT_PATH: '/opt/rustdesk/ssl/betterdesk.crt',
                SSL_KEY_PATH: '/opt/rustdesk/ssl/betterdesk.key'
            },
            schema: []
        },
        tls: {
            enabled: false,
            cert_path: '/opt/rustdesk/ssl/betterdesk.crt',
            key_path: '/opt/rustdesk/ssl/betterdesk.key',
            supports_pem_upload: true
        }
    }, overrides || {});
}

function dockerCaps(options) {
    options = options || {};
    const mounted = options.mounted === true;
    const channel = options.channel === true;
    const values = mounted ? {
        PUBLIC_SERVER_ID: 'container.example.com',
        SIGNAL_PORT: '21116',
        HTTPS_ENABLED: 'false'
    } : {};
    return {
        environment: 'docker',
        operations: {
            read_config: mounted,
            write_config: mounted,
            write_tls: false,
            restore: mounted,
            restart: channel,
            pull: channel
        },
        reasons: {
            write_tls: 'docker_environment',
            read_config: mounted ? '' : 'docker_config_not_mounted',
            write_config: mounted ? '' : 'docker_config_not_mounted',
            restart: channel ? '' : 'docker_host_channel_unavailable',
            pull: channel ? '' : 'docker_host_channel_unavailable'
        },
        services: channel ? ['betterdesk'] : [],
        restart_supported: channel,
        config: {
            path: mounted ? '/app/data/managed-instance.env' : undefined,
            paths: mounted ? ['/app/data/managed-instance.env'] : [],
            exists: mounted,
            values,
            schema: []
        },
        tls: { enabled: false, supports_pem_upload: false },
        docker: {
            hot_settings: true,
            restart_channel: channel,
            compose_command: 'docker compose pull && docker compose up -d',
            restart_command: 'docker compose up -d --force-recreate',
            hot_settings_url: '/settings'
        }
    };
}

describe('Go console managed-instance wizard — capability-driven steps', () => {
    test('derives capability flags per environment', () => {
        const bare = M.capabilityFlags(baremetalCaps());
        expect(bare).toMatchObject({
            environment: 'baremetal', docker: false, writeConfig: true, writeTls: true,
            restart: true, pull: false, tlsUpload: true, restartChannel: false
        });

        const noConfig = M.capabilityFlags(dockerCaps({}));
        expect(noConfig).toMatchObject({
            environment: 'docker', docker: true, writeConfig: false, writeTls: false,
            restart: false, pull: false, tlsUpload: false, hotSettings: true,
            restartChannel: false, composeCommand: 'docker compose pull && docker compose up -d',
            restartCommand: 'docker compose up -d --force-recreate', hotSettingsURL: '/settings'
        });

        const mounted = M.capabilityFlags(dockerCaps({ mounted: true, channel: true }));
        expect(mounted).toMatchObject({
            writeConfig: true, writeTls: false, restart: true, pull: true,
            restartChannel: true, tlsUpload: false, mountedConfig: true,
            configPath: '/app/data/managed-instance.env'
        });
    });

    test('renders only supported operations per environment', () => {
        expect(M.buildStepPlan(baremetalCaps())).toEqual(['address', 'ports', 'tls', 'config', 'services', 'preview']);
        expect(M.buildStepPlan(dockerCaps({}))).toEqual(['guidance']);
        expect(M.buildStepPlan(dockerCaps({ mounted: true }))).toEqual(['address', 'ports', 'tls', 'config', 'services', 'preview']);
        expect(M.buildStepPlan(dockerCaps({ mounted: true, channel: true }))).toEqual(['address', 'ports', 'tls', 'config', 'services', 'preview']);

        // Bare-metal without hostd managed-instance allow-list shows guidance only.
        const unavailable = baremetalCaps({ operations: {}, restart_supported: false, config: { paths: [], values: {} } });
        expect(M.buildStepPlan(unavailable)).toEqual(['guidance']);
        expect(M.buildStepPlan({ environment: 'baremetal', operations: {} })).toEqual(['guidance']);
    });
});

describe('Go console managed-instance wizard — state, payload and validation', () => {
    test('builds initial state from capability values', () => {
        const initial = M.createInitialState({ capabilities: baremetalCaps() });
        expect(initial).toMatchObject({
            server_address: 'old.example.com',
            relay_address: '',
            api_url: '',
            signal_port: 21116,
            relay_port: 21117,
            console_port: 5000,
            tls_enabled: false,
            tls_cert_path: '/opt/rustdesk/ssl/betterdesk.crt',
            tls_key_path: '/opt/rustdesk/ssl/betterdesk.key',
            tls_cert_pem: '',
            tls_key_pem: '',
            restart_after_apply: true,
            pull_image: false,
            _environment: 'baremetal'
        });
        expect(Number.isNaN(initial.https_port)).toBe(true);
        expect(initial._api_port_key).toBe('GO_API_PORT');
        expect(initial._tls_cert_key).toBe('SSL_CERT_PATH');

        const docker = M.createInitialState({ capabilities: dockerCaps({ mounted: true }) });
        expect(docker).toMatchObject({
            server_address: 'container.example.com',
            signal_port: 21116,
            _environment: 'docker'
        });
        expect(M.createInitialState({ capabilities: {} }).server_address).toBe('');
    });

    test('maps changed fields to allow-listed env keys and keeps PEM ephemeral', () => {
        const caps = baremetalCaps();
        const initial = M.createInitialState({ capabilities: caps });
        const state = Object.assign({}, initial, {
            server_address: 'new.example.com',
            signal_port: 21117,
            tls_enabled: true,
            billing_timezone: 'Europe/Warsaw',
            tls_cert_pem: 'CERT-PEM',
            tls_key_pem: 'KEY-PEM'
        });
        const payload = M.buildInstancePayload(state, initial, caps);
        expect(payload).toEqual({
            config: {
                PUBLIC_SERVER_ID: 'new.example.com',
                SIGNAL_PORT: '21117',
                HTTPS_ENABLED: 'true',
                BILLING_TIMEZONE: 'Europe/Warsaw'
            },
            restart: true,
            tls: { cert_pem: 'CERT-PEM', key_pem: 'KEY-PEM' }
        });
        expect(payload.config.SSL_CERT_PATH).toBeUndefined();
        expect(payload.config.PORT).toBeUndefined();

        // Docker mounted config never sends a TLS upload payload or pull without a channel.
        const dockerCapsMounted = dockerCaps({ mounted: true });
        const dockerInitial = M.createInitialState({ capabilities: dockerCapsMounted });
        const dockerState = Object.assign({}, dockerInitial, {
            server_address: 'x.example.com',
            tls_cert_pem: 'CERT-PEM',
            tls_key_pem: 'KEY-PEM',
            pull_image: true
        });
        const dockerPayload = M.buildInstancePayload(dockerState, dockerInitial, dockerCapsMounted);
        expect(dockerPayload).toEqual({
            config: { PUBLIC_SERVER_ID: 'x.example.com' },
            restart: true
        });
        expect(dockerPayload.tls).toBeUndefined();
        expect(dockerPayload.pull).toBeUndefined();

        // Pull is sent only for Docker with a configured channel.
        const channelCaps = dockerCaps({ mounted: true, channel: true });
        const channelInitial = M.createInitialState({ capabilities: channelCaps });
        const channelState = Object.assign({}, channelInitial, { pull_image: true });
        const channelPayload = M.buildInstancePayload(channelState, channelInitial, channelCaps);
        expect(channelPayload.pull).toBe(true);
        expect(channelPayload.config).toEqual({});
    });

    test('uses the existing API_PORT key when that is what the config holds', () => {
        const caps = baremetalCaps();
        caps.config.values = { API_PORT: '21114' };
        const initial = M.createInitialState({ capabilities: caps });
        expect(initial.api_port).toBe(21114);
        expect(initial._api_port_key).toBe('API_PORT');
        const state = Object.assign({}, initial, { api_port: 21115 });
        const payload = M.buildInstancePayload(state, initial, caps);
        expect(payload.config).toEqual({ API_PORT: '21115' });
    });

    test('validates ports, URLs, timezones and TLS pair completeness', () => {
        const caps = baremetalCaps();
        const initial = M.createInitialState({ capabilities: caps });
        expect(M.validateStepState(initial, initial, caps)).toBe('');
        expect(M.validateStepState(Object.assign({}, initial, { signal_port: 0 }), initial, caps)).not.toBe('');
        expect(M.validateStepState(Object.assign({}, initial, { relay_port: 70000 }), initial, caps)).not.toBe('');
        expect(M.validateStepState(Object.assign({}, initial, { console_port: 'abc' }), initial, caps)).not.toBe('');
        expect(M.validateStepState(Object.assign({}, initial, { api_url: 'ftp://x' }), initial, caps)).not.toBe('');
        expect(M.validateStepState(Object.assign({}, initial, { server_address: 'bad host' }), initial, caps)).not.toBe('');
        expect(M.validateStepState(Object.assign({}, initial, { tz: 'Not/A/Zone!' }), initial, caps)).not.toBe('');
        expect(M.validateStepState(Object.assign({}, initial, { tls_cert_pem: 'CERT' }), initial, caps)).not.toBe('');
        expect(M.validateStepState(Object.assign({}, initial, { tls_cert_pem: 'CERT', tls_key_pem: 'KEY' }), initial, caps)).toBe('');
        // Docker guidance has no editable state to validate.
        expect(M.validateStepState({}, {}, dockerCaps({}))).toBe('');
    });

    test('flags critical changes only when an apply would write something', () => {
        const caps = baremetalCaps();
        const initial = M.createInitialState({ capabilities: caps });
        expect(M.isCriticalChange(initial, initial, caps)).toBe(false);
        expect(M.isCriticalChange(initial, Object.assign({}, initial, { server_address: 'new.example.com' }), caps)).toBe(true);
        expect(M.isCriticalChange(initial, Object.assign({}, initial, { tls_key_pem: 'K', tls_cert_pem: 'C' }), caps)).toBe(true);
        expect(M.isCriticalChange(initial, Object.assign({}, initial, { http_redirect_https: true }), caps)).toBe(true);

        const dockerCapsNoConfig = dockerCaps({});
        const dockerInitial = M.createInitialState({ capabilities: dockerCapsNoConfig });
        expect(M.isCriticalChange(dockerInitial, Object.assign({}, dockerInitial, { server_address: 'ignored.example.com' }), dockerCapsNoConfig)).toBe(false);

        const dockerMounted = dockerCaps({ mounted: true });
        const mountedInitial = M.createInitialState({ capabilities: dockerMounted });
        expect(M.isCriticalChange(mountedInitial, Object.assign({}, mountedInitial, { server_address: 'x.example.com' }), dockerMounted)).toBe(true);
    });
});

describe('Go console managed-instance wizard — plan, apply flow and Docker guidance', () => {
    test('calls plan before apply and completes through the Go endpoints', () => {
        const caps = baremetalCaps();
        const initial = M.createInitialState({ capabilities: caps });
        const state = Object.assign({}, initial, { server_address: 'new.example.com' });
        const flow = M.buildApplyFlow(initial, state, caps);
        expect(flow.plan).toEqual({
            id: 'plan', method: 'POST', url: '/api/panel/instance/plan',
            body: { config: { PUBLIC_SERVER_ID: 'new.example.com' }, restart: true }
        });
        expect(flow.apply).toEqual({
            id: 'apply', method: 'POST', url: '/api/panel/instance/apply',
            body: { config: { PUBLIC_SERVER_ID: 'new.example.com' }, restart: true }
        });
        expect(flow.complete.url).toBe('/api/panel/deployment/wizards/managed-instance/complete');
        expect(flow.plan.url).not.toBe(flow.apply.url);
        const known = new Set(Object.values(M.ENDPOINTS));
        [flow.plan, flow.apply, flow.complete].forEach((op) => expect(known.has(op.url)).toBe(true));
    });

    test('renders the dry-run plan diff, warnings, restart impact and backup path', () => {
        const plan = {
            environment: 'docker',
            config_path: '/app/data/managed-instance.env',
            backup_path: '/app/data/managed-instance.env.bak-20261231-120000.000',
            diff: {
                config: [
                    { key: 'PUBLIC_SERVER_ID', old: 'old.example.com', new: 'new.example.com' },
                    { key: 'SIGNAL_PORT', old: '21116', new: '21117' }
                ]
            },
            warnings: [
                { code: 'public_address_change', severity: 'warning', message: 'Changing the advertised address changed DNS and TLS.' },
                { code: 'restart_required', severity: 'warning', message: 'Restart is required after applying.' }
            ],
            required_restarts: ['betterdesk'],
            restart: true,
            restart_required: true,
            compose_command: 'docker compose up -d --force-recreate'
        };
        const html = M.renderPlanHtml(plan, dockerCaps({ mounted: true }));
        expect(html).toContain('data-mi-plan-diff');
        expect(html).toContain('old.example.com');
        expect(html).toContain('new.example.com');
        expect(html).toContain('data-warning-code="public_address_change"');
        expect(html).toContain('data-mi-restart-required');
        expect(html).toContain('docker compose up -d --force-recreate');
        expect(html).toContain(plan.backup_path);
        expect(html).toContain('data-mi-plan-backup');
    });

    test('shows exact Docker compose guidance without requiring docker.sock', () => {
        const caps = dockerCaps({});
        const html = M.guideHtml(caps);
        expect(html).toContain('data-mi-compose-command');
        expect(html).toContain('docker compose pull &amp;&amp; docker compose up -d');
        expect(html).toContain('docker compose up -d --force-recreate');
        expect(html).toContain('data-mi-guidance-docker');
        expect(html).toContain('/settings');
        expect(html).toContain('docker.sock');
        expect(html).toMatch(/No docker\.sock mount is required or used/);
        expect(html).not.toContain('data-mi-plan');
        expect(M.dockerGuideCommands(caps)).toEqual({
            compose: 'docker compose pull && docker compose up -d',
            restart: 'docker compose up -d --force-recreate'
        });

        const bareUnavailable = M.guideHtml({ environment: 'baremetal', operations: {}, reasons: { write_config: 'host_mode_off' } });
        expect(bareUnavailable).toContain('HOST_UPDATE_MODE=hostd');
        expect(bareUnavailable).toContain('host_mode_off');
        expect(bareUnavailable).not.toContain('data-mi-guidance-docker');
    });

    test('renders apply result with restart-required guidance and rollback hint', () => {
        const html = M.applyResultHtml({
            applied: true,
            changed: true,
            restart_required: true,
            compose_command: 'docker compose up -d --force-recreate',
            backup_path: '/app/data/managed-instance.env.bak-1',
            steps: [{ step: 'write_config', ok: true }, { step: 'restart', ok: true, service: 'betterdesk' }]
        }, dockerCaps({ mounted: true }));
        expect(html).toContain('data-mi-apply-restart-required');
        expect(html).toContain('docker compose up -d --force-recreate');
        expect(html).toContain('data-mi-apply-backup');
        expect(html).toContain('data-mi-apply-steps');
        expect(html).toContain('A backup of the configuration is written before any change');

        const noChanges = M.applyResultHtml({ no_changes: true }, dockerCaps({}));
        expect(noChanges).toContain('nothing to write');
    });
});

describe('Go console managed-instance wizard — draft secret exclusion', () => {
    test('marks both PEM fields as secret and strips them before saving a draft', async () => {
        expect(M.SECRET_FIELDS).toEqual(['tls_cert_pem', 'tls_key_pem']);
        expect(M.DRAFT_FIELDS).toContain('tls_cert_pem');
        expect(M.DRAFT_FIELDS).toContain('tls_key_pem');

        const saved = [];
        const saver = W.createDraftAutosaver({
            wizardId: 'managed-instance',
            secretFields: M.SECRET_FIELDS,
            storage: null,
            save: (payload) => { saved.push(payload); return Promise.resolve({}); },
            load: () => Promise.resolve(null),
            remove: () => Promise.resolve({})
        });
        saver.schedule({
            server_address: 'draft.example.com',
            signal_port: 21116,
            https_port: NaN,
            tls_enabled: true,
            tls_cert_pem: '-----BEGIN CERTIFICATE-----\nSECRET-CERT\n-----END CERTIFICATE-----',
            tls_key_pem: '-----BEGIN PRIVATE KEY-----\nSECRET-KEY\n-----END PRIVATE KEY-----',
            _environment: 'baremetal',
            _tls_cert_key: 'SSL_CERT_PATH'
        });
        await saver.saveNow({
            server_address: 'draft.example.com',
            signal_port: 21116,
            https_port: NaN,
            tls_enabled: true,
            tls_cert_pem: '-----BEGIN CERTIFICATE-----\nSECRET-CERT\n-----END CERTIFICATE-----',
            tls_key_pem: '-----BEGIN PRIVATE KEY-----\nSECRET-KEY\n-----END PRIVATE KEY-----',
            _environment: 'baremetal'
        });
        expect(saved.length).toBe(1);
        expect(saved[0]).toEqual({
            server_address: 'draft.example.com',
            signal_port: 21116,
            tls_enabled: true
        });
        const dumped = JSON.stringify(saved);
        expect(dumped).not.toContain('BEGIN CERTIFICATE');
        expect(dumped).not.toContain('SECRET-CERT');
        expect(dumped).not.toContain('BEGIN PRIVATE KEY');
        expect(dumped).not.toContain('SECRET-KEY');
        expect(dumped).not.toContain('_environment');
    });
});
