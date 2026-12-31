/**
 * BetterDesk Go console — wizard shell (ported and hardened from the Node console).
 *
 * Controls inside steps come from console-kit.css only. The modal follows the
 * Go console contract: `.modal-overlay` + `hidden` attribute + `open` class,
 * role="dialog", aria-modal="true", focus trap and Esc/backdrop close guard.
 *
 * Draft autosave talks to the P1 Deployment Center endpoints:
 *   GET    /api/panel/deployment/state
 *   PUT    /api/panel/deployment/wizards/{id}/draft
 *   DELETE /api/panel/deployment/wizards/{id}/draft
 *   POST   /api/panel/deployment/wizards/{id}/complete
 *   POST   /api/panel/session/reauth
 *
 * Pure helpers (close guard, diff rows, autosave controller) are exported for
 * the Node/Jest tests: `module.exports = api` when running outside a browser.
 */
(function () {
    'use strict';

    var rootWindow = typeof window !== 'undefined'
        ? window
        : (typeof globalThis !== 'undefined' ? globalThis : {});
    var modalSeq = 0;
    var openStack = [];
    var sessionElevatedUntil = 0;

    function apiError(message, status, data) {
        var error = new Error(message);
        error.status = status;
        if (data && typeof data === 'object') {
            error.data = data;
            if (data.code) error.code = data.code;
        }
        return error;
    }

    function interpolate(text, vars) {
        if (!vars || typeof vars !== 'object') return String(text);
        return String(text).replace(/\{(\w+)\}/g, function (match, name) {
            return vars[name] !== undefined && vars[name] !== null ? String(vars[name]) : match;
        });
    }

    function nestedLookup(tree, key) {
        if (!tree || typeof tree !== 'object') return undefined;
        var parts = String(key).split('.');
        var node = tree;
        for (var i = 0; i < parts.length; i++) {
            var part = parts[i];
            if (!part || part === '__proto__' || part === 'prototype' || part === 'constructor') return undefined;
            if (!node || typeof node !== 'object' || !(part in node)) return undefined;
            node = node[part];
        }
        return typeof node === 'string' ? node : undefined;
    }

    function t(key, fallback, vars) {
        var globalFn = rootWindow && typeof rootWindow._ === 'function' ? rootWindow._ : null;
        if (globalFn) {
            var translated = globalFn(key);
            if (translated && translated !== key) return interpolate(translated, vars);
        }
        var i18nTree = rootWindow && rootWindow.BetterDesk && rootWindow.BetterDesk.wizardI18n;
        if (i18nTree) {
            var value = nestedLookup(i18nTree, key);
            if (value) return interpolate(value, vars);
        }
        return interpolate(fallback || key, vars);
    }

    function esc(value) {
        return String(value == null ? '' : value)
            .replace(/&/g, '&amp;')
            .replace(/</g, '&lt;')
            .replace(/>/g, '&gt;')
            .replace(/"/g, '&quot;')
            .replace(/'/g, '&#39;');
    }

    function safeLocalStorage() {
        try {
            if (rootWindow && rootWindow.localStorage) return rootWindow.localStorage;
            if (typeof localStorage !== 'undefined') return localStorage;
        } catch (_) { /* storage may be disabled */ }
        return null;
    }

    function draftStorageKey(wizardId, username) {
        var user = username;
        if (user === undefined) {
            var viewer = rootWindow && rootWindow.BetterDesk && rootWindow.BetterDesk.user;
            user = viewer && viewer.username ? viewer.username : '';
        }
        return 'bd.wizard.draft.v1:' + (user ? user + ':' : '') + wizardId;
    }

    function getFetch(options) {
        if (options && typeof options.fetchImpl === 'function') return options.fetchImpl;
        if (typeof fetch === 'function') return fetch;
        if (rootWindow && typeof rootWindow.fetch === 'function') return rootWindow.fetch;
        return null;
    }

    /**
     * Same-origin JSON request helper. Returns the `data` field for the standard
     * `{success:true,data:...}` envelope and throws errors carrying status/code.
     */
    function request(path, options) {
        options = options || {};
        var method = String(options.method || 'GET').toUpperCase();
        var headers = { 'Accept': 'application/json' };
        var fetchImpl = getFetch(options);
        if (!fetchImpl) return Promise.reject(apiError('fetch unavailable', 0, null));
        if (options.body !== undefined) headers['Content-Type'] = 'application/json';
        if (method !== 'GET' && method !== 'HEAD') {
            var token = rootWindow && rootWindow.BetterDesk && rootWindow.BetterDesk.csrfToken;
            if (token) headers['X-CSRF-Token'] = token;
        }
        return fetchImpl(path, {
            method: method,
            credentials: 'same-origin',
            headers: headers,
            body: options.body === undefined ? undefined : JSON.stringify(options.body)
        }).then(function (response) {
            return response.text().then(function (raw) {
                var payload = null;
                try { payload = raw ? JSON.parse(raw) : null; } catch (_) { payload = null; }
                if (!response.ok) {
                    var message = (payload && (payload.error || payload.message)) || ('HTTP ' + response.status);
                    throw apiError(message, response.status, payload);
                }
                if (payload && typeof payload === 'object' && payload.success === true && payload.data !== undefined) {
                    return payload.data;
                }
                return payload;
            });
        });
    }

    function deploymentWizardPath(id, suffix) {
        return '/api/panel/deployment/wizards/' + encodeURIComponent(String(id)) + suffix;
    }

    function loadDeploymentState(fetchImpl) {
        return request('/api/panel/deployment/state', { fetchImpl: fetchImpl });
    }

    function saveDeploymentDraft(wizardId, data, fetchImpl) {
        return request(deploymentWizardPath(wizardId, '/draft'), {
            method: 'PUT',
            body: { data: data },
            fetchImpl: fetchImpl
        });
    }

    function deleteDeploymentDraft(wizardId, fetchImpl) {
        return request(deploymentWizardPath(wizardId, '/draft'), {
            method: 'DELETE',
            fetchImpl: fetchImpl
        });
    }

    function completeDeploymentWizard(wizardId, fetchImpl) {
        return request(deploymentWizardPath(wizardId, '/complete'), {
            method: 'POST',
            body: {},
            fetchImpl: fetchImpl
        });
    }

    function postReauth(credentials, fetchImpl) {
        credentials = credentials || {};
        var body = {};
        if (credentials.password) body.password = credentials.password;
        if (credentials.code) body.code = credentials.code;
        return request('/api/panel/session/reauth', {
            method: 'POST',
            body: body,
            fetchImpl: fetchImpl
        });
    }

    function isReauthError(err) {
        if (!err) return false;
        if (err.code === 'reauth_required') return true;
        if (err.data && typeof err.data === 'object') {
            if (err.data.code === 'reauth_required' || err.data.reauth_required === true) return true;
        }
        return false;
    }

    function isSessionElevated() {
        return sessionElevatedUntil > Date.now();
    }

    function markSessionElevated(data) {
        if (data && data.elevated_until) {
            var parsed = Date.parse(data.elevated_until);
            if (!isNaN(parsed)) { sessionElevatedUntil = parsed; return; }
        }
        if (data && typeof data.ttl_seconds === 'number' && data.ttl_seconds > 0) {
            sessionElevatedUntil = Date.now() + data.ttl_seconds * 1000;
            return;
        }
        sessionElevatedUntil = Date.now() + 5 * 60 * 1000;
    }

    function clearSessionElevation() {
        sessionElevatedUntil = 0;
    }

    /* ── Close guard (pure logic + stateful controller) ─────────────────── */

    /**
     * Pure backdrop decision:
     * close only when pointerdown, pointerup and click all happened on the
     * backdrop, the pointer did not drag, and no text selection is active.
     */
    function evaluateBackdropClose(input) {
        var state = input || {};
        if (state.pointerDownOnBackdrop !== true) return false;
        if (state.pointerUpOnBackdrop === false) return false;
        if (state.clickOnBackdrop !== true) return false;
        if (state.moved === true) return false;
        if (state.selectionStartedInside === true) return false;
        if (state.selectionActive === true) return false;
        return true;
    }

    /**
     * Stateful pointer/click guard. Events are normalized to
     * `{targetIsBackdrop, button, clientX, clientY}` so the decision logic can
     * be exercised without a DOM.
     */
    function createBackdropGuard(options) {
        options = options || {};
        var threshold = typeof options.dragThreshold === 'number' ? options.dragThreshold : 6;
        var down = null;
        var lastUp = null;
        var moved = false;

        function distance(x1, y1, x2, y2) {
            var dx = (Number(x2) || 0) - (Number(x1) || 0);
            var dy = (Number(y2) || 0) - (Number(y1) || 0);
            return Math.sqrt(dx * dx + dy * dy);
        }

        function pointerDown(event) {
            event = event || {};
            down = null;
            lastUp = null;
            moved = false;
            if (event.button !== undefined && event.button !== null && event.button !== 0) return;
            var onBackdrop = event.targetIsBackdrop === true;
            var selectionInside = false;
            if (!onBackdrop && typeof options.hasSelectionInside === 'function') {
                try { selectionInside = !!options.hasSelectionInside(); } catch (_) { selectionInside = false; }
            }
            down = {
                onBackdrop: onBackdrop,
                x: Number(event.clientX) || 0,
                y: Number(event.clientY) || 0,
                selectionStartedInside: selectionInside
            };
        }

        function pointerUp(event) {
            if (!down) return;
            event = event || {};
            var x = Number(event.clientX);
            var y = Number(event.clientY);
            if (!isNaN(x) && !isNaN(y) && distance(down.x, down.y, x, y) > threshold) moved = true;
            lastUp = { targetIsBackdrop: event.targetIsBackdrop === true };
        }

        function click(event) {
            event = event || {};
            if (!down) {
                lastUp = null;
                return false;
            }
            var x = Number(event.clientX);
            var y = Number(event.clientY);
            if (!isNaN(x) && !isNaN(y) && distance(down.x, down.y, x, y) > threshold) moved = true;
            var upOnBackdrop = lastUp ? lastUp.targetIsBackdrop : event.targetIsBackdrop === true;
            var selectionActive = false;
            if (typeof options.hasSelectionInside === 'function') {
                try { selectionActive = !!options.hasSelectionInside(); } catch (_) { selectionActive = false; }
            }
            var decision = evaluateBackdropClose({
                pointerDownOnBackdrop: down.onBackdrop,
                pointerUpOnBackdrop: upOnBackdrop,
                clickOnBackdrop: event.targetIsBackdrop === true,
                moved: moved,
                selectionStartedInside: down.selectionStartedInside,
                selectionActive: selectionActive
            });
            down = null;
            lastUp = null;
            moved = false;
            if (decision && typeof options.onClose === 'function') options.onClose(event);
            return decision;
        }

        function cancel() {
            down = null;
            lastUp = null;
            moved = false;
        }

        return { pointerDown: pointerDown, pointerUp: pointerUp, click: click, cancel: cancel };
    }

    /* ── Summary diff ───────────────────────────────────────────────────── */

    function normalizeDiffValue(value) {
        if (value === undefined || value === null) return '';
        if (typeof value === 'boolean') return value ? 'true' : 'false';
        if (typeof value === 'object') {
            try { return JSON.stringify(value); } catch (_) { return String(value); }
        }
        return String(value);
    }

    function diffLabel(spec, key, labelFor) {
        if (spec && typeof spec.label === 'string' && spec.label) return spec.label;
        if (typeof labelFor === 'function') {
            var fromFn = labelFor(key, spec && spec.key ? spec : null);
            if (fromFn) return String(fromFn);
        } else if (labelFor && typeof labelFor === 'object' && labelFor[key]) {
            return String(labelFor[key]);
        }
        var i18nValue = t('deployment.fields.' + key, '');
        if (i18nValue && i18nValue !== 'deployment.fields.' + key) return i18nValue;
        return key;
    }

    /**
     * Returns changed rows `{key,label,from,to,changed,secret}` between the
     * baseline and current state. Secret values are never returned.
     */
    function computeDiffRows(initial, current, fields, options) {
        options = options || {};
        var secrets = new Set(options.secretFields || []);
        var formatValue = typeof options.formatValue === 'function' ? options.formatValue : null;
        var specs = [];
        if (Array.isArray(fields)) {
            fields.forEach(function (field) {
                if (typeof field === 'string') specs.push({ key: field });
                else if (field && typeof field.key === 'string') specs.push(field);
            });
        } else {
            var seen = new Set();
            [initial || {}, current || {}].forEach(function (source) {
                Object.keys(source).forEach(function (key) {
                    if (key.charAt(0) === '_' || seen.has(key)) return;
                    if (typeof source[key] === 'function') return;
                    seen.add(key);
                    specs.push({ key: key });
                });
            });
        }
        var rows = [];
        specs.forEach(function (spec) {
            var key = spec.key;
            var isSecret = secrets.has(key) || spec.secret === true;
            var initialValue = initial ? initial[key] : undefined;
            var currentValue = current ? current[key] : undefined;
            if (isSecret) {
                var currentEmpty = currentValue === undefined || currentValue === null || currentValue === '';
                var initialEmpty = initialValue === undefined || initialValue === null || initialValue === '';
                if (!currentEmpty && (initialEmpty || !Object.is(initialValue, currentValue))) {
                    rows.push({
                        key: key,
                        label: diffLabel(spec, key, options.labelFor),
                        from: '',
                        to: '',
                        changed: true,
                        secret: true
                    });
                }
                return;
            }
            var fromText = formatValue
                ? formatValue(initialValue, spec, 'from')
                : normalizeDiffValue(initialValue);
            var toText = formatValue
                ? formatValue(currentValue, spec, 'to')
                : normalizeDiffValue(currentValue);
            fromText = fromText === undefined || fromText === null ? '' : String(fromText);
            toText = toText === undefined || toText === null ? '' : String(toText);
            if (fromText === toText) return;
            rows.push({
                key: key,
                label: diffLabel(spec, key, options.labelFor),
                from: fromText,
                to: toText,
                changed: true,
                secret: false
            });
        });
        return rows;
    }

    function renderDiffHtml(rows, emptyText) {
        if (!rows || !rows.length) {
            return '<p class="wizard-help wizard-diff-empty">' +
                esc(emptyText || t('wizard.summary_no_changes', 'No changes to apply.')) + '</p>';
        }
        var oldLabel = esc(t('wizard.summary_old', 'Current'));
        var newLabel = esc(t('wizard.summary_new', 'New'));
        return '<div class="summary-list wizard-diff-list">' + rows.map(function (row) {
            if (row.secret) {
                return '<div class="summary-list-item wizard-diff-row" data-diff-key="' + esc(row.key) + '">' +
                    '<span class="summary-list-label">' + esc(row.label) + '</span>' +
                    '<span class="summary-list-value wizard-diff-values"><span class="wizard-diff-new">' +
                    esc(t('wizard.summary_secret', 'Changed (hidden)')) + '</span></span></div>';
            }
            var fromText = row.from === '' ? '—' : row.from;
            var toText = row.to === '' ? '—' : row.to;
            return '<div class="summary-list-item wizard-diff-row" data-diff-key="' + esc(row.key) + '">' +
                '<span class="summary-list-label">' + esc(row.label) + '</span>' +
                '<span class="summary-list-value wizard-diff-values">' +
                '<span class="wizard-diff-old" aria-label="' + oldLabel + '">' + esc(fromText) + '</span>' +
                '<span class="wizard-diff-arrow" aria-hidden="true">→</span>' +
                '<span class="wizard-diff-new" aria-label="' + newLabel + '">' + esc(toText) + '</span>' +
                '</span></div>';
        }).join('') + '</div>';
    }

    function createSummaryStep(options) {
        options = options || {};
        return {
            id: options.id || 'summary',
            type: 'summary',
            summary: true,
            title: options.title || t('wizard.summary_title', 'Review changes'),
            render: function (state, wizard) {
                var initial = options.initial || (wizard && wizard.initialState) || {};
                var secretFields = options.secretFields || (wizard && wizard.secretFields ? Array.from(wizard.secretFields) : []);
                var diffOptions = {
                    secretFields: secretFields,
                    formatValue: options.formatValue || (wizard && wizard.config && wizard.config.formatValue),
                    labelFor: options.labelFor || (wizard && wizard.config && wizard.config.labelFor)
                };
                var description = '<p class="wizard-desc">' +
                    esc(options.description || t('wizard.review_changes', 'Review the changes before applying them.')) +
                    '</p>';
                var sections = Array.isArray(options.sections) ? options.sections : [];
                if (sections.length) {
                    var editLabel = options.editLabel || t('wizard.summary_edit', 'Edit');
                    var emptyLabel = options.sectionEmptyLabel || t('wizard.summary_section_no_changes', 'No changes in this section.');
                    return description + sections.map(function (section) {
                        var rows = computeDiffRows(initial, state, section.fields || null, diffOptions);
                        var jump = section.stepId
                            ? '<button type="button" class="btn btn-ghost btn-sm" data-wizard-jump="' + esc(section.stepId) + '">' +
                                esc(section.editLabel || editLabel) + '</button>'
                            : '';
                        return '<section class="wizard-summary-section" data-wizard-summary-section="' + esc(section.stepId || '') + '">' +
                            '<div class="wizard-summary-section-head">' +
                            '<h3 class="wizard-summary-section-title">' + esc(section.title || section.stepId || '') + '</h3>' +
                            jump +
                            '</div>' +
                            renderDiffHtml(rows, section.emptyLabel || emptyLabel) +
                            '</section>';
                    }).join('');
                }
                var fields = options.fields || (wizard && wizard.config && wizard.config.summaryFields) || null;
                var rows = computeDiffRows(initial, state, fields, diffOptions);
                return description + renderDiffHtml(rows);
            }
        };
    }

    /* ── Draft autosave controller ──────────────────────────────────────── */

    /**
     * Debounced draft saver against the P1 API.
     *
     * - `schedule(state)` stores the latest snapshot and saves after `delay`.
     * - `saveNow(state)` flushes immediately (step change, close).
     * - `restore()` loads the server draft; secret fields are never returned.
     * - `discard()` deletes the draft (cancel, completion).
     * - localStorage is written only when a request fails and is retried on
     *   the next save or restore.
     */
    function createDraftAutosaver(options) {
        options = options || {};
        var wizardId = String(options.wizardId || '');
        var delay = typeof options.delay === 'number' && options.delay >= 0 ? options.delay : 500;
        var setTimer = typeof options.setTimeout === 'function'
            ? options.setTimeout
            : function (fn, ms) { return setTimeout(fn, ms); };
        var clearTimer = typeof options.clearTimeout === 'function'
            ? options.clearTimeout
            : function (handle) { clearTimeout(handle); };
        var storage = options.storage || null;
        var storageKey = options.storageKey || ('bd.wizard.draft.v1:' + wizardId);
        var onStatus = typeof options.onStatus === 'function' ? options.onStatus : function () {};
        var nowIso = typeof options.now === 'function' ? options.now : function () { return new Date().toISOString(); };
        var save = typeof options.save === 'function' ? options.save : function () { return Promise.resolve(); };
        var load = typeof options.load === 'function' ? options.load : function () { return Promise.resolve(null); };
        var remove = typeof options.remove === 'function' ? options.remove : function () { return Promise.resolve(); };
        var secretFields = new Set(options.secretFields || []);
        var allowedFields = Array.isArray(options.allowedFields) ? new Set(options.allowedFields) : null;
        var pendingState = null;
        var timer = null;
        var chain = Promise.resolve(true);
        var lastSavedAt = '';
        var lastStatus = 'idle';

        function setStatus(status, info) {
            lastStatus = status;
            try { onStatus(status, info || {}); } catch (_) { /* listener errors are not fatal */ }
        }

        function setSecretFields(list) {
            secretFields = new Set(list || []);
        }

        function setAllowedFields(list) {
            allowedFields = Array.isArray(list) ? new Set(list) : null;
        }

        function applySchema(draftFields) {
            if (!Array.isArray(draftFields) || !draftFields.length) return;
            var keys = [];
            var secrets = new Set(options.secretFields || []);
            draftFields.forEach(function (field) {
                if (!field || typeof field.key !== 'string') return;
                keys.push(field.key);
                if (field.secret) secrets.add(field.key);
            });
            if (!keys.length) return;
            allowedFields = new Set(keys);
            secretFields = secrets;
        }

        function sanitizePayload(state) {
            var out = {};
            if (!state || typeof state !== 'object') return out;
            Object.keys(state).forEach(function (key) {
                if (!key || key.charAt(0) === '_') return;
                if (secretFields.has(key)) return;
                if (allowedFields && !allowedFields.has(key)) return;
                var value = state[key];
                if (value === undefined || typeof value === 'function' || typeof value === 'symbol') return;
                if (typeof value === 'number' && !Number.isFinite(value)) return;
                out[key] = value;
            });
            return out;
        }

        function readFallback() {
            if (!storage || typeof storage.getItem !== 'function') return null;
            var raw = null;
            try { raw = storage.getItem(storageKey); } catch (_) { return null; }
            if (!raw) return null;
            try {
                var parsed = JSON.parse(raw);
                if (!parsed || typeof parsed !== 'object' || !parsed.data || typeof parsed.data !== 'object') return null;
                if (parsed.wizard_id && parsed.wizard_id !== wizardId) return null;
                return parsed;
            } catch (_) {
                return null;
            }
        }

        function writeFallback(payload) {
            if (!storage || typeof storage.setItem !== 'function') return false;
            try {
                storage.setItem(storageKey, JSON.stringify({
                    wizard_id: wizardId,
                    data: payload,
                    saved_at: nowIso()
                }));
                return true;
            } catch (_) {
                return false;
            }
        }

        function clearFallback() {
            if (!storage || typeof storage.removeItem !== 'function') return;
            try { storage.removeItem(storageKey); } catch (_) { /* ignore */ }
        }

        function runSave(payload, keepFallbackOnError) {
            chain = chain.then(function () {
                return Promise.resolve().then(function () { return save(payload); });
            }).then(function () {
                lastSavedAt = nowIso();
                clearFallback();
                setStatus('saved', { updatedAt: lastSavedAt });
                return true;
            }, function (error) {
                if (keepFallbackOnError !== false) writeFallback(payload);
                setStatus('error', { error: error });
                return false;
            });
            return chain;
        }

        function flush() {
            if (timer !== null) {
                clearTimer(timer);
                timer = null;
            }
            var payload = pendingState;
            pendingState = null;
            if (payload === null) return chain;
            return runSave(payload, true);
        }

        function schedule(state) {
            pendingState = sanitizePayload(state);
            if (timer !== null) clearTimer(timer);
            setStatus('saving', {});
            timer = setTimer(function () {
                timer = null;
                flush();
            }, delay);
        }

        function saveNow(state) {
            if (state !== undefined) pendingState = sanitizePayload(state);
            return flush();
        }

        function flushPending() {
            var local = readFallback();
            if (!local || !local.data) return Promise.resolve(false);
            var payload = sanitizePayload(local.data);
            return runSave(payload, false);
        }

        function restore() {
            var loadFailed = false;
            return Promise.resolve()
                .then(function () { return load(); })
                .catch(function () { loadFailed = true; return null; })
                .then(function (remote) {
                    remote = remote || null;
                    if (remote) {
                        var draftFields = Array.isArray(remote.draftFields)
                            ? remote.draftFields
                            : (Array.isArray(remote.draft_fields) ? remote.draft_fields : []);
                        applySchema(draftFields);
                    }
                    var data = {};
                    var updatedAt = '';
                    var source = 'server';
                    if (remote) {
                        var rawDraft = remote.draft || remote.data || {};
                        data = sanitizePayload(rawDraft);
                        updatedAt = remote.updatedAt || remote.updated_at || '';
                    }
                    var local = readFallback();
                    var usedLocal = false;
                    if (local && local.data && typeof local.data === 'object') {
                        if (loadFailed || !remote) {
                            data = sanitizePayload(local.data);
                            updatedAt = local.saved_at || updatedAt;
                            source = 'local';
                            usedLocal = true;
                        } else {
                            var localData = sanitizePayload(local.data);
                            if (Object.keys(localData).length) {
                                data = Object.assign({}, data, localData);
                                source = 'local';
                                usedLocal = true;
                                Promise.resolve().then(function () { return flushPending(); }).catch(function () {});
                            }
                        }
                    }
                    var hasKeys = Object.keys(data).length > 0;
                    if (hasKeys) {
                        lastSavedAt = updatedAt;
                        setStatus('restored', { updatedAt: updatedAt, source: source, loadFailed: loadFailed });
                    }
                    return {
                        data: data,
                        updatedAt: updatedAt,
                        source: source,
                        hasKeys: hasKeys,
                        loadFailed: loadFailed
                    };
                });
        }

        function discard() {
            if (timer !== null) {
                clearTimer(timer);
                timer = null;
            }
            pendingState = null;
            clearFallback();
            chain = chain.then(function () {
                return Promise.resolve().then(function () { return remove(); });
            }).then(function () {
                setStatus('cleared', {});
                return true;
            }, function (error) {
                setStatus('error', { error: error });
                return false;
            });
            return chain;
        }

        function destroy() {
            if (timer !== null) {
                clearTimer(timer);
                timer = null;
            }
            pendingState = null;
        }

        return {
            wizardId: wizardId,
            storageKey: storageKey,
            delay: delay,
            schedule: schedule,
            saveNow: saveNow,
            flush: flush,
            flushPending: flushPending,
            restore: restore,
            discard: discard,
            cancel: discard,
            destroy: destroy,
            hasPending: function () { return timer !== null || pendingState !== null; },
            getStatus: function () { return lastStatus; },
            getLastSavedAt: function () { return lastSavedAt; },
            setSecretFields: setSecretFields,
            setAllowedFields: setAllowedFields,
            sanitizePayload: sanitizePayload
        };
    }

    /* ── DOM helpers ────────────────────────────────────────────────────── */

    function hasActiveSelectionInside(container) {
        var win = null;
        if (typeof window !== 'undefined') win = window;
        else if (rootWindow && typeof rootWindow.getSelection === 'function') win = rootWindow;
        if (!win || typeof win.getSelection !== 'function' || !container) return false;
        var selection = null;
        try { selection = win.getSelection(); } catch (_) { return false; }
        if (!selection || selection.isCollapsed || selection.rangeCount === 0) return false;
        try {
            if (selection.anchorNode && container.contains(selection.anchorNode)) return true;
        } catch (_) { /* ignore */ }
        for (var i = 0; i < selection.rangeCount; i++) {
            var range = null;
            try { range = selection.getRangeAt(i); } catch (_) { continue; }
            if (!range || range.collapsed) continue;
            try {
                if (typeof range.intersectsNode === 'function' && range.intersectsNode(container)) return true;
            } catch (_) { /* ignore */ }
            try {
                if (range.commonAncestorContainer && container.contains(range.commonAncestorContainer)) return true;
            } catch (_) { /* ignore */ }
        }
        return false;
    }

    function isElementVisible(el) {
        if (!el || el.hidden) return false;
        if (el.disabled) return false;
        if (el.getAttribute && el.getAttribute('aria-hidden') === 'true') return false;
        if (el.closest && el.closest('[hidden]')) return false;
        return true;
    }

    function getFocusable(root) {
        if (!root || typeof root.querySelectorAll !== 'function') return [];
        var selector = 'a[href],button:not([disabled]),input:not([disabled]):not([type="hidden"]),select:not([disabled]),textarea:not([disabled]),[tabindex]:not([tabindex="-1"])';
        return Array.prototype.slice.call(root.querySelectorAll(selector)).filter(isElementVisible);
    }

    function trapTab(event, dialog) {
        var focusables = getFocusable(dialog);
        if (!focusables.length) {
            event.preventDefault();
            if (dialog && typeof dialog.focus === 'function') {
                if (!dialog.hasAttribute('tabindex')) dialog.setAttribute('tabindex', '-1');
                dialog.focus({ preventScroll: true });
            }
            return;
        }
        var first = focusables[0];
        var last = focusables[focusables.length - 1];
        var active = document.activeElement;
        if (event.shiftKey) {
            if (active === first || !dialog.contains(active)) {
                event.preventDefault();
                last.focus();
            }
        } else if (active === last || !dialog.contains(active)) {
            event.preventDefault();
            first.focus();
        }
    }

    /* ── Wizard instance ────────────────────────────────────────────────── */

    function Wizard(container, config) {
        this.container = container;
        this.config = config || {};
        this.wizardId = this.config.wizardId || '';
        this.secretFields = new Set(this.config.secretFields || []);
        this.initialState = Object.assign({}, this.config.initialState || {});
        this.state = Object.assign({}, this.initialState);
        this.baseline = Object.assign({}, this.initialState);
        this.steps = Array.isArray(this.config.steps) ? this.config.steps.slice() : [];
        if (this.config.summaryStep) {
            var summaryOptions = typeof this.config.summaryStep === 'object' ? this.config.summaryStep : {};
            this.steps.push(createSummaryStep(Object.assign({
                initial: this.initialState,
                fields: this.config.summaryFields,
                secretFields: Array.from(this.secretFields),
                formatValue: this.config.formatValue,
                labelFor: this.config.labelFor
            }, summaryOptions)));
        }
        this.stepIndex = 0;
        this.finished = false;
        this.busy = false;
        this.result = null;
        this.dirty = false;
        this.dirtyFields = new Set();
        this.discarded = false;
        this.closed = false;
        this.draftRestored = false;
        this.secretOmitted = false;
        this.draftStatus = { text: '', visible: false, isError: false };
        this.reauthPromise = null;
        this.reauthCancel = null;
        this._requestClose = null;
        this.autosaver = null;
        var self = this;
        if (this.wizardId && this.config.autosave !== false) {
            this.autosaver = createDraftAutosaver({
                wizardId: this.wizardId,
                delay: this.config.autosaveDelay,
                secretFields: Array.from(this.secretFields),
                storage: this.config.storage !== undefined ? this.config.storage : safeLocalStorage(),
                storageKey: this.config.storageKey || draftStorageKey(this.wizardId),
                save: typeof this.config.saveDraft === 'function'
                    ? this.config.saveDraft
                    : function (data) {
                        return saveDeploymentDraft(self.wizardId, data, self.config.fetchImpl).then(function (result) {
                            if (result && Array.isArray(result.omitted_secrets) && result.omitted_secrets.length) {
                                self.secretOmitted = true;
                            }
                            return result;
                        });
                    },
                load: typeof this.config.loadDraft === 'function'
                    ? this.config.loadDraft
                    : function () {
                        return loadDeploymentState(self.config.fetchImpl).then(function (payload) {
                            var wizards = payload && Array.isArray(payload.wizards) ? payload.wizards : [];
                            for (var i = 0; i < wizards.length; i++) {
                                if (wizards[i] && wizards[i].id === self.wizardId) {
                                    return {
                                        draft: wizards[i].draft || {},
                                        draftFields: wizards[i].draft_fields || [],
                                        updatedAt: wizards[i].draft_updated_at || ''
                                    };
                                }
                            }
                            return null;
                        });
                    },
                remove: typeof this.config.deleteDraft === 'function'
                    ? this.config.deleteDraft
                    : function () { return deleteDeploymentDraft(self.wizardId, self.config.fetchImpl); },
                onStatus: function (status, info) { self.handleDraftStatus(status, info); }
            });
        }
        this.render();
        if (this.autosaver) this.restoreDraft();
    }

    Wizard.prototype.escape = esc;

    Wizard.prototype.draftStatusHtml = function () {
        var status = this.draftStatus || { text: '', visible: false, isError: false };
        return '<div class="wizard-draft-status' + (status.isError ? ' is-error' : '') + '" data-wizard-draft-status role="status" aria-live="polite"' +
            (status.visible && status.text ? '' : ' hidden') + '>' + esc(status.text || '') + '</div>';
    };

    Wizard.prototype.handleDraftStatus = function (status, info) {
        info = info || {};
        var text = '';
        var visible = true;
        var isError = false;
        if (status === 'saving') text = t('wizard.draft_saving', 'Saving draft…');
        else if (status === 'saved') text = t('wizard.draft_saved', 'Draft saved');
        else if (status === 'restored') text = t('wizard.draft_restored', 'Draft restored');
        else if (status === 'error') {
            text = t('wizard.draft_failed', 'Draft could not be saved');
            isError = true;
        } else {
            text = '';
            visible = false;
        }
        this.draftStatus = { text: text, visible: visible && !!text, isError: isError };
        var el = this.container && typeof this.container.querySelector === 'function'
            ? this.container.querySelector('[data-wizard-draft-status]')
            : null;
        if (el) {
            el.textContent = text;
            el.hidden = !this.draftStatus.visible;
            if (el.classList) el.classList.toggle('is-error', isError);
        }
    };

    Wizard.prototype.restoreDraft = function () {
        var self = this;
        if (!this.autosaver) return Promise.resolve(null);
        return this.autosaver.restore().then(function (result) {
            if (self.closed || self.discarded) return result;
            if (!result || !result.data || !Object.keys(result.data).length) return result;
            var merged = {};
            Object.keys(result.data).forEach(function (key) {
                if (self.secretFields.has(key)) return;
                if (self.dirtyFields.has(key)) return;
                var initialValue = self.initialState[key];
                var currentValue = self.state[key];
                var untouched = currentValue === initialValue ||
                    currentValue === undefined || currentValue === null || currentValue === '';
                if (!untouched) return;
                self.state[key] = result.data[key];
                merged[key] = result.data[key];
            });
            if (!Object.keys(merged).length) return result;
            self.dirty = true;
            self.draftRestored = true;
            self.baseline = Object.assign({}, self.initialState);
            if (!self.finished) self.render();
            self.handleDraftStatus('restored', { updatedAt: result.updatedAt, source: result.source });
            return result;
        }).catch(function () { return null; });
    };

    Wizard.prototype.persistOnStepChange = function () {
        if (!this.autosaver || this.discarded) return;
        if (this.dirty || this.autosaver.hasPending()) {
            this.autosaver.saveNow(this.state);
        }
    };

    Wizard.prototype.render = function () {
        var c = this.config;
        if (this.finished) return this.renderDone();
        var step = this.steps[this.stepIndex] || { id: 'empty', title: '' };
        var isLast = this.stepIndex === this.steps.length - 1;
        var nextLabel = step.nextLabel || (isLast
            ? (c.applyLabel || t('wizard.apply', 'Apply settings'))
            : t('wizard.next', 'Next'));
        var backLabel = t('wizard.back', 'Back');
        var cancelLabel = t('wizard.cancel', 'Cancel');
        var stepTitle = typeof step.title === 'function' ? step.title(this.state) : step.title;
        var stepBodyHtml = '';
        if (typeof step.render === 'function') {
            stepBodyHtml = step.render(this.state, this) || '';
        } else if (step.type === 'summary' || step.summary) {
            stepBodyHtml = this.renderSummaryDiff(step);
        }

        this.container.innerHTML = `
            <div class="wizard">
                <div class="wizard-main wizard-content">
                    <ol class="wizard-steps" aria-label="${esc(t('wizard.progress', 'Progress'))}">
                        ${this.steps.map(function (s, i) {
                            var title = typeof s.title === 'function' ? s.title(this.state) : s.title;
                            var cls = i === this.stepIndex ? 'is-active' : (i < this.stepIndex ? 'is-done' : '');
                            var current = i === this.stepIndex ? ' aria-current="step"' : '';
                            return `<li class="wizard-step ${cls}"${current}><span class="wizard-step-index">${i + 1}</span>${esc(title || '')}</li>`;
                        }, this).join('')}
                    </ol>
                    <p class="wizard-progress-text">${esc(t('wizard.step_of', 'Step {n} of {total}', {
                        n: this.stepIndex + 1,
                        total: this.steps.length
                    }))}: ${esc(stepTitle || '')}</p>
                    <h2 class="wizard-step-title" tabindex="-1">${esc(stepTitle || '')}</h2>
                    ${this.draftStatusHtml()}
                    <div class="wizard-step-body" data-wizard-step="${esc(step.id || String(this.stepIndex))}">
                        ${stepBodyHtml}
                    </div>
                    <p class="form-error wizard-error" role="alert" hidden></p>
                    <div class="wizard-actions">
                        <button type="button" class="btn btn-ghost" data-wizard-back ${this.stepIndex === 0 ? 'disabled' : ''}>${esc(backLabel)}</button>
                        <div class="wizard-actions-right">
                            <button type="button" class="btn btn-ghost" data-wizard-cancel>${esc(cancelLabel)}</button>
                            <button type="button" class="btn btn-primary" data-wizard-next>${esc(nextLabel)}</button>
                        </div>
                    </div>
                </div>
            </div>`;

        this.bindCommon();
        var body = this.container.querySelector('.wizard-step-body');
        this.decorateSecretFields(body);
        if (body && typeof step.bind === 'function') {
            step.bind(body, this, this.state);
        }
        if (body && typeof step.onEnter === 'function') {
            Promise.resolve(step.onEnter(body, this, this.state)).catch(function (err) {
                this.showError(err && err.message ? err.message : String(err));
            }.bind(this));
        }
        if (typeof this.config.onRender === 'function') {
            this.config.onRender(this.container, this);
        }
        var focusTarget = this.container.querySelector('.wizard-step-title');
        if (focusTarget && typeof focusTarget.focus === 'function') {
            focusTarget.setAttribute('tabindex', '-1');
            focusTarget.focus({ preventScroll: true });
        }
    };

    Wizard.prototype.decorateSecretFields = function (body) {
        if (!body || !this.secretFields || !this.secretFields.size) return;
        var showHint = this.draftRestored || this.secretOmitted;
        if (!showHint) return;
        if (typeof document === 'undefined') return;
        var inputs = body.querySelectorAll('input, textarea');
        var self = this;
        Array.prototype.forEach.call(inputs, function (input) {
            var name = input.getAttribute && input.getAttribute('name');
            if (!name || !self.secretFields.has(name)) return;
            if (body.querySelector('[data-wizard-secret-hint="' + name + '"]')) return;
            var hint = document.createElement('span');
            hint.className = 'form-hint wizard-secret-hint';
            hint.setAttribute('data-wizard-secret-hint', name);
            hint.textContent = t('wizard.secret_enter_again', 'Enter again for security');
            if (typeof input.insertAdjacentElement === 'function') {
                input.insertAdjacentElement('afterend', hint);
            } else if (input.parentNode) {
                input.parentNode.appendChild(hint);
            }
        });
    };

    Wizard.prototype.renderSummaryDiff = function (step) {
        step = step || {};
        var fields = step.fields || this.config.summaryFields || null;
        var initial = step.initial || this.initialState || this.baseline || {};
        var rows = computeDiffRows(initial, this.state, fields, {
            secretFields: step.secretFields || Array.from(this.secretFields || []),
            formatValue: step.formatValue || this.config.formatValue,
            labelFor: step.labelFor || this.config.labelFor
        });
        return '<p class="wizard-desc">' +
            esc(step.description || t('wizard.review_changes', 'Review the changes before applying them.')) +
            '</p>' + renderDiffHtml(rows);
    };

    Wizard.prototype.bindCommon = function () {
        var self = this;
        this.container.querySelector('[data-wizard-back]')?.addEventListener('click', function () {
            if (self.busy || self.stepIndex === 0) return;
            var step = self.steps[self.stepIndex];
            if (typeof step.onLeave === 'function') step.onLeave(self.state, self);
            self.persistOnStepChange();
            self.stepIndex -= 1;
            self.render();
        });
        this.container.querySelector('[data-wizard-next]')?.addEventListener('click', function () { self.next(); });
        this.container.querySelector('[data-wizard-cancel]')?.addEventListener('click', function () { self.cancel(); });
        this.container.querySelectorAll('[data-wizard-jump]').forEach(function (btn) {
            btn.addEventListener('click', function () {
                if (self.busy) return;
                var stepId = btn.getAttribute('data-wizard-jump');
                var target = -1;
                for (var i = 0; i < self.steps.length - 1; i++) {
                    if (self.steps[i] && self.steps[i].id === stepId) { target = i; break; }
                }
                if (target < 0) return;
                var current = self.steps[self.stepIndex];
                if (current && typeof current.onLeave === 'function') current.onLeave(self.state, self);
                self.persistOnStepChange();
                self.stepIndex = target;
                self.render();
            });
        });
        var handleFieldEvent = function (event) {
            var target = event.target;
            var name = target && target.name;
            if (name) self.dirtyFields.add(name);
            self.dirty = true;
            if (name && typeof self.config.onChange === 'function') {
                self.config.onChange(name, target, self.state, self);
            }
            // Step bind handlers run after this bubble listener, so refresh the
            // summary and draft once they have updated the state object.
            queueMicrotask(function () {
                if (self.finished || self.closed) return;
                self.updateSummary();
                if (self.autosaver && !self.discarded) self.autosaver.schedule(self.state);
            });
        };
        var body = this.container.querySelector('.wizard-step-body');
        if (body) {
            body.addEventListener('change', handleFieldEvent);
            body.addEventListener('input', handleFieldEvent);
        }
    };

    Wizard.prototype.updateSummary = function () {
        var box = this.container.querySelector('[data-wizard-summary]');
        if (!box) return;
        var summary = typeof this.config.summary === 'function' ? (this.config.summary(this.state, this.stepIndex) || []) : [];
        box.innerHTML = summary.map(function (item) {
            return `<div class="summary-list-item"><span class="summary-list-label">${esc(item.label)}</span><span class="summary-list-value">${esc(item.value)}</span></div>`;
        }).join('');
    };

    Wizard.prototype.showError = function (message) {
        var el = this.container.querySelector('.wizard-error');
        if (!el) return;
        el.textContent = message || '';
        el.hidden = !message;
    };

    Wizard.prototype.clearInvalidMarks = function () {
        var body = this.container.querySelector('.wizard-step-body');
        if (!body || !body.querySelectorAll) return;
        Array.prototype.forEach.call(body.querySelectorAll('[aria-invalid="true"]'), function (el) {
            el.removeAttribute('aria-invalid');
        });
    };

    Wizard.prototype.requiredMessage = function (field) {
        var label = '';
        try {
            if (field.labels && field.labels.length) label = field.labels[0].textContent || '';
            if (!label && field.getAttribute) {
                label = field.getAttribute('aria-label') || '';
                var id = field.getAttribute('id');
                if (!label && id) {
                    var forLabel = document.querySelector('label[for="' + id + '"]');
                    if (forLabel) label = forLabel.textContent || '';
                }
            }
        } catch (_) { label = ''; }
        label = String(label || '').trim();
        if (label) return t('common.field_required', '{field} is required', { field: label });
        return t('wizard.error_required', 'This field is required.');
    };

    Wizard.prototype.validateRequiredFields = function (body) {
        if (!body || typeof body.querySelectorAll !== 'function') return null;
        var fields = body.querySelectorAll('[required]');
        for (var i = 0; i < fields.length; i++) {
            var field = fields[i];
            if (!isElementVisible(field)) continue;
            var type = String(field.type || '').toLowerCase();
            var invalid = false;
            if (type === 'checkbox' || type === 'radio') {
                invalid = !field.checked;
            } else if (type !== 'file') {
                invalid = !String(field.value || '').trim();
            }
            if (invalid) {
                field.setAttribute('aria-invalid', 'true');
                if (typeof field.focus === 'function') field.focus();
                return this.requiredMessage(field);
            }
        }
        return null;
    };

    Wizard.prototype.next = async function () {
        if (this.busy) return;
        var step = this.steps[this.stepIndex];
        if (!step) return;
        this.showError('');
        this.clearInvalidMarks();
        var body = this.container.querySelector('.wizard-step-body');
        try {
            if (typeof step.collect === 'function') {
                step.collect(body, this.state, this);
            }
            var err = null;
            if (typeof step.validate === 'function') {
                err = await step.validate(this.state, this);
            }
            if (!err && typeof this.config.validateStep === 'function') {
                err = await this.config.validateStep(step.id || this.stepIndex, this.state, this);
            }
            if (!err && typeof this.config.validate === 'function') {
                err = await this.config.validate(this.state, this, step);
            }
            if (!err) err = this.validateRequiredFields(body);
            if (err) {
                this.showError(typeof err === 'string' ? err : (err.message || String(err)));
                return;
            }
        } catch (err) {
            this.showError(err && err.message ? err.message : String(err));
            return;
        }
        if (this.stepIndex < this.steps.length - 1) {
            if (typeof step.onLeave === 'function') step.onLeave(this.state, this);
            this.persistOnStepChange();
            this.stepIndex += 1;
            this.render();
            return;
        }
        if (typeof this.config.apply !== 'function') return;
        this.busy = true;
        var btn = this.container.querySelector('[data-wizard-next]');
        if (btn) {
            btn.disabled = true;
            btn.setAttribute('aria-busy', 'true');
        }
        try {
            var outcome = await this.runApply();
            if (outcome && outcome.cancelled) {
                if (btn) {
                    btn.disabled = false;
                    btn.removeAttribute('aria-busy');
                }
                return;
            }
            this.result = (outcome && outcome.result) || {};
            this.finished = true;
            if (this.autosaver) {
                try { await this.autosaver.discard(); } catch (_) { /* delete is best effort */ }
            }
            if (typeof this.config.onApplied === 'function') {
                this.config.onApplied(this.result, this.state, this);
            }
            this.renderDone();
        } catch (err) {
            this.showError(err && err.message ? err.message : String(err));
            if (btn) {
                btn.disabled = false;
                btn.removeAttribute('aria-busy');
            }
        } finally {
            this.busy = false;
        }
    };

    Wizard.prototype.requiresReauth = function () {
        var c = this.config;
        if (typeof c.critical === 'function') {
            try { return !!c.critical(this.state, this); } catch (_) { return false; }
        }
        return c.critical === true;
    };

    Wizard.prototype.runApply = async function () {
        var prompts = 0;
        for (;;) {
            try {
                if (this.requiresReauth() && !isSessionElevated() && prompts < 2) {
                    prompts += 1;
                    var allowed = await this.promptReauth();
                    if (!allowed) return { cancelled: true };
                }
                var result = await this.config.apply(this.state, this);
                if (this.wizardId && this.config.complete !== false) {
                    var completion = await completeDeploymentWizard(this.wizardId, this.config.fetchImpl);
                    return { result: result || {}, completion: completion || null };
                }
                return { result: result || {} };
            } catch (err) {
                if (isReauthError(err) && prompts < 2) {
                    prompts += 1;
                    clearSessionElevation();
                    var ok = await this.promptReauth();
                    if (!ok) return { cancelled: true };
                    continue;
                }
                if (isReauthError(err)) {
                    throw new Error(t('wizard.reauth_required', 'Re-authentication is required for this change.'));
                }
                throw err;
            }
        }
    };

    Wizard.prototype.promptReauth = function () {
        if (this.reauthPromise) return this.reauthPromise;
        var host = this.container;
        if (!host || typeof host.querySelector !== 'function' || typeof document === 'undefined') {
            return Promise.resolve(false);
        }
        var self = this;
        var promptId = 'wizard-reauth-' + (++modalSeq);
        var wizardRoot = host.querySelector('.wizard');
        var wrap = document.createElement('div');
        wrap.className = 'wizard-reauth';
        wrap.setAttribute('role', 'group');
        wrap.setAttribute('aria-labelledby', promptId + '-title');
        wrap.innerHTML = `
            <h3 class="wizard-heading" id="${promptId}-title">${esc(t('wizard.reauth_title', 'Confirm your identity'))}</h3>
            <p class="wizard-desc">${esc(t('wizard.reauth_description', 'Enter your password or authenticator code to apply critical changes.'))}</p>
            <div class="wizard-fields">
                <div class="form-group">
                    <label class="form-label" for="${promptId}-password">${esc(t('wizard.reauth_password', 'Password'))}</label>
                    <input class="form-input" id="${promptId}-password" name="reauth_password" type="password" autocomplete="current-password">
                </div>
                <div class="form-group">
                    <label class="form-label" for="${promptId}-code">${esc(t('wizard.reauth_code', 'Authenticator or recovery code'))}</label>
                    <input class="form-input" id="${promptId}-code" name="reauth_code" type="text" inputmode="numeric" autocomplete="one-time-code">
                </div>
            </div>
            <p class="form-error wizard-error" data-reauth-error role="alert" hidden></p>
            <div class="wizard-actions">
                <button type="button" class="btn btn-ghost" data-reauth-cancel>${esc(t('wizard.reauth_cancel', t('wizard.cancel', 'Cancel')))}</button>
                <button type="button" class="btn btn-primary" data-reauth-submit>${esc(t('wizard.reauth_submit', 'Confirm and apply'))}</button>
            </div>`;
        if (wizardRoot) wizardRoot.hidden = true;
        host.appendChild(wrap);
        var passwordInput = wrap.querySelector('[name="reauth_password"]');
        var codeInput = wrap.querySelector('[name="reauth_code"]');
        var errorEl = wrap.querySelector('[data-reauth-error]');
        var submitBtn = wrap.querySelector('[data-reauth-submit]');
        var cancelBtn = wrap.querySelector('[data-reauth-cancel]');
        var settled = false;
        var resolveFn = null;
        var promise = new Promise(function (resolve) { resolveFn = resolve; });
        var showReauthError = function (message) {
            if (!errorEl) return;
            errorEl.textContent = message || '';
            errorEl.hidden = !message;
        };
        var finish = function (ok) {
            if (settled) return;
            settled = true;
            self.reauthPromise = null;
            self.reauthCancel = null;
            wrap.remove();
            if (wizardRoot) wizardRoot.hidden = false;
            if (resolveFn) resolveFn(!!ok);
        };
        var submit = async function () {
            var password = passwordInput ? passwordInput.value : '';
            var code = codeInput ? String(codeInput.value || '').trim() : '';
            if (!password && !code) {
                showReauthError(t('wizard.error_required', 'This field is required.'));
                if (passwordInput) passwordInput.focus();
                return;
            }
            showReauthError('');
            if (submitBtn) {
                submitBtn.disabled = true;
                submitBtn.setAttribute('aria-busy', 'true');
            }
            try {
                var data = await postReauth({ password: password, code: code }, self.config.fetchImpl);
                markSessionElevated(data);
                if (submitBtn) {
                    submitBtn.disabled = false;
                    submitBtn.removeAttribute('aria-busy');
                }
                finish(true);
            } catch (err) {
                if (submitBtn) {
                    submitBtn.disabled = false;
                    submitBtn.removeAttribute('aria-busy');
                }
                var message;
                if (err && err.status === 429) {
                    message = t('wizard.reauth_rate_limited', 'Too many attempts. Try again later.');
                } else {
                    message = t('wizard.reauth_failed', 'Re-authentication failed.');
                    if (err && err.message) message += ' ' + err.message;
                }
                showReauthError(message);
                if (passwordInput) {
                    passwordInput.value = '';
                    passwordInput.focus();
                }
            }
        };
        this.reauthCancel = function () { finish(false); };
        this.reauthPromise = promise;
        if (submitBtn) submitBtn.addEventListener('click', submit);
        if (cancelBtn) cancelBtn.addEventListener('click', function () { finish(false); });
        wrap.addEventListener('keydown', function (event) {
            if (event.key === 'Enter') {
                event.preventDefault();
                submit();
            }
        });
        if (passwordInput && typeof passwordInput.focus === 'function') passwordInput.focus();
        return promise;
    };

    Wizard.prototype.handleEscape = function () {
        if (this.reauthCancel) {
            this.reauthCancel();
            return;
        }
        if (this.busy) return;
        if (typeof this._requestClose === 'function') this._requestClose('escape');
        else this.close('escape');
    };

    Wizard.prototype.close = function (reason) {
        if (this.closed) return;
        if (this.reauthCancel) this.reauthCancel();
        this.closed = true;
        if (this.autosaver && !this.finished && !this.discarded) {
            try {
                if (this.dirty || this.autosaver.hasPending()) this.autosaver.saveNow(this.state);
            } catch (_) { /* close must never be blocked by autosave */ }
        }
        if (typeof this.config.onClose === 'function') {
            this.config.onClose(this, reason);
        } else if (this.container && this.container._wizardOverlay && this.container._wizardOverlay.parentNode) {
            this.container._wizardOverlay.parentNode.removeChild(this.container._wizardOverlay);
        }
    };

    Wizard.prototype.cancel = function () {
        if (this.busy && !this.reauthCancel) return;
        if (this.reauthCancel) this.reauthCancel();
        this.discarded = true;
        var self = this;
        var cleanup = function () {
            if (typeof self.config.onCancel === 'function') {
                try { self.config.onCancel(self); } catch (_) { /* ignore */ }
            }
            if (!self.closed) self.close('cancel');
        };
        if (this.autosaver) {
            this.autosaver.discard().then(cleanup, cleanup);
        } else {
            cleanup();
        }
    };

    Wizard.prototype.renderDone = function () {
        var c = this.config;
        var result = this.result || {};
        var title = result.doneTitle || c.doneTitle || t('wizard.done_title', 'Done');
        var text = result.doneText || c.doneText || t('wizard.done_text', 'Settings applied.');
        var summary = typeof c.summary === 'function' ? (c.summary(this.state, this.steps.length) || []) : [];
        var actions = typeof c.doneActions === 'function'
            ? (c.doneActions(result, this.state, this) || [])
            : (result.actions || []);
        var self = this;
        this.container.innerHTML = `
            <div class="wizard">
                <div class="wizard-main wizard-content wizard-done">
                    <h2 class="wizard-done-title">${esc(title)}</h2>
                    <p class="wizard-done-text">${esc(text)}</p>
                    <div class="wizard-done-body">${result.html || ''}</div>
                    <div class="summary-list">
                        ${summary.map(function (item) {
                            return `<div class="summary-list-item"><span class="summary-list-label">${esc(item.label)}</span><span class="summary-list-value">${esc(item.value)}</span></div>`;
                        }).join('')}
                    </div>
                    <div class="wizard-done-actions">
                        ${actions.map(function (a, i) {
                            return a.href
                                ? `<a class="btn ${a.primary ? 'btn-primary' : 'btn-secondary'}" href="${esc(a.href)}">${esc(a.label)}</a>`
                                : `<button type="button" class="btn ${a.primary ? 'btn-primary' : 'btn-secondary'}" data-wizard-done-action="${i}">${esc(a.label)}</button>`;
                        }).join('')}
                    </div>
                </div>
            </div>`;
        this.container.querySelectorAll('[data-wizard-done-action]').forEach(function (btn) {
            btn.addEventListener('click', function () {
                var action = actions[Number(btn.getAttribute('data-wizard-done-action'))];
                if (action && typeof action.onClick === 'function') action.onClick(self);
                else self.close('done');
            });
        });
        if (typeof c.onDoneRender === 'function') c.onDoneRender(this.container, this);
    };

    function create(container, config) {
        return new Wizard(container, config);
    }

    function openModal(options) {
        var opts = options || {};
        var doc = document;
        var previousActive = doc.activeElement;
        var overlay = doc.createElement('div');
        overlay.className = 'modal-overlay wizard-overlay';
        overlay.hidden = true;
        overlay.setAttribute('role', 'dialog');
        overlay.setAttribute('aria-modal', 'true');
        var titleId = 'wizard-modal-title-' + (++modalSeq);
        overlay.setAttribute('aria-labelledby', titleId);
        var title = typeof opts.title === 'function' ? opts.title() : opts.title;
        overlay.innerHTML = `
            <div class="modal wizard-modal" role="document">
                <div class="modal-header">
                    <h2 class="modal-title" id="${titleId}">${esc(title || '')}</h2>
                    <button type="button" class="modal-close" data-wizard-close aria-label="${esc(t('wizard.close', t('common.close', 'Close')))}">
                        <span class="material-icons" aria-hidden="true">close</span>
                    </button>
                </div>
                <div class="modal-body"><div data-wizard-host></div></div>
            </div>`;
        doc.body.appendChild(overlay);
        overlay.hidden = false;
        overlay.classList.add('open');

        var dialog = overlay.querySelector('.wizard-modal');
        var host = overlay.querySelector('[data-wizard-host]');
        var closing = false;
        var removed = false;
        var wizard = null;
        var handle = {
            overlay: overlay,
            host: host,
            wizard: null,
            close: function () { if (wizard) wizard.close('api'); },
            cancel: function () { if (wizard) wizard.cancel(); },
            requestClose: null
        };

        function removeModal() {
            if (removed) return;
            removed = true;
            doc.removeEventListener('keydown', onKeyDown, true);
            var stackIndex = openStack.indexOf(handle);
            if (stackIndex >= 0) openStack.splice(stackIndex, 1);
            overlay.hidden = true;
            overlay.classList.remove('open');
            if (overlay.parentNode) overlay.parentNode.removeChild(overlay);
            if (previousActive && typeof previousActive.focus === 'function') {
                try {
                    if (doc.contains(previousActive)) previousActive.focus({ preventScroll: true });
                } catch (_) { /* ignore */ }
            }
        }

        function requestClose(reason) {
            if (closing || removed) return;
            if (wizard && wizard.busy && !wizard.reauthCancel) return;
            closing = true;
            if (wizard && wizard.reauthCancel) wizard.reauthCancel();
            var finalize = function () {
                if (wizard) wizard.close(reason);
                else removeModal();
            };
            if (typeof opts.onBeforeClose === 'function' && wizard) {
                Promise.resolve()
                    .then(function () { return opts.onBeforeClose(handle, reason); })
                    .then(function (allow) {
                        if (allow === false) {
                            closing = false;
                            return;
                        }
                        finalize();
                    })
                    .catch(function () {
                        closing = false;
                    });
                return;
            }
            finalize();
        }
        handle.requestClose = requestClose;

        function onKeyDown(event) {
            if (openStack[openStack.length - 1] !== handle) return;
            if (event.key === 'Escape') {
                event.preventDefault();
                event.stopPropagation();
                if (wizard) wizard.handleEscape();
                else requestClose('escape');
                return;
            }
            if (event.key === 'Tab' && dialog) {
                trapTab(event, dialog);
            }
        }
        doc.addEventListener('keydown', onKeyDown, true);
        openStack.push(handle);

        var selectionWindow = doc.defaultView || (typeof window !== 'undefined' ? window : rootWindow);
        var guard = createBackdropGuard({
            onClose: function () { requestClose('backdrop'); },
            hasSelectionInside: function () {
                if (typeof selectionWindow.getSelection !== 'function') return false;
                return hasActiveSelectionInside(dialog);
            }
        });
        overlay.addEventListener('pointerdown', function (event) {
            guard.pointerDown({
                targetIsBackdrop: event.target === overlay,
                button: event.button,
                clientX: event.clientX,
                clientY: event.clientY
            });
        });
        overlay.addEventListener('pointerup', function (event) {
            guard.pointerUp({
                targetIsBackdrop: event.target === overlay,
                clientX: event.clientX,
                clientY: event.clientY
            });
        });
        overlay.addEventListener('pointercancel', function () { guard.cancel(); });
        overlay.addEventListener('click', function (event) {
            guard.click({
                targetIsBackdrop: event.target === overlay,
                clientX: event.clientX,
                clientY: event.clientY
            });
        });
        overlay.querySelector('[data-wizard-close]')?.addEventListener('click', function () {
            requestClose('close');
        });

        var config = Object.assign({}, opts, {
            onClose: function (instance, reason) {
                if (typeof opts.onClose === 'function') {
                    try { opts.onClose(instance, reason); } catch (_) { /* ignore */ }
                }
                removeModal();
            }
        });
        if (host) host._wizardOverlay = overlay;
        wizard = create(host, config);
        wizard._requestClose = requestClose;
        handle.wizard = wizard;

        var focusTarget = host && host.querySelector ? host.querySelector('.wizard-step-title, input, select, textarea, .btn-primary') : null;
        if (focusTarget && typeof focusTarget.focus === 'function') {
            try { focusTarget.focus({ preventScroll: true }); } catch (_) { /* ignore */ }
        }
        return handle;
    }

    var api = {
        create: create,
        openModal: openModal,
        esc: esc,
        t: t,
        request: request,
        postReauth: postReauth,
        evaluateBackdropClose: evaluateBackdropClose,
        createBackdropGuard: createBackdropGuard,
        createDraftAutosaver: createDraftAutosaver,
        computeDiffRows: computeDiffRows,
        renderDiffHtml: renderDiffHtml,
        createSummaryStep: createSummaryStep,
        hasActiveSelectionInside: hasActiveSelectionInside,
        draftStorageKey: draftStorageKey,
        isSessionElevated: isSessionElevated,
        clearSessionElevation: clearSessionElevation
    };

    if (typeof window !== 'undefined') window.BetterDeskWizard = api;
    if (typeof module !== 'undefined' && module.exports) module.exports = api;
})();
