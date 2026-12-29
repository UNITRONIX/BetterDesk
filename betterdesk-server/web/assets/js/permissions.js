/* BetterDesk Go console — role permission matrix. */
(function () {
    'use strict';

    var page = document.getElementById('permissions-page');
    if (!page) return;

    var CATEGORIES = [
        { id: 'Device', icon: 'devices', permissions: [
            'device.view', 'device.connect', 'device.edit', 'device.delete', 'device.ban',
            'device.change_id', 'device.connection_mode',
            'remote_target.view', 'remote_target.connect', 'remote_target.edit',
            'remote_target.delete', 'remote_target.test'
        ] },
        { id: 'User', icon: 'group', permissions: ['user.view', 'user.create', 'user.edit', 'user.delete'] },
        { id: 'Server', icon: 'dns', permissions: ['server.config', 'server.keys', 'server.attestation'] },
        { id: 'Organizations', icon: 'corporate_fare', permissions: [
            'org.create', 'org.edit', 'org.delete', 'org.manage_users', 'org.manage_devices'
        ] },
        { id: 'Audit', icon: 'policy', permissions: ['audit.view', 'metrics.view', 'blocklist.edit'] },
        { id: 'CDAP', icon: 'hub', permissions: ['cdap.view', 'cdap.command', 'cdap.terminal', 'cdap.files'] },
        { id: 'Enrollment', icon: 'how_to_reg', permissions: ['enrollment.manage', 'enrollment.approve'] },
        { id: 'Chat', icon: 'chat', permissions: ['chat.access'] },
        { id: 'Branding', icon: 'palette', permissions: ['branding.edit'] }
    ];

    var ROLE_ICONS = {
        super_admin: 'shield_person',
        admin: 'admin_panel_settings',
        server_admin: 'dns',
        global_admin: 'public',
        operator: 'engineering',
        viewer: 'visibility',
        pro: 'star'
    };

    var state = {
        roles: [],
        allPermissions: [],
        overrides: [],
        selectedRole: '',
        effective: {}
    };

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

    function humanize (permission) {
        var text = permission.replace(/[._]/g, ' ');
        return text.charAt(0).toUpperCase() + text.slice(1);
    }

    function loadRoles () {
        return api('/api/roles').then(function (payload) {
            state.roles = (payload && payload.roles) || [];
            state.allPermissions = (payload && payload.all_permissions) || [];
            populateRoleSelect();
        });
    }

    function loadOverrides () {
        return api('/api/role-permissions').then(function (payload) {
            state.overrides = (payload && payload.overrides) || [];
        });
    }

    function loadEffective (role) {
        return api('/api/roles/' + encodeURIComponent(role) + '/permissions').then(function (payload) {
            var permissions = (payload && payload.permissions) || [];
            state.effective = {};
            permissions.forEach(function (permission) { state.effective[permission] = true; });
        });
    }

    function populateRoleSelect () {
        var select = document.getElementById('role-select');
        if (!select) return;
        while (select.options.length > 1) select.remove(1);
        state.roles.forEach(function (role) {
            if (['admin', 'super_admin', 'user'].indexOf(role.name) === -1) return;
            var option = document.createElement('option');
            option.value = role.name;
            option.textContent = role.name + ' \u2013 level ' + role.level;
            select.appendChild(option);
        });
        if (state.selectedRole) select.value = state.selectedRole;
    }

    function selectedRoleInfo () {
        for (var i = 0; i < state.roles.length; i++) {
            if (state.roles[i].name === state.selectedRole) return state.roles[i];
        }
        return null;
    }

    function roleOverrides (role) {
        return state.overrides.filter(function (override) { return override.role === role; });
    }

    function renderRoleInfo (role) {
        var banner = document.getElementById('role-info-banner');
        if (!banner) return;
        document.getElementById('role-info-name').textContent = role.name;
        var level = 'Level ' + role.level;
        if (role.is_super_admin) level += ' — full administrator';
        else if (role.is_server_level) level += ' — server level';
        document.getElementById('role-info-level').textContent = level;
        document.getElementById('role-info-icon').textContent = ROLE_ICONS[role.name] || 'shield';
        document.getElementById('role-perm-count').textContent = Object.keys(state.effective).length + '/' + state.allPermissions.length;
        document.getElementById('role-override-count').textContent = roleOverrides(role.name).length;
        banner.classList.remove('hidden');
    }

    function matrixCategories () {
        var known = {};
        var categories = CATEGORIES.map(function (category) {
            category.permissions.forEach(function (permission) { known[permission] = true; });
            return category;
        });
        var other = state.allPermissions.filter(function (permission) { return !known[permission]; });
        if (other.length) categories.push({ id: 'Other', icon: 'extension', permissions: other });
        return categories;
    }

    function toggleFor (permission, granted) {
        var label = el('label', 'toggle-label');
        var input = document.createElement('input');
        input.type = 'checkbox';
        input.className = 'toggle-switch';
        input.setAttribute('data-perm', permission);
        input.checked = Boolean(granted);
        label.appendChild(input);
        return label;
    }

    function revertButton (permission) {
        var button = el('button', 'btn-icon-sm btn-revert');
        button.type = 'button';
        button.setAttribute('data-perm', permission);
        button.title = 'Revert to default';
        button.setAttribute('aria-label', 'Revert ' + permission + ' to default');
        button.appendChild(el('span', 'material-icons', 'undo'));
        return button;
    }

    function renderMatrix (role) {
        var container = document.getElementById('permissions-matrix');
        var empty = document.getElementById('permissions-empty');
        var locked = document.getElementById('permissions-locked');
        var reset = document.getElementById('btn-reset-overrides');
        if (!container) return;

        if (role.is_super_admin) {
            container.classList.add('hidden');
            empty.classList.add('hidden');
            locked.classList.remove('hidden');
            if (reset) reset.disabled = true;
            return;
        }
        locked.classList.add('hidden');
        empty.classList.add('hidden');
        container.classList.remove('hidden');

        var overrideMap = {};
        roleOverrides(role.name).forEach(function (override) { overrideMap[override.permission] = override.granted; });
        var defaultSet = {};
        (role.permissions || []).forEach(function (permission) { defaultSet[permission] = true; });

        var fragment = document.createDocumentFragment();
        matrixCategories().forEach(function (category) {
            var permissions = category.permissions.filter(function (permission) {
                return state.allPermissions.indexOf(permission) >= 0;
            });
            if (!permissions.length) return;

            var block = el('div', 'perm-category');
            var header = el('div', 'perm-category-header');
            header.appendChild(el('span', 'material-icons', category.icon));
            header.appendChild(el('h3', null, category.id));
            block.appendChild(header);

            var body = el('div', 'perm-category-body');
            permissions.forEach(function (permission) {
                var granted = Boolean(state.effective[permission]);
                var isOverride = Object.prototype.hasOwnProperty.call(overrideMap, permission);
                var row = el('div', 'perm-row' + (isOverride ? ' perm-override' : '') + (granted ? ' perm-granted' : ' perm-denied'));

                var info = el('div', 'perm-info');
                info.appendChild(el('span', 'perm-name', humanize(permission)));
                info.appendChild(el('span', 'perm-key', permission));
                if (isOverride) info.appendChild(el('span', 'perm-badge override', 'Custom'));
                else if (defaultSet[permission]) info.appendChild(el('span', 'perm-badge default', 'Default'));
                row.appendChild(info);

                var actions = el('div', 'perm-actions');
                if (isOverride) actions.appendChild(revertButton(permission));
                actions.appendChild(toggleFor(permission, granted));
                row.appendChild(actions);

                body.appendChild(row);
            });
            block.appendChild(body);
            fragment.appendChild(block);
        });
        container.innerHTML = '';
        container.appendChild(fragment);
        if (reset) reset.disabled = roleOverrides(role.name).length === 0;
    }

    function refreshRole () {
        var role = selectedRoleInfo();
        if (!role) return Promise.resolve();
        return Promise.all([loadEffective(role.name), loadOverrides()]).then(function () {
            renderRoleInfo(role);
            renderMatrix(role);
        });
    }

    function onRoleChange (event) {
        state.selectedRole = event.target.value;
        if (!state.selectedRole) return;
        refreshRole().catch(function (error) {
            toast(error.message || 'Could not load permissions', 'error');
        });
    }

    function onToggle (event) {
        var toggle = event.target;
        if (!toggle.classList || !toggle.classList.contains('toggle-switch')) return;
        if (!state.selectedRole) return;
        var permission = toggle.getAttribute('data-perm');
        var granted = toggle.checked;
        toggle.disabled = true;
        api('/api/role-permissions', {
            method: 'POST',
            body: { role: state.selectedRole, permission: permission, granted: granted }
        }).then(function () {
            toast('Permission saved');
            return refreshRole();
        }).catch(function (error) {
            toggle.checked = !granted;
            toast(error.message || 'Could not save permission', 'error');
        }).finally(function () {
            toggle.disabled = false;
        });
    }

    function onRevert (event) {
        var button = event.target.closest ? event.target.closest('.btn-revert') : null;
        if (!button || !state.selectedRole) return;
        var permission = button.getAttribute('data-perm');
        button.disabled = true;
        api('/api/role-permissions/' + encodeURIComponent(state.selectedRole) + '/' + encodeURIComponent(permission), {
            method: 'DELETE'
        }).then(function () {
            toast('Override reverted');
            return refreshRole();
        }).catch(function (error) {
            toast(error.message || 'Could not revert override', 'error');
        }).finally(function () {
            button.disabled = false;
        });
    }

    function resetOverrides () {
        if (!state.selectedRole) return;
        var overrides = roleOverrides(state.selectedRole);
        if (!overrides.length) return;
        if (!window.confirm('Remove all ' + overrides.length + ' custom override(s) for "' + state.selectedRole + '"?')) return;
        var chain = Promise.resolve();
        overrides.forEach(function (override) {
            chain = chain.then(function () {
                return api('/api/role-permissions/' + encodeURIComponent(state.selectedRole) + '/' + encodeURIComponent(override.permission), { method: 'DELETE' });
            });
        });
        chain.then(function () {
            toast('Overrides reset');
            return refreshRole();
        }).catch(function (error) {
            toast(error.message || 'Could not reset overrides', 'error');
        });
    }

    function bind () {
        var select = document.getElementById('role-select');
        if (select) select.addEventListener('change', onRoleChange);
        var matrix = document.getElementById('permissions-matrix');
        if (matrix) {
            matrix.addEventListener('change', onToggle);
            matrix.addEventListener('click', onRevert);
        }
        var reset = document.getElementById('btn-reset-overrides');
        if (reset) reset.addEventListener('click', resetOverrides);
    }

    bind();
    Promise.all([loadRoles(), loadOverrides()]).catch(function (error) {
        toast(error.status === 403 ? 'No permission to manage roles.' : 'Could not load roles.', 'error');
    });
})();
