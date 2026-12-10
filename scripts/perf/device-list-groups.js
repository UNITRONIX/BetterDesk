/**
 * Device list group loading: N+1 vs batched.
 *
 * GET /api/devices used to call db.getDeviceGroupsForPeer once per device, so a
 * page with N rows issued N statements against auth.db. This benchmark measures
 * that difference against a real SQLite database, because the Go benchmark
 * harness only covers the Go API and cannot see a console-side query pattern.
 *
 *   node scripts/perf/device-list-groups.js [peerCount]
 *
 * Prints total time and statement count for both paths, so the comparison is a
 * number rather than a claim.
 */

'use strict';

const os = require('os');
const path = require('path');
const fs = require('fs');

const PEER_COUNT = Number(process.argv[2] || 500);
const GROUPS_PER_PEER = 2;

async function main() {
    const { getAdapter } = require('../../web-nodejs/services/dbAdapter');

    const dbPath = path.join(os.tmpdir(), `bd-devlist-${Date.now()}.db`);
    const adapter = getAdapter({
        dbPath,
        authDbPath: null,
        dataDir: path.dirname(dbPath),
    });
    await adapter.init();

    // Seed: PEER_COUNT peers, each in GROUPS_PER_PEER groups.
    const groups = [];
    for (let g = 0; g < Math.max(3, GROUPS_PER_PEER); g += 1) {
        groups.push(await adapter.createDeviceGroup({ name: `Bench group ${g}`, source_type: 'manual' }));
    }
    const peerIds = [];
    for (let i = 0; i < PEER_COUNT; i += 1) {
        const id = `BENCHPEER${String(i).padStart(8, '0')}`;
        peerIds.push(id);
        for (let g = 0; g < GROUPS_PER_PEER; g += 1) {
            await adapter.addDeviceToGroup(groups[g % groups.length].guid, id);
        }
    }

    // Count statements by wrapping the SQLite driver handle the adapter exposes.
    function countStatements(handle) {
        const original = handle.prepare.bind(handle);
        const stats = { prepared: 0 };
        handle.prepare = (sql) => {
            stats.prepared += 1;
            return original(sql);
        };
        return stats;
    }

    const handle = typeof adapter.getSqliteMainDb === 'function'
        ? adapter.getSqliteMainDb()
        : null;

    async function measure(label, fn) {
        // Warm the prepared-statement cache so the first run is not penalised.
        await fn();
        const stats = handle ? countStatements(handle) : { prepared: 0 };
        const started = process.hrtime.bigint();
        const result = await fn();
        const elapsedMs = Number(process.hrtime.bigint() - started) / 1e6;
        if (handle) handle.prepare = Object.getPrototypeOf(handle).prepare.bind(handle);
        return { label, elapsedMs, statements: stats.prepared, peers: result.size || result.length };
    }

    // Path A: one query per peer (the previous implementation).
    const perPeer = await measure('per-peer lookup', async () => {
        const map = new Map();
        for (const id of peerIds) {
            map.set(id, await adapter.getDeviceGroupsForPeer(id));
        }
        return map;
    });

    // Path B: one query for the whole page (the current implementation).
    const batched = await measure('batched lookup', async () => {
        return adapter.getDeviceGroupsForPeers(peerIds);
    });

    const speedup = perPeer.elapsedMs / batched.elapsedMs;
    const statementReduction = perPeer.statements / Math.max(1, batched.statements);

    console.log('');
    console.log(`Device list group loading — ${PEER_COUNT} peers, ${GROUPS_PER_PEER} groups each`);
    console.log('');
    console.log(`  ${perPeer.label.padEnd(20)} ${perPeer.elapsedMs.toFixed(2).padStart(9)} ms  ${String(perPeer.statements).padStart(6)} statements`);
    console.log(`  ${batched.label.padEnd(20)} ${batched.elapsedMs.toFixed(2).padStart(9)} ms  ${String(batched.statements).padStart(6)} statements`);
    console.log('');
    console.log(`  time:       ${speedup.toFixed(1)}x faster`);
    console.log(`  statements: ${statementReduction.toFixed(0)}x fewer`);
    console.log('');

    await adapter.close();
    try { fs.unlinkSync(dbPath); } catch (_) { /* best effort */ }
}

main().catch((err) => {
    console.error('benchmark failed:', err);
    process.exit(1);
});
