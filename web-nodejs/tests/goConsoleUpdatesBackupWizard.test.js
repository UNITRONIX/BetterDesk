'use strict';

const fs = require('fs');
const path = require('path');

const goWeb = path.join(__dirname, '..', '..', 'betterdesk-server', 'web');
const U = require(path.join(goWeb, 'assets', 'js', 'updates_backup.js'));

function baseState(overrides) {
    return Object.assign({
        update_channel: 'stable',
        backup_schedule_enabled: false,
        backup_schedule_cron: '0 2 * * *',
        backup_retention_days: 14,
        backup_before_update: true,
        _image_based: false,
        _channel_locked: false,
        _branch: 'main',
        _version: '3.6.119'
    }, overrides || {});
}

describe('Go console updates & backup wizard — pure helpers', () => {
    test('parses settings views, booleans, cron expressions and retention ranges', () => {
        expect(U.parseBool(true, false)).toBe(true);
        expect(U.parseBool('false', true)).toBe(false);
        expect(U.parseBool('1', false)).toBe(true);
        expect(U.parseBool('', true)).toBe(true);
        expect(U.parseBool('weird', false)).toBe(false);

        expect(U.settingValue({ value: ' 30 ' }, '14')).toBe('30');
        expect(U.settingValue({ value: '', default: 'false' }, 'x')).toBe('false');
        expect(U.settingValue(null, 'fallback')).toBe('fallback');
        expect(U.readBoolSetting({ value: '', default: 'false' }, true)).toBe(false);
        expect(U.readIntSetting({ value: '30' }, 14, 1, 3650)).toBe(30);
        expect(U.readIntSetting({ value: '0' }, 14, 1, 3650)).toBe(14);
        expect(U.readIntSetting({ value: '4000' }, 14, 1, 3650)).toBe(14);
        expect(U.readIntSetting({ value: 'nope' }, 14, 1, 3650)).toBe(14);

        expect(U.normalizeChannel('Development', 'stable')).toBe('development');
        expect(U.normalizeChannel('beta', 'stable')).toBe('stable');
        expect(U.normalizeChannel('', '')).toBe('stable');
        expect(U.normalizeCron(' 0   2  * * * ')).toBe('0 2 * * *');
        expect(U.normalizeCron(null)).toBe('');
        expect(U.isValidCron('0 2 * * *')).toBe(true);
        expect(U.isValidCron('0 */12 * * 0')).toBe(true);
        expect(U.isValidCron('not a cron')).toBe(false);
        expect(U.isValidCron('0 2 * *')).toBe(false);
        expect(U.isValidCron('0 2 * * * extra')).toBe(false);
        expect(U.isValidCron('')).toBe(false);
        expect(U.validRetentionDays(1)).toBe(true);
        expect(U.validRetentionDays(3650)).toBe(true);
        expect(U.validRetentionDays(0)).toBe(false);
        expect(U.validRetentionDays(3651)).toBe(false);
        expect(U.validRetentionDays(1.5)).toBe(false);

        expect(U.presetForCron('0 2 * * *').id).toBe('daily');
        expect(U.presetForCron('0 */12 * * *').id).toBe('every12h');
        expect(U.presetForCron('0 2 * * 0').id).toBe('weekly');
        expect(U.presetForCron('15 3 * * *')).toBeNull();
        expect(U.cronForPreset('weekly', '0 2 * * *')).toBe('0 2 * * 0');
        expect(U.cronForPreset('custom', '15 3 * * *')).toBe('15 3 * * *');
        expect(U.cronForPreset('custom', 'bad')).toBe('0 2 * * *');

        expect(U.scheduleChoice(baseState())).toBe('off');
        expect(U.scheduleChoice(baseState({ backup_schedule_enabled: true }))).toBe('daily');
        expect(U.scheduleChoice(baseState({ backup_schedule_enabled: true, backup_schedule_cron: '15 3 * * *' }))).toBe('custom');
    });

    test('builds the initial state from registry keys and updater status', () => {
        const initial = U.createInitialState({
            status: { channel: 'development', branch: 'dev', version: '9.9.9', imageBased: false, canChangeChannel: true },
            updateChannel: { value: '', default: '' },
            scheduleEnabled: { value: 'true' },
            scheduleCron: { value: '0 */12 * * *' },
            retentionDays: { value: '30' },
            backupBeforeUpdate: { value: 'false' }
        });
        expect(initial).toMatchObject({
            update_channel: 'development',
            backup_schedule_enabled: true,
            backup_schedule_cron: '0 */12 * * *',
            backup_retention_days: 30,
            backup_before_update: false,
            _image_based: false,
            _channel_locked: false,
            _branch: 'dev',
            _version: '9.9.9'
        });

        const defaults = U.createInitialState({});
        expect(defaults).toMatchObject({
            update_channel: 'stable',
            backup_schedule_enabled: false,
            backup_schedule_cron: '0 2 * * *',
            backup_retention_days: 14,
            backup_before_update: true,
            _image_based: false
        });

        const docker = U.createInitialState({
            status: { channel: 'stable', branch: 'main', imageBased: true, canChangeChannel: false },
            updateChannel: { value: 'development' }
        });
        expect(docker._image_based).toBe(true);
        expect(docker._channel_locked).toBe(true);
        expect(U.imageBasedStatus({ image_based: true })).toBe(true);
        expect(U.imageBasedStatus({ canChangeChannel: false })).toBe(true);
        expect(U.imageBasedStatus({ imageBased: false })).toBe(false);
    });

    test('validates channel, cron and retention state', () => {
        expect(U.validateChannelState(baseState())).toBe('');
        expect(U.validateChannelState(baseState({ update_channel: 'beta' }))).not.toBe('');
        expect(U.validateScheduleState(baseState())).toBe('');
        expect(U.validateScheduleState(baseState({ backup_schedule_enabled: true }))).toBe('');
        expect(U.validateScheduleState(baseState({ backup_schedule_enabled: true, backup_schedule_cron: 'bad' }))).not.toBe('');
        expect(U.validateScheduleState(baseState({ backup_schedule_cron: 'bad' }))).not.toBe('');
        expect(U.validateScheduleState(baseState({ backup_retention_days: 0 }))).not.toBe('');
        expect(U.validateScheduleState(baseState({ backup_retention_days: 3651 }))).not.toBe('');
        expect(U.validateScheduleState(baseState({ backup_retention_days: NaN }))).not.toBe('');
        expect(U.validateState(baseState())).toBe('');
        expect(U.validateState(baseState({ update_channel: 'beta' }))).not.toBe('');
    });

    test('flags critical changes and ignores the locked Docker channel', () => {
        const initial = baseState();
        expect(U.isCriticalChange(initial, baseState())).toBe(false);
        expect(U.isCriticalChange(initial, baseState({ update_channel: 'development' }))).toBe(true);
        expect(U.isCriticalChange(baseState({ _image_based: true }), baseState({ _image_based: true, update_channel: 'development' }))).toBe(false);
        [
            { backup_schedule_enabled: true },
            { backup_schedule_cron: '0 */12 * * *' },
            { backup_retention_days: 30 },
            { backup_before_update: false }
        ].forEach((change) => {
            expect(U.isCriticalChange(initial, baseState(change))).toBe(true);
        });
        // Whitespace differences in cron are not a change.
        expect(U.isCriticalChange(initial, baseState({ backup_schedule_cron: ' 0  2 * * * ' }))).toBe(false);
        // Docker still treats backup changes as critical.
        expect(U.isCriticalChange(baseState({ _image_based: true }), baseState({ _image_based: true, backup_retention_days: 7 }))).toBe(true);
    });

    test('builds an ordered apply plan over existing endpoints only', () => {
        const initial = baseState();
        const unchanged = U.buildApplyPlan(initial, baseState(), {});
        expect(unchanged.operations).toEqual([
            { id: 'complete', method: 'POST', url: '/api/panel/deployment/wizards/updates-backup/complete', body: {} }
        ]);

        const changed = U.buildApplyPlan(initial, baseState({
            update_channel: 'development',
            backup_schedule_enabled: true,
            backup_schedule_cron: '0 */12 * * *',
            backup_retention_days: 30,
            backup_before_update: false
        }), {});
        expect(changed.operations.map((op) => op.id)).toEqual([
            'update_channel', 'backup_schedule_enabled', 'backup_schedule_cron',
            'backup_retention_days', 'backup_before_update', 'complete'
        ]);
        expect(changed.operations[0]).toEqual({
            id: 'update_channel', method: 'PUT', url: '/api/settings/update_channel', body: { value: 'development' }
        });
        expect(changed.operations[1]).toEqual({
            id: 'backup_schedule_enabled', method: 'PUT', url: '/api/settings/backup_schedule_enabled', body: { value: 'true' }
        });
        expect(changed.operations[2]).toEqual({
            id: 'backup_schedule_cron', method: 'PUT', url: '/api/settings/backup_schedule_cron', body: { value: '0 */12 * * *' }
        });
        expect(changed.operations[3]).toEqual({
            id: 'backup_retention_days', method: 'PUT', url: '/api/settings/backup_retention_days', body: { value: '30' }
        });
        expect(changed.operations[4]).toEqual({
            id: 'backup_before_update', method: 'PUT', url: '/api/settings/backup_before_update', body: { value: 'false' }
        });
        expect(changed.operations[5].url).toBe('/api/panel/deployment/wizards/updates-backup/complete');

        const known = new Set(Object.values(U.ENDPOINTS));
        changed.operations.forEach((op) => {
            expect(known.has(op.url)).toBe(true);
            expect(op.url.startsWith('/api/')).toBe(true);
        });

        // Docker image deployments never call the channel endpoint.
        const dockerState = baseState({ _image_based: true, backup_retention_days: 21 });
        const dockerPlan = U.buildApplyPlan(dockerState, Object.assign({}, dockerState, { update_channel: 'development' }), { image_based: true });
        expect(dockerPlan.imageBased).toBe(true);
        expect(dockerPlan.operations.map((op) => op.id)).toEqual(['complete']);
        const dockerBackupPlan = U.buildApplyPlan(dockerState, Object.assign({}, dockerState, {
            update_channel: 'development',
            backup_schedule_enabled: true
        }), { image_based: true });
        expect(dockerBackupPlan.operations.map((op) => op.id)).toEqual(['backup_schedule_enabled', 'complete']);

        expect(U.buildBackupNowPlan()).toEqual({
            id: 'backup_create', method: 'POST', url: '/api/system/backup/create', body: {}
        });
    });

    test('formats summary labels and values', () => {
        const previous = globalThis.BetterDeskWizard;
        globalThis.BetterDeskWizard = {
            t: (key, fallback) => ({
                'wizard.updates.step1_title': 'Update channel',
                'wizard.updates.schedule_enabled': 'Enable scheduled backups',
                'wizard.updates.channel_stable': 'Stable (main)',
                'wizard.updates.channel_development': 'Development (dev)',
                'wizard.updates.schedule_daily': 'Daily at 02:00',
                'wizard.updates.schedule_every_12h': 'Every 12 hours',
                'wizard.updates.schedule_weekly': 'Weekly (Sunday at 02:00)',
                'deployment.first_start.yes': 'Yes',
                'deployment.first_start.no': 'No'
            }[key] || fallback)
        };
        try {
            expect(U.summaryLabel('update_channel')).toBe('Update channel');
            expect(U.summaryLabel('backup_schedule_enabled')).toBe('Enable scheduled backups');
            expect(U.summaryLabel('unknown_field')).toBe('unknown_field');
            expect(U.summaryValue('stable', { key: 'update_channel' })).toBe('Stable (main)');
            expect(U.summaryValue('development', { key: 'update_channel' })).toBe('Development (dev)');
            expect(U.summaryValue(true, { key: 'backup_schedule_enabled' })).toBe('Yes');
            expect(U.summaryValue(false, { key: 'backup_before_update' })).toBe('No');
            expect(U.summaryValue('0 2 * * *', { key: 'backup_schedule_cron' })).toBe('Daily at 02:00');
            expect(U.summaryValue('0 */12 * * *', { key: 'backup_schedule_cron' })).toBe('Every 12 hours');
            expect(U.summaryValue('15 3 * * *', { key: 'backup_schedule_cron' })).toBe('15 3 * * *');
            expect(U.summaryValue(30, { key: 'backup_retention_days' })).toBe('30');
            expect(U.summaryValue(null, { key: 'backup_retention_days' })).toBe('');
        } finally {
            if (previous === undefined) delete globalThis.BetterDeskWizard;
            else globalThis.BetterDeskWizard = previous;
        }
        expect(U.summaryValue('development', { key: 'update_channel' })).toBe('Development (dev)');
        expect(U.summaryValue(true, { key: 'backup_schedule_enabled' })).toBe('Yes');
    });

    test('pins the endpoint table to existing routes', () => {
        expect(U.ENDPOINTS).toEqual({
            state: '/api/panel/deployment/state',
            draft: '/api/panel/deployment/wizards/updates-backup/draft',
            complete: '/api/panel/deployment/wizards/updates-backup/complete',
            reauth: '/api/panel/session/reauth',
            updaterStatus: '/api/system/updater/status',
            updateChannel: '/api/settings/update_channel',
            scheduleEnabled: '/api/settings/backup_schedule_enabled',
            scheduleCron: '/api/settings/backup_schedule_cron',
            retentionDays: '/api/settings/backup_retention_days',
            backupBeforeUpdate: '/api/settings/backup_before_update',
            backupCreate: '/api/system/backup/create'
        });
        Object.values(U.ENDPOINTS).forEach((url) => {
            expect(url).not.toContain('/api/settings/updates/channel');
            expect(url).not.toContain('/api/settings/backup/schedule');
            expect(url).not.toContain('/api/settings/updates/backup-before');
        });
    });
});

