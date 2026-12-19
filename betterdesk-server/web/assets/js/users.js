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
    var canManageAccess = page.dataset.canManageAccess === 'true';
    var accessEditor = document.getElementById('user-access-policy-editor');
    var accessChoices = document.getElementById('user-access-policy-choices');
    var accessCatalog = [];
    var accessReady = false;
    var modalGeneration = 0;

    function renderAccess (policies, effective) {
        accessChoices.replaceChildren();
        var direct = new Map((policies || []).map(function (policy) { return [policy.resource_key, policy.access_level]; }));
        accessCatalog.forEach(function (area) {
            var row = el('div', 'form-group');
            var label = el('label', 'form-label', msg('users.access_section_' + area.key, area.label));
            var select = el('select', 'form-select');
            select.id = 'user-access-' + area.key;
            select.dataset.accessSection = area.key;
            label.htmlFor = select.id;
            ['none', 'read', 'write'].forEach(function (level, rank) {
                var option = el('option', null, rank + ' — ' + msg('users.access_' + level, LEVEL_FALLBACKS[level] || level));
                option.value = level;
                select.appendChild(option);
            });
            select.value = direct.get(area.key) || (effective && effective[area.key] && effective[area.key].access) || 'none';
            row.appendChild(label);
            row.appendChild(select);
            accessChoices.appendChild(row);
        });
        accessReady = true;
    }

    function loadAccess (user) {
        var generation = ++modalGeneration;
        accessReady = false;
        accessChoices.replaceChildren();
        accessChoices.appendChild(el('p', 'form-hint', msg('common.loading', 'Loading…')));
        api('/api/panel/catalog').then(function (catalog) {
            accessCatalog = catalog.sections || [];
            if (!accessCatalog.length) throw new Error('Panel access catalog unavailable');
            return user ? api('/api/panel/access/users/' + encodeURIComponent(user.id)) : null;
        }).then(function (payload) {
            if (generation !== modalGeneration) return;
            var data = payload && payload.data;
            renderAccess(data && data.sections, data && data.effective && data.effective.sections);
        }).catch(function (error) {
            if (generation !== modalGeneration) return;
            accessChoices.replaceChildren(el('p', 'form-hint', error.message));
        });
    }

    function updateAccessVisibility () {
        accessEditor.hidden = !canManageAccess || roleSelect.value !== 'user';
    }

    function msg (key, fallback) {
        if (typeof window._ === 'function') {
            var translated = window._(key);
            if (translated && translated !== key) return translated;
        }
        return fallback;
    }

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
        var badge = el('span', 'role-badge role-' + String(role || 'user').replace(/_/g, '-'));
        badge.textContent = role ? msg('users.role_' + role, ROLE_LABEL_FALLBACKS[role] || role) : '-';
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
            menu.appendChild(menuItem(msg('actions.edit', 'Edit'), 'edit', function () { openModal(user); }));
        }
        if (canEdit && (user.auth_provider || 'local') === 'local') {
            menu.appendChild(menuItem(msg('users.reset_password', 'Reset password'), 'lock_reset', function () {
                resetPassword(user);
            }));
        }
        if (canEdit) {
            menu.appendChild(menuItem(msg('users.organizations', 'Organizations'), 'corporate_fare', function () {
                openOrganizations(user);
            }));
        }
        if (canDelete && user.username !== selfName) {
            menu.appendChild(menuItem(msg('actions.delete', 'Delete'), 'delete', function () {
                window.UI.modal.confirm({
                    title: msg('users.delete_title', 'Delete user'),
                    message: msg('users.delete_confirm', 'Delete user {name}?').replace('{name}', user.username),
                    confirmLabel: msg('actions.delete', 'Delete'),
                    danger: true
                }).then(function (ok) {
                    if (!ok) return;
                    api('/api/users/' + encodeURIComponent(user.id), { method: 'DELETE' }).then(function () {
                        toast(msg('users.delete_success', 'User deleted'));
                        load();
                    }).catch(function (error) { toast(error.message || 'Delete failed', 'error'); });
                });
            }));
        }

        wrapper.appendChild(button);
        wrapper.appendChild(menu);
        actions.appendChild(wrapper);
        row.appendChild(actions);

        // Right-click opens the same actions, matching the devices page.
        row.addEventListener('contextmenu', function (event) {
            if (event.target.closest('button, input, a, .kebab-wrapper')) return;
            event.preventDefault();
            var items = [];
            if (canEdit) {
                items.push({ label: msg('actions.edit', 'Edit'), icon: 'edit', onSelect: function () { openModal(user); } });
                if ((user.auth_provider || 'local') === 'local') {
                    items.push({ label: msg('users.reset_password', 'Reset password'), icon: 'lock_reset', onSelect: function () { resetPassword(user); } });
                }
                items.push({ label: msg('users.organizations', 'Organizations'), icon: 'corporate_fare', onSelect: function () { openOrganizations(user); } });
            }
            if (canDelete && user.username !== selfName) {
                items.push({ separator: true });
                items.push({
                    label: msg('actions.delete', 'Delete'),
                    icon: 'delete',
                    danger: true,
                    onSelect: function () {
                        window.UI.modal.confirm({
                            title: msg('users.delete_title', 'Delete user'),
                            message: msg('users.delete_confirm', 'Delete user {name}?').replace('{name}', user.username),
                            confirmLabel: msg('actions.delete', 'Delete'),
                            danger: true
                        }).then(function (ok) {
                            if (!ok) return;
                            api('/api/users/' + encodeURIComponent(user.id), { method: 'DELETE' }).then(function () {
                                toast(msg('users.delete_success', 'User deleted'));
                                load();
                            }).catch(function (error) { toast(error.message || 'Delete failed', 'error'); });
                        });
                    }
                });
            }
            if (items.length) window.UI.contextMenu.open(event, items);
        });
        return row;
    }

    // Admin password reset. The Go API refuses a local password on LDAP/OIDC
    // accounts, so the menu only offers it for local ones.
    function resetPassword (user) {
        window.UI.modal.prompt({
            title: msg('users.reset_password', 'Reset password'),
            label: msg('users.new_password', 'New password'),
            inputType: 'password',
            confirmLabel: msg('users.reset_password', 'Reset password')
        }).then(function (value) {
            if (!value) return;
            return api('/api/users/' + encodeURIComponent(user.id) + '/reset-password', {
                method: 'POST',
                body: { newPassword: value }
            }).then(function () {
                toast(msg('users.password_reset_success', 'Password reset'));
            }).catch(function (error) { toast(error.message, 'error'); });
        });
    }

    // Organization membership for one account. The Go API exposes the list and
    // the assignment; the modal shows the current links and lets the operator
    // add one by ID.
    function openOrganizations (user) {
        var body = el('div', 'user-orgs');
        var list = el('div', 'user-orgs-list');
        list.appendChild(el('p', 'device-detail-empty', msg('common.loading', 'Loading…')));
        body.appendChild(list);

        var form = el('form', 'user-orgs-form');
        var input = el('input', 'form-input');
        input.type = 'text';
        input.placeholder = msg('users.org_membership_hint', 'Organization ID');
        var add = el('button', 'btn btn-secondary btn-sm', msg('actions.add', 'Add'));
        add.type = 'submit';
        form.appendChild(input);
        form.appendChild(add);
        body.appendChild(form);

        var handle = window.UI.modal.open({
            title: msg('users.organizations', 'Organizations') + ' — ' + user.username,
            body: body,
            actions: [{ label: msg('actions.close', 'Close'), className: 'btn-secondary' }]
        });

        function paint (orgs) {
            list.innerHTML = '';
            if (!orgs.length) {
                list.appendChild(el('p', 'device-detail-empty', msg('users.no_organizations', 'No organization membership.')));
                return;
            }
            orgs.forEach(function (org) {
                var row = el('div', 'user-org-row');
                row.appendChild(el('span', null, org.name || org.org_id || org.id));
                row.appendChild(el('span', 'user-org-role', org.role || ''));
                list.appendChild(row);
            });
        }

        function reload () {
            return api('/api/users/' + encodeURIComponent(user.id) + '/organizations').then(function (payload) {
                paint((payload && (payload.organizations || payload.data)) || []);
            }).catch(function (error) {
                list.innerHTML = '';
                list.appendChild(el('p', 'device-detail-empty', error.message));
            });
        }

        form.addEventListener('submit', function (event) {
            event.preventDefault();
            var orgId = input.value.trim();
            if (!orgId) return;
            api('/api/users/' + encodeURIComponent(user.id) + '/organizations', {
                method: 'POST',
                body: { org_id: orgId }
            }).then(function () {
                input.value = '';
                toast(msg('common.saved', 'Saved'));
                return reload();
            }).catch(function (error) { toast(error.message, 'error'); });
        });

        reload();
        return handle;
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

    var ROLE_LABEL_FALLBACKS = {
        admin: 'Administrator',
        user: 'User',
        pro: 'API Pro',
        helpdesk: 'Helpdesk'
    };

    var LEVEL_FALLBACKS = {
        none: 'None',
        read: 'Read',
        write: 'Full'
    };

    function loadRoles () {
        return api('/api/roles').then(function (payload) {
            var roles = (payload && payload.roles) || [];
            roleSelect.innerHTML = '';
            roles.forEach(function (role) {
                var option = document.createElement('option');
                option.value = role.name;
                option.textContent = msg('users.role_' + role.name, ROLE_LABEL_FALLBACKS[role.name] || role.name);
                if (!canManageAccess && role.name !== 'helpdesk') option.disabled = true;
                roleSelect.appendChild(option);
            });
            if (!roles.length) ensureRoleOption('user');
        }).catch(function () {
            ensureRoleOption('user');
        });
    }

    function ensureRoleOption (role) {
        if (!role) return;
        for (var i = 0; i < roleSelect.options.length; i++) {
            if (roleSelect.options[i].value === role) return;
        }
        var option = document.createElement('option');
        option.value = role;
        option.textContent = msg('users.role_' + role, ROLE_LABEL_FALLBACKS[role] || role);
        roleSelect.appendChild(option);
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
        ensureRoleOption(user ? user.role : 'user');
        roleSelect.value = user ? user.role : canManageAccess ? 'user' : 'helpdesk';
        updateAccessVisibility();
        if (canManageAccess) loadAccess(user);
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
        modalGeneration++;
    }

    roleSelect.addEventListener('change', updateAccessVisibility);

    if (form) {
        form.addEventListener('submit', function (event) {
            event.preventDefault();
            if (formError) formError.hidden = true;
            var body = {
                username: usernameInput.value.trim(),
                role: roleSelect.value
            };
            if (passwordInput.value) body.password = passwordInput.value;
            var saveAccess = canManageAccess && body.role === 'user';
            if (saveAccess && !accessReady) {
                formError.textContent = msg('users.loading_access_policy', 'Access policy is not ready');
                formError.hidden = false;
                return;
            }
            var wasEditing = Boolean(editing);
            var request = editing
                ? api('/api/users/' + encodeURIComponent(editing.id), { method: 'PUT', body: body })
                : api('/api/users', { method: 'POST', body: body });
            if (submitBtn) submitBtn.disabled = true;
            request.then(function (created) {
                if (!editing) editing = created;
                if (!saveAccess) return;
                var sections = Array.from(accessChoices.querySelectorAll('[data-access-section]')).map(function (select) {
                    return { resource_key: select.dataset.accessSection, access_level: select.value };
                });
                return api('/api/panel/access/users/' + encodeURIComponent(editing.id), { method: 'PUT', body: { sections: sections } });
            }).then(function () {
                toast(wasEditing ? 'User updated' : 'User created');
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

    // Invitation flow: the account is only created when the invitee follows
    // the emailed link, so this modal never touches the users list.
    var inviteModal = document.getElementById('invite-modal');
    var inviteForm = document.getElementById('invite-form');
    var inviteError = document.getElementById('invite-form-error');
    var inviteUsername = document.getElementById('invite-username');
    var inviteEmail = document.getElementById('invite-email');
    var inviteRole = document.getElementById('invite-role');
    var inviteSubmit = document.getElementById('invite-form-submit');

    function openInviteModal () {
        if (!inviteModal) return;
        if (inviteError) inviteError.hidden = true;
        inviteForm.reset();
        inviteRole.innerHTML = roleSelect.innerHTML;
        if (!inviteRole.options.length) {
            var fallback = document.createElement('option');
            fallback.value = 'user';
            fallback.textContent = 'user';
            inviteRole.appendChild(fallback);
        }
        inviteModal.hidden = false;
        inviteUsername.focus();
    }
    function closeInviteModal () {
        if (inviteModal) inviteModal.hidden = true;
    }
    var inviteBtn = document.getElementById('invite-user-btn');
    if (inviteBtn) inviteBtn.addEventListener('click', openInviteModal);
    var inviteClose = document.getElementById('invite-modal-close');
    if (inviteClose) inviteClose.addEventListener('click', closeInviteModal);
    var inviteCancel = document.getElementById('invite-form-cancel');
    if (inviteCancel) inviteCancel.addEventListener('click', closeInviteModal);
    if (inviteModal) {
        inviteModal.addEventListener('click', function (event) {
            if (event.target === inviteModal) closeInviteModal();
        });
    }
    if (inviteForm) {
        inviteForm.addEventListener('submit', function (event) {
            event.preventDefault();
            if (inviteError) inviteError.hidden = true;
            if (inviteSubmit) inviteSubmit.disabled = true;
            api('/api/panel/users/invite', {
                method: 'POST',
                body: {
                    username: inviteUsername.value.trim(),
                    email: inviteEmail.value.trim(),
                    role: inviteRole.value
                }
            }).then(function () {
                toast('Invite sent');
                closeInviteModal();
            }).catch(function (error) {
                if (inviteError) {
                    inviteError.textContent = error.message || 'Invite failed';
                    inviteError.hidden = false;
                }
            }).then(function () {
                if (inviteSubmit) inviteSubmit.disabled = false;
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
            if (inviteModal && !inviteModal.hidden) closeInviteModal();
        }
    });

    loadRoles();
    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', load);
    } else {
        load();
    }
})();
