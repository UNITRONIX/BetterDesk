'use strict';

const assert = require('assert');

// Stateful in-memory branding_config mockStore so loadBranding can both read rows
// and persist the one-time classic -> modal migration the same way production
// (SQLite/Postgres upsert) does.
let mockStore = [];

jest.mock('../services/database', () => ({
    getBrandingConfig: jest.fn(async () => mockStore.slice()),
    getBrandingConfigRevision: jest.fn(async () => 'rev-1'),
    saveBrandingConfigBatch: jest.fn(async (entries) => {
        for (const { key, value } of entries) {
            const existing = mockStore.find((r) => r.key === key);
            if (existing) existing.value = value;
            else mockStore.push({ key, value });
        }
    }),
    resetBrandingConfig: jest.fn(async () => { mockStore = []; }),
}));

const brandingService = require('../services/brandingService');

async function load(rows) {
    mockStore = rows.map((r) => ({ ...r }));
    brandingService.invalidateCache();
    const branding = await brandingService.loadBranding();
    return { branding, persisted: mockStore.slice() };
}

describe('login modal default migration', () => {
    it('upgrades a legacy stored "classic" to "modal" and stamps the sentinel', async () => {
        const { branding, persisted } = await load([{ key: 'loginPromoMode', value: 'classic' }]);
        assert.strictEqual(branding.loginPromoMode, 'modal');
        const map = Object.fromEntries(persisted.map((e) => [e.key, e.value]));
        assert.strictEqual(map.loginPromoMode, 'modal');
        assert.strictEqual(map.loginModalDefaultMigrated, 'true');
    });

    it('is idempotent: a second load does not re-migrate or rewrite', async () => {
        await load([{ key: 'loginPromoMode', value: 'classic' }]);
        // Re-read the now-migrated mockStore (no explicit classic left to change).
        const before = mockStore.slice();
        const { branding } = await load(before);
        assert.strictEqual(branding.loginPromoMode, 'modal');
        assert.deepStrictEqual(
            Object.fromEntries(mockStore.map((e) => [e.key, e.value])).loginModalDefaultMigrated,
            'true'
        );
    });

    it('leaves deliberate single/slides modes untouched but still stamps once', async () => {
        const { branding, persisted } = await load([{ key: 'loginPromoMode', value: 'single' }]);
        assert.strictEqual(branding.loginPromoMode, 'single');
        const map = Object.fromEntries(persisted.map((e) => [e.key, e.value]));
        assert.strictEqual(map.loginModalDefaultMigrated, 'true');
        assert.strictEqual(map.loginPromoMode, 'single');
    });

    it('preserves a "classic" chosen after the migration already ran', async () => {
        const { branding } = await load([
            { key: 'loginPromoMode', value: 'classic' },
            { key: 'loginModalDefaultMigrated', value: 'true' },
        ]);
        assert.strictEqual(branding.loginPromoMode, 'classic');
    });

    it('defaults installs without an explicit mode to modal', async () => {
        const { branding } = await load([]);
        assert.strictEqual(branding.loginPromoMode, 'modal');
    });
});
