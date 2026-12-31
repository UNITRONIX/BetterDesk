'use strict';

const path = require('path');

const W = require(path.join(__dirname, '..', '..', 'betterdesk-server', 'web', 'assets', 'js', 'wizard.js'));

function createScheduler() {
    let nextId = 1;
    const timers = new Map();
    return {
        setTimeout(fn, ms) {
            const id = nextId++;
            timers.set(id, { fn, ms });
            return id;
        },
        clearTimeout(id) {
            timers.delete(id);
        },
        pending() {
            return timers.size;
        },
        delays() {
            return Array.from(timers.values()).map((timer) => timer.ms);
        },
        runAll() {
            const entries = Array.from(timers.entries());
            timers.clear();
            entries.forEach(([, timer]) => timer.fn());
        }
    };
}

function createStorage(initial) {
    const data = new Map(Object.entries(initial || {}));
    return {
        getItem(key) { return data.has(key) ? data.get(key) : null; },
        setItem(key, value) { data.set(key, String(value)); },
        removeItem(key) { data.delete(key); },
        raw(key) { return data.has(key) ? data.get(key) : null; }
    };
}

function settle() {
    return new Promise((resolve) => setImmediate(resolve));
}

async function settleAll(times = 4) {
    for (let i = 0; i < times; i++) await settle();
}

