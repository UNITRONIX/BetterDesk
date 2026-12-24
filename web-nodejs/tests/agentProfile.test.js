'use strict';

const nacl = require('tweetnacl');

const {
    normalizeServerHost,
    relayEndpointForHost,
    buildApiUrl,
    normalizeConnection,
} = require('../lib/agentConnection');
const {
    buildProfile,
    signProfile,
    verifyProfile,
    publicKeyFromSeed,
    decodeSeed,
    profileFingerprint,
} = require('../lib/agentProfile');

const TEST_SEED = Buffer.alloc(32, 7).toString('base64');

describe('agentConnection', () => {
    describe('normalizeServerHost', () => {
        test('strips scheme, path and port so the result is a bare host', () => {
            // A host carrying a scheme or port breaks the built API URL.
            expect(normalizeServerHost('https://desk.example.com:21114/api')).toEqual({
                valid: true,
                host: 'desk.example.com',
            });
            expect(normalizeServerHost('desk.example.com').host).toBe('desk.example.com');
            expect(normalizeServerHost('  192.168.1.10  ').host).toBe('192.168.1.10');
        });

        test('rejects empty and malformed hosts', () => {
            expect(normalizeServerHost('')).toEqual({
                valid: false,
                host: '',
                error: 'server_host_required',
            });
            expect(normalizeServerHost('not a host!').error).toBe('server_host_invalid');
            expect(normalizeServerHost('999.1.1.1').error).toBe('server_host_invalid');
        });
    });

    describe('relayEndpointForHost', () => {
        test('always emits an explicit port', () => {
            // A bare relay host makes the client dial the API port and every
            // session dies with a relay pair timeout.
            expect(relayEndpointForHost('desk.example.com')).toMatch(/^desk\.example\.com:\d+$/);
        });

        test('does not double a port that is already present', () => {
            expect(relayEndpointForHost('desk.example.com:21117')).toBe('desk.example.com:21117');
            expect(relayEndpointForHost('https://desk.example.com:21118')).toBe(
                'desk.example.com:21118'
            );
        });

        test('returns empty for empty input', () => {
            expect(relayEndpointForHost('')).toBe('');
        });
    });

    describe('buildApiUrl', () => {
        test('omits default ports and keeps explicit ones', () => {
            expect(buildApiUrl('desk.example.com', true, '443')).toBe('https://desk.example.com');
            expect(buildApiUrl('desk.example.com', false, '80')).toBe('http://desk.example.com');
            expect(buildApiUrl('desk.example.com', true, '21114')).toBe(
                'https://desk.example.com:21114'
            );
            expect(buildApiUrl('desk.example.com', false, '21121')).toBe(
                'http://desk.example.com:21121'
            );
        });
    });

    describe('normalizeConnection', () => {
        test('produces a complete connection section from minimal input', () => {
            const result = normalizeConnection({
                server_host: 'desk.example.com',
                use_https: true,
                api_port: '443',
                public_key: 'KEY',
            });
            expect(result.valid).toBe(true);
            expect(result.connection).toEqual({
                server_host: 'desk.example.com',
                relay_host: expect.stringMatching(/^desk\.example\.com:\d+$/),
                api_server: 'https://desk.example.com',
                api_port: '443',
                use_https: true,
                public_key: 'KEY',
            });
        });

        test('reports every missing required field', () => {
            const result = normalizeConnection({ server_host: '', public_key: '' });
            expect(result.valid).toBe(false);
            expect(result.errors).toEqual(
                expect.arrayContaining(['server_host_required', 'public_key_required'])
            );
        });

        test('rejects an out-of-range API port', () => {
            const result = normalizeConnection({
                server_host: 'desk.example.com',
                api_port: '70000',
                public_key: 'KEY',
            });
            expect(result.valid).toBe(false);
            expect(result.errors).toContain('api_port_invalid');
        });
    });
});

