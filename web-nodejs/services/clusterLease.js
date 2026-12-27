/**
 * Cluster leadership leases for Node background jobs.
 *
 * Jobs that must run once per cluster (alert evaluation, scheduled backups,
 * housekeeping, status sync, session cleanup) acquire a time-bounded lease in
 * the shared PostgreSQL database. The Go server uses the same cluster_leases
 * table and lease semantics. SQLite installs are single-instance and always
 * hold the lease.
 */
const os = require('os');
const { getAdapter, DB_TYPE } = require('./dbAdapter');

const DEFAULT_TTL_SECONDS = 15;

function isSharedDatabase() {
    return DB_TYPE === 'postgres' || DB_TYPE === 'postgresql';
}

function leaseTtlSeconds() {
    const raw = parseInt(process.env.CLUSTER_LEASE_TTL, 10);
    if (Number.isFinite(raw) && raw >= 3 && raw <= 3600) return raw;
    return DEFAULT_TTL_SECONDS;
}

function ownerInstanceId() {
    const envId = String(process.env.INSTANCE_ID || '').trim();
    if (envId) return envId.slice(0, 64);
    let host = 'node';
    try { host = os.hostname() || host; } catch (_) { /* ignore */ }
    // Stable per-host owner: two Node processes on the same host without
    // INSTANCE_ID still coordinate via distinct pids.
    return `node-${host}-${process.pid}`.replace(/[^A-Za-z0-9._-]/g, '_').slice(0, 64);
}

/**
 * Try to acquire (or renew) the named lease. Returns true when this process
 * currently owns the lease.
 * @param {string} name
 * @returns {Promise<boolean>}
 */
async function acquire(name) {
    const leaseName = String(name || '').trim();
    if (!leaseName) throw new Error('clusterLease: lease name is required');
    if (!isSharedDatabase()) return true;
    const adapter = getAdapter();
    if (!adapter || typeof adapter.clusterLeaseAcquire !== 'function') return true;
    try {
        const term = await adapter.clusterLeaseAcquire(leaseName, ownerInstanceId(), leaseTtlSeconds());
        return term !== null && term !== undefined;
    } catch (err) {
        // Missing cluster table during early startup: fail closed for background
        // jobs so two processes cannot both run them, but log once per call site.
        console.warn(`[clusterLease] acquire ${leaseName} failed: ${err.message}`);
        return false;
    }
}

/**
 * Release a lease owned by this process (graceful shutdown).
 * @param {string} name
 */
async function release(name) {
    if (!isSharedDatabase()) return false;
    const adapter = getAdapter();
    if (!adapter || typeof adapter.clusterLeaseRelease !== 'function') return false;
    try {
        return await adapter.clusterLeaseRelease(String(name), ownerInstanceId());
    } catch (err) {
        console.warn(`[clusterLease] release ${name} failed: ${err.message}`);
        return false;
    }
}

/**
 * Run fn only when this process holds the named lease. Returns
 * { skipped: true, reason: 'not_leader' } otherwise.
 * @template T
 * @param {string} name
 * @param {() => Promise<T>} fn
 * @returns {Promise<T | { skipped: true, reason: string }>}
 */
async function runIfLeader(name, fn) {
    if (!(await acquire(name))) {
        return { skipped: true, reason: 'not_leader' };
    }
    return fn();
}

/**
 * Periodic helper that acquires/renews the lease before each run. The lease
 * expires automatically when the process crashes or stops renewing.
 * @param {string} name
 * @param {number} intervalMs
 * @param {() => Promise<any>} fn
 * @returns {{ stop: () => void }}
 */
function startLeasedInterval(name, intervalMs, fn) {
    const ms = Math.max(1000, Number(intervalMs) || 60000);
    const timer = setInterval(() => {
        runIfLeader(name, fn).catch((err) => {
            console.warn(`[clusterLease] ${name} job failed: ${err.message}`);
        });
    }, ms);
    if (typeof timer.unref === 'function') timer.unref();
    return { stop: () => clearInterval(timer) };
}

module.exports = {
    acquire,
    release,
    runIfLeader,
    startLeasedInterval,
    ownerInstanceId,
    leaseTtlSeconds,
    isSharedDatabase,
};
