'use strict';

const { isExcluded, syncDocsFromRepo } = require('../services/updateService');

/**
 * The updater must never download runtime state, but it must still download
 * every tracked file the Go build needs. `betterdesk-server/web/data/` holds
 * the supporters catalogue that web/embed.go compiles into the binary, so a
 * blanket `data/` exclusion broke the server build with
 * "pattern data/supporters.json: no matching files found".
 */
describe('updateService exclusion patterns', () => {
    test('keeps the embedded supporters catalogue in the update set', () => {
        expect(isExcluded('betterdesk-server/web/data/supporters.json')).toBe(false);
    });

    test('still excludes nested runtime data directories', () => {
        expect(isExcluded('betterdesk-server/data/db_v2.sqlite3')).toBe(true);
        expect(isExcluded('betterdesk-server/data/anything')).toBe(true);
        expect(isExcluded('betterdesk-agent/data/state.json')).toBe(true);
        expect(isExcluded('data/foo')).toBe(true);
    });

    test('still excludes the console data directory and its state files', () => {
        expect(isExcluded('web-nodejs/data/auth.db')).toBe(true);
        expect(isExcluded('web-nodejs/data/.session_secret')).toBe(true);
    });

    test('still excludes secrets, databases and compiled binaries', () => {
        expect(isExcluded('web-nodejs/.env')).toBe(true);
        expect(isExcluded('betterdesk-server/.api_key')).toBe(true);
        expect(isExcluded('betterdesk-server/db_v2.sqlite3-wal')).toBe(true);
        expect(isExcluded('betterdesk-server/betterdesk-server-linux-amd64')).toBe(true);
    });

    test('keeps ordinary server and console sources in the update set', () => {
        expect(isExcluded('betterdesk-server/web/embed.go')).toBe(false);
        expect(isExcluded('betterdesk-server/api/panel_viewer.go')).toBe(false);
        expect(isExcluded('web-nodejs/services/updateService.js')).toBe(false);
    });

    test('still excludes documentation from the default update set', () => {
        expect(isExcluded('docs/features/STATUS_TRACKING_v3.md')).toBe(true);
    });
});

describe('updateService documentation sync', () => {
    const originalEnv = process.env.SYNC_DOCS_ON_UPDATE;

    afterEach(() => {
        if (originalEnv === undefined) delete process.env.SYNC_DOCS_ON_UPDATE;
        else process.env.SYNC_DOCS_ON_UPDATE = originalEnv;
    });

    test('is off unless the operator opts in', async () => {
        delete process.env.SYNC_DOCS_ON_UPDATE;
        await expect(syncDocsFromRepo('deadbeef')).resolves.toEqual({ enabled: false });
    });

    test('reports a missing SHA instead of throwing when enabled', async () => {
        process.env.SYNC_DOCS_ON_UPDATE = 'true';
        await expect(syncDocsFromRepo('')).resolves.toEqual({
            enabled: true,
            error: 'no commit SHA to read documentation from',
        });
    });
});