describe('Go console wizard shell — close guard', () => {
    test('pure decision closes only when pointerdown, pointerup and click hit the backdrop', () => {
        expect(W.evaluateBackdropClose({
            pointerDownOnBackdrop: true,
            pointerUpOnBackdrop: true,
            clickOnBackdrop: true
        })).toBe(true);
        expect(W.evaluateBackdropClose({
            pointerDownOnBackdrop: true,
            clickOnBackdrop: true
        })).toBe(true);
        expect(W.evaluateBackdropClose({})).toBe(false);
        expect(W.evaluateBackdropClose({
            pointerDownOnBackdrop: false,
            pointerUpOnBackdrop: true,
            clickOnBackdrop: true
        })).toBe(false);
        expect(W.evaluateBackdropClose({
            pointerDownOnBackdrop: true,
            pointerUpOnBackdrop: true,
            clickOnBackdrop: false
        })).toBe(false);
        expect(W.evaluateBackdropClose({
            pointerDownOnBackdrop: true,
            pointerUpOnBackdrop: false,
            clickOnBackdrop: true
        })).toBe(false);
    });

    test('text selection and drags prevent closing', () => {
        const base = {
            pointerDownOnBackdrop: true,
            pointerUpOnBackdrop: true,
            clickOnBackdrop: true
        };
        expect(W.evaluateBackdropClose(Object.assign({}, base, { selectionActive: true }))).toBe(false);
        expect(W.evaluateBackdropClose(Object.assign({}, base, { selectionStartedInside: true }))).toBe(false);
        expect(W.evaluateBackdropClose(Object.assign({}, base, { moved: true }))).toBe(false);
    });

    test('pointerdown inside the modal and click outside does not close', () => {
        let closed = 0;
        const guard = W.createBackdropGuard({ onClose: () => { closed += 1; } });
        guard.pointerDown({ targetIsBackdrop: false, button: 0, clientX: 120, clientY: 120 });
        guard.pointerUp({ targetIsBackdrop: true, clientX: 10, clientY: 10 });
        expect(guard.click({ targetIsBackdrop: true, clientX: 10, clientY: 10 })).toBe(false);
        expect(closed).toBe(0);
    });

    test('pointerdown on backdrop and pointerup inside the dialog does not close', () => {
        let closed = 0;
        const guard = W.createBackdropGuard({ onClose: () => { closed += 1; } });
        guard.pointerDown({ targetIsBackdrop: true, button: 0, clientX: 10, clientY: 10 });
        guard.pointerUp({ targetIsBackdrop: false, clientX: 200, clientY: 200 });
        // The browser reports the common ancestor (overlay) as the click target.
        expect(guard.click({ targetIsBackdrop: true, clientX: 200, clientY: 200 })).toBe(false);
        expect(closed).toBe(0);
    });

    test('backdrop pointerdown and click closes exactly once and resets state', () => {
        let closed = 0;
        const guard = W.createBackdropGuard({ onClose: () => { closed += 1; } });
        guard.pointerDown({ targetIsBackdrop: true, button: 0, clientX: 10, clientY: 10 });
        guard.pointerUp({ targetIsBackdrop: true, clientX: 11, clientY: 11 });
        expect(guard.click({ targetIsBackdrop: true, clientX: 11, clientY: 11 })).toBe(true);
        expect(closed).toBe(1);
        // A second click without a fresh pointerdown is ignored.
        expect(guard.click({ targetIsBackdrop: true, clientX: 11, clientY: 11 })).toBe(false);
        expect(closed).toBe(1);
    });

    test('selection started inside the dialog and released on the backdrop does not close', () => {
        let closed = 0;
        let selectionActive = false;
        const guard = W.createBackdropGuard({
            onClose: () => { closed += 1; },
            hasSelectionInside: () => selectionActive
        });
        guard.pointerDown({ targetIsBackdrop: false, button: 0, clientX: 100, clientY: 100 });
        selectionActive = true;
        guard.pointerUp({ targetIsBackdrop: true, clientX: 5, clientY: 5 });
        expect(guard.click({ targetIsBackdrop: true, clientX: 5, clientY: 5 })).toBe(false);
        expect(closed).toBe(0);

        // Even a fresh backdrop click is ignored while the selection is non-empty.
        guard.pointerDown({ targetIsBackdrop: true, button: 0, clientX: 5, clientY: 5 });
        guard.pointerUp({ targetIsBackdrop: true, clientX: 5, clientY: 5 });
        expect(guard.click({ targetIsBackdrop: true, clientX: 5, clientY: 5 })).toBe(false);
        expect(closed).toBe(0);

        selectionActive = false;
        guard.pointerDown({ targetIsBackdrop: true, button: 0, clientX: 5, clientY: 5 });
        guard.pointerUp({ targetIsBackdrop: true, clientX: 5, clientY: 5 });
        expect(guard.click({ targetIsBackdrop: true, clientX: 5, clientY: 5 })).toBe(true);
        expect(closed).toBe(1);
    });

    test('drag across the backdrop is ignored and pointercancel resets', () => {
        let closed = 0;
        const guard = W.createBackdropGuard({ onClose: () => { closed += 1; } });
        guard.pointerDown({ targetIsBackdrop: true, button: 0, clientX: 100, clientY: 100 });
        guard.pointerUp({ targetIsBackdrop: true, clientX: 140, clientY: 140 });
        expect(guard.click({ targetIsBackdrop: true, clientX: 140, clientY: 140 })).toBe(false);
        expect(closed).toBe(0);

        guard.pointerDown({ targetIsBackdrop: true, button: 0, clientX: 100, clientY: 100 });
        guard.cancel();
        expect(guard.click({ targetIsBackdrop: true, clientX: 100, clientY: 100 })).toBe(false);
        expect(closed).toBe(0);

        guard.pointerDown({ targetIsBackdrop: true, button: 2, clientX: 10, clientY: 10 });
        guard.pointerUp({ targetIsBackdrop: true, clientX: 10, clientY: 10 });
        expect(guard.click({ targetIsBackdrop: true, clientX: 10, clientY: 10 })).toBe(false);
        expect(closed).toBe(0);
    });
});

