/* BetterDesk Go console — generated reports and CSV export. */
(function () {
    'use strict';

    var page = document.getElementById('reports-page');
    if (!page) return;

    var canWrite = page.getAttribute('data-can-write') === 'true';
    var tab = page.getAttribute('data-tab') || 'generate';
    var state = { types: [], result: null };

    function csrf () {
        return (window.BetterDesk && window.BetterDesk.csrfToken) || '';
    }

    function api (path, options) {
        options = options || {};
        var headers = { 'Accept': 'application/json' };
        if (options.body) headers['Content-Type'] = 'application/json';
        if (options.method && options.method !== 'GET') headers['X-CSRF-Token'] = csrf();
        return fetch(path, {
            method: options.method || 'GET',
            credentials: 'same-origin',
            headers: headers,
            body: options.body ? JSON.stringify(options.body) : undefined
        }).then(function (response) {
            return response.text().then(function (raw) {
                var data = null;
                try { data = raw ? JSON.parse(raw) : null; } catch (e) { data = null; }
                if (!response.ok) {
                    var error = new Error((data && (data.error || data.message)) || ('HTTP ' + response.status));
                    error.status = response.status;
                    throw error;
                }
                return data;
            });
        });
    }

    function toast (message, kind) {
        var host = document.getElementById('toast-container');
        if (!host) return;
        var item = document.createElement('div');
        item.className = 'toast toast-' + (kind || 'info');
        item.setAttribute('role', 'status');
        item.textContent = message;
        item.style.cssText = 'padding:10px 14px;margin-top:8px;border-radius:8px;background:var(--bg-elevated,#222);border:1px solid var(--border-color,#333);color:var(--text-primary,#eee);box-shadow:0 8px 24px rgba(0,0,0,.25)';
        host.appendChild(item);
        window.setTimeout(function () { item.remove(); }, 3200);
    }

    function el (tag, className, content) {
        var node = document.createElement(tag);
        if (className) node.className = className;
        if (content !== undefined && content !== null) node.textContent = String(content);
        return node;
    }

    function formatDate (value) {
        if (!value) return '-';
        var date = new Date(value);
        return isNaN(date.getTime()) ? '-' : date.toLocaleString();
    }

    function typeLabel (type) {
        for (var i = 0; i < state.types.length; i++) {
            if (state.types[i].type === type) return state.types[i].label;
        }
        return type;
    }

    function emptyRow (colspan, message) {
        var row = el('tr');
        var cell = el('td', 'reports-muted', message);
        cell.colSpan = colspan;
        cell.style.textAlign = 'center';
        cell.style.padding = '24px';
        row.appendChild(cell);
        return row;
    }

    function showError (id, message) {
        var node = document.getElementById(id);
        if (!node) return;
        node.textContent = message || '';
        node.hidden = !message;
    }

    /* ── Generate tab ───────────────────────────────────── */

    function loadTypes () {
        var select = document.getElementById('report-type');
        if (!select) return Promise.resolve();
        return api('/api/panel/reports/types').then(function (payload) {
            state.types = (payload && payload.types) || [];
            select.innerHTML = '';
            state.types.forEach(function (item) {
                var option = document.createElement('option');
                option.value = item.type;
                option.textContent = item.label || item.type;
                select.appendChild(option);
            });
            if (!state.types.length) {
                var option = document.createElement('option');
                option.value = '';
                option.textContent = 'No report types available';
                select.appendChild(option);
            }
        }).catch(function (error) {
            showError('report-error', error.message || 'Could not load report types.');
        });
    }

    function collectFilters () {
        var limit = parseInt(document.getElementById('report-limit').value, 10);
        if (!limit || limit < 1) limit = 500;
        return {
            from: document.getElementById('report-from').value || '',
            to: document.getElementById('report-to').value || '',
            device_id: document.getElementById('report-device').value.trim(),
            limit: limit
        };
    }

    function scalarSummary (data) {
        var items = [];
        Object.keys(data || {}).forEach(function (key) {
            var value = data[key];
            var kind = typeof value;
            if (kind === 'number' || kind === 'string' || kind === 'boolean') {
                items.push({ key: key, value: value });
            }
        });
        return items;
    }

    function renderSummary (data) {
        var host = document.getElementById('report-summary');
        host.innerHTML = '';
        scalarSummary(data).forEach(function (item) {
            var card = el('div', 'reports-summary-item');
            card.appendChild(el('span', 'reports-summary-label', item.key.replace(/_/g, ' ')));
            card.appendChild(el('span', 'reports-summary-value', String(item.value)));
            host.appendChild(card);
        });
    }

    function renderTable (result) {
        var head = document.getElementById('report-preview-head');
        var body = document.getElementById('report-preview-body');
        head.innerHTML = '';
        body.innerHTML = '';

        (result.header || []).forEach(function (column) {
            head.appendChild(el('th', null, column));
        });
        if (!(result.header || []).length) {
            var hiddenHead = el('th', null, '');
            head.appendChild(hiddenHead);
        }

        var rows = result.rows || [];
        if (!rows.length) {
            body.appendChild(emptyRow(Math.max((result.header || []).length, 1), 'No rows for the selected filters.'));
            return;
        }
        rows.forEach(function (row) {
            var tr = el('tr');
            row.forEach(function (cell) { tr.appendChild(el('td', null, cell)); });
            body.appendChild(tr);
        });
    }

    function renderResult (result, filters) {
        state.result = result;
        var card = document.getElementById('report-preview-card');
        card.hidden = false;

        document.getElementById('report-preview-title').textContent = result.label || typeLabel(result.type);
        document.getElementById('report-preview-meta').textContent =
            (result.row_count || 0) + ' rows \u00b7 generated ' + formatDate(result.generated_at);

        renderSummary(result.data);
        renderTable(result);

        var note = document.getElementById('report-preview-note');
        var capped = filters && result.row_count >= filters.limit;
        note.hidden = !capped;
        note.textContent = capped ? 'Preview capped at ' + filters.limit + ' rows; the CSV export uses the same limit.' : '';

        var download = document.getElementById('report-download');
        if (download) download.disabled = false;
        var save = document.getElementById('report-save');
        if (save) save.disabled = !canWrite;
    }

    function generate () {
        var type = document.getElementById('report-type').value;
        if (!type) {
            showError('report-error', 'Choose a report type first.');
            return;
        }
        var filters = collectFilters();
        showError('report-error', '');
        var button = document.getElementById('report-generate');
        if (button) button.disabled = true;
        api('/api/panel/reports/generate', { method: 'POST', body: { type: type, filters: filters } })
            .then(function (result) { renderResult(result, filters); })
            .catch(function (error) {
                state.result = null;
                var download = document.getElementById('report-download');
                if (download) download.disabled = true;
                var save = document.getElementById('report-save');
                if (save) save.disabled = true;
                showError('report-error', error.message || 'Could not generate the report.');
            })
            .finally(function () {
                if (button) button.disabled = false;
            });
    }

    function csvUrl () {
        var type = document.getElementById('report-type').value;
        var filters = collectFilters();
        var params = new URLSearchParams({ type: type });
        Object.keys(filters).forEach(function (key) {
            if (filters[key] !== '' && filters[key] !== null) params.set(key, filters[key]);
        });
        return '/api/panel/reports/generate.csv?' + params.toString();
    }

    function downloadCSV () {
        if (!state.result) return;
        var link = document.createElement('a');
        link.href = csvUrl();
        link.setAttribute('download', '');
        document.body.appendChild(link);
        link.click();
        link.remove();
    }

    function saveReport () {
        if (!state.result) return;
        var title = window.prompt('Report title', typeLabel(state.result.type) + ' \u2014 ' + new Date().toLocaleDateString());
        if (!title) return;
        api('/api/panel/reports/saved', {
            method: 'POST',
            body: {
                title: title.trim(),
                report_type: state.result.type,
                filters: state.result.filters,
                payload: state.result.data
            }
        }).then(function () {
            toast('Report saved');
        }).catch(function (error) {
            toast(error.message || 'Could not save the report', 'error');
        });
    }

    function bindGenerate () {
        var form = document.getElementById('report-form');
        if (form) form.addEventListener('submit', function (event) { event.preventDefault(); generate(); });
        var download = document.getElementById('report-download');
        if (download) download.addEventListener('click', downloadCSV);
        var save = document.getElementById('report-save');
        if (save) save.addEventListener('click', saveReport);
    }

    /* ── Saved tab ──────────────────────────────────────── */

    function prefillFromQuery () {
        var params = new URLSearchParams(window.location.search);
        var type = params.get('type');
        var select = document.getElementById('report-type');
        if (type) {
            if (select && !Array.prototype.some.call(select.options, function (candidate) { return candidate.value === type; })) {
                var option = document.createElement('option');
                option.value = type;
                option.textContent = type;
                select.appendChild(option);
            }
            if (select) select.value = type;
        }
        var from = document.getElementById('report-from');
        var to = document.getElementById('report-to');
        var device = document.getElementById('report-device');
        var limit = document.getElementById('report-limit');
        if (from && params.get('from')) from.value = params.get('from').slice(0, 10);
        if (to && params.get('to')) to.value = params.get('to').slice(0, 10);
        if (device && params.get('device_id')) device.value = params.get('device_id');
        if (limit && params.get('limit')) limit.value = params.get('limit');
        return Boolean(type);
    }

    function openSaved (item) {
        var filters = {};
        try { filters = item.filters ? JSON.parse(item.filters) : {}; } catch (e) { filters = {}; }
        var params = new URLSearchParams({ type: item.report_type });
        Object.keys(filters).forEach(function (key) {
            if (filters[key] !== '' && filters[key] !== null && filters[key] !== undefined) params.set(key, filters[key]);
        });
        window.location.href = '/reports?' + params.toString();
    }

    function deleteSaved (item) {
        if (!window.confirm('Delete saved report "' + item.title + '"?')) return;
        api('/api/panel/reports/saved/' + encodeURIComponent(item.id), { method: 'DELETE' })
            .then(function () { toast('Report deleted'); return loadSaved(); })
            .catch(function (error) { toast(error.message || 'Could not delete the report', 'error'); });
    }

    function savedAction (icon, label, handler) {
        var button = el('button', 'btn-icon');
        button.type = 'button';
        button.title = label;
        button.setAttribute('aria-label', label);
        button.appendChild(el('span', 'material-icons', icon));
        button.addEventListener('click', handler);
        return button;
    }

    function renderSaved (items) {
        var body = document.getElementById('saved-reports-body');
        if (!body) return;
        body.innerHTML = '';
        if (!items.length) {
            body.appendChild(emptyRow(5, 'No saved reports yet. Generate a report and choose "Save report".'));
            return;
        }
        items.forEach(function (item) {
            var row = el('tr');
            row.appendChild(el('td', null, item.title));
            row.appendChild(el('td', null, typeLabel(item.report_type)));
            row.appendChild(el('td', null, item.created_by || '-'));
            row.appendChild(el('td', null, formatDate(item.created_at)));
            var actions = el('td', 'col-actions');
            actions.appendChild(savedAction('open_in_new', 'Load report', function () { openSaved(item); }));
            if (canWrite) actions.appendChild(savedAction('delete', 'Delete report', function () { deleteSaved(item); }));
            row.appendChild(actions);
            body.appendChild(row);
        });
    }

    function loadSaved () {
        var body = document.getElementById('saved-reports-body');
        if (!body) return Promise.resolve();
        showError('saved-reports-error', '');
        return api('/api/panel/reports/saved').then(function (items) {
            renderSaved(items || []);
        }).catch(function (error) {
            body.innerHTML = '';
            body.appendChild(emptyRow(5, 'Could not load saved reports.'));
            showError('saved-reports-error', error.message || 'Could not load saved reports.');
        });
    }

    function bindSaved () {
        var refresh = document.getElementById('saved-reports-refresh');
        if (refresh) refresh.addEventListener('click', loadSaved);
    }

    /* ── Init ───────────────────────────────────────────── */

    function init () {
        if (tab === 'saved') {
            bindSaved();
            loadTypes().then(loadSaved);
            return;
        }
        bindGenerate();
        loadTypes().then(function () {
            if (prefillFromQuery()) generate();
        });
    }

    init();
})();
