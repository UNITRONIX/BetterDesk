/* BetterDesk Go console — users page. */
(function () {
    'use strict';

    var page = document.getElementById('users-page');
    if (!page) return;

    var canEdit = page.dataset.canEdit === 'true';
    var canDelete = page.dataset.canDelete === 'true';
    var selfName = page.dataset.self || '';

    var tbody = document.getElementById('users-tbody');
    var emptyState = document.getElementById('users-empty');
    var modal = document.getElementById('user-modal');
    var form = document.getElementById('user-form');
    var formError = document.getElementById('user-form-error');
    var usernameInput = document.getElementById('user-username');
    var passwordInput = document.getElementById('user-password');
    var passwordHint = document.getElementById('user-password-hint');
    var roleSelect = document.getElementById('user-role');
    var modalTitle = document.getElementById('user-modal-title');
    var submitBtn = document.getElementById('user-form-submit');

    var editing = null;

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

    function roleBadge (role) {
        var badge = el('span', 'role-badge role-' + String(role || 'viewer').replace(/_/g, '-'));
        badge.textContent = role || '-';
        return badge;
    }

    function renderRow (user) {
        var row = el('tr');
        row.dataset.id = user.id;

        row.appendChild(el('td', 'user-name-cell', user.username));
        var roleCell = el('td');
        roleCell.appendChild(roleBadge(user.role));
        row.appendChild(roleCell);
        row.appendChild(el('td', null, user.auth_provider || 'local'));

        var totpCell = el('td');
        var totp = el('span', 'badge ' + (user.totp_enabled ? 'badge-success' : 'badge-muted'), user.totp_enabled ? 'On' : 'Off');
        totpCell.appendChild(totp);
        row.appendChild(totpCell);

        row.appendChild(el('td', null, formatDate(user.created_at)));
        row.appendChild(el('td', null, user.last_login ? formatDate(user.last_login) : 'Never'));

        var actions = el('td', 'col-actions');
        var wrapper = el('div', 'kebab-wrapper');
        var button = el('button', 'kebab-btn');
        button.type = 'button';
        button.title = 'Actions';
        button.appendChild(icon('more_vert'));
        var menu = el('div', 'kebab-menu');
        button.addEventListener('click', function (event) {
            event.stopPropagation();
            var open = menu.classList.contains('open');
            closeMenus();
            if (!open) menu.classList.add('open');
        });

        if (canEdit) {
            menu.appendChild(menuItem('Edit', 'edit', function () { openModal(user); }));
        }
        if (canDelete && user.username !== selfName) {
            menu.appendChild(menuItem('Delete', 'delete', function () {
                if (!window.confirm('Delete user ' + user.username + '?')) return;
                api('/api/users/' + encodeURIComponent(user.id), { method: 'DELETE' }).then(function () {
                    toast('User deleted');
                    load();
                }).catch(function (error) { toast(error.message || 'Delete failed', 'error'); });
            }));
        }

        wrapper.appendChild(button);
        wrapper.appendChild(menu);
        actions.appendChild(wrapper);
        row.appendChild(actions);
        return row;
    }

    function menuItem (label, iconName, onClick) {
        var button = el('button', 'kebab-menu-item');
        button.type = 'button';
        button.appendChild(icon(iconName));
        button.appendChild(document.createTextNode(' ' + label));
        button.addEventListener('click', function (event) {
            event.stopPropagation();
            closeMenus();
            onClick();
        });
        return button;
    }

    function closeMenus () {
        Array.prototype.slice.call(document.querySelectorAll('.kebab-menu.open')).forEach(function (menu) {
            menu.classList.remove('open');
        });
    }

    function render (users) {
        tbody.innerHTML = '';
        users.forEach(function (user) { tbody.appendChild(renderRow(user)); });
        if (emptyState) emptyState.classList.toggle('hidden', users.length > 0);
    }

    function load () {
        api('/api/users').then(function (payload) {
            render(Array.isArray(payload) ? payload : []);
        }).catch(function (error) {
            tbody.innerHTML = '';
            var row = el('tr');
            var cell = el('td', null, error.status === 403 ? 'No user permission.' : 'Could not load users: ' + error.message);
            cell.colSpan = 7;
            cell.style.textAlign = 'center';
            cell.style.padding = '32px';
            row.appendChild(cell);
            tbody.appendChild(row);
        });
    }

    function openModal (user) {
        editing = user || null;
        form.reset();
        if (formError) formError.hidden = true;
        var provider = user ? (user.auth_provider || 'local') : 'local';
        var providerManaged = provider !== 'local';

        modalTitle.textContent = user ? 'Edit user' : 'Add user';
        usernameInput.value = user ? user.username : '';
        usernameInput.readOnly = Boolean(user) && providerManaged;
        passwordInput.value = '';
        passwordInput.disabled = providerManaged;
        passwordInput.required = !user;
        passwordHint.hidden = !user;
        roleSelect.value = user ? user.role : 'viewer';
        if (submitBtn) submitBtn.disabled = false;

        modal.hidden = false;
        modal.classList.add('is-open');
        window.setTimeout(function () {
            if (!usernameInput.readOnly) usernameInput.focus();
            else passwordInput.focus();
        }, 30);
    }

    function closeModal () {
        modal.hidden = true;
        modal.classList.remove('is-open');
        editing = null;
    }

    if (form) {
        form.addEventListener('submit', function (event) {
            event.preventDefault();
            if (formError) formError.hidden = true;
            var body = {
                username: usernameInput.value.trim(),
                role: roleSelect.value
            };
            if (passwordInput.value) body.password = passwordInput.value;
            var request = editing
                ? api('/api/users/' + encodeURIComponent(editing.id), { method: 'PUT', body: body })
                : api('/api/users', { method: 'POST', body: body });
            if (submitBtn) submitBtn.disabled = true;
            request.then(function () {
                toast(editing ? 'User updated' : 'User created');
                closeModal();
                load();
            }).catch(function (error) {
                if (formError) {
                    formError.textContent = error.message || 'Save failed';
                    formError.hidden = false;
                }
            }).finally(function () {
                if (submitBtn) submitBtn.disabled = false;
            });
        });
    }

    var addBtn = document.getElementById('add-user-btn');
    if (addBtn) addBtn.addEventListener('click', function () { openModal(null); });
    var closeBtn = document.getElementById('user-modal-close');
    if (closeBtn) closeBtn.addEventListener('click', closeModal);
    var cancelBtn = document.getElementById('user-form-cancel');
    if (cancelBtn) cancelBtn.addEventListener('click', closeModal);
    if (modal) {
        modal.addEventListener('click', function (event) {
            if (event.target === modal) closeModal();
        });
    }
    document.addEventListener('click', closeMenus);
    document.addEventListener('keydown', function (event) {
        if (event.key === 'Escape') {
            closeMenus();
            if (modal && !modal.hidden) closeModal();
        }
    });

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', load);
    } else {
        load();
    }
})();