describe('Go console wizard shell — summary diff', () => {
    test('lists only changed rows old -> new', () => {
        const rows = W.computeDiffRows(
            { host: 'old.example', port: 587, secure: false, unchanged: 'x' },
            { host: 'new.example', port: 587, secure: true, unchanged: 'x' },
            [{ key: 'host', label: 'Host' }, { key: 'port', label: 'Port' }, { key: 'secure', label: 'TLS' }, { key: 'unchanged', label: 'Unchanged' }]
        );
        expect(rows).toEqual([
            { key: 'host', label: 'Host', from: 'old.example', to: 'new.example', changed: true, secret: false },
            { key: 'secure', label: 'TLS', from: 'false', to: 'true', changed: true, secret: false }
        ]);
    });

    test('never exposes secret values in diff rows or rendered html', () => {
        const rows = W.computeDiffRows(
            { smtp_host: 'mail.example', smtp_password: '' },
            { smtp_host: 'mail.example', smtp_password: 'super-secret' },
            ['smtp_host', 'smtp_password'],
            { secretFields: ['smtp_password'], labelFor: { smtp_password: 'Password' } }
        );
        expect(rows).toHaveLength(1);
        expect(rows[0].secret).toBe(true);
        expect(rows[0].from).toBe('');
        expect(rows[0].to).toBe('');
        expect(JSON.stringify(rows)).not.toContain('super-secret');
        const html = W.renderDiffHtml(rows);
        expect(html).not.toContain('super-secret');
        expect(html).toContain('Changed (hidden)');
    });

    test('summary step renders no-changes and diff rows', () => {
        const step = W.createSummaryStep({
            fields: [{ key: 'mode', label: 'Mode' }],
            initial: { mode: 'open' }
        });
        expect(step.type).toBe('summary');
        expect(step.title).toBe('Review changes');
        expect(step.render({ mode: 'open' }, null)).toContain('No changes to apply.');
        const html = step.render({ mode: 'locked' }, null);
        expect(html).toContain('Mode');
        expect(html).toContain('open');
        expect(html).toContain('locked');
        expect(html).toContain('wizard-diff-old');
        expect(html).toContain('wizard-diff-new');
    });
});

