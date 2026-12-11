'use strict';

/**
 * End-to-end check: a profile signed by this console must verify against the
 * public key embedded in clients.
 *
 * This is the one failure mode the panel cannot detect on its own — a profile
 * signed with a seed that does not match the client key is silently discarded at
 * runtime, and the agent stays a full client. Run this after rotating keys or
 * pointing the console at a different BetterDesk-Client release.
 *
 * Usage:
 *   node scripts/verify-quick-support-chain.js
 *   BETTERDESK_CLIENT_REPO=../BetterDesk-Client node scripts/verify-quick-support-chain.js
 *   node scripts/verify-quick-support-chain.js --seed /path/seed --client-repo /path/repo
 */

const fs = require('fs');
const os = require('os');
const path = require('path');

const profileLib = require('../lib/agentProfile');

function defaultSeedPath() {
    if (process.platform === 'win32') {
        const base = process.env.LOCALAPPDATA || os.homedir();
        return path.join(base, 'BetterDesk', 'QS-signing', 'custom-client-signing.seed');
    }
    return path.join(os.homedir(), '.local', 'share', 'betterdesk', 'qs-signing', 'custom-client-signing.seed');
}

function parseArgs(argv) {
    const args = { seed: null, clientRepo: null };
    for (let i = 0; i < argv.length; i += 1) {
        if (argv[i] === '--seed') args.seed = argv[++i];
        else if (argv[i] === '--client-repo') args.clientRepo = argv[++i];
    }
    return args;
}

function main() {
    const args = parseArgs(process.argv.slice(2));
    const seedPath = args.seed
        || process.env.BETTERDESK_QS_SEED_PATH
        || defaultSeedPath();
    const clientRepo = args.clientRepo
        || process.env.BETTERDESK_CLIENT_REPO
        || path.resolve(__dirname, '..', '..', '..', 'BetterDesk-Client');

    const pubPath = path.join(clientRepo, 'res', 'betterdesk', 'custom-client-signing.pub');
    if (!fs.existsSync(seedPath)) {
        console.error(`Seed not found: ${seedPath}`);
        console.error('Generate one with: python scripts/new_custom_client_signing_pair.py');
        return 2;
    }
    if (!fs.existsSync(pubPath)) {
        console.error(`Client public key not found: ${pubPath}`);
        console.error('Point --client-repo at a BetterDesk-Client checkout.');
        return 2;
    }

    const seed = fs.readFileSync(seedPath, 'utf8').replace(/\s+/g, '');
    const embeddedPub = fs.readFileSync(pubPath, 'utf8').trim();

    const profile = profileLib.buildProfile({
        appName: 'Quick Support verification',
        connection: {
            server_host: 'verify.example.invalid',
            relay_host: 'verify.example.invalid:21117',
            api_server: 'https://verify.example.invalid',
            public_key: 'VERIFY-ONLY',
        },
        session: { approve_mode: 'both' },
    });

    let content;
    try {
        ({ content } = profileLib.signProfile(profile, seed));
    } catch (err) {
        console.error(`Cannot sign with this seed: ${err.code || err.message}`);
        return 2;
    }

    const verified = profileLib.verifyProfile(content, embeddedPub);
    console.log(`client public key : ${embeddedPub}`);
    console.log(`profile verifies  : ${verified.valid}`);
    if (verified.valid) {
        console.log(`conn-type         : ${verified.payload['conn-type']}`);
        console.log('PASS: profiles signed here are accepted by this client build.');
        return 0;
    }

    console.error(
        'FAIL: the client rejects profiles signed with this seed.\n'
        + 'The console and the built client embed different keys. Rebuild the client\n'
        + 'so it embeds res/betterdesk/custom-client-signing.pub, or point the console\n'
        + 'at the matching seed.'
    );
    return 1;
}

process.exit(main());
