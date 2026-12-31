/* BetterDesk Go console — Deployment Center hub.
 *
 * Renders the wizard grid from GET /api/panel/deployment/state and opens each
 * wizard through the shared wizard shell (window.BetterDeskWizard). Deep links
 * (`/deployment?wizard=<id>`) open the matching modal after the state loads.
 * Later wizard phases register their own modal factories via
 * window.BetterDeskDeployment.registerWizard(id, opener).
 */
(function () {
    'use strict';

    var rootWindow = typeof window !== 'undefined' ? window : {};

    function wizardApi() {
        if (rootWindow.BetterDeskWizard) return rootWindow.BetterDeskWizard;
        if (typeof globalThis !== 'undefined' && globalThis.BetterDeskWizard) return globalThis.BetterDeskWizard;
        return null;
    }

    function translate(key, fallback) {
        var api = wizardApi();
        if (api && typeof api.t === 'function') {
            var value = api.t(key, fallback);
            if (value) return value;
        }
        return fallback || key;
    }

    function esc(value) {
        var api = wizardApi();
        if (api && typeof api.esc === 'function') return api.esc(value);
        return String(value == null ? '' : value)
            .replace(/&/g, '&amp;')
            .replace(/</g, '&lt;')
            .replace(/>/g, '&gt;')
            .replace(/"/g, '&quot;')
            .replace(/'/g, '&#39;');
    }

    /* ── Pure helpers (exported for Node tests) ─────────────────────────── */

    function parseWizardQuery(search) {
        var raw = String(search || '');
        if (raw.charAt(0) === '?') raw = raw.slice(1);
        if (!raw) return '';
        try {
            if (typeof URLSearchParams === 'function') {
                return String(new URLSearchParams(raw).get('wizard') || '').trim();
            }
        } catch (_) { /* fall back to manual parsing */ }
        var match = /(?:^|&)wizard=([^&]*)/.exec(raw);
        if (!match) return '';
        try {
            return decodeURIComponent(match[1].replace(/\+/g, ' ')).trim();
        } catch (_) {
            return match[1].trim();
        }
    }

    function wizardStatus(wizard) {
        if (!wizard || typeof wizard !== 'object') return 'not_started';
        if (wizard.status === 'completed' || wizard.completed === true) return 'completed';
        if (wizard.status === 'draft') return 'draft';
        if (wizard.draft && typeof wizard.draft === 'object' && Object.keys(wizard.draft).length > 0) return 'draft';
        return 'not_started';
    }

    function statusBadgeKey(status) {
        if (status === 'completed') return 'deployment.status_done';
        if (status === 'draft') return 'deployment.status_draft';
        return 'deployment.status_not_configured';
    }

    function statusBadgeFallback(status) {
        if (status === 'completed') return 'Done';
        if (status === 'draft') return 'Draft';
        return 'Not configured';
    }

    function groupWizards(wizards) {
        var groups = { toConfigure: [], completed: [], drafts: [] };
        (Array.isArray(wizards) ? wizards : []).forEach(function (wizard) {
            if (!wizard || typeof wizard !== 'object' || !wizard.id) return;
            var status = wizardStatus(wizard);
            if (status === 'completed') groups.completed.push(wizard);
            else if (status === 'draft') groups.drafts.push(wizard);
            else groups.toConfigure.push(wizard);
        });
        return groups;
    }

    function findWizard(wizards, id) {
        var wanted = String(id || '').trim();
        if (!wanted || !Array.isArray(wizards)) return null;
        for (var i = 0; i < wizards.length; i++) {
            if (wizards[i] && wizards[i].id === wanted) return wizards[i];
        }
        return null;
    }

    function humanizeId(id) {
        var text = String(id || '').replace(/[-_]+/g, ' ').trim();
        if (!text) return 'Wizard';
        return text.charAt(0).toUpperCase() + text.slice(1);
    }

    function navPageMeta(navPages, path) {
        var wanted = String(path || '').trim();
        if (!wanted || !Array.isArray(navPages)) return null;
        for (var i = 0; i < navPages.length; i++) {
            if (navPages[i] && navPages[i].path === wanted) return navPages[i];
        }
        return null;
    }

    function navPageLabel(navPages, path) {
        var meta = navPageMeta(navPages, path);
        if (!meta) return String(path || '');
        var fallback = typeof meta.fallback === 'string' && meta.fallback ? meta.fallback : String(path || '');
        var key = typeof meta.label_key === 'string' ? meta.label_key : '';
        return key ? translate(key, fallback) : fallback;
    }

    function nextHiddenPages(hiddenPages, path, hide) {
        var current = [];
        (Array.isArray(hiddenPages) ? hiddenPages : []).forEach(function (page) {
            if (typeof page === 'string' && page && current.indexOf(page) === -1) current.push(page);
        });
        var target = String(path || '').trim();
        if (!target) return current;
        var index = current.indexOf(target);
        if (hide && index === -1) current.push(target);
        if (!hide && index !== -1) current.splice(index, 1);
        current.sort();
        return current;
    }

    function unconfiguredSuggestions(navPages, hiddenPages) {
        var hidden = {};
        (Array.isArray(hiddenPages) ? hiddenPages : []).forEach(function (page) { hidden[page] = true; });
        return (Array.isArray(navPages) ? navPages : []).filter(function (page) {
            return page && typeof page.path === 'string' && page.configured === false && !hidden[page.path];
        });
    }

    function wizardTitle(wizard) {
        var fallback = humanizeId(wizard && wizard.id);
        return translate((wizard && wizard.title_key) || '', fallback);
    }

    function wizardDescription(wizard) {
        var key = (wizard && wizard.description_key) || '';
        return translate(key, key || '');
    }

    function statusLabel(status) {
        return translate(statusBadgeKey(status), statusBadgeFallback(status));
    }

    function statusBadgeHtml(status) {
        return '<span class="badge deployment-badge deployment-badge--' + esc(status) + '">' +
            esc(statusLabel(status)) + '</span>';
    }

    function renderBox(wizard) {
        var id = String(wizard.id || '');
        var status = wizardStatus(wizard);
        var pageLink = typeof wizard.page_link === 'string' ? wizard.page_link.trim() : '';
        var hasDraft = status === 'draft';
        var icon = typeof wizard.icon === 'string' && wizard.icon ? wizard.icon : 'extension';
        var html = '<article class="deployment-box deployment-box--' + esc(status) +
            '" data-wizard-id="' + esc(id) + '" data-wizard-status="' + esc(status) + '">';
        html += '<div class="deployment-box-head">' +
            '<span class="deployment-box-icon" aria-hidden="true"><span class="material-icons">' + esc(icon) + '</span></span>' +
            '<div class="deployment-box-heading">' +
            '<h3 class="deployment-box-title">' + esc(wizardTitle(wizard)) + '</h3>' +
            statusBadgeHtml(status) +
            '</div>' +
            '</div>';
        html += '<p class="deployment-box-desc">' + esc(wizardDescription(wizard)) + '</p>';
        if (hasDraft) {
            html += '<p class="deployment-box-draft"><span class="material-icons" aria-hidden="true">edit_note</span>' +
                '<span>' + esc(translate('deployment.continue_draft', 'Continue draft')) + '</span></p>';
        }
        if (wizard.snoozed && status !== 'completed') {
            html += '<p class="deployment-box-snoozed"><span class="material-icons" aria-hidden="true">schedule</span>' +
                '<span>' + esc(translate('deployment.first_start.snoozed', 'Skipped for now')) + '</span></p>';
        }
        html += '<div class="deployment-box-actions">' +
            '<button type="button" class="btn btn-primary btn-sm" data-deployment-action="open-wizard" data-wizard-id="' +
            esc(id) + '">' + esc(translate('deployment.open_wizard', 'Open wizard')) + '</button>';
        if (pageLink) {
            html += '<a class="btn btn-ghost btn-sm" data-deployment-action="go-to-tab" href="' + esc(pageLink) + '">' +
                esc(translate('deployment.go_to_tab', 'Go to tab')) + '</a>';
        }
        html += '</div></article>';
        return html;
    }

    function renderSection(key, titleKey, fallback, items, emptyKey, emptyFallback) {
        var html = '<section class="deployment-section" data-deployment-section="' + esc(key) +
            '" aria-labelledby="deployment-section-' + esc(key) + '">' +
            '<h2 class="deployment-section-title" id="deployment-section-' + esc(key) + '">' +
            esc(translate(titleKey, fallback)) + '</h2>';
        if (!items || !items.length) {
            html += '<p class="form-hint deployment-empty">' + esc(translate(emptyKey, emptyFallback)) + '</p>';
        } else {
            html += '<div class="deployment-grid">' + items.map(renderBox).join('') + '</div>';
        }
        return html + '</section>';
    }

    function renderHiddenTabs(hiddenPages, navPages) {
        var pages = Array.isArray(hiddenPages) ? hiddenPages : [];
        var suggestions = unconfiguredSuggestions(navPages, pages);
        var html = '<section class="deployment-section" data-deployment-section="hidden_tabs" ' +
            'aria-labelledby="deployment-section-hidden-tabs">' +
            '<h2 class="deployment-section-title" id="deployment-section-hidden-tabs">' +
            esc(translate('deployment.sections.hidden_tabs', 'Hidden tabs')) + '</h2>';
        if (!pages.length) {
            html += '<p class="form-hint deployment-empty">' +
                esc(translate('deployment.hidden_tabs_empty', 'No hidden tabs.')) + '</p>';
        } else {
            html += '<ul class="deployment-hidden-list">' + pages.map(function (page) {
                return '<li class="deployment-hidden-item" data-hidden-page="' + esc(String(page)) + '">' +
                    '<span class="deployment-hidden-label">' + esc(navPageLabel(navPages, page)) + '</span>' +
                    '<code>' + esc(String(page)) + '</code>' +
                    '<button type="button" class="btn btn-secondary btn-sm" data-deployment-action="show-tab" data-page="' +
                    esc(String(page)) + '">' + esc(translate('deployment.hidden_tabs_show', 'Show again')) + '</button>' +
                    '</li>';
            }).join('') + '</ul>';
        }
        if (suggestions.length) {
            html += '<div class="deployment-suggestions" data-deployment-suggestions>' +
                '<h3 class="deployment-subsection-title">' +
                esc(translate('deployment.suggestions_title', 'Not configured pages')) + '</h3>' +
                '<p class="form-hint">' +
                esc(translate('deployment.suggestions_hint', 'These pages have no saved configuration yet. Hide any you do not use; you can restore them here at any time.')) +
                '</p><ul class="deployment-hidden-list">' + suggestions.map(function (page) {
                    return '<li class="deployment-hidden-item" data-suggestion-page="' + esc(page.path) + '">' +
                        '<span class="deployment-hidden-label">' + esc(navPageLabel(navPages, page.path)) + '</span>' +
                        '<code>' + esc(page.path) + '</code>' +
                        '<button type="button" class="btn btn-ghost btn-sm" data-deployment-action="hide-tab" data-page="' +
                        esc(page.path) + '">' + esc(translate('deployment.hidden_tabs_hide', 'Hide tab')) + '</button>' +
                        '</li>';
                }).join('') + '</ul></div>';
        }
        return html + '</section>';
    }

    /* ── Browser wiring ─────────────────────────────────────────────────── */

    var registeredOpeners = {};
    var liveOpenWizard = null;
    var liveReload = null;

    function init() {
        if (typeof document === 'undefined') return;
        var page = document.getElementById('deployment-page');
        if (!page) return;
        var stateHost = document.getElementById('deployment-state');
        var noticeEl = document.getElementById('deployment-notice');
        if (!stateHost) return;
        var stateUrl = page.getAttribute('data-state-url') || '/api/panel/deployment/state';

        var state = { wizards: [], hidden_pages: [], nav_pages: [], notices: [] };

        function showNotice(message, kind) {
            if (!noticeEl) return;
            noticeEl.textContent = message || '';
            noticeEl.hidden = !message;
            if (noticeEl.classList) noticeEl.classList.toggle('is-error', kind === 'error');
        }

        function fetchState() {
            var api = wizardApi();
            if (api && typeof api.request === 'function') {
                return api.request(stateUrl, { method: 'GET' });
            }
            return fetch(stateUrl, {
                method: 'GET',
                credentials: 'same-origin',
                headers: { 'Accept': 'application/json' }
            }).then(function (response) {
                return response.text().then(function (raw) {
                    var payload = null;
                    try { payload = raw ? JSON.parse(raw) : null; } catch (_) { payload = null; }
                    if (!response.ok) {
                        throw new Error((payload && (payload.error || payload.message)) || ('HTTP ' + response.status));
                    }
                    if (payload && payload.success === true && payload.data !== undefined) return payload.data;
                    return payload || {};
                });
            });
        }

        function normalizeState(data) {
            data = data && typeof data === 'object' ? data : {};
            return {
                wizards: Array.isArray(data.wizards) ? data.wizards : [],
                hidden_pages: Array.isArray(data.hidden_pages) ? data.hidden_pages : [],
                nav_pages: Array.isArray(data.nav_pages) ? data.nav_pages : [],
                notices: Array.isArray(data.notices) ? data.notices : []
            };
        }

        function requestJson(url, options) {
            var api = wizardApi();
            if (api && typeof api.request === 'function') {
                return api.request(url, options);
            }
            var method = String((options && options.method) || 'GET').toUpperCase();
            var headers = { 'Accept': 'application/json' };
            if (options && options.body !== undefined) headers['Content-Type'] = 'application/json';
            if (method !== 'GET' && method !== 'HEAD') {
                var token = rootWindow.BetterDesk && rootWindow.BetterDesk.csrfToken;
                if (token) headers['X-CSRF-Token'] = token;
            }
            return fetch(url, {
                method: method,
                credentials: 'same-origin',
                headers: headers,
                body: options && options.body !== undefined ? JSON.stringify(options.body) : undefined
            }).then(function (response) {
                return response.text().then(function (raw) {
                    var payload = null;
                    try { payload = raw ? JSON.parse(raw) : null; } catch (_) { payload = null; }
                    if (!response.ok) {
                        throw new Error((payload && (payload.error || payload.message)) || ('HTTP ' + response.status));
                    }
                    if (payload && payload.success === true && payload.data !== undefined) return payload.data;
                    return payload || {};
                });
            });
        }

        function setHiddenPages(path, hide) {
            var next = nextHiddenPages(state.hidden_pages, path, hide);
            var current = (Array.isArray(state.hidden_pages) ? state.hidden_pages.slice() : []).sort();
            if (next.join('\n') === current.join('\n')) return Promise.resolve(null);
            showNotice('');
            return requestJson('/api/panel/nav/prefs', {
                method: 'PUT',
                body: { hidden_pages: next }
            }).then(function (data) {
                var saved = data && Array.isArray(data.hidden_pages) ? data.hidden_pages : next;
                state.hidden_pages = saved;
                state.nav_pages = (state.nav_pages || []).map(function (page) {
                    if (!page || typeof page !== 'object') return page;
                    var copy = {};
                    for (var key in page) {
                        if (Object.prototype.hasOwnProperty.call(page, key)) copy[key] = page[key];
                    }
                    if (copy.path) copy.hidden = saved.indexOf(copy.path) !== -1;
                    return copy;
                });
                render();
                if (typeof rootWindow.location.reload === 'function') rootWindow.location.reload();
                return saved;
            }).catch(function () {
                showNotice(translate('deployment.nav_prefs_failed', 'Could not update hidden tabs.'), 'error');
                return null;
            });
        }

        function render() {
            var groups = groupWizards(state.wizards);
            var html = '';
            html += renderSection(
                'to_configure',
                'deployment.sections.to_configure', 'To configure',
                groups.toConfigure,
                'deployment.empty_section', 'No wizards available.'
            );
            if (groups.completed.length) {
                html += renderSection(
                    'completed',
                    'deployment.sections.completed', 'Completed',
                    groups.completed,
                    'deployment.empty_section', 'No wizards available.'
                );
            }
            if (groups.drafts.length) {
                html += renderSection(
                    'drafts',
                    'deployment.sections.drafts', 'Drafts',
                    groups.drafts,
                    'deployment.empty_section', 'No wizards available.'
                );
            }
            html += renderHiddenTabs(state.hidden_pages, state.nav_pages);
            stateHost.innerHTML = html;
            stateHost.setAttribute('aria-busy', 'false');
        }

        function renderLoadError() {
            stateHost.innerHTML = '<div class="deployment-load-error" data-deployment-error>' +
                '<p class="form-error">' + esc(translate('deployment.load_failed', 'Could not load the Deployment Center state.')) + '</p>' +
                '<button type="button" class="btn btn-secondary btn-sm" data-deployment-action="retry">' +
                esc(translate('deployment.retry', 'Retry')) + '</button>' +
                '</div>';
            stateHost.setAttribute('aria-busy', 'false');
        }

        function defaultOpener(wizard) {
            var api = wizardApi();
            if (!api || typeof api.openModal !== 'function') {
                throw new Error(translate('deployment.load_failed', 'Could not load the Deployment Center state.'));
            }
            var title = wizardTitle(wizard);
            var status = wizardStatus(wizard);
            var pageLink = typeof wizard.page_link === 'string' ? wizard.page_link.trim() : '';
            api.openModal({
                title: title,
                autosave: false,
                complete: false,
                critical: false,
                applyLabel: translate('deployment.go_to_tab', 'Go to tab'),
                steps: [{
                    id: 'overview',
                    title: translate('deployment.overview_step', 'Overview'),
                    render: function () {
                        var html = '<p class="wizard-desc">' + esc(wizardDescription(wizard)) + '</p>';
                        html += '<p class="deployment-modal-status">' + statusBadgeHtml(status);
                        if (status === 'draft') {
                            html += ' <span class="deployment-draft-flag">' +
                                '<span class="material-icons" aria-hidden="true">edit_note</span>' +
                                '<span>' + esc(translate('deployment.continue_draft', 'Continue draft')) + '</span></span>';
                        }
                        html += '</p>';
                        return html;
                    }
                }],
                apply: function () {
                    if (pageLink) rootWindow.location.assign(pageLink);
                    return {
                        doneTitle: title,
                        doneText: translate('deployment.opening_tab', 'Opening settings tab…')
                    };
                }
            });
        }

        function openWizard(id) {
            var wizard = findWizard(state.wizards, id);
            if (!wizard) {
                showNotice(translate('deployment.wizard_not_found', 'Unknown wizard.'));
                return false;
            }
            showNotice('');
            var opener = registeredOpeners[wizard.id] || defaultOpener;
            try {
                opener(wizard);
            } catch (err) {
                showNotice(String(err && err.message ? err.message : err), 'error');
                return false;
            }
            return true;
        }

        function applyDeepLink() {
            var id = parseWizardQuery(rootWindow.location ? rootWindow.location.search : '');
            if (!id) return false;
            return openWizard(id);
        }

        function loadState(options) {
            options = options || {};
            stateHost.setAttribute('aria-busy', 'true');
            showNotice('');
            return fetchState().then(function (data) {
                state = normalizeState(data);
                render();
                if (options.deepLink !== false) applyDeepLink();
                return state;
            }).catch(function () {
                renderLoadError();
                return null;
            });
        }

        stateHost.addEventListener('click', function (event) {
            var target = event.target;
            if (!target || typeof target.closest !== 'function') return;
            var actionEl = target.closest('[data-deployment-action]');
            if (actionEl) {
                var action = actionEl.getAttribute('data-deployment-action');
                if (action === 'open-wizard') {
                    event.preventDefault();
                    openWizard(actionEl.getAttribute('data-wizard-id'));
                } else if (action === 'retry') {
                    event.preventDefault();
                    loadState({ deepLink: true });
                } else if (action === 'show-tab' || action === 'hide-tab') {
                    event.preventDefault();
                    setHiddenPages(actionEl.getAttribute('data-page'), action === 'hide-tab');
                }
                return;
            }
            if (target.closest('a, button')) return;
            var box = target.closest('.deployment-box');
            if (!box) return;
            if (typeof rootWindow.getSelection === 'function') {
                var selection = rootWindow.getSelection();
                if (selection && !selection.isCollapsed) return;
            }
            openWizard(box.getAttribute('data-wizard-id'));
        });

        liveOpenWizard = openWizard;
        liveReload = function () {
            return loadState({ deepLink: true });
        };

        loadState({ deepLink: true });
    }

    var exported = {
        parseWizardQuery: parseWizardQuery,
        wizardStatus: wizardStatus,
        statusBadgeKey: statusBadgeKey,
        statusBadgeFallback: statusBadgeFallback,
        groupWizards: groupWizards,
        findWizard: findWizard,
        nextHiddenPages: nextHiddenPages,
        unconfiguredSuggestions: unconfiguredSuggestions,
        navPageLabel: navPageLabel,
        renderHiddenTabs: renderHiddenTabs,
        openWizard: function (id) {
            if (typeof liveOpenWizard === 'function') return liveOpenWizard(id);
            return false;
        },
        registerWizard: function (id, opener) {
            if (!id || typeof opener !== 'function') return;
            registeredOpeners[String(id)] = opener;
        },
        reload: function () {
            if (typeof liveReload === 'function') return liveReload();
            return Promise.resolve(null);
        }
    };
    if (typeof window !== 'undefined') window.BetterDeskDeployment = exported;
    if (typeof module !== 'undefined' && module.exports) module.exports = exported;

    if (typeof document !== 'undefined') {
        if (typeof document.readyState === 'string' && document.readyState === 'loading') {
            document.addEventListener('DOMContentLoaded', init);
        } else {
            init();
        }
    }
})();
