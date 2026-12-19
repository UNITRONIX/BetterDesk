/* BetterDesk Go console — organizations. */
(function () {
    'use strict';

    var root = document.getElementById('organizations-page');
    if (!root) return;

    var orgId = (root.getAttribute('data-org-id') || '').trim();
    var can = {
        create: root.getAttribute('data-can-create') === 'true',
        edit: root.getAttribute('data-can-edit') === 'true',
        del: root.getAttribute('data-can-delete') === 'true',
        manageUsers: root.getAttribute('data-can-manage-users') === 'true',
        manageDevices: root.getAttribute('data-can-manage-devices') === 'true',
        deviceEdit: root.getAttribute('data-can-device-edit') === 'true'
    };

    var catalog = {};
    try {
        catalog = JSON.parse(document.getElementById('organizations-i18n').textContent || '{}') || {};
    } catch (e) { catalog = {}; }

    function msg (key, fallback) {
        return catalog[key] || fallback;
    }

    function byId (id) {
        return document.getElementById(id);
    }

    function csrf () {
        return (window.BetterDesk && window.BetterDesk.csrfToken) || '';
    }

    function api (method, path, body) {
        var options = { method: method, credentials: 'same-origin', headers: { 'Accept': 'application/json' } };
        if (method !== 'GET' && method !== 'HEAD') options.headers['X-CSRF-Token'] = csrf();
        if (body !== undefined) {
            options.headers['Content-Type'] = 'application/json';
            options.body = JSON.stringify(body);
        }
        return fetch(path, options).then(function (response) {
            return response.text().then(function (raw) {
                var data = null;
                try { data = raw ? JSON.parse(raw) : null; } catch (e) { data = null; }
                if (!response.ok) {
                    var error = new Error((data && (data.error || data.message)) || ('HTTP ' + response.status));
                    error.status = response.status;
                    throw error;
                }
                return data || {};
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
        window.setTimeout(function () { item.remove(); }, 3800);
    }

    function el (tag, className, text) {
        var node = document.createElement(tag);
        if (className) node.className = className;
        if (text !== undefined && text !== null) node.textContent = String(text);
        return node;
    }

    function iconButton (icon, title, extraClass) {
        var btn = el('button', 'btn btn-icon btn-sm' + (extraClass ? ' ' + extraClass : ''));
        btn.type = 'button';
        btn.title = title;
        var span = el('span', 'material-icons', icon);
        span.setAttribute('aria-hidden', 'true');
        btn.appendChild(span);
        return btn;
    }

    function formatDate (value) {
        if (!value) return '—';
        var date = new Date(value);
        if (isNaN(date.getTime())) return '—';
        try {
            var lang = (window.BetterDesk && window.BetterDesk.lang) || undefined;
            return date.toLocaleString(lang, {
                year: 'numeric', month: 'short', day: 'numeric',
                hour: '2-digit', minute: '2-digit'
            });
        } catch (e) {
            return '—';
        }
    }

    var ROLE_VALUES = ['user', 'operator', 'admin', 'owner'];
    var ROLE_LABELS = {
        user: msg('roleUser', 'Member'),
        operator: msg('roleOperator', 'Operator'),
        admin: msg('roleAdmin', 'Administrator'),
        owner: msg('roleOwner', 'Owner (Org Admin)')
    };

    function roleLabel (role) {
        return ROLE_LABELS[String(role || 'user')] || String(role || '');
    }

    function roleOptions (selected) {
        var select = el('select', 'form-input');
        ROLE_VALUES.forEach(function (role) {
            var option = el('option', null, roleLabel(role));
            option.value = role;
            if (role === selected) option.selected = true;
            select.appendChild(option);
        });
        return select;
    }

    function appendCell (row, value) {
        var td = el('td', null, value === undefined || value === null || value === '' ? '—' : value);
        row.appendChild(td);
        return td;
    }

    function tableEmpty (tbody, colspan, text) {
        tbody.textContent = '';
        var row = el('tr');
        var cell = el('td', 'org-muted', text);
        cell.colSpan = colspan;
        row.appendChild(cell);
        tbody.appendChild(row);
    }

    function orgApi (suffix) {
        return '/api/org/' + encodeURIComponent(orgId) + (suffix || '');
    }

    // ------------------------------------------------------------------
    //  Generic modal
    // ------------------------------------------------------------------
    var modalEl = byId('org-modal');
    var modalTitle = byId('org-modal-title');
    var modalBody = byId('org-modal-body');
    var modalSave = byId('org-modal-save');
    var modalSubmit = null;
    var modalSaveLabel = modalSave ? modalSave.textContent : 'Save';

    function openModal (title, build, onSubmit) {
        if (!modalEl) return;
        modalTitle.textContent = title;
        modalBody.textContent = '';
        modalSave.textContent = modalSaveLabel;
        modalSave.disabled = false;
        modalSubmit = onSubmit || null;
        if (build) build(modalBody);
        modalEl.hidden = false;
        modalEl.classList.add('open');
        var first = modalBody.querySelector('input:not([type=hidden]), select, textarea');
        if (first) window.setTimeout(function () { first.focus(); }, 30);
    }

    function closeModal () {
        if (!modalEl) return;
        modalEl.hidden = true;
        modalEl.classList.remove('open');
        modalSubmit = null;
    }

    function modalGroup (parent, labelText, control) {
        var group = el('div', 'form-group');
        group.appendChild(el('label', 'form-label', labelText));
        group.appendChild(control);
        parent.appendChild(group);
        return control;
    }

    if (modalEl) {
        byId('org-modal-close').addEventListener('click', closeModal);
        byId('org-modal-cancel').addEventListener('click', closeModal);
        modalEl.addEventListener('click', function (event) {
            if (event.target === modalEl) closeModal();
        });
        modalSave.addEventListener('click', function () {
            if (!modalSubmit) return;
            var result = modalSubmit();
            if (result && typeof result.then === 'function') {
                result.catch(function (error) {
                    toast(error.message, 'error');
                });
            }
        });
    }

    // ------------------------------------------------------------------
    //  List mode
    // ------------------------------------------------------------------
    var state = { orgs: [], currentOrg: null };

    function autoSlug (name) {
        return String(name || '')
            .toLowerCase()
            .replace(/[^a-z0-9]+/g, '-')
            .replace(/^-|-$/g, '')
            .slice(0, 64);
    }

    function loadOrgs () {
        return api('GET', '/api/org').then(function (payload) {
            state.orgs = (payload && payload.organizations) || [];
            renderOrgs();
        }).catch(function (error) {
            var list = byId('org-list');
            if (!list) return;
            list.textContent = '';
            list.appendChild(el('div', 'org-empty', error.message));
        });
    }

    function renderOrgs () {
        var count = byId('org-count');
        if (count) count.textContent = String(state.orgs.length);
        var list = byId('org-list');
        if (!list) return;
        list.textContent = '';
        if (!state.orgs.length) {
            var empty = el('div', 'org-empty');
            empty.appendChild(el('span', 'material-icons', 'business'));
            empty.appendChild(el('p', null, msg('noOrgs', 'No organizations yet')));
            empty.appendChild(el('p', 'org-muted', msg('noOrgsHint', 'Create your first organization to start managing devices and users.')));
            list.appendChild(empty);
            return;
        }
        state.orgs.forEach(function (org) {
            var card = el('div', 'org-card');
            var info = el('div', 'org-card-info');
            var icon = el('div', 'org-card-icon');
            icon.appendChild(el('span', 'material-icons', 'business'));
            info.appendChild(icon);
            var text = el('div', 'org-card-text');
            var nameLink = el('a', 'org-card-name', org.name || org.id);
            nameLink.href = '/organizations?org=' + encodeURIComponent(org.id);
            text.appendChild(nameLink);
            text.appendChild(el('span', 'org-card-slug', org.slug || ''));
            info.appendChild(text);
            card.appendChild(info);
            card.appendChild(el('span', 'org-card-meta', formatDate(org.created_at)));
            var actions = el('div', 'org-card-actions');
            if (can.edit) {
                var editBtn = iconButton('edit', msg('editLabel', 'Edit'));
                editBtn.addEventListener('click', function () { openOrgModal(org); });
                actions.appendChild(editBtn);
            }
            if (can.del) {
                var removeBtn = iconButton('delete', msg('deleteLabel', 'Delete'), 'btn-danger');
                removeBtn.addEventListener('click', function () { deleteOrg(org); });
                actions.appendChild(removeBtn);
            }
            card.appendChild(actions);
            list.appendChild(card);
        });
    }

    function openOrgModal (org) {
        var editing = !!org;
        openModal(editing ? msg('editOrg', 'Edit Organization') : msg('createOrg', 'Create Organization'), function (body) {
            var form = el('div', 'org-form');
            body.appendChild(form);
            var nameInput = el('input', 'form-input');
            nameInput.type = 'text';
            nameInput.id = 'org-modal-name';
            nameInput.value = (org && org.name) || '';
            modalGroup(form, msg('name', 'Name'), nameInput);
            var slugInput = el('input', 'form-input');
            slugInput.type = 'text';
            slugInput.id = 'org-modal-slug';
            slugInput.value = (org && org.slug) || '';
            modalGroup(form, msg('slug', 'Slug (URL-safe)'), slugInput);
            var logoInput = el('input', 'form-input');
            logoInput.type = 'text';
            logoInput.id = 'org-modal-logo';
            logoInput.placeholder = 'https://...';
            logoInput.value = (org && org.logo_url) || '';
            modalGroup(form, msg('logoUrl', 'Logo URL'), logoInput);
            if (!editing) {
                nameInput.addEventListener('input', function () {
                    slugInput.value = autoSlug(nameInput.value);
                });
            }
        }, function () {
            var name = byId('org-modal-name').value.trim();
            var slug = byId('org-modal-slug').value.trim().toLowerCase();
            var logoUrl = byId('org-modal-logo').value.trim();
            if (!name || !slug) {
                toast(msg('nameSlugRequired', 'Name and slug are required'), 'warning');
                return;
            }
            var payload = { name: name, slug: slug, logo_url: logoUrl };
            var request;
            if (editing) {
                request = api('PUT', '/api/org/' + encodeURIComponent(org.id), payload);
            } else {
                request = api('POST', '/api/org', payload).then(function (created) {
                    if (created && created.id && !created.company_group_guid && can.deviceEdit) {
                        return api('POST', '/api/panel/device-groups', {
                            name: created.name || name,
                            team_id: created.id,
                            source_type: 'manual',
                            note: 'Default group created with organization (commercialization)'
                        }).catch(function () { /* org stays even without its default group */ });
                    }
                });
            }
            return request.then(function () {
                closeModal();
                toast(editing ? msg('orgUpdated', 'Organization updated') : msg('orgCreated', 'Organization created'), 'success');
                if (orgId) {
                    loadOrgHeader();
                } else {
                    loadOrgs();
                }
            });
        });
    }

    function deleteOrg (org) {
        if (!window.confirm(msg('confirmDeleteOrg', 'Delete this organization and all associated data?'))) return;
        api('DELETE', '/api/org/' + encodeURIComponent(org.id)).then(function () {
            toast(msg('orgDeleted', 'Organization deleted'), 'success');
            if (orgId) {
                window.location.href = '/organizations';
            } else {
                loadOrgs();
            }
        }).catch(function (error) {
            toast(error.message, 'error');
        });
    }

    // ------------------------------------------------------------------
    //  Detail mode
    // ------------------------------------------------------------------
    var ab = { peers: [], tags: [], enabled: true, flags: {}, showJson: false };

    function activateTab (name) {
        Array.prototype.forEach.call(root.querySelectorAll('.org-tab'), function (tab) {
            tab.classList.toggle('active', tab.getAttribute('data-tab') === name);
        });
        Array.prototype.forEach.call(root.querySelectorAll('.org-tab-content'), function (panel) {
            if (panel.getAttribute('data-tab-content') === name) {
                panel.removeAttribute('hidden');
            } else {
                panel.setAttribute('hidden', '');
            }
        });
    }

    function initDetail () {
        Array.prototype.forEach.call(root.querySelectorAll('.org-tab'), function (tab) {
            tab.addEventListener('click', function () { activateTab(tab.getAttribute('data-tab')); });
        });
        var initial = (root.getAttribute('data-active-tab') || '').trim();
        if (['users', 'devices', 'invitations', 'settings', 'address-book', 'device-groups'].indexOf(initial) === -1) {
            initial = 'users';
        }
        activateTab(initial);

        var teamId = byId('org-team-id');
        if (teamId) teamId.textContent = orgId;

        var editBtn = byId('org-edit');
        if (editBtn) editBtn.addEventListener('click', function () { openOrgModal(state.currentOrg || { id: orgId }); });
        var deleteBtn = byId('org-delete');
        if (deleteBtn) deleteBtn.addEventListener('click', function () { deleteOrg({ id: orgId }); });
        var addUserBtn = byId('org-add-user');
        if (addUserBtn) addUserBtn.addEventListener('click', openAddUserModal);
        var assignBtn = byId('org-assign-device');
        if (assignBtn) assignBtn.addEventListener('click', openAssignDeviceModal);
        var inviteBtn = byId('org-create-invite');
        if (inviteBtn) inviteBtn.addEventListener('click', openInviteModal);
        var settingsBtn = byId('org-settings-save');
        if (settingsBtn) settingsBtn.addEventListener('click', saveSettings);
        var abAdd = byId('org-ab-add-peer');
        if (abAdd) {
            abAdd.addEventListener('click', function () {
                syncPeers();
                ab.peers.push({ id: '', alias: '', tags: [] });
                renderPeers();
            });
        }
        var abToggle = byId('org-ab-toggle-json');
        if (abToggle) abToggle.addEventListener('click', toggleAbJson);
        var abSave = byId('org-ab-save');
        if (abSave) abSave.addEventListener('click', saveAddressBook);
        var abImport = byId('org-ab-import');
        if (abImport) abImport.addEventListener('click', importOrgDevices);
        var groupCreate = byId('org-group-create');
        if (groupCreate) groupCreate.addEventListener('click', openGroupModal);

        loadOrgHeader();
        loadUsers();
        loadDevices();
        loadInvitations();
        loadSettings();
        loadAddressBook();
        loadDeviceGroups();
    }

    function loadOrgHeader () {
        return api('GET', '/api/org/' + encodeURIComponent(orgId)).then(function (org) {
            state.currentOrg = org;
            var name = byId('org-detail-name');
            if (name) name.textContent = org.name || org.slug || org.id;
            var slug = byId('org-detail-slug');
            if (slug) slug.textContent = org.slug || '';
        }).catch(function (error) {
            toast(msg('loadingFailed', 'Failed to load organization data') + ': ' + error.message, 'error');
        });
    }

    // ------------------------------------------------------------------
    //  Users tab
    // ------------------------------------------------------------------
    function loadUsers () {
        return api('GET', orgApi('/users')).then(function (payload) {
            var users = (payload && payload.users) || [];
            var count = byId('org-users-count');
            if (count) count.textContent = String(users.length);
            var tbody = byId('org-users-body');
            if (!tbody) return;
            tbody.textContent = '';
            if (!users.length) {
                tableEmpty(tbody, 6, msg('noUsers', 'No users in this organization.'));
                return;
            }
            users.forEach(function (user) {
                var row = el('tr');
                var nameCell = el('td');
                nameCell.appendChild(el('strong', null, user.username || ''));
                row.appendChild(nameCell);
                appendCell(row, user.display_name);
                appendCell(row, user.email);
                var roleCell = el('td');
                var roleClass = String(user.role || 'user').replace(/[^a-z0-9_-]/gi, '');
                roleCell.appendChild(el('span', 'role-badge role-' + roleClass, roleLabel(user.role)));
                row.appendChild(roleCell);
                appendCell(row, formatDate(user.last_login));
                var actions = el('td', 'col-actions');
                if (can.manageUsers) {
                    var editBtn = iconButton('edit', msg('editRole', 'Edit Role'));
                    editBtn.addEventListener('click', function () { openRoleModal(user); });
                    actions.appendChild(editBtn);
                    var removeBtn = iconButton('person_remove', msg('removeLabel', 'Remove'), 'btn-danger');
                    removeBtn.addEventListener('click', function () { removeUser(user); });
                    actions.appendChild(removeBtn);
                }
                row.appendChild(actions);
                tbody.appendChild(row);
            });
        }).catch(function (error) {
            toast(msg('loadingFailed', 'Failed to load organization data') + ': ' + error.message, 'error');
        });
    }

    function openAddUserModal () {
        api('GET', orgApi('/available-users')).then(function (payload) {
            var available = (payload && payload.users) || [];
            openModal(msg('addUser', 'Add User'), function (body) {
                var tabs = el('div', 'org-modal-tabs');
                var createTab = el('button', 'org-modal-tab active', msg('createNewUser', 'Create New'));
                createTab.type = 'button';
                createTab.setAttribute('data-pane', 'create');
                var existingLabel = msg('addExistingUser', 'Add Existing');
                if (!available.length) existingLabel += ' (' + msg('noneAvailable', 'none') + ')';
                var existingTab = el('button', 'org-modal-tab', existingLabel);
                existingTab.type = 'button';
                existingTab.setAttribute('data-pane', 'existing');
                tabs.appendChild(createTab);
                tabs.appendChild(existingTab);
                body.appendChild(tabs);

                var createPane = el('div', 'org-form');
                var username = el('input', 'form-input');
                username.type = 'text';
                username.id = 'org-modal-username';
                modalGroup(createPane, msg('username', 'Username'), username);
                var password = el('input', 'form-input');
                password.type = 'password';
                password.id = 'org-modal-password';
                modalGroup(createPane, msg('password', 'Password'), password);
                var roleSelect = roleOptions('user');
                roleSelect.id = 'org-modal-user-role';
                modalGroup(createPane, msg('role', 'Role'), roleSelect);
                body.appendChild(createPane);

                var existingPane = el('div', 'org-form');
                existingPane.hidden = true;
                if (available.length) {
                    var userSelect = el('select', 'form-input');
                    userSelect.id = 'org-modal-existing';
                    var emptyOption = el('option', null, '— ' + msg('selectUser', 'Select user') + ' —');
                    emptyOption.value = '';
                    userSelect.appendChild(emptyOption);
                    available.forEach(function (user) {
                        var option = el('option', null, (user.username || '') + ' (' + roleLabel(user.role) + ')');
                        option.value = String(user.id);
                        userSelect.appendChild(option);
                    });
                    modalGroup(existingPane, msg('selectUser', 'Select user'), userSelect);
                    var existingRole = roleOptions('user');
                    existingRole.id = 'org-modal-existing-role';
                    modalGroup(existingPane, msg('orgRole', 'Organization Role'), existingRole);
                    existingPane.appendChild(el('p', 'settings-row-hint', msg('linkUserHint', 'Selected user will be linked to this organization using their server account credentials.')));
                } else {
                    existingPane.appendChild(el('p', 'org-muted', msg('noAvailableUsers', 'All server users are already linked to this organization.')));
                }
                body.appendChild(existingPane);

                function showPane (name) {
                    createTab.classList.toggle('active', name === 'create');
                    existingTab.classList.toggle('active', name === 'existing');
                    createPane.hidden = name !== 'create';
                    existingPane.hidden = name !== 'existing';
                }
                createTab.addEventListener('click', function () { showPane('create'); });
                existingTab.addEventListener('click', function () { showPane('existing'); });
            }, function () {
                var active = modalBody.querySelector('.org-modal-tab.active');
                var pane = active ? active.getAttribute('data-pane') : 'create';
                if (pane === 'create') {
                    var username = byId('org-modal-username').value.trim();
                    var password = byId('org-modal-password').value;
                    var role = byId('org-modal-user-role').value || 'user';
                    if (!username || !password) return;
                    return api('POST', orgApi('/users'), { username: username, password: password, role: role }).then(function () {
                        closeModal();
                        toast(msg('userAdded', 'User added'), 'success');
                        loadUsers();
                    });
                }
                var userId = byId('org-modal-existing') ? byId('org-modal-existing').value : '';
                var existingRole = byId('org-modal-existing-role') ? byId('org-modal-existing-role').value : 'user';
                if (!userId) {
                    toast(msg('selectUser', 'Select user'), 'warning');
                    return;
                }
                return api('POST', orgApi('/members'), { user_id: parseInt(userId, 10), role: existingRole }).then(function () {
                    closeModal();
                    toast(msg('userLinked', 'User linked to organization'), 'success');
                    loadUsers();
                });
            });
        }).catch(function (error) {
            toast(error.message, 'error');
        });
    }

    function openRoleModal (user) {
        openModal(msg('editRole', 'Edit Role'), function (body) {
            var form = el('div', 'org-form');
            var select = roleOptions(String(user.role || 'user'));
            select.id = 'org-modal-role';
            modalGroup(form, msg('role', 'Role'), select);
            body.appendChild(form);
        }, function () {
            var role = byId('org-modal-role').value;
            return api('PUT', orgApi('/users/' + encodeURIComponent(user.id)), { role: role }).then(function () {
                closeModal();
                toast(msg('userUpdated', 'User role updated'), 'success');
                loadUsers();
            });
        });
    }

    function removeUser (user) {
        if (!window.confirm(msg('confirmRemoveUser', 'Remove this user from the organization?'))) return;
        api('DELETE', orgApi('/users/' + encodeURIComponent(user.id))).then(function () {
            toast(msg('userRemoved', 'User removed'), 'success');
            loadUsers();
        }).catch(function (error) {
            toast(error.message, 'error');
        });
    }

    // ------------------------------------------------------------------
    //  Devices tab
    // ------------------------------------------------------------------
    function loadDevices () {
        return api('GET', orgApi('/devices')).then(function (payload) {
            var devices = (payload && payload.devices) || [];
            var count = byId('org-devices-count');
            if (count) count.textContent = String(devices.length);
            var tbody = byId('org-devices-body');
            if (!tbody) return;
            tbody.textContent = '';
            if (!devices.length) {
                tableEmpty(tbody, 6, msg('noDevices', 'No devices assigned to this organization.'));
                return;
            }
            devices.forEach(function (device) {
                var row = el('tr');
                appendCell(row, device.device_id);
                appendCell(row, device.department);
                appendCell(row, device.building);
                appendCell(row, device.location);
                appendCell(row, device.assigned_user_id);
                var actions = el('td', 'col-actions');
                if (can.manageDevices) {
                    var removeBtn = iconButton('link_off', msg('confirmUnassignDevice', 'Unassign'), 'btn-danger');
                    removeBtn.addEventListener('click', function () { unassignDevice(device); });
                    actions.appendChild(removeBtn);
                }
                row.appendChild(actions);
                tbody.appendChild(row);
            });
        }).catch(function (error) {
            toast(msg('loadingFailed', 'Failed to load organization data') + ': ' + error.message, 'error');
        });
    }

    function openAssignDeviceModal () {
        openModal(msg('assignDevice', 'Assign Device'), function (body) {
            var form = el('div', 'org-form');
            var deviceId = el('input', 'form-input');
            deviceId.type = 'text';
            deviceId.id = 'org-modal-device-id';
            modalGroup(form, msg('deviceId', 'Device ID'), deviceId);
            var department = el('input', 'form-input');
            department.type = 'text';
            department.id = 'org-modal-device-dept';
            modalGroup(form, msg('department', 'Department'), department);
            var building = el('input', 'form-input');
            building.type = 'text';
            building.id = 'org-modal-device-building';
            modalGroup(form, msg('building', 'Building'), building);
            body.appendChild(form);
        }, function () {
            var deviceId = byId('org-modal-device-id').value.trim();
            if (!deviceId) return;
            var payload = {
                device_id: deviceId,
                department: byId('org-modal-device-dept').value.trim(),
                building: byId('org-modal-device-building').value.trim()
            };
            return api('POST', orgApi('/devices'), payload).then(function () {
                closeModal();
                toast(msg('deviceAssigned', 'Device assigned'), 'success');
                loadDevices();
            });
        });
    }

    function unassignDevice (device) {
        if (!window.confirm(msg('confirmUnassignDevice', 'Unassign this device from the organization?'))) return;
        api('DELETE', orgApi('/devices/' + encodeURIComponent(device.device_id))).then(function () {
            toast(msg('deviceUnassigned', 'Device unassigned'), 'success');
            loadDevices();
        }).catch(function (error) {
            toast(error.message, 'error');
        });
    }

    // ------------------------------------------------------------------
    //  Invitations tab
    // ------------------------------------------------------------------
    function loadInvitations () {
        return api('GET', orgApi('/invitations')).then(function (payload) {
            var invitations = (payload && payload.invitations) || [];
            var count = byId('org-invitations-count');
            if (count) count.textContent = String(invitations.length);
            var tbody = byId('org-invitations-body');
            if (!tbody) return;
            tbody.textContent = '';
            if (!invitations.length) {
                tableEmpty(tbody, 5, msg('noInvitations', 'No invitations.'));
                return;
            }
            invitations.forEach(function (invitation) {
                var row = el('tr');
                var tokenCell = el('td');
                var token = String(invitation.token || '');
                tokenCell.appendChild(el('code', null, token ? token.slice(0, 16) + '…' : '—'));
                row.appendChild(tokenCell);
                appendCell(row, invitation.email);
                var roleCell = el('td');
                var roleClass = String(invitation.role || 'user').replace(/[^a-z0-9_-]/gi, '');
                roleCell.appendChild(el('span', 'role-badge role-' + roleClass, roleLabel(invitation.role)));
                row.appendChild(roleCell);
                appendCell(row, formatDate(invitation.expires_at));
                appendCell(row, invitation.used_at ? formatDate(invitation.used_at) : '—');
                tbody.appendChild(row);
            });
        }).catch(function (error) {
            toast(msg('loadingFailed', 'Failed to load organization data') + ': ' + error.message, 'error');
        });
    }

    function openInviteModal () {
        openModal(msg('createInvitation', 'Create Invitation'), function (body) {
            var form = el('div', 'org-form');
            var email = el('input', 'form-input');
            email.type = 'email';
            email.id = 'org-modal-invite-email';
            email.placeholder = 'optional';
            modalGroup(form, msg('email', 'Email'), email);
            var roleSelect = roleOptions('user');
            roleSelect.id = 'org-modal-invite-role';
            modalGroup(form, msg('role', 'Role'), roleSelect);
            var hours = el('input', 'form-input');
            hours.type = 'number';
            hours.id = 'org-modal-invite-hours';
            hours.min = '1';
            hours.max = '720';
            hours.value = '72';
            modalGroup(form, msg('expiresHours', 'Expiration (hours)'), hours);
            body.appendChild(form);
        }, function () {
            var email = byId('org-modal-invite-email').value.trim();
            var role = byId('org-modal-invite-role').value || 'user';
            var hours = parseInt(byId('org-modal-invite-hours').value, 10) || 72;
            return api('POST', orgApi('/invite'), { email: email, role: role, expires_in_hours: hours }).then(function () {
                closeModal();
                toast(msg('invitationCreated', 'Invitation created'), 'success');
                loadInvitations();
            });
        });
    }

    // ------------------------------------------------------------------
    //  Settings tab
    // ------------------------------------------------------------------
    function loadSettings () {
        return api('GET', orgApi('/settings')).then(function (payload) {
            var settings = (payload && payload.settings) || [];
            var values = {};
            settings.forEach(function (setting) {
                values[setting.key] = setting.value;
            });
            function apply (id, value) {
                var field = byId(id);
                if (field && value !== undefined && value !== null) field.value = value;
            }
            apply('org-setting-connection-policy', values.connection_policy);
            apply('org-setting-allow-file-transfer', values.allow_file_transfer);
            apply('org-setting-allow-clipboard', values.allow_clipboard);
            apply('org-setting-max-session', values.max_session_duration_min);
            var tbody = byId('org-raw-settings-body');
            if (!tbody) return;
            tbody.textContent = '';
            settings.forEach(function (setting) {
                var row = el('tr');
                var keyCell = el('td');
                keyCell.appendChild(el('code', null, setting.key || ''));
                row.appendChild(keyCell);
                appendCell(row, setting.value);
                tbody.appendChild(row);
            });
        }).catch(function (error) {
            toast(msg('loadingFailed', 'Failed to load organization data') + ': ' + error.message, 'error');
        });
    }

    function saveSettings () {
        var entries = [
            { key: 'connection_policy', value: byId('org-setting-connection-policy').value || 'unattended' },
            { key: 'allow_file_transfer', value: byId('org-setting-allow-file-transfer').value || 'true' },
            { key: 'allow_clipboard', value: byId('org-setting-allow-clipboard').value || 'true' },
            { key: 'max_session_duration_min', value: byId('org-setting-max-session').value || '120' }
        ];
        var button = byId('org-settings-save');
        if (button) button.disabled = true;
        var chain = Promise.resolve();
        entries.forEach(function (entry) {
            chain = chain.then(function () {
                return api('PUT', orgApi('/settings'), entry);
            });
        });
        chain.then(function () {
            toast(msg('settingsSaved', 'Settings saved'), 'success');
            return loadSettings();
        }).catch(function (error) {
            toast(error.message, 'error');
        }).then(function () {
            if (button) button.disabled = false;
        });
    }

    // ------------------------------------------------------------------
    //  Address book tab
    // ------------------------------------------------------------------
    function splitTags (raw) {
        return String(raw || '').split(',').map(function (tag) { return tag.trim(); }).filter(Boolean);
    }

    function parseAddressBook (raw) {
        if (!raw || raw === '{}') return { peers: [], tags: [] };
        if (typeof raw === 'object') return raw;
        try { return JSON.parse(raw); } catch (e) { return { peers: [], tags: [] }; }
    }

    function loadAddressBook () {
        return Promise.all([
            api('GET', orgApi('/address-book')),
            api('GET', orgApi('/peer-credentials')).catch(function () { return { credentials: [] }; })
        ]).then(function (results) {
            var data = results[0] || {};
            var flags = {};
            ((results[1] && results[1].credentials) || []).forEach(function (row) {
                var id = String(row.peer_id || '').trim();
                if (id && row.password_set !== false) flags[id] = true;
            });
            var parsed = parseAddressBook(data.data);
            ab.enabled = data.enabled !== false;
            ab.peers = Array.isArray(parsed.peers) ? parsed.peers.map(function (peer) {
                return {
                    id: String(peer.id || '').trim(),
                    alias: String(peer.alias || '').trim(),
                    tags: Array.isArray(peer.tags) ? peer.tags.map(String) : []
                };
            }) : [];
            ab.tags = Array.isArray(parsed.tags) ? parsed.tags.map(String) : [];
            ab.flags = flags;
            ab.showJson = false;
            var enabled = byId('org-ab-enabled');
            if (enabled) enabled.checked = ab.enabled;
            var tags = byId('org-ab-tags');
            if (tags) tags.value = ab.tags.join(', ');
            var json = byId('org-ab-json');
            if (json) json.value = JSON.stringify({ peers: ab.peers, tags: ab.tags }, null, 2);
            renderPeers();
        }).catch(function (error) {
            toast(msg('loadingFailed', 'Failed to load organization data') + ': ' + error.message, 'error');
        });
    }

    function syncPeers () {
        var rows = root.querySelectorAll('#org-ab-peers-body tr[data-index]');
        ab.peers = Array.prototype.map.call(rows, function (row) {
            var idField = row.querySelector('.org-ab-peer-id');
            var aliasField = row.querySelector('.org-ab-peer-alias');
            var tagsField = row.querySelector('.org-ab-peer-tags');
            return {
                id: idField ? idField.value.trim() : '',
                alias: aliasField ? aliasField.value.trim() : '',
                tags: tagsField ? splitTags(tagsField.value) : []
            };
        }).filter(function (peer) { return peer.id; });
    }

    function renderPeers () {
        var tbody = byId('org-ab-peers-body');
        if (!tbody) return;
        tbody.textContent = '';
        if (!ab.peers.length) {
            var row = el('tr');
            var cell = el('td', 'org-ab-empty', msg('abNoPeers', 'No contacts yet — add a device ID or import organization devices.'));
            cell.colSpan = 5;
            row.appendChild(cell);
            tbody.appendChild(row);
            return;
        }
        ab.peers.forEach(function (peer, index) {
            var row = el('tr');
            row.setAttribute('data-index', String(index));

            var idCell = el('td');
            var idInput = el('input', 'form-input org-ab-peer-id');
            idInput.type = 'text';
            idInput.maxLength = 64;
            idInput.value = peer.id || '';
            idInput.disabled = !can.edit;
            idCell.appendChild(idInput);
            row.appendChild(idCell);

            var aliasCell = el('td');
            var aliasInput = el('input', 'form-input org-ab-peer-alias');
            aliasInput.type = 'text';
            aliasInput.maxLength = 120;
            aliasInput.value = peer.alias || '';
            aliasInput.disabled = !can.edit;
            aliasCell.appendChild(aliasInput);
            row.appendChild(aliasCell);

            var tagsCell = el('td');
            var tagsInput = el('input', 'form-input org-ab-peer-tags');
            tagsInput.type = 'text';
            tagsInput.value = (peer.tags || []).join(', ');
            tagsInput.disabled = !can.edit;
            tagsCell.appendChild(tagsInput);
            row.appendChild(tagsCell);

            var passwordCell = el('td', 'org-ab-password-cell');
            var isSet = !!(peer.id && ab.flags[peer.id]);
            passwordCell.appendChild(el('span', 'org-ab-password-flag' + (isSet ? ' is-set' : ''), isSet ? msg('abPasswordSet', 'Set') : msg('abPasswordUnset', 'Not set')));
            if (can.edit) {
                var setBtn = iconButton('lock', msg('abSetPassword', 'Set password'), 'btn-secondary');
                setBtn.addEventListener('click', function () {
                    syncPeers();
                    var current = ab.peers[index];
                    if (current) setPeerPassword(current);
                });
                var clearBtn = iconButton('lock_open', msg('abClearPassword', 'Clear password'), 'btn-secondary');
                clearBtn.disabled = !isSet;
                clearBtn.addEventListener('click', function () {
                    syncPeers();
                    var current = ab.peers[index];
                    if (current) clearPeerPassword(current);
                });
                passwordCell.appendChild(setBtn);
                passwordCell.appendChild(clearBtn);
            }
            row.appendChild(passwordCell);

            var actionCell = el('td', 'org-ab-actions');
            if (can.edit) {
                var removeBtn = iconButton('delete', msg('removeLabel', 'Remove'), 'btn-danger');
                removeBtn.addEventListener('click', function () {
                    syncPeers();
                    ab.peers.splice(index, 1);
                    renderPeers();
                });
                actionCell.appendChild(removeBtn);
            }
            row.appendChild(actionCell);
            tbody.appendChild(row);
        });
    }

    function setPeerPassword (peer) {
        var id = String(peer.id || '').trim();
        if (!id) {
            toast(msg('abPeerIdRequired', 'Enter a device ID before setting a password'), 'error');
            return;
        }
        var password = window.prompt(msg('abSetPasswordPrompt', 'Enter the permanent unattended password for this workstation:'));
        if (password === null) return;
        password = String(password).trim();
        if (!password) {
            toast(msg('abPasswordRequired', 'Password cannot be empty'), 'error');
            return;
        }
        api('PUT', orgApi('/peer-credentials/' + encodeURIComponent(id)), { password: password }).then(function () {
            ab.flags[id] = true;
            toast(msg('abPasswordSaved', 'Preset password saved (encrypted)'), 'success');
            renderPeers();
        }).catch(function (error) {
            toast(error.message || msg('abPasswordSaveFailed', 'Failed to save preset password'), 'error');
        });
    }

    function clearPeerPassword (peer) {
        var id = String(peer.id || '').trim();
        if (!id) return;
        if (!window.confirm(msg('abClearPasswordConfirm', 'Clear the stored preset password for this contact?'))) return;
        api('DELETE', orgApi('/peer-credentials/' + encodeURIComponent(id))).then(function () {
            delete ab.flags[id];
            toast(msg('abPasswordCleared', 'Preset password cleared'), 'success');
            renderPeers();
        }).catch(function (error) {
            toast(error.message || msg('abPasswordClearFailed', 'Failed to clear preset password'), 'error');
        });
    }

    function buildAbPayloadStructured () {
        syncPeers();
        var tags = splitTags(byId('org-ab-tags').value);
        var peers = ab.peers.map(function (peer) {
            var entry = { id: String(peer.id || '').trim() };
            if (peer.alias) entry.alias = peer.alias;
            if (peer.tags && peer.tags.length) entry.tags = peer.tags;
            return entry;
        }).filter(function (peer) { return peer.id; });
        return { peers: peers, tags: tags };
    }

    function readAbJson () {
        var raw = byId('org-ab-json').value.trim() || '{}';
        var parsed = JSON.parse(raw);
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
            throw new Error(msg('abInvalidJson', 'Address book must be valid JSON'));
        }
        if (parsed.peers && !Array.isArray(parsed.peers)) {
            throw new Error(msg('abPeersArrayRequired', 'Address book peers must be an array'));
        }
        if (parsed.tags && !Array.isArray(parsed.tags)) {
            throw new Error(msg('abTagsArrayRequired', 'Address book tags must be an array'));
        }
        return parsed;
    }

    function buildAbPayload () {
        return ab.showJson ? readAbJson() : buildAbPayloadStructured();
    }

    function toggleAbJson () {
        var wrap = byId('org-ab-json-wrap');
        var label = byId('org-ab-toggle-label');
        var structured = byId('org-ab-structured');
        if (!ab.showJson) {
            var payload = buildAbPayloadStructured();
            byId('org-ab-json').value = JSON.stringify(payload, null, 2);
            ab.showJson = true;
            if (wrap) wrap.hidden = false;
            if (structured) structured.hidden = true;
            if (label) label.textContent = msg('abHideJson', 'Structured editor');
            return;
        }
        var parsed;
        try {
            parsed = readAbJson();
        } catch (error) {
            toast(error.message || msg('abInvalidJson', 'Address book must be valid JSON'), 'error');
            return;
        }
        ab.peers = Array.isArray(parsed.peers) ? parsed.peers.map(function (peer) {
            return {
                id: String(peer.id || '').trim(),
                alias: String(peer.alias || '').trim(),
                tags: Array.isArray(peer.tags) ? peer.tags.map(String) : []
            };
        }).filter(function (peer) { return peer.id; }) : [];
        ab.tags = Array.isArray(parsed.tags) ? parsed.tags.map(String) : [];
        var tagsField = byId('org-ab-tags');
        if (tagsField) tagsField.value = ab.tags.join(', ');
        renderPeers();
        ab.showJson = false;
        if (wrap) wrap.hidden = true;
        if (structured) structured.removeAttribute('hidden');
        if (label) label.textContent = msg('abShowJson', 'Advanced JSON');
    }

    function saveAddressBook () {
        var data;
        try {
            data = buildAbPayload();
        } catch (error) {
            toast(error.message || msg('abInvalidJson', 'Address book must be valid JSON'), 'error');
            return;
        }
        var enabled = byId('org-ab-enabled');
        api('PUT', orgApi('/address-book'), { data: data, enabled: !!(enabled && enabled.checked) }).then(function () {
            ab.enabled = !!(enabled && enabled.checked);
            toast(msg('abSaved', 'Address book saved'), 'success');
        }).catch(function (error) {
            toast(error.message || msg('abSaveFailed', 'Failed to save address book'), 'error');
        });
    }

    function importOrgDevices () {
        var data;
        try {
            data = buildAbPayload();
        } catch (error) {
            toast(error.message || msg('abInvalidJson', 'Address book must be valid JSON'), 'error');
            return;
        }
        Promise.all([
            api('GET', orgApi('/devices')),
            api('GET', '/api/panel/device-groups').catch(function () { return { groups: [] }; })
        ]).then(function (results) {
            var devices = (results[0] && results[0].devices) || [];
            var groups = ((results[1] && results[1].groups) || []).filter(function (group) {
                return String(group.team_id || '').trim() === orgId;
            });
            var peerLists = groups.map(function (group) {
                return api('GET', '/api/panel/device-groups/' + encodeURIComponent(group.guid) + '/peers')
                    .then(function (payload) { return (payload && payload.peers) || []; })
                    .catch(function () { return []; });
            });
            return Promise.all(peerLists).then(function (lists) {
                var peers = Array.isArray(data.peers) ? data.peers : [];
                var seen = {};
                peers.forEach(function (peer) {
                    var id = String(peer.id || '').trim();
                    if (id) seen[id] = true;
                });
                var incoming = {};
                var order = [];
                function consider (rawId, rawAlias) {
                    var id = String(rawId || '').trim();
                    if (!id || id.length > 128 || seen[id] || Object.prototype.hasOwnProperty.call(incoming, id)) return;
                    incoming[id] = String(rawAlias || '').trim().slice(0, 120);
                    order.push(id);
                }
                devices.forEach(function (device) {
                    var id = String(device.device_id || '').trim();
                    consider(id, device.assigned_user_id || device.department || device.location || device.building || id);
                });
                lists.forEach(function (ids) {
                    ids.forEach(function (rawId) { consider(rawId, rawId); });
                });
                order.forEach(function (id) {
                    peers.push({ id: id, alias: incoming[id] || id });
                    seen[id] = true;
                });
                data.peers = peers;
                data.tags = Array.isArray(data.tags) ? data.tags : [];
                ab.peers = peers.map(function (peer) {
                    return {
                        id: String(peer.id || '').trim(),
                        alias: String(peer.alias || '').trim(),
                        tags: Array.isArray(peer.tags) ? peer.tags.map(String) : []
                    };
                });
                ab.tags = data.tags;
                if (ab.showJson) {
                    byId('org-ab-json').value = JSON.stringify(data, null, 2);
                } else {
                    var tagsField = byId('org-ab-tags');
                    if (tagsField) tagsField.value = ab.tags.join(', ');
                    renderPeers();
                }
                toast(order.length ? msg('abImported', 'Organization devices imported') : msg('abImportNone', 'No new organization devices to import'), order.length ? 'success' : 'info');
            });
        }).catch(function (error) {
            toast(error.message || msg('loadingFailed', 'Failed to load organization data'), 'error');
        });
    }

    // ------------------------------------------------------------------
    //  Device groups tab
    // ------------------------------------------------------------------
    function groupTypeLabel (group) {
        if ((group.source_type || 'manual') === 'tag' && group.tag_filter) {
            return msg('groupTypeTag', 'Tag') + ': ' + group.tag_filter;
        }
        return msg('groupTypeManual', 'Manual');
    }

    function renderGroupsTable (container, groups, userGroupNames, emptyText) {
        container.textContent = '';
        if (!groups.length) {
            container.appendChild(el('p', 'org-groups-empty', emptyText));
            return;
        }
        var wrap = el('div', 'table-wrapper');
        var table = el('table', 'data-table org-groups-table');
        var thead = el('thead');
        var headRow = el('tr');
        [msg('groupName', 'Name'), msg('groupType', 'Type'), msg('groupMembers', 'Devices'), msg('groupAllowedUserGroups', 'Allowed user groups')].forEach(function (label) {
            headRow.appendChild(el('th', null, label));
        });
        thead.appendChild(headRow);
        table.appendChild(thead);
        var tbody = el('tbody');
        groups.forEach(function (group) {
            var row = el('tr');
            var nameCell = el('td');
            nameCell.appendChild(el('strong', null, group.name || group.guid || ''));
            if (group.note) nameCell.appendChild(el('div', 'org-group-note', group.note));
            row.appendChild(nameCell);
            appendCell(row, groupTypeLabel(group));
            appendCell(row, String(group.member_count || 0));
            var allowed = (group.allowed_groups || []).map(function (guid) {
                return userGroupNames[guid] || guid;
            }).filter(Boolean).join(', ');
            appendCell(row, allowed || '—');
            tbody.appendChild(row);
        });
        table.appendChild(tbody);
        wrap.appendChild(table);
        container.appendChild(wrap);
    }

    function renderUserGroups (container, groups) {
        container.textContent = '';
        if (!groups.length) {
            container.appendChild(el('p', 'org-groups-empty', msg('noOrgUserGroups', 'No user groups linked to this organization.')));
            return;
        }
        var wrap = el('div', 'table-wrapper');
        var table = el('table', 'data-table org-groups-table');
        var thead = el('thead');
        var headRow = el('tr');
        headRow.appendChild(el('th', null, msg('groupName', 'Name')));
        headRow.appendChild(el('th', null, msg('userGroupMembers', 'Members')));
        thead.appendChild(headRow);
        table.appendChild(thead);
        var tbody = el('tbody');
        groups.forEach(function (group) {
            var row = el('tr');
            var nameCell = el('td');
            nameCell.appendChild(el('strong', null, group.name || group.guid || ''));
            if (group.note) nameCell.appendChild(el('div', 'org-group-note', group.note));
            row.appendChild(nameCell);
            appendCell(row, String(group.member_count || 0));
            tbody.appendChild(row);
        });
        table.appendChild(tbody);
        wrap.appendChild(table);
        container.appendChild(wrap);
    }

    function loadDeviceGroups () {
        return Promise.all([
            api('GET', '/api/panel/device-groups').catch(function () { return { groups: [] }; }),
            api('GET', '/api/user-groups').catch(function () { return { data: [] }; })
        ]).then(function (results) {
            var allGroups = (results[0] && results[0].groups) || [];
            var allUserGroups = (results[1] && results[1].data) || [];
            var userGroupNames = {};
            allUserGroups.forEach(function (group) {
                if (group.guid) userGroupNames[group.guid] = group.name || group.guid;
            });
            var teamGroups = allGroups.filter(function (group) {
                return String(group.team_id || '').trim() === orgId;
            });
            var teamUserGroups = allUserGroups.filter(function (group) {
                return String(group.team_id || '').trim() === orgId;
            });
            var groupContainer = byId('org-device-groups-list');
            if (groupContainer) {
                renderGroupsTable(groupContainer, teamGroups, userGroupNames, msg('noOrgDeviceGroups', 'No device groups are linked to this organization yet.'));
            }
            var userContainer = byId('org-user-groups-list');
            if (userContainer) renderUserGroups(userContainer, teamUserGroups);
        }).catch(function (error) {
            toast(msg('loadingFailed', 'Failed to load organization data') + ': ' + error.message, 'error');
        });
    }

    function openGroupModal () {
        var orgName = (state.currentOrg && state.currentOrg.name) || '';
        var defaultName = orgName
            ? orgName + ' — ' + msg('groupDevicesSuffix', 'devices')
            : msg('createOrgDeviceGroup', 'Create device group');
        openModal(msg('createOrgDeviceGroup', 'Create device group'), function (body) {
            var form = el('div', 'org-form');
            var name = el('input', 'form-input');
            name.type = 'text';
            name.id = 'org-modal-group-name';
            name.maxLength = 80;
            name.value = defaultName;
            modalGroup(form, msg('groupName', 'Name'), name);
            form.appendChild(el('p', 'settings-row-hint', msg('linkTeamIdHint', 'The group will be linked to this organization automatically (team ID = organization ID).')));
            body.appendChild(form);
        }, function () {
            var name = byId('org-modal-group-name').value.trim();
            if (!name) {
                toast(msg('groupNameRequired', 'Group name is required'), 'error');
                return;
            }
            return api('POST', '/api/panel/device-groups', { name: name, team_id: orgId, source_type: 'manual' }).then(function () {
                closeModal();
                toast(msg('orgDeviceGroupCreated', 'Device group created'), 'success');
                loadDeviceGroups();
            });
        });
    }

    // ------------------------------------------------------------------
    //  Init
    // ------------------------------------------------------------------
    if (orgId) {
        initDetail();
    } else {
        var createBtn = byId('org-create');
        if (createBtn) createBtn.addEventListener('click', function () { openOrgModal(null); });
        loadOrgs();
    }
})();
