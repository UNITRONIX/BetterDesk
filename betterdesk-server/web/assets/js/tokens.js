/* BetterDesk Go console — device tokens. */
(function () {
    'use strict';

    var page = document.getElementById('tokens-page');
    if (!page) return;

    var canAdmin = page.getAttribute('data-can-admin') === 'true';
    var state = { tokens: [], editing: null };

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

    function emptyRow (colspan, message) {
        var row = el('tr');
        var cell = el('td', 'tickets-muted', message);
        cell.colSpan = colspan;
        cell.style.textAlign = 'center';
        cell.style.padding = '24px';
        row.appendChild(cell);
        return row;
    }

    function statusBadge (status) {
        var map = { pending: 'no_signal', active: 'online', used: 'online', revoked: 'banned', expired: 'offline' };
        var badge = el('span', 'status-badge ' + (map[status] || ''));
        badge.appendChild(el('span', 'status-dot'));
        badge.appendChild(document.createTextNode(status || '-'));
        return badge;
    }

    function openModal (id) {
        var modal = document.getElementById(id);
        if (!modal) return;
        modal.hidden = false;
        modal.classList.add('open');
        modal.classList.add('is-open');
    }

    function closeModal (id) {
        var modal = document.getElementById(id);
        if (!modal) return;
        modal.hidden = true;
        modal.classList.remove('open');
        modal.classList.remove('is-open');
    }

    function loadMode () {
        api('/api/enrollment/mode').then(function (data) {
            var radios = document.querySelectorAll('input[name="enrollment-mode"]');
            for (var i = 0; i < radios.length; i++) {
                radios[i].checked = radios[i].value === data.mode;
                radios[i].disabled = !canAdmin;
            }
        }).catch(function (error) {
            var radios = document.querySelectorAll('input[name="enrollment-mode"]');
            for (var i = 0; i < radios.length; i++) radios[i].disabled = true;
            toast(error.status === 403 ? 'No enrollment permission' : 'Enrollment mode unavailable', 'error');
        });
    }

    function saveMode (mode) {
        if (!canAdmin) return;
        api('/api/enrollment/mode', { method: 'PUT', body: { mode: mode } }).then(function () {
            toast('Enrollment mode updated');
        }).catch(function (error) {
            toast(error.message || 'Could not update enrollment mode', 'error');
            loadMode();
        });
    }

    function loadTokens () {
        var body = document.getElementById('tokens-body');
        if (!body) return;
        var includeRevoked = document.getElementById('tokens-include-revoked');
        var query = includeRevoked && includeRevoked.checked ? '?include_revoked=true' : '';
        api('/api/tokens' + query).then(function (payload) {
            state.tokens = (payload && payload.tokens) || [];
            renderTokens();
        }).catch(function (error) {
            body.innerHTML = '';
            body.appendChild(emptyRow(8, error.status === 403 ? 'No token permission.' : 'Tokens are unavailable.'));
        });
    }

    function renderTokens () {
        var body = document.getElementById('tokens-body');
        if (!body) return;
        var search = (document.getElementById('tokens-search').value || '').trim().toLowerCase();
        var tokens = state.tokens.filter(function (token) {
            if (!search) return true;
            return (token.name || '').toLowerCase().indexOf(search) >= 0 ||
                (token.token_prefix || '').toLowerCase().indexOf(search) >= 0 ||
                (token.peer_id || '').toLowerCase().indexOf(search) >= 0;
        });

        var stats = { total: state.tokens.length, active: 0, used: 0, revoked: 0 };
        state.tokens.forEach(function (token) {
            if (token.status === 'active' || token.status === 'pending') stats.active++;
            else if (token.status === 'used') stats.used++;
            else if (token.status === 'revoked') stats.revoked++;
        });
        setText('token-stat-total', stats.total);
        setText('token-stat-active', stats.active);
        setText('token-stat-used', stats.used);
        setText('token-stat-revoked', stats.revoked);

        body.innerHTML = '';
        if (!tokens.length) {
            body.appendChild(emptyRow(8, 'No tokens found'));
            return;
        }
        tokens.forEach(function (token) {
            var row = el('tr');
            row.appendChild(el('td', null, (token.token_prefix || '-') + '…'));
            var nameCell = el('td');
            nameCell.appendChild(el('div', 'cell-primary', token.name || '-'));
            if (token.note) nameCell.appendChild(el('div', 'cell-secondary', token.note));
            row.appendChild(nameCell);
            var statusCell = el('td');
            statusCell.appendChild(statusBadge(token.status));
            row.appendChild(statusCell);
            row.appendChild(el('td', null, token.use_count + ' / ' + (token.max_uses > 0 ? token.max_uses : '∞')));
            row.appendChild(el('td', null, token.peer_id || '-'));
            row.appendChild(el('td', null, token.expires_at ? formatDate(token.expires_at) : 'Never'));
            row.appendChild(el('td', null, formatDate(token.created_at)));
            var actions = el('td', 'col-actions');
            if (canAdmin && token.status !== 'revoked') {
                actions.appendChild(actionButton('edit', 'Edit', function () { openEdit(token); }));
                actions.appendChild(actionButton('block', 'Revoke', function () { revoke(token); }));
            }
            row.appendChild(actions);
            body.appendChild(row);
        });
    }

    function actionButton (icon, label, handler) {
        var button = el('button', 'btn-icon');
        button.type = 'button';
        button.title = label;
        button.setAttribute('aria-label', label);
        button.appendChild(el('span', 'material-icons', icon));
        button.addEventListener('click', handler);
        return button;
    }

    function setText (id, value) {
        var node = document.getElementById(id);
        if (node) node.textContent = String(value);
    }

    function openCreate () {
        ['token-create-name', 'token-create-note'].forEach(function (id) {
            var node = document.getElementById(id);
            if (node) node.value = '';
        });
        document.getElementById('token-create-max-uses').value = '1';
        document.getElementById('token-create-expires').value = '0';
        var error = document.getElementById('token-create-error');
        if (error) { error.hidden = true; error.textContent = ''; }
        openModal('token-create-modal');
    }

    function submitCreate (event) {
        event.preventDefault();
        var error = document.getElementById('token-create-error');
        var submit = document.getElementById('token-create-submit');
        if (error) { error.hidden = true; error.textContent = ''; }
        if (submit) submit.disabled = true;
        api('/api/tokens', {
            method: 'POST',
            body: {
                name: document.getElementById('token-create-name').value.trim(),
                max_uses: parseInt(document.getElementById('token-create-max-uses').value, 10) || 0,
                expires_in: parseInt(document.getElementById('token-create-expires').value, 10) || 0,
                note: document.getElementById('token-create-note').value.trim()
            }
        }).then(function (token) {
            closeModal('token-create-modal');
            showReveal([token]);
            loadTokens();
        }).catch(function (err) {
            if (error) { error.textContent = err.message || 'Could not create token'; error.hidden = false; }
        }).finally(function () {
            if (submit) submit.disabled = false;
        });
    }

    function openBulk () {
        document.getElementById('token-bulk-count').value = '10';
        document.getElementById('token-bulk-prefix').value = 'Device';
        document.getElementById('token-bulk-max-uses').value = '1';
        document.getElementById('token-bulk-expires').value = '0';
        var error = document.getElementById('token-bulk-error');
        if (error) { error.hidden = true; error.textContent = ''; }
        openModal('token-bulk-modal');
    }

    function submitBulk (event) {
        event.preventDefault();
        var error = document.getElementById('token-bulk-error');
        var submit = document.getElementById('token-bulk-submit');
        if (error) { error.hidden = true; error.textContent = ''; }
        if (submit) submit.disabled = true;
        api('/api/tokens/generate-bulk', {
            method: 'POST',
            body: {
                count: parseInt(document.getElementById('token-bulk-count').value, 10) || 0,
                name_prefix: document.getElementById('token-bulk-prefix').value.trim(),
                max_uses: parseInt(document.getElementById('token-bulk-max-uses').value, 10) || 0,
                expires_in: parseInt(document.getElementById('token-bulk-expires').value, 10) || 0
            }
        }).then(function (payload) {
            closeModal('token-bulk-modal');
            showReveal((payload && payload.tokens) || []);
            loadTokens();
        }).catch(function (err) {
            if (error) { error.textContent = err.message || 'Could not generate tokens'; error.hidden = false; }
        }).finally(function () {
            if (submit) submit.disabled = false;
        });
    }

    function showReveal (tokens) {
        var list = document.getElementById('token-reveal-list');
        if (!list) return;
        list.innerHTML = '';
        tokens.forEach(function (token) {
            var row = el('div', 'tokens-reveal-row');
            row.appendChild(el('span', 'tokens-reveal-code', token.token || ''));
            row.appendChild(actionButton('content_copy', 'Copy', function () {
                copy(token.token || '').then(function () { toast('Copied'); });
            }));
            list.appendChild(row);
        });
        openModal('token-reveal-modal');
    }

    function copy (value) {
        if (navigator.clipboard && navigator.clipboard.writeText) {
            return navigator.clipboard.writeText(value);
        }
        var area = document.createElement('textarea');
        area.value = value;
        document.body.appendChild(area);
        area.select();
        try { document.execCommand('copy'); } finally { area.remove(); }
        return Promise.resolve();
    }

    function openEdit (token) {
        state.editing = token;
        document.getElementById('token-edit-name').value = token.name || '';
        document.getElementById('token-edit-max-uses').value = token.max_uses || 0;
        document.getElementById('token-edit-note').value = token.note || '';
        document.getElementById('token-edit-peer').value = token.peer_id || '';
        var error = document.getElementById('token-edit-error');
        if (error) { error.hidden = true; error.textContent = ''; }
        openModal('token-edit-modal');
    }

    function submitEdit (event) {
        event.preventDefault();
        if (!state.editing) return;
        var error = document.getElementById('token-edit-error');
        var submit = document.getElementById('token-edit-submit');
        if (error) { error.hidden = true; error.textContent = ''; }
        if (submit) submit.disabled = true;
        var peer = document.getElementById('token-edit-peer').value.trim();
        var request = api('/api/tokens/' + state.editing.id, {
            method: 'PUT',
            body: {
                name: document.getElementById('token-edit-name').value.trim(),
                max_uses: parseInt(document.getElementById('token-edit-max-uses').value, 10) || 0,
                note: document.getElementById('token-edit-note').value.trim()
            }
        });
        if (peer && peer !== (state.editing.peer_id || '')) {
            request = request.then(function () {
                return api('/api/tokens/' + state.editing.id + '/bind', { method: 'POST', body: { peer_id: peer } });
            });
        }
        request.then(function () {
            toast('Token updated');
            closeModal('token-edit-modal');
            loadTokens();
        }).catch(function (err) {
            if (error) { error.textContent = err.message || 'Could not update token'; error.hidden = false; }
        }).finally(function () {
            if (submit) submit.disabled = false;
        });
    }

    function revoke (token) {
        if (!window.confirm('Revoke token "' + (token.name || token.token_prefix) + '"? Devices already registered with it will not be affected.')) return;
        api('/api/tokens/' + token.id, { method: 'DELETE' }).then(function () {
            toast('Token revoked');
            loadTokens();
        }).catch(function (error) {
            toast(error.message || 'Could not revoke token', 'error');
        });
    }

    function bind () {
        var createOpen = document.getElementById('tokens-create-open');
        if (createOpen) createOpen.addEventListener('click', openCreate);
        var bulkOpen = document.getElementById('tokens-bulk-open');
        if (bulkOpen) bulkOpen.addEventListener('click', openBulk);
        var createForm = document.getElementById('token-create-form');
        if (createForm) createForm.addEventListener('submit', submitCreate);
        var bulkForm = document.getElementById('token-bulk-form');
        if (bulkForm) bulkForm.addEventListener('submit', submitBulk);
        var editForm = document.getElementById('token-edit-form');
        if (editForm) editForm.addEventListener('submit', submitEdit);

        [['token-create-close', 'token-create-modal'], ['token-create-cancel', 'token-create-modal'],
         ['token-bulk-close', 'token-bulk-modal'], ['token-bulk-cancel', 'token-bulk-modal'],
         ['token-edit-close', 'token-edit-modal'], ['token-edit-cancel', 'token-edit-modal'],
         ['token-reveal-close', 'token-reveal-modal'], ['token-reveal-done', 'token-reveal-modal']].forEach(function (pair) {
            var button = document.getElementById(pair[0]);
            if (button) button.addEventListener('click', function () { closeModal(pair[1]); });
        });

        ['token-create-modal', 'token-bulk-modal', 'token-edit-modal', 'token-reveal-modal'].forEach(function (id) {
            var modal = document.getElementById(id);
            if (!modal) return;
            modal.addEventListener('click', function (event) {
                if (event.target === modal) closeModal(id);
            });
        });
        document.addEventListener('keydown', function (event) {
            if (event.key !== 'Escape') return;
            ['token-create-modal', 'token-bulk-modal', 'token-edit-modal', 'token-reveal-modal'].forEach(closeModal);
        });

        var refresh = document.getElementById('tokens-refresh');
        if (refresh) refresh.addEventListener('click', loadTokens);
        var includeRevoked = document.getElementById('tokens-include-revoked');
        if (includeRevoked) includeRevoked.addEventListener('change', loadTokens);
        var search = document.getElementById('tokens-search');
        if (search) search.addEventListener('input', renderTokens);

        document.querySelectorAll('input[name="enrollment-mode"]').forEach(function (radio) {
            radio.addEventListener('change', function () {
                if (radio.checked) saveMode(radio.value);
            });
        });
    }

    bind();
    loadMode();
    loadTokens();
})();
