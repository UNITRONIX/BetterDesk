'use strict';

/**
 * Verify the deployed signing chain end to end.
 *
 * Asks the instance server to sign a throwaway profile, then verifies the
 * result against the public key that same server published along with its
 * attestation. This is the one failure mode neither side can see on its own:
 * a console pointed at a server whose key the client rejects produces profiles
 * that are silently discarded, leaving the agent a full client.
 *
 * The private key never leaves the server, so this check needs no seed access.
 *
 * Usage:
 *   node scripts/verify-quick-support-chain.js
 *
 * Exit codes: 0 = chain verified, 1 = chain broken, 2 = cannot reach the server.
 */

const config = require('../config/config');

async function main() {
    const api = require('../services/betterdeskApi');
    const profileLib = require('../lib/agentProfile');

    const status = await api.getQuickSupportInstanceKeys();
    if (!status || status.success !== true || !status.data) {
        console.error('Cannot read instance keys from the server.');
        console.error(`  error: ${(status && status.error) || 'unknown'}`);
        console.error(`  api:   ${config.betterdeskApiUrl || '(not configured)'}`);
        console.error('Check that the server is running and the console API key is valid.');
        return 2;
    }

    const publishedKey = status.data.profile_key;
    if (!publishedKey) {
        console.error('The server did not publish a profile signing key.');
        return 1;
    }
    if (!status.data.attestation_available) {
        console.error('The server published a key without an attestation; agents cannot pin it.');
        return 1;
    }

    const payload = profileLib.buildProfile({
        appName: 'Quick Support verification',
        connection: {
            server_host: 'verify.example.invalid',
            relay_host: 'verify.example.invalid:21117',
            api_server: 'https://verify.example.invalid',
            public_key: 'VERIFY-ONLY',
        },
        session: { approve_mode: 'both' },
    });

    const signed = await api.signQuickSupportProfile(payload);
    if (!signed || signed.success !== true || !signed.data) {
        console.error('The server refused to sign the test profile.');
        console.error(`  error: ${(signed && signed.error) || 'unknown'}`);
        return 1;
    }
    if (signed.data.public_key !== publishedKey) {
        console.error('The signing key differs from the published key.');
        console.error(`  published: ${publishedKey}`);
        console.error(`  signed:    ${signed.data.public_key}`);
        return 1;
    }

    const verified = profileLib.verifyProfile(signed.data.signed, publishedKey);
    console.log(`instance host  : ${status.data.instance_host || '(unknown)'}`);
    console.log(`profile key    : ${publishedKey}`);
    console.log(`profile verifies: ${verified.valid}`);
    if (!verified.valid) {
        console.error('FAIL: the server produced a signature its own published key rejects.');
        return 1;
    }
    if (verified.payload['conn-type'] !== 'incoming') {
        console.error(`FAIL: signed profile is not incoming-only (conn-type=${verified.payload['conn-type']}).`);
        return 1;
    }
    console.log('PASS: profiles signed here verify against the key the server publishes.');
    return 0;
}

main()
    .then((code) => process.exit(code))
    .catch((err) => {
        console.error(`verification failed: ${err.message}`);
        process.exit(2);
    });