describe('agentProfile', () => {
    describe('seed handling', () => {
        test('accepts a 32-byte base64 seed and rejects anything else', () => {
            expect(decodeSeed(TEST_SEED)).toHaveLength(32);
            expect(decodeSeed('')).toBeNull();
            expect(decodeSeed('short')).toBeNull();
            expect(decodeSeed('not base64 !!!')).toBeNull();
        });

        test('derives the public key from the seed', () => {
            const publicKey = publicKeyFromSeed(TEST_SEED);
            const expected = Buffer.from(
                nacl.sign.keyPair.fromSeed(new Uint8Array(Buffer.from(TEST_SEED, 'base64')))
                    .publicKey
            ).toString('base64');
            expect(publicKey).toBe(expected);
        });
    });

    describe('buildProfile', () => {
        const connection = {
            server_host: 'desk.example.com',
            relay_host: 'desk.example.com:21117',
            api_server: 'https://desk.example.com',
            public_key: 'SERVERKEY',
        };

        test('puts mode keys top-level (they become HARD_SETTINGS) and connection in override', () => {
            const profile = buildProfile({ connection, appName: 'ACME Support' });
            // Top-level keys are the ones the client promotes to HARD_SETTINGS.
            expect(profile['conn-type']).toBe('incoming');
            expect(profile['disable-settings']).toBe('Y');
            expect(profile['app-name']).toBe('ACME Support');
            // Connection is locked so the end user cannot repoint the agent.
            expect(profile['override-settings']).toMatchObject({
                'custom-rendezvous-server': 'desk.example.com',
                'relay-server': 'desk.example.com:21117',
                'api-server': 'https://desk.example.com',
                key: 'SERVERKEY',
                'hide-server-settings': 'Y',
            });
        });

        test('enrollment is on by default and can be disabled explicitly', () => {
            expect(buildProfile({ connection })['betterdesk-instance-enrollment']).toBe('Y');
            expect(
                buildProfile({ connection, enrollment: false })['betterdesk-instance-enrollment']
            ).toBeUndefined();
        });

        test('session options are forwarded as override settings', () => {
            const profile = buildProfile({
                connection,
                session: {
                    approve_mode: 'both',
                    verification_method: 'use-both-passwords',
                    allow_quick_support_password: true,
                    allow_logon_screen_password: false,
                },
            });
            expect(profile['override-settings']).toMatchObject({
                'approve-mode': 'both',
                'verification-method': 'use-both-passwords',
                'allow-quick-support-password': 'Y',
                'allow-logon-screen-password': 'N',
            });
        });
    });

    describe('sign and verify', () => {
        test('a signed profile verifies with its own public key', () => {
            const connection = {
                server_host: 'desk.example.com',
                relay_host: 'desk.example.com:21117',
                api_server: 'https://desk.example.com',
                public_key: 'SERVERKEY',
            };
            const profile = buildProfile({ connection });
            const { content } = signProfile(profile, TEST_SEED);

            const result = verifyProfile(content, publicKeyFromSeed(TEST_SEED));
            expect(result.valid).toBe(true);
            expect(result.payload['conn-type']).toBe('incoming');
        });

        test('a profile signed by another key does not verify', () => {
            const profile = buildProfile({ connection: { server_host: 'desk.example.com' } });
            const { content } = signProfile(profile, TEST_SEED);
            const otherSeed = Buffer.alloc(32, 9).toString('base64');

            expect(verifyProfile(content, publicKeyFromSeed(otherSeed)).valid).toBe(false);
        });

        test('tampering with the payload invalidates the signature', () => {
            const profile = buildProfile({ connection: { server_host: 'desk.example.com' } });
            const { content } = signProfile(profile, TEST_SEED);
            const publicKey = publicKeyFromSeed(TEST_SEED);

            const raw = Buffer.from(content, 'base64');
            // Flip a byte inside the message, past the 64-byte signature.
            raw[raw.length - 2] ^= 0xff;
            expect(verifyProfile(raw.toString('base64'), publicKey).valid).toBe(false);
        });

        test('signing without a usable seed fails loudly', () => {
            expect(() => signProfile({ a: 1 }, '')).toThrow(/seed_invalid/);
            expect(() => signProfile({ a: 1 }, 'short')).toThrow(/seed_invalid/);
        });
    });

    describe('profileFingerprint', () => {
        test('is stable across key order and changes with the payload', () => {
            const a = { b: 1, a: 2 };
            const b = { a: 2, b: 1 };
            expect(profileFingerprint(a)).toBe(profileFingerprint(b));
            expect(profileFingerprint(a)).not.toBe(profileFingerprint({ a: 3, b: 1 }));
        });
    });
});

