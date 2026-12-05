'use strict';

const fs = require('fs');
const path = require('path');

describe('Users page effective scope count (#558)', () => {
    const source = fs.readFileSync(
        path.join(__dirname, '../public/js/users.js'),
        'utf8'
    );

    function loadEffectiveScopeCountsSource() {
        const start = source.indexOf('async function loadEffectiveScopeCounts');
        const end = source.indexOf('function renderUserGroupsManager');
        expect(start).toBeGreaterThan(-1);
        expect(end).toBeGreaterThan(start);
        return source.slice(start, end);
    }

    test('reads the unwrapped effective-scope count', () => {
        const fn = loadEffectiveScopeCountsSource();

        expect(fn).toContain('/api/users/${userId}/effective-scope');
        expect(fn).toMatch(/const count = resp\?\.count \?\? 0;/);
        expect(fn).not.toContain('resp.data?.count');
        expect(fn).not.toContain('resp.data.count');
    });
});