describe('Go console wizard shell — draft autosave', () => {
    test('debounces input saves and flushes the latest snapshot', async () => {
        const scheduler = createScheduler();
        const saved = [];
        const statuses = [];
        const autosaver = W.createDraftAutosaver({
            wizardId: 'security',
            delay: 500,
            setTimeout: scheduler.setTimeout,
            clearTimeout: scheduler.clearTimeout,
            secretFields: ['admin_password'],
            save: (data) => { saved.push(data); return Promise.resolve({ ok: true }); },
            onStatus: (status) => statuses.push(status)
        });

        autosaver.schedule({ enrollment_mode: 'open', admin_password: 'first' });
        autosaver.schedule({ enrollment_mode: 'managed', admin_password: 'second' });
        autosaver.schedule({ enrollment_mode: 'locked', admin_password: 'third' });

        expect(saved).toHaveLength(0);
        expect(scheduler.pending()).toBe(1);
        expect(scheduler.delays()).toEqual([500]);
        expect(statuses).toContain('saving');

        scheduler.runAll();
        await settleAll();

        expect(saved).toEqual([{ enrollment_mode: 'locked' }]);
        expect(JSON.stringify(saved)).not.toContain('password');
        expect(statuses[statuses.length - 1]).toBe('saved');
        expect(autosaver.getLastSavedAt()).not.toBe('');
    });

    test('saveNow flushes immediately on step change and close and cancels the debounce timer', async () => {
        const scheduler = createScheduler();
        const saved = [];
        const autosaver = W.createDraftAutosaver({
            wizardId: 'email',
            delay: 500,
            setTimeout: scheduler.setTimeout,
            clearTimeout: scheduler.clearTimeout,
            secretFields: ['smtp_password'],
            save: (data) => { saved.push(data); return Promise.resolve(); }
        });
        autosaver.schedule({ smtp_host: 'old.example' });
        expect(scheduler.pending()).toBe(1);
        await autosaver.saveNow({ smtp_host: 'new.example', smtp_password: 'secret' });
        expect(saved).toEqual([{ smtp_host: 'new.example' }]);
        expect(scheduler.pending()).toBe(0);
        expect(autosaver.hasPending()).toBe(false);
    });

    test('restores the server draft and never pre-fills secret fields', async () => {
        const loaded = [{
            draft: { smtp_host: 'mail.example', smtp_port: 587, smtp_password: 'leaked', rogue: true },
            draftFields: [
                { key: 'smtp_host' },
                { key: 'smtp_port' },
                { key: 'smtp_password', secret: true }
            ],
            updatedAt: '2026-12-31T10:00:00Z'
        }];
        const autosaver = W.createDraftAutosaver({
            wizardId: 'email',
            secretFields: ['smtp_password'],
            save: () => Promise.resolve(),
            remove: () => Promise.resolve(),
            load: () => Promise.resolve(loaded.shift())
        });
        const result = await autosaver.restore();
        expect(result.hasKeys).toBe(true);
        expect(result.source).toBe('server');
        expect(result.updatedAt).toBe('2026-12-31T10:00:00Z');
        expect(result.data).toEqual({ smtp_host: 'mail.example', smtp_port: 587 });
        expect(result.data.smtp_password).toBeUndefined();
        expect(result.data.rogue).toBeUndefined();
        expect(autosaver.getStatus()).toBe('restored');
    });

    test('uses localStorage fallback only after a failed request and retries it', async () => {
        const storage = createStorage();
        const saved = [];
        const statuses = [];
        let fail = true;
        const autosaver = W.createDraftAutosaver({
            wizardId: 'updates-backup',
            storageKey: 'test:updates-backup',
            storage,
            secretFields: ['backup_smb_password'],
            save: (data) => {
                saved.push(data);
                if (fail) return Promise.reject(new Error('offline'));
                return Promise.resolve({ ok: true });
            },
            onStatus: (status) => statuses.push(status)
        });
        // No localStorage write before any attempt.
        expect(storage.raw('test:updates-backup')).toBeNull();

        await autosaver.saveNow({ update_channel: 'stable', backup_smb_password: 'secret' });
        expect(saved).toEqual([{ update_channel: 'stable' }]);
        expect(statuses[statuses.length - 1]).toBe('error');
        const queued = storage.raw('test:updates-backup');
        expect(queued).not.toBeNull();
        expect(queued).not.toContain('secret');
        expect(JSON.parse(queued).wizard_id).toBe('updates-backup');

        fail = false;
        const retried = await autosaver.flushPending();
        expect(retried).toBe(true);
        expect(saved[saved.length - 1]).toEqual({ update_channel: 'stable' });
        expect(storage.raw('test:updates-backup')).toBeNull();
        expect(statuses[statuses.length - 1]).toBe('saved');

        // A successful save clears any earlier fallback.
        storage.setItem('test:updates-backup', JSON.stringify({ wizard_id: 'updates-backup', data: { update_channel: 'x' } }));
        await autosaver.saveNow({ update_channel: 'development' });
        expect(storage.raw('test:updates-backup')).toBeNull();
    });

    test('falls back to localStorage on load failure without leaking secrets', async () => {
        const storage = createStorage({
            'test:security': JSON.stringify({
                wizard_id: 'security',
                data: { enrollment_mode: 'managed', admin_password: 'secret' },
                saved_at: '2026-12-31T11:00:00Z'
            })
        });
        const autosaver = W.createDraftAutosaver({
            wizardId: 'security',
            storageKey: 'test:security',
            storage,
            secretFields: ['admin_password'],
            save: () => Promise.resolve(),
            remove: () => Promise.resolve(),
            load: () => Promise.reject(new Error('network down'))
        });
        const result = await autosaver.restore();
        expect(result.hasKeys).toBe(true);
        expect(result.source).toBe('local');
        expect(result.loadFailed).toBe(true);
        expect(result.data).toEqual({ enrollment_mode: 'managed' });
        expect(result.data.admin_password).toBeUndefined();
        expect(autosaver.getStatus()).toBe('restored');
    });

    test('merges pending local fallback over the server draft and retries it', async () => {
        const storage = createStorage({
            'test:email': JSON.stringify({
                wizard_id: 'email',
                data: { smtp_host: 'local.example' }
            })
        });
        const saved = [];
        const autosaver = W.createDraftAutosaver({
            wizardId: 'email',
            storageKey: 'test:email',
            storage,
            save: (data) => { saved.push(data); return Promise.resolve(); },
            remove: () => Promise.resolve(),
            load: () => Promise.resolve({
                draft: { smtp_host: 'server.example', smtp_port: 587 },
                draftFields: [{ key: 'smtp_host' }, { key: 'smtp_port' }]
            })
        });
        const result = await autosaver.restore();
        expect(result.data).toEqual({ smtp_host: 'local.example', smtp_port: 587 });
        expect(result.source).toBe('local');
        await settleAll();
        expect(saved).toEqual([{ smtp_host: 'local.example' }]);
        expect(storage.raw('test:email')).toBeNull();
    });

    test('discard deletes the draft, cancels pending debounce and clears fallback', async () => {
        const scheduler = createScheduler();
        const storage = createStorage();
        const calls = [];
        const statuses = [];
        const autosaver = W.createDraftAutosaver({
            wizardId: 'managed-instance',
            storageKey: 'test:managed-instance',
            storage,
            setTimeout: scheduler.setTimeout,
            clearTimeout: scheduler.clearTimeout,
            save: (data) => { calls.push(['save', data]); return Promise.resolve(); },
            remove: () => { calls.push(['remove']); return Promise.resolve(); },
            onStatus: (status) => statuses.push(status)
        });
        storage.setItem('test:managed-instance', JSON.stringify({ wizard_id: 'managed-instance', data: { server_address: 'x' } }));
        autosaver.schedule({ server_address: 'y' });
        expect(scheduler.pending()).toBe(1);
        await autosaver.discard();
        expect(scheduler.pending()).toBe(0);
        expect(calls).toEqual([['remove']]);
        expect(storage.raw('test:managed-instance')).toBeNull();
        expect(statuses[statuses.length - 1]).toBe('cleared');
    });
});

