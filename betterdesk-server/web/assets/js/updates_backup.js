/* BetterDesk Go console — Updates & backup wizard (Deployment Center).
 *
 * Steps: update channel (with Docker image guidance) and backup policy
 * (schedule, retention, pre-update backup and "Create backup now"), followed
 * by the shared summary diff step. Settings are read and written through the
 * existing settings registry endpoints and backup/update operations use the
 * existing system endpoints (see ENDPOINTS); the wizard adds no configuration
 * path of its own. Docker image deployments lock the update channel and the
 * guidance names the host compose commands instead.
 *
 * Pure helpers are exported for the Node/Jest tests: `module.exports = api`
 * when running outside a browser.
 */
(function () {
    'use strict';

    var rootWindow = typeof window !== 'undefined' ? window : {};

    var ENDPOINTS = {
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
    };

    var SUMMARY_FIELDS = [
        'update_channel',
        'backup_schedule_enabled',
        'backup_schedule_cron',
        'backup_retention_days',
        'backup_before_update'
    ];

    var SUMMARY_LABEL_KEYS = {
        update_channel: 'wizard.updates.step1_title',
        backup_schedule_enabled: 'wizard.updates.schedule_enabled',
        backup_schedule_cron: 'wizard.updates.schedule_frequency',
        backup_retention_days: 'wizard.updates.retention',
        backup_before_update: 'wizard.updates.backup_before_update'
    };

    var CHANNELS = ['stable', 'development'];
    var DEFAULT_CHANNEL = 'stable';
    var DEFAULT_CRON = '0 2 * * *';
    var DEFAULT_RETENTION_DAYS = 14;
    var MIN_RETENTION_DAYS = 1;
    var MAX_RETENTION_DAYS = 3650;

    var SCHEDULE_PRESETS = [
        { id: 'daily', cron: '0 2 * * *', labelKey: 'wizard.updates.schedule_daily', fallback: 'Daily at 02:00' },
        { id: 'every12h', cron: '0 */12 * * *', labelKey: 'wizard.updates.schedule_every_12h', fallback: 'Every 12 hours' },
        { id: 'weekly', cron: '0 2 * * 0', labelKey: 'wizard.updates.schedule_weekly', fallback: 'Weekly (Sunday at 02:00)' }
    ];

    function shell() {
        if (rootWindow.BetterDeskWizard) return rootWindow.BetterDeskWizard;
        if (typeof globalThis !== 'undefined' && globalThis.BetterDeskWizard) return globalThis.BetterDeskWizard;
        return null;
    }

    function translate(key, fallback, vars) {
        var api = shell();
        if (api && typeof api.t === 'function') {
            var value = api.t(key, fallback, vars);
            if (value) return value;
        }
        if (vars && fallback) {
            return String(fallback).replace(/\{(\w+)\}/g, function (match, name) {
                return Object.prototype.hasOwnProperty.call(vars, name) ? String(vars[name]) : match;
            });
        }
        return fallback || key;
    }

    function esc(value) {
        var api = shell();
        if (api && typeof api.esc === 'function') return api.esc(value);
        return String(value == null ? '' : value)
            .replace(/&/g, '&amp;')
            .replace(/</g, '&lt;')
            .replace(/>/g, '&gt;')
            .replace(/"/g, '&quot;')
            .replace(/'/g, '&#39;');
    }

    function requestJSON(url, options) {
        options = options || {};
        var api = shell();
        if (api && typeof api.request === 'function') return api.request(url, options);
        return Promise.reject(new Error('request helper unavailable'));
    }

    function loadJSON(url) {
        return requestJSON(url, { method: 'GET' }).catch(function () { return null; });
    }

    /* ── Pure helpers (exported for Node tests) ─────────────────────────── */

    function parseBool(value, fallback) {
        if (typeof value === 'boolean') return value;
        if (typeof value === 'number') return value !== 0;
        var raw = String(value == null ? '' : value).trim().toLowerCase();
        if (!raw) return fallback;
        if (raw === 'true' || raw === '1' || raw === 'yes' || raw === 'on') return true;
        if (raw === 'false' || raw === '0' || raw === 'no' || raw === 'off') return false;
        return fallback;
    }

    function settingValue(raw, fallback) {
        var value = '';
        if (raw && typeof raw === 'object') {
            if (raw.value !== undefined && raw.value !== null && String(raw.value).trim() !== '') {
                value = String(raw.value).trim();
            } else if (raw.default !== undefined && raw.default !== null && String(raw.default).trim() !== '') {
                value = String(raw.default).trim();
            }
        }
        return value !== '' ? value : fallback;
    }

    function readBoolSetting(raw, fallback) {
        return parseBool(settingValue(raw, ''), fallback);
    }

    function readIntSetting(raw, fallback, min, max) {
        var parsed = Number(settingValue(raw, ''));
        if (!Number.isInteger(parsed)) return fallback;
        if (Number.isInteger(min) && parsed < min) return fallback;
        if (Number.isInteger(max) && parsed > max) return fallback;
        return parsed;
    }

    function normalizeChannel(value, fallback) {
        var channel = String(value == null ? '' : value).trim().toLowerCase();
        if (CHANNELS.indexOf(channel) !== -1) return channel;
        return fallback || DEFAULT_CHANNEL;
    }

    function normalizeCron(value) {
        var raw = String(value == null ? '' : value).trim();
        if (!raw) return '';
        return raw.split(/\s+/).join(' ');
    }

    function isValidCron(value) {
        var fields = normalizeCron(value).split(' ');
        if (fields.length !== 5) return false;
        for (var i = 0; i < fields.length; i++) {
            if (!/^[0-9*/,?-]+$/.test(fields[i])) return false;
        }
        return true;
    }

    function validRetentionDays(value) {
        var parsed = Number(value);
        return Number.isInteger(parsed) && parsed >= MIN_RETENTION_DAYS && parsed <= MAX_RETENTION_DAYS;
    }

    function presetForCron(value) {
        var cron = normalizeCron(value);
        for (var i = 0; i < SCHEDULE_PRESETS.length; i++) {
            if (SCHEDULE_PRESETS[i].cron === cron) return SCHEDULE_PRESETS[i];
        }
        return null;
    }

    function cronForPreset(id, current) {
        for (var i = 0; i < SCHEDULE_PRESETS.length; i++) {
            if (SCHEDULE_PRESETS[i].id === id) return SCHEDULE_PRESETS[i].cron;
        }
        var existing = normalizeCron(current);
        return isValidCron(existing) ? existing : DEFAULT_CRON;
    }

    function scheduleChoice(state) {
        state = state || {};
        if (!state.backup_schedule_enabled) return 'off';
        var preset = presetForCron(state.backup_schedule_cron);
        return preset ? preset.id : 'custom';
    }

    function imageBasedStatus(status) {
        if (!status || typeof status !== 'object') return false;
        return status.imageBased === true || status.image_based === true || status.canChangeChannel === false;
    }

    function createInitialState(loaded) {
        loaded = loaded || {};
        var status = loaded.status && typeof loaded.status === 'object' ? loaded.status : {};
        var imageBased = imageBasedStatus(status);
        var statusChannel = normalizeChannel(
            status.channel,
            status.branch === 'dev' ? 'development' : DEFAULT_CHANNEL
        );
        var channelSettingRaw = String(settingValue(loaded.updateChannel, '')).trim().toLowerCase();
        var channelSetting = CHANNELS.indexOf(channelSettingRaw) !== -1 ? channelSettingRaw : '';
        var cron = normalizeCron(settingValue(loaded.scheduleCron, ''));
        if (!isValidCron(cron)) cron = DEFAULT_CRON;
        return {
            update_channel: channelSetting || statusChannel,
            backup_schedule_enabled: readBoolSetting(loaded.scheduleEnabled, false),
            backup_schedule_cron: cron,
            backup_retention_days: readIntSetting(loaded.retentionDays, DEFAULT_RETENTION_DAYS, MIN_RETENTION_DAYS, MAX_RETENTION_DAYS),
            backup_before_update: readBoolSetting(loaded.backupBeforeUpdate, true),
            _image_based: imageBased,
            _channel_locked: imageBased,
            _branch: typeof status.branch === 'string' ? status.branch : '',
            _version: typeof status.version === 'string' ? status.version : ''
        };
    }

    function validateChannelState(state) {
        state = state || {};
        var channel = String(state.update_channel == null ? '' : state.update_channel).trim().toLowerCase();
        if (CHANNELS.indexOf(channel) === -1) {
            return translate('wizard.updates.channel_invalid', 'Choose the stable or development update channel.');
        }
        return '';
    }

    function validateScheduleState(state) {
        state = state || {};
        if (!validRetentionDays(state.backup_retention_days)) {
            return translate('wizard.updates.retention_invalid', 'Enter a whole number of days between 1 and 3650.');
        }
        if (!isValidCron(state.backup_schedule_cron)) {
            return translate('wizard.updates.schedule_cron_invalid', 'Enter a valid five-field cron expression.');
        }
        return '';
    }

    function validateState(state) {
        return validateChannelState(state) || validateScheduleState(state);
    }

    function isCriticalChange(initial, current, context) {
        initial = initial || {};
        current = current || {};
        context = context || {};
        var imageBased = context.image_based === true || context.imageBased === true || !!initial._image_based;
        if (!imageBased && normalizeChannel(initial.update_channel) !== normalizeChannel(current.update_channel)) return true;
        if (Boolean(initial.backup_schedule_enabled) !== Boolean(current.backup_schedule_enabled)) return true;
        if (normalizeCron(initial.backup_schedule_cron) !== normalizeCron(current.backup_schedule_cron)) return true;
        if (Number(initial.backup_retention_days) !== Number(current.backup_retention_days)) return true;
        if (Boolean(initial.backup_before_update) !== Boolean(current.backup_before_update)) return true;
        return false;
    }

    function boolValue(value) {
        return value ? 'true' : 'false';
    }

    /**
     * Ordered operations for "Apply settings". Settings use the existing
     * generic settings endpoints; completion clears the draft only after every
     * write succeeded. Docker image deployments never write the channel.
     */
    function buildApplyPlan(initial, current, context) {
        initial = initial || {};
        current = current || {};
        context = context || {};
        var imageBased = context.image_based === true || context.imageBased === true || !!initial._image_based;
        var operations = [];

        if (!imageBased && normalizeChannel(initial.update_channel) !== normalizeChannel(current.update_channel)) {
            operations.push({
                id: 'update_channel',
                method: 'PUT',
                url: ENDPOINTS.updateChannel,
                body: { value: normalizeChannel(current.update_channel) }
            });
        }
        if (Boolean(initial.backup_schedule_enabled) !== Boolean(current.backup_schedule_enabled)) {
            operations.push({
                id: 'backup_schedule_enabled',
                method: 'PUT',
                url: ENDPOINTS.scheduleEnabled,
                body: { value: boolValue(current.backup_schedule_enabled) }
            });
        }
        if (normalizeCron(initial.backup_schedule_cron) !== normalizeCron(current.backup_schedule_cron)) {
            operations.push({
                id: 'backup_schedule_cron',
                method: 'PUT',
                url: ENDPOINTS.scheduleCron,
                body: { value: normalizeCron(current.backup_schedule_cron) }
            });
        }
        if (Number(initial.backup_retention_days) !== Number(current.backup_retention_days)) {
            operations.push({
                id: 'backup_retention_days',
                method: 'PUT',
                url: ENDPOINTS.retentionDays,
                body: { value: String(Number(current.backup_retention_days)) }
            });
        }
        if (Boolean(initial.backup_before_update) !== Boolean(current.backup_before_update)) {
            operations.push({
                id: 'backup_before_update',
                method: 'PUT',
                url: ENDPOINTS.backupBeforeUpdate,
                body: { value: boolValue(current.backup_before_update) }
            });
        }
        operations.push({ id: 'complete', method: 'POST', url: ENDPOINTS.complete, body: {} });
        return { operations: operations, imageBased: imageBased };
    }

    function buildBackupNowPlan() {
        return { id: 'backup_create', method: 'POST', url: ENDPOINTS.backupCreate, body: {} };
    }

    function summaryLabel(key) {
        var labelKey = SUMMARY_LABEL_KEYS[key];
        if (labelKey) return translate(labelKey, key);
        return key;
    }

    function summaryValue(value, spec) {
        var key = spec && spec.key;
        if (key === 'backup_schedule_enabled' || key === 'backup_before_update') {
            return value === true
                ? translate('deployment.first_start.yes', 'Yes')
                : translate('deployment.first_start.no', 'No');
        }
        if (key === 'update_channel') {
            var channel = normalizeChannel(value, DEFAULT_CHANNEL);
            if (channel === 'development') {
                return translate('wizard.updates.channel_development', 'Development (dev)');
            }
            return translate('wizard.updates.channel_stable', 'Stable (main)');
        }
        if (key === 'backup_schedule_cron') {
            var preset = presetForCron(value);
            if (preset) return translate(preset.labelKey, preset.fallback);
            if (!stateCronPresent(value)) return translate('wizard.updates.schedule_off', 'Disabled');
            return normalizeCron(value);
        }
        return value === undefined || value === null ? '' : String(value);
    }

    function stateCronPresent(value) {
        return normalizeCron(value) !== '';
    }

    /* ── Shared form helpers ────────────────────────────────────────────── */

    function inputValue(state, name) {
        var value = state ? state[name] : '';
        return value === undefined || value === null || (typeof value === 'number' && !Number.isFinite(value))
            ? ''
            : String(value);
    }

    function bindStandardInputs(body, state, fieldNames) {
        var names = {};
        (fieldNames || []).forEach(function (name) { names[name] = true; });
        var handler = function (event) {
            var target = event.target;
            if (!target || !target.name) return;
            if (String(target.name).charAt(0) === '_') {
                if (target.type === 'checkbox') state[target.name] = !!target.checked;
                else state[target.name] = target.value;
                return;
            }
            if (!names[target.name]) return;
            if (target.type === 'checkbox') state[target.name] = !!target.checked;
            else if (target.type === 'radio') {
                if (target.checked) state[target.name] = target.value;
            } else if (target.name === 'backup_retention_days') {
                state.backup_retention_days = parseRetentionInput(target.value);
            } else if (target.name === 'backup_schedule_cron') {
                state.backup_schedule_cron = target.value;
            } else {
                state[target.name] = target.value;
            }
        };
        body.addEventListener('input', handler);
        body.addEventListener('change', handler);
    }

    function parseRetentionInput(raw) {
        var text = String(raw == null ? '' : raw).trim();
        if (!/^\d+$/.test(text)) return NaN;
        var parsed = Number(text);
        return Number.isInteger(parsed) ? parsed : NaN;
    }

    function collectStandardInputs(body, state, fieldNames) {
        (fieldNames || []).forEach(function (name) {
            var fields = body.querySelectorAll('[name="' + name + '"]');
            if (!fields.length) return;
            var first = fields[0];
            if (first.type === 'checkbox') {
                state[name] = !!first.checked;
            } else if (first.type === 'radio') {
                Array.prototype.forEach.call(fields, function (input) {
                    if (input.checked) state[name] = input.value;
                });
            } else if (name === 'backup_retention_days') {
                state[name] = parseRetentionInput(first.value);
            } else {
                state[name] = first.value;
            }
        });
    }

    function collectBackupFields(body, state) {
        var enabled = body.querySelector('[name="backup_schedule_enabled"]');
        var frequency = body.querySelector('[name="_schedule_frequency"]');
        var cron = body.querySelector('[name="backup_schedule_cron"]');
        var retention = body.querySelector('[name="backup_retention_days"]');
        var before = body.querySelector('[name="backup_before_update"]');
        if (enabled) state.backup_schedule_enabled = !!enabled.checked;
        if (frequency) {
            var choice = String(frequency.value || 'off');
            if (choice === 'off') {
                state.backup_schedule_enabled = false;
            } else if (choice === 'custom') {
                state.backup_schedule_enabled = true;
            } else {
                state.backup_schedule_enabled = true;
                state.backup_schedule_cron = cronForPreset(choice, state.backup_schedule_cron);
            }
        }
        if (cron && (!frequency || String(frequency.value || 'off') === 'custom')) {
            state.backup_schedule_cron = cron.value;
        }
        if (retention) state.backup_retention_days = parseRetentionInput(retention.value);
        if (before) state.backup_before_update = !!before.checked;
    }

    function setResult(body, message, kind) {
        var el = body && body.querySelector ? body.querySelector('[data-updates-backup-result]') : null;
        if (!el) return;
        el.textContent = message || '';
        el.hidden = !message;
        if (el.classList) {
            el.classList.toggle('is-ok', kind === 'ok');
            el.classList.toggle('is-error', kind === 'error');
        }
    }

    function setStepError(body, message) {
        var el = body && body.querySelector ? body.querySelector('[data-updates-step-error]') : null;
        if (!el) return;
        el.textContent = message || '';
        el.hidden = !message;
    }

    /* ── Context loading ────────────────────────────────────────────────── */

    function loadContext(meta) {
        return Promise.all([
            loadJSON(ENDPOINTS.state),
            loadJSON(ENDPOINTS.updaterStatus),
            loadJSON(ENDPOINTS.updateChannel),
            loadJSON(ENDPOINTS.scheduleEnabled),
            loadJSON(ENDPOINTS.scheduleCron),
            loadJSON(ENDPOINTS.retentionDays),
            loadJSON(ENDPOINTS.backupBeforeUpdate)
        ]).then(function (results) {
            var stateData = results[0] && typeof results[0] === 'object' ? results[0] : {};
            var status = results[1] && typeof results[1] === 'object' ? results[1] : {};

            var metaFromState = null;
            var wizards = Array.isArray(stateData.wizards) ? stateData.wizards : [];
            for (var i = 0; i < wizards.length; i++) {
                if (wizards[i] && wizards[i].id === 'updates-backup') { metaFromState = wizards[i]; break; }
            }

            var initial = createInitialState({
                status: status,
                updateChannel: results[2],
                scheduleEnabled: results[3],
                scheduleCron: results[4],
                retentionDays: results[5],
                backupBeforeUpdate: results[6]
            });

            return {
                meta: Object.assign({}, metaFromState || {}, meta || {}),
                stateData: stateData,
                status: status,
                initial: initial
            };
        });
    }

    /* ── Steps ──────────────────────────────────────────────────────────── */

    function updatesStep(ctx) {
        return {
            id: 'updates',
            title: translate('wizard.updates.step1_title', 'Update channel'),
            render: function (state) {
                var locked = state._image_based === true;
                var html = '<p class="wizard-desc">' +
                    esc(translate('wizard.updates.step1_desc', 'Choose which releases this server installs.')) +
                    '</p>';
                if (locked) {
                    html += '<div class="updates-docker-note" data-updates-docker-note role="note">' +
                        '<h3 class="wizard-heading">' + esc(translate('wizard.updates.docker_title', 'Docker image deployment')) + '</h3>' +
                        '<p class="form-hint">' + esc(translate('wizard.updates.docker_note', 'This deployment runs from a container image. The update channel is fixed by the image tag; set BETTERDESK_IMAGE_TAG on the host, then run: docker compose pull && docker compose up -d.')) + '</p>' +
                        '</div>';
                }
                html += '<div class="choice-card-grid" data-updates-channels>' +
                    channelCard(state, 'stable', 'wizard.updates.channel_stable', 'Stable (main)', locked) +
                    channelCard(state, 'development', 'wizard.updates.channel_development', 'Development (dev)', locked) +
                    '</div>';
                html += '<p class="form-hint updates-channel-hint">' +
                    esc(translate('wizard.updates.channel_hint', 'The channel applies to update checks and host-side updates. Installed commits stay in place until an update is applied.')) +
                    '</p>';
                html += '<p class="form-error updates-step-error" data-updates-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindStandardInputs(body, state, ['update_channel']);
                if (state._image_based === true) {
                    Array.prototype.forEach.call(body.querySelectorAll('[name="update_channel"]'), function (input) {
                        input.disabled = true;
                    });
                }
                body.addEventListener('change', function (event) {
                    if (!event.target || event.target.name !== 'update_channel') return;
                    Array.prototype.forEach.call(body.querySelectorAll('.choice-card'), function (card) {
                        var input = card.querySelector('input[name="update_channel"]');
                        if (card.classList) card.classList.toggle('is-selected', !!(input && input.checked));
                    });
                });
            },
            collect: function (body, state) {
                collectStandardInputs(body, state, ['update_channel']);
                setStepError(body, '');
            },
            validate: function (state) {
                return validateChannelState(state);
            }
        };
    }

    function channelCard(state, value, labelKey, fallback, locked) {
        var checked = normalizeChannel(state.update_channel) === value;
        return '<label class="choice-card' + (checked ? ' is-selected' : '') + '">' +
            '<input type="radio" name="update_channel" value="' + esc(value) + '"' +
            (checked ? ' checked' : '') + (locked ? ' disabled' : '') + '>' +
            '<span class="choice-card-body">' +
            '<span class="choice-card-title">' + esc(translate(labelKey, fallback)) + '</span>' +
            '</span></label>';
    }

    function scheduleOptions(state) {
        var choice = scheduleChoice(state);
        var options = [
            { value: 'off', labelKey: 'wizard.updates.schedule_off', fallback: 'Disabled' },
            { value: 'daily', labelKey: 'wizard.updates.schedule_daily', fallback: 'Daily at 02:00' },
            { value: 'every12h', labelKey: 'wizard.updates.schedule_every_12h', fallback: 'Every 12 hours' },
            { value: 'weekly', labelKey: 'wizard.updates.schedule_weekly', fallback: 'Weekly (Sunday at 02:00)' },
            { value: 'custom', labelKey: 'wizard.updates.schedule_custom', fallback: 'Custom cron expression' }
        ];
        return options.map(function (opt) {
            return '<option value="' + esc(opt.value) + '"' + (choice === opt.value ? ' selected' : '') + '>' +
                esc(translate(opt.labelKey, opt.fallback)) + '</option>';
        }).join('');
    }

    function backupStep(ctx) {
        return {
            id: 'backups',
            title: translate('wizard.updates.step2_title', 'Backups'),
            render: function (state) {
                var enabled = state.backup_schedule_enabled === true;
                var choice = scheduleChoice(state);
                var html = '<p class="wizard-desc">' +
                    esc(translate('wizard.updates.step2_desc', 'Schedule automatic database backups and choose how long to keep them.')) +
                    '</p>';
                html += '<div class="updates-fields">' +
                    '<label class="form-check"><input type="checkbox" name="backup_schedule_enabled"' +
                    (enabled ? ' checked' : '') + '>' +
                    '<span>' + esc(translate('wizard.updates.schedule_enabled', 'Enable scheduled backups')) + '</span></label>' +
                    '<div class="form-group"><label class="form-label" for="updates-schedule-frequency">' +
                    esc(translate('wizard.updates.schedule_frequency', 'Backup frequency')) + '</label>' +
                    '<select class="form-select" id="updates-schedule-frequency" name="_schedule_frequency"' +
                    (enabled ? '' : ' disabled') + '>' + scheduleOptions(state) + '</select></div>' +
                    '<div class="form-group updates-schedule-custom" data-updates-cron-row' + (enabled && choice === 'custom' ? '' : ' hidden') + '>' +
                    '<label class="form-label" for="updates-schedule-cron">' +
                    esc(translate('wizard.updates.schedule_custom', 'Custom cron expression')) + '</label>' +
                    '<input class="form-input" id="updates-schedule-cron" name="backup_schedule_cron" type="text" maxlength="64" autocomplete="off" value="' +
                    esc(inputValue(state, 'backup_schedule_cron')) + '"' + (enabled ? '' : ' disabled') + '>' +
                    '<p class="form-hint">' +
                    esc(translate('wizard.updates.schedule_cron_hint', 'Five-field cron expression, for example 0 2 * * * for a daily backup at 02:00.')) +
                    '</p></div>' +
                    '<div class="updates-grid">' +
                    '<div class="form-group"><label class="form-label" for="updates-retention-days">' +
                    esc(translate('wizard.updates.retention', 'Retention (days)')) + '</label>' +
                    '<input class="form-input" id="updates-retention-days" name="backup_retention_days" type="number" min="1" max="3650" step="1" value="' +
                    esc(inputValue(state, 'backup_retention_days')) + '">' +
                    '<p class="form-hint">' +
                    esc(translate('wizard.updates.retention_hint', 'Backups older than this many days are removed. Enter 1 to 3650.')) +
                    '</p></div>' +
                    '</div>' +
                    '<label class="form-check"><input type="checkbox" name="backup_before_update"' +
                    (state.backup_before_update !== false ? ' checked' : '') + '>' +
                    '<span>' + esc(translate('wizard.updates.backup_before_update', 'Create a backup before every update')) + '</span></label>' +
                    '</div>';

                html += '<div class="updates-backup" data-updates-backup>' +
                    '<h3 class="wizard-heading">' + esc(translate('wizard.updates.backup_now', 'Create backup now')) + '</h3>' +
                    '<p class="form-hint">' +
                    esc(translate('wizard.updates.backup_now_hint', 'Creates a database backup immediately using the existing backup endpoint.')) +
                    '</p>' +
                    '<div class="updates-backup-row">' +
                    '<button type="button" class="btn btn-secondary btn-sm" data-updates-backup-now>' +
                    esc(translate('wizard.updates.backup_now', 'Create backup now')) + '</button>' +
                    '</div>' +
                    '<p class="wizard-test-result" data-updates-backup-result role="status" hidden></p>' +
                    '</div>';
                html += '<p class="form-hint updates-restore-note">' +
                    esc(translate('wizard.updates.restore_note', 'Restoring a backup stays on the Settings Backup tab; this wizard only creates backups.')) +
                    ' <a class="btn-link" href="/settings?tab=backup">' +
                    esc(translate('wizard.updates.restore_link', 'Open backup settings')) + '</a></p>';
                html += '<p class="form-error updates-step-error" data-updates-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindStandardInputs(body, state, ['backup_schedule_enabled', 'backup_schedule_cron', 'backup_retention_days', 'backup_before_update']);
                var syncFrequency = function (event) {
                    var target = event.target;
                    if (!target || target.name !== '_schedule_frequency') return;
                    var choice = String(target.value || 'off');
                    if (choice === 'off') {
                        state.backup_schedule_enabled = false;
                    } else {
                        state.backup_schedule_enabled = true;
                        if (choice !== 'custom') state.backup_schedule_cron = cronForPreset(choice, state.backup_schedule_cron);
                    }
                    var enabled = state.backup_schedule_enabled === true;
                    var cronRow = body.querySelector('[data-updates-cron-row]');
                    var cronInput = body.querySelector('[name="backup_schedule_cron"]');
                    if (cronRow) cronRow.hidden = !(enabled && choice === 'custom');
                    if (cronInput) {
                        cronInput.disabled = !(enabled && choice === 'custom');
                        if (!cronInput.disabled) cronInput.value = state.backup_schedule_cron || '';
                    }
                };
                body.addEventListener('change', syncFrequency);
                body.addEventListener('change', function (event) {
                    if (!event.target || event.target.name !== 'backup_schedule_enabled') return;
                    var enabled = !!event.target.checked;
                    state.backup_schedule_enabled = enabled;
                    var select = body.querySelector('[name="_schedule_frequency"]');
                    if (select) {
                        select.disabled = !enabled;
                        if (enabled && select.value === 'off') select.value = 'daily';
                        if (enabled && select.value === 'daily') state.backup_schedule_cron = cronForPreset('daily', state.backup_schedule_cron);
                    }
                    syncFrequency({ target: select || { name: '_schedule_frequency', value: enabled ? 'daily' : 'off' } });
                });
                var backupBtn = body.querySelector('[data-updates-backup-now]');
                if (backupBtn) {
                    backupBtn.addEventListener('click', function () {
                        runBackupNow(body);
                    });
                }
            },
            collect: function (body, state) {
                collectBackupFields(body, state);
                setStepError(body, '');
            },
            validate: function (state) {
                return validateScheduleState(state);
            }
        };
    }

    /* ── Create backup now ──────────────────────────────────────────────── */

    function runBackupNow(body) {
        var button = body.querySelector('[data-updates-backup-now]');
        var op = buildBackupNowPlan();
        if (button) button.disabled = true;
        setResult(body, translate('wizard.updates.backing_up', 'Creating backup\u2026'), '');
        return requestJSON(op.url, { method: op.method, body: op.body }).then(function (data) {
            var name = data && typeof data.name === 'string' ? data.name : '';
            setResult(body, translate('wizard.updates.backup_created', 'Backup created: {name}', { name: name }), 'ok');
            return data;
        }).catch(function (err) {
            setResult(body, (err && err.message) ? err.message : translate('wizard.updates.backup_failed', 'Could not create a backup.'), 'error');
            return null;
        }).then(function (result) {
            if (button) button.disabled = false;
            return result;
        });
    }

    /* ── Apply ──────────────────────────────────────────────────────────── */

    function applyUpdatesBackup(ctx, state) {
        var plan = buildApplyPlan(ctx.initial, state, { image_based: ctx.initial && ctx.initial._image_based === true });
        var chain = Promise.resolve();
        plan.operations.forEach(function (op) {
            chain = chain.then(function () {
                return requestJSON(op.url, { method: op.method, body: op.body });
            });
        });
        return chain.then(function () {
            return {
                doneTitle: translate('wizard.updates.done_title', 'Update settings saved'),
                doneText: translate('wizard.updates.done_text', 'Update and backup preferences have been saved.')
            };
        });
    }

    function reloadPage() {
        if (rootWindow.location && typeof rootWindow.location.reload === 'function') {
            rootWindow.location.reload();
        }
    }

    /* ── Modal wiring ───────────────────────────────────────────────────── */

    function buildModalConfig(ctx) {
        var meta = ctx.meta || {};
        var titleKey = meta.title_key || 'deployment.wizards.updates_backup.title';
        var sectionUpdates = translate('wizard.updates.step1_title', 'Update channel');
        var sectionBackups = translate('wizard.updates.step2_title', 'Backups');
        return {
            title: translate(titleKey, translate('deployment.wizards.updates_backup.title', 'Updates & backup')),
            wizardId: 'updates-backup',
            initialState: ctx.initial,
            secretFields: ['backup_smb_password'],
            steps: [
                updatesStep(ctx),
                backupStep(ctx)
            ],
            summaryFields: SUMMARY_FIELDS,
            summaryStep: {
                description: translate('wizard.review_changes', 'Review the changes before applying them.'),
                editLabel: translate('deployment.first_start.summary_edit', 'Edit'),
                sectionEmptyLabel: translate('deployment.first_start.summary_section_empty', 'No changes in this section.'),
                sections: [
                    {
                        stepId: 'updates',
                        title: sectionUpdates,
                        fields: ['update_channel']
                    },
                    {
                        stepId: 'backups',
                        title: sectionBackups,
                        fields: ['backup_schedule_enabled', 'backup_schedule_cron', 'backup_retention_days', 'backup_before_update']
                    }
                ]
            },
            labelFor: summaryLabel,
            formatValue: summaryValue,
            critical: function (state) {
                return isCriticalChange(ctx.initial, state, { image_based: ctx.initial && ctx.initial._image_based === true });
            },
            complete: false,
            applyLabel: translate('wizard.apply', 'Apply settings'),
            apply: function (state) {
                return applyUpdatesBackup(ctx, state);
            },
            doneActions: function () {
                return [{
                    label: translate('wizard.close', 'Close'),
                    primary: true,
                    onClick: function () { reloadPage(); }
                }];
            }
        };
    }

    function openUpdatesBackup(meta) {
        var api = shell();
        if (!api || typeof api.openModal !== 'function') {
            return Promise.reject(new Error('wizard shell unavailable'));
        }
        return loadContext(meta).then(function (ctx) {
            return api.openModal(buildModalConfig(ctx));
        });
    }

    function registerOpener() {
        var dep = rootWindow.BetterDeskDeployment;
        if (!dep || typeof dep.registerWizard !== 'function') return;
        dep.registerWizard('updates-backup', function (meta) {
            return openUpdatesBackup(meta).catch(function (err) {
                if (rootWindow.console && rootWindow.console.error) rootWindow.console.error('updates-backup wizard:', err);
            });
        });
    }

    function bindOpeners() {
        if (typeof document === 'undefined' || typeof document.addEventListener !== 'function') return;
        document.addEventListener('click', function (event) {
            var target = event.target;
            if (!target || typeof target.closest !== 'function') return;
            var trigger = target.closest('[data-open-deployment-wizard="updates-backup"]');
            if (!trigger) return;
            event.preventDefault();
            openUpdatesBackup().catch(function (err) {
                if (rootWindow.console && rootWindow.console.error) rootWindow.console.error('updates-backup wizard:', err);
            });
        });
    }

    function init() {
        if (typeof document === 'undefined') return;
        registerOpener();
        bindOpeners();
    }

    var exported = {
        ENDPOINTS: ENDPOINTS,
        SUMMARY_FIELDS: SUMMARY_FIELDS,
        SCHEDULE_PRESETS: SCHEDULE_PRESETS,
        DEFAULT_CRON: DEFAULT_CRON,
        DEFAULT_RETENTION_DAYS: DEFAULT_RETENTION_DAYS,
        parseBool: parseBool,
        settingValue: settingValue,
        readBoolSetting: readBoolSetting,
        readIntSetting: readIntSetting,
        normalizeChannel: normalizeChannel,
        normalizeCron: normalizeCron,
        isValidCron: isValidCron,
        validRetentionDays: validRetentionDays,
        presetForCron: presetForCron,
        cronForPreset: cronForPreset,
        scheduleChoice: scheduleChoice,
        imageBasedStatus: imageBasedStatus,
        createInitialState: createInitialState,
        validateChannelState: validateChannelState,
        validateScheduleState: validateScheduleState,
        validateState: validateState,
        isCriticalChange: isCriticalChange,
        buildApplyPlan: buildApplyPlan,
        buildBackupNowPlan: buildBackupNowPlan,
        summaryLabel: summaryLabel,
        summaryValue: summaryValue,
        openUpdatesBackup: openUpdatesBackup
    };
    if (typeof window !== 'undefined') window.BetterDeskUpdatesBackupWizard = exported;
    if (typeof module !== 'undefined' && module.exports) module.exports = exported;

    if (typeof document !== 'undefined') {
        if (typeof document.readyState === 'string' && document.readyState === 'loading') {
            document.addEventListener('DOMContentLoaded', init);
        } else {
            init();
        }
    }
})();
