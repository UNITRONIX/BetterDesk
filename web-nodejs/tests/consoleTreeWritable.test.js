'use strict';

const path = require('path');
const {
    CONSOLE_WRITABLE_TARGETS,
    findUnwritableConsoleTargets,
} = require('../lib/consoleTreeWritable');

const ROOT = '/opt/BetterDeskConsole';

function stats(uid, gid) {
    return { uid, gid };
}

describe('findUnwritableConsoleTargets', () => {
    test('reports ok when every target is writable', () => {
        const result = findUnwritableConsoleTargets(ROOT, {
            existsSync: () => true,
            accessSync: () => {},
            statSync: () => stats(996, 988),
        });
        expect(result).toEqual({ ok: true, blocked: [] });
    });

    test('reports the blocked targets with their owner', () => {
        const denied = new Set([path.join(ROOT, 'lang'), path.join(ROOT, 'server.js')]);
        const owners = new Map([
            [path.join(ROOT, 'lang'), stats(197609, 197121)],
            [path.join(ROOT, 'server.js'), stats(0, 0)],
        ]);
        const result = findUnwritableConsoleTargets(ROOT, {
            existsSync: () => true,
            accessSync: (target) => {
                if (denied.has(target)) {
                    const err = new Error(`EACCES: permission denied, open '${target}'`);
                    err.code = 'EACCES';
                    throw err;
                }
            },
            statSync: (target) => owners.get(target) || stats(996, 988),
        });

        expect(result.ok).toBe(false);
        expect(result.blocked.map((entry) => entry.path)).toEqual([
            path.join(ROOT, 'server.js'),
            path.join(ROOT, 'lang'),
        ]);
        expect(result.blocked[0]).toMatchObject({ code: 'EACCES' });
        expect(result.blocked[1].owner).toBe('197609:197121');
    });

    test('flags an owner that is not the running process uid', () => {
        const originalGetuid = process.getuid;
        process.getuid = () => 996;
        try {
            const result = findUnwritableConsoleTargets(ROOT, {
                existsSync: (target) => target === path.join(ROOT, 'lang'),
                accessSync: () => { throw Object.assign(new Error('denied'), { code: 'EACCES' }); },
                statSync: () => stats(197609, 197121),
            });
            expect(result.blocked).toHaveLength(1);
            expect(result.blocked[0].foreignOwner).toBe(true);
        } finally {
            if (originalGetuid) process.getuid = originalGetuid;
            else delete process.getuid;
        }
    });

    test('skips targets that are not present in the layout', () => {
        const result = findUnwritableConsoleTargets(ROOT, {
            existsSync: () => false,
            accessSync: () => { throw new Error('should not be called'); },
        });
        expect(result.ok).toBe(true);
    });

    test('covers the directories the panel rewrites', () => {
        for (const expected of ['server.js', 'lang', 'public', 'routes', 'services', 'views']) {
            expect(CONSOLE_WRITABLE_TARGETS).toContain(expected);
        }
    });
});
