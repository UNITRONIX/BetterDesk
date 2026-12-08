'use strict';

const { mergeEnv, applySubstitutions, buildEnvSubstitutions, fillEmptyDbUrl } = require('../lib/envMerge');

describe('envMerge', () => {
    it('preserves existing keys and appends missing template keys', () => {
        const existing = `# custom
MY_FEATURE=true
PORT=5000
SESSION_SECRET=keep-me
`;

        const template = applySubstitutions(`PORT=5000
HOST=0.0.0.0
TRUST_PROXY=false
SESSION_SECRET=__SESSION_SECRET__
`, { SESSION_SECRET: 'new-should-not-apply' });

        const { content, added } = mergeEnv(existing, template);
        expect(content).toContain('MY_FEATURE=true');
        expect(content).toContain('SESSION_SECRET=keep-me');
        expect(content).toContain('HOST=0.0.0.0');
        expect(content).toContain('TRUST_PROXY=false');
        expect(added).toContain('HOST');
        expect(added).toContain('TRUST_PROXY');
        expect(added).not.toContain('SESSION_SECRET');
    });

    it('defaults the panel users and branding owner flags to Go', () => {
        const substitutions = buildEnvSubstitutions({
            envMap: new Map(),
            config: {},
        });
        expect(substitutions.BACKEND_PANEL_USERS).toBe('go');
        expect(substitutions.BACKEND_PANEL_BRANDING).toBe('go');
    });
});

describe('fillEmptyDbUrl', () => {
    it('fills a blank or placeholder DB_URL and keeps a real one (#572)', () => {
        const blank = fillEmptyDbUrl('DB_URL=\nPORT=1\n', 'postgres://user:secret@db/betterdesk');
        expect(blank.filled).toBe(true);
        expect(blank.content).toContain('DB_URL=postgres://user:secret@db/betterdesk');

        const placeholder = fillEmptyDbUrl('DB_URL=__DB_URL__\n', 'postgres://user:secret@db/betterdesk');
        expect(placeholder.filled).toBe(true);
        expect(placeholder.content).not.toContain('__DB_URL__');

        const kept = fillEmptyDbUrl('DB_URL=postgres://operator\n', 'postgres://other');
        expect(kept.filled).toBe(false);
        expect(kept.content).toContain('DB_URL=postgres://operator');
        expect(kept.content).not.toContain('postgres://other');

        const missing = fillEmptyDbUrl('PORT=1\n', 'postgres://user:secret@db/betterdesk');
        expect(missing.filled).toBe(false);
        expect(missing.content).toBe('PORT=1\n');
    });
});