describe('agentConnection public endpoint defaults', () => {
    const fs = require('fs');
    const os = require('os');
    const path = require('path');
    const config = require('../config/config');
    const endpoints = require('../services/rustDeskPublicEndpointsService');
    const agentConnection = require('../lib/agentConnection');

    let tempDir;
    let previousHbbs;
    let previousEnv;

    beforeEach(() => {
        tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-qs-defaults-'));
        previousHbbs = config.hbbsApiUrl;
        previousEnv = {
            PUBLIC_SERVER_ID: process.env.PUBLIC_SERVER_ID,
            PUBLIC_RELAY_SERVER: process.env.PUBLIC_RELAY_SERVER,
            PUBLIC_API_URL: process.env.PUBLIC_API_URL,
            PANEL_PUBLIC_HOST: process.env.PANEL_PUBLIC_HOST,
        };
        delete process.env.PUBLIC_SERVER_ID;
        delete process.env.PUBLIC_RELAY_SERVER;
        delete process.env.PUBLIC_API_URL;
        delete process.env.PANEL_PUBLIC_HOST;
        endpoints._setPathsForTests({
            envPath: path.join(tempDir, 'console.env'),
            durablePath: path.join(tempDir, 'public-endpoints.env'),
            dataDir: tempDir,
        });
    });

    afterEach(() => {
        config.hbbsApiUrl = previousHbbs;
        for (const [key, value] of Object.entries(previousEnv)) {
            if (value === undefined) delete process.env[key];
            else process.env[key] = value;
        }
        endpoints._setPathsForTests(null);
        fs.rmSync(tempDir, { recursive: true, force: true });
    });

    test('PUBLIC_API_URL drives host, scheme and port and omits :443', () => {
        process.env.PUBLIC_API_URL = 'https://desk.example.com';
        expect(agentConnection.defaultServerHost()).toBe('desk.example.com');
        expect(agentConnection.defaultUseHttps()).toBe(true);
        expect(agentConnection.defaultApiPort()).toBe('443');

        const result = agentConnection.normalizeConnection({ public_key: 'KEY' });
        expect(result.valid).toBe(true);
        expect(result.connection.api_server).toBe('https://desk.example.com');
    });

    test('PUBLIC_API_URL keeps a non-default port', () => {
        process.env.PUBLIC_API_URL = 'https://api.example.com:21121';
        expect(agentConnection.defaultApiPort()).toBe('21121');
        const result = agentConnection.normalizeConnection({ public_key: 'KEY' });
        expect(result.connection.api_server).toBe('https://api.example.com:21121');
    });

    test('PUBLIC_SERVER_ID and PUBLIC_RELAY_SERVER supply the public host and relay', () => {
        process.env.PUBLIC_SERVER_ID = 'desk.example.com';
        process.env.PUBLIC_RELAY_SERVER = 'relay.example.com:21119';
        const result = agentConnection.normalizeConnection({ public_key: 'KEY' });
        expect(result.connection.server_host).toBe('desk.example.com');
        expect(result.connection.relay_host).toBe('relay.example.com:21119');
    });

    test('without PUBLIC_* a direct deployment keeps the :21114 API URL', () => {
        config.hbbsApiUrl = 'http://127.0.0.1:21114/api';
        expect(agentConnection.defaultServerHost()).toBe('127.0.0.1');
        expect(agentConnection.defaultApiPort()).toBe('21114');
        expect(agentConnection.defaultUseHttps()).toBe(false);
        const result = agentConnection.normalizeConnection({ public_key: 'KEY' });
        expect(result.connection.api_server).toBe('http://127.0.0.1:21114');
    });

    test('proxy request supplies https defaults when no PUBLIC_API_URL is set', () => {
        const defaults = agentConnection.requestConnectionDefaults({
            headers: {
                host: 'desk.example.com',
                'x-forwarded-proto': 'https',
            },
            protocol: 'http',
        });
        expect(defaults.server_host).toBe('desk.example.com');
        expect(defaults.use_https).toBe(true);
        expect(defaults.api_port).toBe('443');
    });

    test('direct http console request keeps 21114 instead of guessing the console port', () => {
        config.hbbsApiUrl = 'http://127.0.0.1:21114/api';
        const defaults = agentConnection.requestConnectionDefaults({
            headers: { host: '192.168.1.20:5000' },
            protocol: 'http',
        });
        expect(defaults.server_host).toBe('192.168.1.20');
        expect(defaults.use_https).toBe(false);
        expect(defaults.api_port).toBe('21114');
    });

    test('internal admin host does not replace the declared public client host', () => {
        process.env.PUBLIC_SERVER_ID = 'desk.example.com';
        const defaults = agentConnection.requestConnectionDefaults({
            headers: { host: 'betterdesk.domain.internal', 'x-forwarded-proto': 'https' },
            protocol: 'http',
        });
        expect(defaults.server_host).toBe('desk.example.com');
    });

    test('PANEL_PUBLIC_HOST alone is enough to hold the client host', () => {
        process.env.PANEL_PUBLIC_HOST = 'desk.example.com';
        const defaults = agentConnection.requestConnectionDefaults({
            headers: { host: 'console.internal:5000' },
            protocol: 'http',
        });
        expect(defaults.server_host).toBe('desk.example.com');
    });

    test('request host equal to the declared host still supplies scheme and port', () => {
        process.env.PUBLIC_SERVER_ID = 'desk.example.com';
        const defaults = agentConnection.requestConnectionDefaults({
            headers: { host: 'desk.example.com', 'x-forwarded-proto': 'https' },
            protocol: 'http',
        });
        expect(defaults.server_host).toBe('desk.example.com');
        expect(defaults.use_https).toBe(true);
        expect(defaults.api_port).toBe('443');
    });

    test('private-only names count as internal, LAN-routable addresses do not', () => {
        expect(agentConnection.isPrivateOnlyName('betterdesk.domain.internal')).toBe(true);
        expect(agentConnection.isPrivateOnlyName('desk.lan')).toBe(true);
        expect(agentConnection.isPrivateOnlyName('desk.home.arpa')).toBe(true);
        expect(agentConnection.isPrivateOnlyName('betterdesk-server')).toBe(true);
        expect(agentConnection.isPrivateOnlyName('desk.example.com')).toBe(false);
        expect(agentConnection.isPrivateOnlyName('192.168.1.20')).toBe(false);
        expect(agentConnection.isPrivateOnlyName('203.0.113.10')).toBe(false);

        expect(agentConnection.isLoopbackOrInternalHost('desk.internal')).toBe(true);
        expect(agentConnection.isLoopbackOrInternalHost('192.168.1.20')).toBe(false);
        expect(agentConnection.isLoopbackOrInternalHost('desk.example.com')).toBe(false);
    });
});
