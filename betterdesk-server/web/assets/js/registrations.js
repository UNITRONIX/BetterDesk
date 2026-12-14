/* BetterDesk Go console — registrations page. */
(function () {
    'use strict';

    var page = document.getElementById('registrations-page');
    if (!page) return;

    var tbody = document.getElementById('registrations-body');
    var countEl = document.getElementById('registrations-count');
    var searchInput = document.getElementById('registrations-search');
    var refreshBtn = document.getElementById('registrations-refresh');
    var filterButtons = Array.prototype.slice.call(document.querySelectorAll('.filter-btn'));
    var state = { rows: [], status: '' };

    function api (path, options) {
        options = options || {};
        var headers = { 'Accept': 'application/json' };
        if (options.body) headers['Content-Type'] = 'application/json';
        if (options.method && options.method !== 'GET') {
            headers['X-CSRF-Token'] = (window.BetterDesk && window.BetterDesk.csrfToken) || '';
        }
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

    function msg (key, fallback) {
        if (typeof window._ === 'function') {
            var translated = window._(key);
            if (translated && translated !== key) return translated;
        }
        return fallback;
    }

    function toast (message, kind) {
        var host = document.getElementById('toast-container');
        if (!host) return;
        var item = document.createElement('div');
        item.className = 'toast toast-' + (kind || 'info');        item.setAttribute('role', 'status');
        item.textContent = message;
        item.style.cssText = 'padding:10px 14px;margin-top:8px;border-radius:8px;background:var(--bg-elevated,#222);border:1px solid var(--border-color,#333);color:var(--text-primary,#eee);box-shadow:0 8px 24px rgba(0,0,0,.25)';
        host.appendChild(item);
        window.setTimeout(function () { item.remove(); }, 3200);
    }

    function el (tag, className, text) {
        var node = document.createElement(tag);
        if (className) node.className = className;
        if (text !== undefined && text !== null) node.textContent = String(text);
        return node;
    }

    function icon (name) {
        var span = el('span', 'material-icons', name);
        span.setAttribute('aria-hidden', 'true');
        return span;
    }

    function formatDate (value) {
        if (!value) return '-';
        var date = new Date(value);
        return isNaN(date.getTime()) ? '-' : date.toLocaleString();
    }

    function matches (row) {
        if (state.status && row.status !== state.status) return false;
        var query = (searchInput && searchInput.value || '').trim().toLowerCase();
        if (!query) return true;
        return [row.device_id, row.hostname, row.platform, row.ip]
            .filter(Boolean).join(' ').toLowerCase().indexOf(query) !== -1;
    }

    function statusBadge (status) {
        var badge = el('span', 'badge ');
        if (status === 'approved') badge.className += 'badge-success';
        else if (status === 'rejected') badge.className += 'badge-danger';
        else badge.className += 'badge-warning';
        badge.textContent = status;
        return badge;
    }

    function renderRow (row) {
        var tr = el('tr');
        var idCell = el('td');
        idCell.appendChild(el('code', null, row.device_id || '-'));
        tr.appendChild(idCell);
        tr.appendChild(el('td', null, row.hostname || '-'));
        tr.appendChild(el('td', 'col-platform', row.platform || '-'));
        tr.appendChild(el('td', null, row.ip || '-'));
        tr.appendChild(el('td', 'col-version', row.version || '-'));
        var statusCell = el('td', 'col-status');
        statusCell.appendChild(statusBadge(row.status));
        tr.appendChild(statusCell);
        var when = row.status === 'pending' ? row.created_at : row.decided_at;
        tr.appendChild(el('td', 'col-requested', formatDate(when)));

        var actions = el('td', 'col-actions');
        if (row.status === 'pending') {
            var approve = el('button', 'btn btn-primary btn-sm');
            approve.type = 'button';
            approve.appendChild(icon('check'));
            approve.appendChild(document.createTextNode(' ' + msg('registrations.approve_btn', 'Approve')));
            approve.addEventListener('click', function () { openApproveModal(row); });
            var reject = el('button', 'btn btn-secondary btn-sm');
            reject.type = 'button';
            reject.appendChild(icon('close'));
            reject.appendChild(document.createTextNode(' ' + msg('registrations.reject_btn', 'Reject')));
            reject.addEventListener('click', function () { openRejectModal(row); });
            actions.appendChild(approve);
            actions.appendChild(reject);
        } else {
            actions.appendChild(el('span', 'form-hint', row.actor || '-'));
        }
        tr.appendChild(actions);
        return tr;
    }

    // Rich approve modal: display name, sync mode, tags and folder, matching the
    // Node console. The Go API accepts all four in one POST.
    function openApproveModal (row) {
        var body = el('div', 'reg-modal-body');

        var nameGroup = el('div', 'form-group');
        nameGroup.appendChild(el('label', 'form-label', msg('registrations.field_name', 'Display name')));
        var nameInput = el('input', 'form-input');
        nameInput.type = 'text';
        nameInput.value = row.hostname || '';
        nameInput.placeholder = row.hostname || row.device_id;
        nameGroup.appendChild(nameInput);
        body.appendChild(nameGroup);

        var syncGroup = el('div', 'form-group');
        syncGroup.appendChild(el('label', 'form-label', msg('registrations.field_sync_mode', 'Sync mode')));
        var syncSelect = el('select', 'form-select');
        [['standard', msg('registrations.sync_standard', 'Standard')],
         ['silent', msg('registrations.sync_silent', 'Silent')],
         ['turbo', msg('registrations.sync_turbo', 'Turbo')]].forEach(function (option) {
            var opt = el('option', null, option[1]);
            opt.value = option[0];
            syncSelect.appendChild(opt);
        });
        syncGroup.appendChild(syncSelect);
        body.appendChild(syncGroup);

        var tagsGroup = el('div', 'form-group');
        tagsGroup.appendChild(el('label', 'form-label', msg('registrations.field_tags', 'Tags')));
        var tagsInput = el('input', 'form-input');
        tagsInput.type = 'text';
        tagsInput.placeholder = msg('registrations.field_tags_placeholder', 'tag1, tag2');
        tagsGroup.appendChild(tagsInput);
        body.appendChild(tagsGroup);

        var folderGroup = el('div', 'form-group');
        folderGroup.appendChild(el('label', 'form-label', msg('registrations.field_folder', 'Folder')));
        var folderSelect = el('select', 'form-select');
        var none = el('option', null, msg('registrations.field_folder_none', 'No folder'));
        none.value = '';
        folderSelect.appendChild(none);
        folderGroup.appendChild(folderSelect);
        body.appendChild(folderGroup);

        // Folders are optional: a failure here must not block approval.
        api('/api/panel/folders').then(function (payload) {
            ((payload && payload.folders) || []).forEach(function (folder) {
                var opt = el('option', null, folder.name);
                opt.value = String(folder.id);
                folderSelect.appendChild(opt);
            });
        }).catch(function () { /* folders are optional */ });

        window.UI.modal.open({
            title: msg('registrations.approve_title', 'Approve device'),
            body: body,
            actions: [
                { label: msg('actions.cancel', 'Cancel'), className: 'btn-secondary' },
                {
                    label: msg('registrations.approve_btn', 'Approve'),
                    className: 'btn-primary',
                    onClick: function () {
                        var payload = {
                            display_name: nameInput.value.trim(),
                            sync_mode: syncSelect.value,
                            tags: tagsInput.value.trim()
                        };
                        var folderId = folderSelect.value;
                        act(row, '/api/enrollment/approve/' + encodeURIComponent(row.device_id),
                            msg('registrations.approved_success', 'Device approved'), payload).then(function (ok) {
                            if (ok && folderId) assignFolder(row.device_id, folderId);
                        });
                    }
                }
            ]
        });
    }

    // Rich reject modal: reason plus an optional ban, matching the Node console.
    function openRejectModal (row) {
        var body = el('div', 'reg-modal-body');

        var reasonGroup = el('div', 'form-group');
        reasonGroup.appendChild(el('label', 'form-label', msg('registrations.reject_reason', 'Reason')));
        var reasonInput = el('textarea', 'form-input');
        reasonInput.rows = 3;
        reasonInput.placeholder = msg('registrations.reject_reason_placeholder', 'Why is this device rejected?');
        reasonGroup.appendChild(reasonInput);
        body.appendChild(reasonGroup);

        var banRow = el('label', 'checkbox-row');
        var banBox = document.createElement('input');
        banBox.type = 'checkbox';
        banRow.appendChild(banBox);
        banRow.appendChild(el('span', null, msg('registrations.reject_ban_option', 'Also ban this device')));
        body.appendChild(banRow);

        window.UI.modal.open({
            title: msg('registrations.reject_title', 'Reject device'),
            body: body,
            actions: [
                { label: msg('actions.cancel', 'Cancel'), className: 'btn-secondary' },
                {
                    label: msg('registrations.reject_btn', 'Reject'),
                    className: 'btn-danger',
                    onClick: function () {
                        act(row, '/api/enrollment/reject/' + encodeURIComponent(row.device_id),
                            msg('registrations.rejected_success', 'Device rejected'),
                            { ban: banBox.checked, reason: reasonInput.value.trim() });
                    }
                }
            ]
        });
    }

    // Folder assignment is a separate call; the approval already succeeded, so a
    // failure here is reported but does not undo it.
    function assignFolder (deviceId, folderId) {
        return api('/api/panel/devices/' + encodeURIComponent(deviceId) + '/folder', {
            method: 'PUT',
            body: { folder_id: parseInt(folderId, 10) || 0 }
        }).catch(function (error) {
            toast(error.message || 'Folder assignment failed', 'error');
        });
    }

    function act (row, path, successMessage, body) {
        return api(path, { method: 'POST', body: body || {} }).then(function () {
            toast(successMessage);
            load();
            return true;
        }).catch(function (error) {
            toast(error.message || 'Action failed', 'error');
            return false;
        });
    }

    function render () {
        var rows = state.rows.filter(matches);
        if (countEl) countEl.textContent = String(rows.length);
        tbody.innerHTML = '';
        if (!rows.length) {
            var emptyRow = el('tr', 'empty-row');
            var cell = el('td');
            cell.colSpan = 8;
            var empty = el('div', 'empty-state');
            empty.appendChild(icon('how_to_reg'));
            empty.appendChild(el('p', null, 'No registrations to review.'));
            cell.appendChild(empty);
            emptyRow.appendChild(cell);
            tbody.appendChild(emptyRow);
            return;
        }
        rows.sort(function (a, b) {
            return new Date(b.decided_at || b.created_at || 0) - new Date(a.decided_at || a.created_at || 0);
        }).forEach(function (row) { tbody.appendChild(renderRow(row)); });
    }

    function load () {
        if (refreshBtn) refreshBtn.disabled = true;
        Promise.all([
            api('/api/enrollment/pending'),
            api('/api/enrollment/history?status=approved').catch(function () { return { devices: [] }; }),
            api('/api/enrollment/history?status=rejected').catch(function () { return { devices: [] }; })
        ]).then(function (results) {
            var pending = (results[0] && results[0].devices || []).map(function (device) {
                device.status = 'pending';
                return device;
            });
            var approved = (results[1] && results[1].devices) || [];
            var rejected = (results[2] && results[2].devices) || [];
            state.rows = pending.concat(approved, rejected);
            render();
        }).catch(function (error) {
            tbody.innerHTML = '';
            var row = el('tr');
            var cell = el('td', null, error.status === 403 ? 'No registration permission.' : 'Could not load registrations: ' + error.message);
            cell.colSpan = 8;
            cell.style.textAlign = 'center';
            cell.style.padding = '32px';
            row.appendChild(cell);
            tbody.appendChild(row);
        }).finally(function () {
            if (refreshBtn) refreshBtn.disabled = false;
        });
    }

    filterButtons.forEach(function (button) {
        button.addEventListener('click', function () {
            filterButtons.forEach(function (other) { other.classList.remove('active'); });
            button.classList.add('active');
            state.status = button.getAttribute('data-status') || '';
            render();
        });
    });
    if (searchInput) searchInput.addEventListener('input', render);
    if (refreshBtn) refreshBtn.addEventListener('click', load);

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', load);
    } else {
        load();
    }
})();