describe('Go console wizard shell — re-auth and translations', () => {
    test('postReauth calls POST /api/panel/session/reauth with CSRF and credentials', async () => {
        const previous = global.BetterDesk;
        global.BetterDesk = { csrfToken: 'csrf-token-1' };
        try {
            const calls = [];
            const fetchImpl = (url, options) => {
                calls.push({ url, options });
                return Promise.resolve({
                    ok: true,
                    status: 200,
                    text: () => Promise.resolve(JSON.stringify({
                        success: true,
                        data: { elevated: true, elevated_until: '2026-12-31T12:05:00Z', ttl_seconds: 300 }
                    }))
                });
            };
            const data = await W.postReauth({ password: 'hunter2', code: '123456' }, fetchImpl);
            expect(calls).toHaveLength(1);
            expect(calls[0].url).toBe('/api/panel/session/reauth');
            expect(calls[0].options.method).toBe('POST');
            expect(calls[0].options.credentials).toBe('same-origin');
            expect(calls[0].options.headers['X-CSRF-Token']).toBe('csrf-token-1');
            expect(JSON.parse(calls[0].options.body)).toEqual({ password: 'hunter2', code: '123456' });
            expect(data.elevated).toBe(true);
        } finally {
            if (previous === undefined) delete global.BetterDesk;
            else global.BetterDesk = previous;
        }
    });

    test('request preserves reauth_required error code and status', async () => {
        const fetchImpl = () => Promise.resolve({
            ok: false,
            status: 403,
            text: () => Promise.resolve(JSON.stringify({
                error: 'Re-authentication required for this change',
                code: 'reauth_required',
                reauth_required: true
            }))
        });
        await expect(W.request('/api/panel/deployment/wizards/security/complete', {
            method: 'POST',
            body: {},
            fetchImpl
        })).rejects.toMatchObject({ status: 403, code: 'reauth_required' });
    });

    test('t uses injected wizardI18n tree and interpolates placeholders', () => {
        const previous = global.BetterDesk;
        global.BetterDesk = {
            wizardI18n: {
                wizard: { step_of: 'Krok {n} z {total}', draft_saved: 'Szkic zapisany' },
                deployment: { title: 'Centrum wdrożeń' }
            }
        };
        try {
            expect(W.t('wizard.step_of', null, { n: 2, total: 3 })).toBe('Krok 2 z 3');
            expect(W.t('wizard.draft_saved', 'Draft saved')).toBe('Szkic zapisany');
            expect(W.t('deployment.title', 'Deployment Center')).toBe('Centrum wdrożeń');
            expect(W.t('wizard.unknown_key', 'Fallback')).toBe('Fallback');
        } finally {
            if (previous === undefined) delete global.BetterDesk;
            else global.BetterDesk = previous;
        }
    });

    test('exposes the public BetterDeskWizard surface', () => {
        ['create', 'openModal', 'esc', 't', 'postReauth', 'createDraftAutosaver', 'evaluateBackdropClose', 'createSummaryStep'].forEach((name) => {
            expect(typeof W[name]).toBe('function');
        });
    });
});