describe('Go console updates & backup wizard — markup contracts', () => {
    const js = fs.readFileSync(path.join(goWeb, 'assets', 'js', 'updates_backup.js'), 'utf8');
    const css = fs.readFileSync(path.join(goWeb, 'assets', 'css', 'updates_backup.css'), 'utf8');
    const settings = fs.readFileSync(path.join(goWeb, 'templates', 'pages', 'settings.html'), 'utf8');
    const pages = fs.readFileSync(path.join(goWeb, 'pages.go'), 'utf8');

    test('registers with the shared wizard shell and wires the Settings card', () => {
        expect(js).toContain("registerWizard('updates-backup'");
        expect(js).toContain('data-open-deployment-wizard');
        expect(js).toContain('complete: false');
        expect(js).toContain("secretFields: ['backup_smb_password']");
        expect(js).toContain('critical: function');
        expect(js).not.toContain('modal-overlay');
        expect(js).not.toMatch(/createElement\('div'\)/);
        expect(settings).toContain('data-open-deployment-wizard="updates-backup"');
        expect(settings).toContain('id="settings-updates-backup-card"');
        expect(settings).toContain('deployment.wizards.updates_backup.title');
        expect(pages).toContain('"updates_backup"');
    });

    test('renders Docker guidance in place of a writable channel', () => {
        expect(js).toContain('data-updates-docker-note');
        expect(js).toContain('_image_based');
        expect(js).toContain('disabled = true');
        expect(js).toContain('wizard.updates.docker_note');
        expect(js).toContain('data-updates-backup-now');
        expect(js).toContain('/api/system/backup/create');
    });

    test('stylesheet stays flat and covers the wizard markup', () => {
        expect(css).toContain('.updates-fields');
        expect(css).toContain('.updates-grid');
        expect(css).toContain('.updates-backup');
        expect(css).toContain('.updates-docker-note');
        expect(css).not.toMatch(/gradient\s*\(/i);
        expect(css).not.toMatch(/backdrop-filter/i);
    });
});
