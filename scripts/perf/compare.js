#!/usr/bin/env node
'use strict';

/**
 * Compare two baseline records produced by run-baseline.sh / .ps1.
 *
 *   node scripts/perf/compare.js scripts/perf/baseline.json scripts/perf/results/after-a3.json
 *
 * Prints ns/op, B/op and allocs/op deltas per benchmark. Exit code stays 0 so the
 * output can be pasted into a report; pass --fail-on-regression to make it a gate.
 */

const fs = require('fs');

function load(path) {
    return JSON.parse(fs.readFileSync(path, 'utf8'));
}

function fmt(value, digits = 1) {
    if (value === null || value === undefined) return 'n/a';
    return Number(value).toFixed(digits);
}

function delta(before, after) {
    if (!before || !after) return null;
    return ((after - before) / before) * 100;
}

function sign(pct) {
    if (pct === null) return '';
    return pct >= 0 ? '+' : '';
}

function line(label, before, after, unit, digits = 1) {
    const pct = delta(before, after);
    const trend = pct === null ? '' : pct < -2 ? ' (better)' : pct > 2 ? ' (worse)' : ' (same)';
    return `  ${label.padEnd(34)} ${fmt(before, digits).padStart(12)} -> ${fmt(after, digits).padStart(12)} ${unit.padEnd(10)} ${sign(pct)}${pct === null ? 'n/a' : fmt(pct, 1)}%${trend}`;
}

function main() {
    const [beforePath, afterPath] = process.argv.slice(2).filter((a) => !a.startsWith('--'));
    const failOnRegression = process.argv.includes('--fail-on-regression');

    if (!beforePath || !afterPath) {
        console.error('usage: node scripts/perf/compare.js <before.json> <after.json> [--fail-on-regression]');
        process.exit(2);
    }

    const before = load(beforePath);
    const after = load(afterPath);

    console.log(`before: ${before.label} @ ${String(before.commit || '').slice(0, 10)} (${before.recorded_at || 'unknown time'})`);
    console.log(`after:  ${after.label} @ ${String(after.commit || '').slice(0, 10)} (${after.recorded_at || 'unknown time'})`);
    console.log('');

    const beforeBench = before.benchmarks || {};
    const afterBench = after.benchmarks || {};
    const names = Object.keys(afterBench).sort();

    let regressions = 0;
    for (const name of names) {
        const b = beforeBench[name];
        const a = afterBench[name];
        if (!a) continue;
        if (!b) {
            console.log(`  ${name}: no baseline value (first measurement)`);
            continue;
        }
        console.log(name);
        console.log(line('ns/op', b.ns_per_op, a.ns_per_op, 'ns/op'));
        if (b.bytes_per_op || a.bytes_per_op) {
            console.log(line('B/op', b.bytes_per_op, a.bytes_per_op, 'B/op'));
        }
        if (b.allocs_per_op || a.allocs_per_op) {
            console.log(line('allocs/op', b.allocs_per_op, a.allocs_per_op, 'allocs/op', 0));
        }
        const pct = delta(b.ns_per_op, a.ns_per_op);
        if (pct !== null && pct > 10) regressions += 1;
        console.log('');
    }

    if (regressions > 0) {
        console.log(`${regressions} benchmark(s) more than 10% slower than the baseline.`);
    } else {
        console.log('No benchmark is more than 10% slower than the baseline.');
    }

    if (failOnRegression && regressions > 0) process.exit(1);
}

main();
