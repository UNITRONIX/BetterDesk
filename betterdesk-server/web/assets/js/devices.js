/* BetterDesk Go console — devices page with folders and device groups. */
(function () {
    'use strict';

    var page = document.getElementById('devices-page');
    if (!page) return;

    var canBan = page.dataset.canBan === 'true';
    var canDelete = page.dataset.canDelete === 'true';
    var canWake = page.dataset.canWol === 'true';
    var canEdit = page.dataset.canEdit === 'true';

    var messages = {};
    try {
        var raw = document.getElementById('devices-i18n');
        if (raw) messages = JSON.parse(raw.textContent || '{}');
    } catch (e) { messages = {}; }
    function msg (key, fallback, params) {
        var text = messages[key] || fallback || '';
        if (params) {
            Object.keys(params).forEach(function (name) {
                text = text.split('{' + name + '}').join(String(params[name]));
            });
        }
        return text;
    }

    var tbody = document.getElementById('devices-tbody');
    var emptyState = document.getElementById('devices-empty');
    var countEl = document.getElementById('devices-count');
    var searchInput = document.getElementById('device-search');
    var statusFilter = document.getElementById('device-status-filter');
    var showDeleted = document.getElementById('device-show-deleted');
    var refreshBtn = document.getElementById('device-refresh-btn');
    var pagerInfo = document.getElementById('devices-pagination-info');
    var pagerControls = document.getElementById('devices-pagination-controls');
    var selectAll = document.getElementById('device-select-all');
    var selectionBar = document.getElementById('device-selection-bar');
    var selectionCount = document.getElementById('device-selection-count');
    var selectionMoveBtn = document.getElementById('selection-move-btn');
    var selectionClearBtn = document.getElementById('selection-clear-btn');
    var customFolders = document.getElementById('custom-folders');
    var customGroups = document.getElementById('custom-device-groups');
    var folderCountAll = document.getElementById('folder-count-all');
    var folderCountUnassigned = document.getElementById('folder-count-unassigned');
    var groupCountAll = document.getElementById('group-count-all');
    var usersDatalist = document.getElementById('acl-users-datalist');

    var state = {
        devices: [],
        page: 1,
        pageSize: 20,
        loading: false,
        folders: [],
        assignments: {},
        groups: [],
        members: {},
        membersPending: {},
        folder: 'all',
        group: 'all',
        selected: {},
        usersReady: false,
        userGroups: null
    };

    var folderMirrorPattern = /^folder_[0-9]+$/;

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
            return response.text().then(function (rawBody) {
                var data = null;
                try { data = rawBody ? JSON.parse(rawBody) : null; } catch (e) { data = null; }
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

    function relativeTime (timestamp) {
        var then = new Date(timestamp || 0).getTime();
        if (!then) return '-';
        var diff = Math.max(0, Date.now() - then);
        var mins = Math.floor(diff / 60000);
        if (mins < 1) return 'now';
        if (mins < 60) return mins + 'm ago';
        var hours = Math.floor(mins / 60);
        if (hours < 24) return hours + 'h ago';
        var days = Math.floor(hours / 24);
        if (days < 30) return days + 'd ago';
        return new Date(then).toLocaleDateString();
    }

    function statusInfo (device) {
        if (device.soft_deleted) return { className: 'banned', label: 'Deleted' };
        if (device.banned) return { className: 'banned', label: 'Banned' };
        if (device.disabled) return { className: 'no_signal', label: 'Disabled' };
        if (device.live_online) return { className: 'online', label: 'Online' };
        return { className: 'offline', label: 'Offline' };
    }

    // ── Grouping data ──────────────────────────────────────────────────

    function tagMatches (tags, filter) {
        var wanted = String(filter || '').trim().toLowerCase();
        if (!wanted) return false;
        return String(tags || '').split(',').some(function (tag) {
            return tag.trim().toLowerCase() === wanted;
        });
    }

    function isFolderMirror (group) {
        return folderMirrorPattern.test(group.guid);
    }

    function folderById (id) {
        for (var i = 0; i < state.folders.length; i++) {
            if (String(state.folders[i].id) === String(id)) return state.folders[i];
        }
        return null;
    }

    function groupByGUID (guid) {
        for (var i = 0; i < state.groups.length; i++) {
            if (state.groups[i].guid === guid) return state.groups[i];
        }
        return null;
    }

    function mirrorForFolder (folder) {
        return groupByGUID('folder_' + folder.id);
    }

    function loadGroupMembers (guid) {
        if (state.membersPending[guid] || Object.prototype.hasOwnProperty.call(state.members, guid)) return;
        state.membersPending[guid] = true;
        api('/api/panel/device-groups/' + encodeURIComponent(guid) + '/peers').then(function (payload) {
            var map = {};
            ((payload && payload.peers) || []).forEach(function (id) { map[id] = true; });
            state.members[guid] = map;
            render();
        }).catch(function () {
            state.members[guid] = {};
        }).then(function () {
            state.membersPending[guid] = false;
        });
    }

    function groupMatches (device) {
        if (state.group === 'all') return true;
        var group = groupByGUID(state.group);
        if (!group) return false;
        if (group.source_type === 'tag') return tagMatches(device.tags, group.tag_filter);
        if (!Object.prototype.hasOwnProperty.call(state.members, group.guid)) {
            loadGroupMembers(group.guid);
            return false;
        }
        return !!state.members[group.guid][device.id];
    }

    function folderMatches (device) {
        if (state.folder === 'all') return true;
        var assigned = state.assignments[device.id];
        if (state.folder === 'unassigned') return !assigned;
        return String(assigned) === String(state.folder);
    }

    function matches (device, query, status) {
        if (status === 'online' && !device.live_online) return false;
        if (status === 'offline' && device.live_online) return false;
        if (status === 'banned' && !device.banned) return false;
        if (!folderMatches(device)) return false;
        if (!groupMatches(device)) return false;
        if (!query) return true;
        var haystack = [device.id, device.hostname, device.display_name, device.os, device.note, device.tags]
            .filter(Boolean).join(' ').toLowerCase();
        return haystack.indexOf(query) !== -1;
    }

    function filtered () {
        var query = (searchInput && searchInput.value || '').trim().toLowerCase();
        var status = statusFilter ? statusFilter.value : 'all';
        var list = state.devices.filter(function (device) { return matches(device, query, status); });
        list.sort(function (a, b) {
            if (!!b.live_online !== !!a.live_online) return b.live_online ? 1 : -1;
            var at = new Date(a.last_online || 0).getTime();
            var bt = new Date(b.last_online || 0).getTime();
            if (at !== bt) return bt - at;
            return String(a.id).localeCompare(String(b.id));
        });
        return list;
    }

    // ── Chip rails ─────────────────────────────────────────────────────

    function activateFolder (value) {
        state.folder = value;
        state.page = 1;
        renderFolderChips();
        render();
    }

    function activateGroup (value) {
        state.group = value;
        state.page = 1;
        renderGroupChips();
        render();
    }

    function chipAction (iconName, title, handler) {
        var button = el('span', 'chip-action');
        button.setAttribute('role', 'button');
        button.setAttribute('tabindex', '0');
        button.title = title;
        button.appendChild(icon(iconName));
        function run (event) {
            event.preventDefault();
            event.stopPropagation();
            handler();
        }
        button.addEventListener('click', run);
        button.addEventListener('keydown', function (event) {
            if (event.key === 'Enter' || event.key === ' ') run(event);
        });
        return button;
    }

    function renderFolderChips () {
        if (!customFolders) return;
        var unassigned = state.devices.filter(function (device) { return !state.assignments[device.id]; }).length;
        if (folderCountAll) folderCountAll.textContent = String(state.devices.length);
        if (folderCountUnassigned) folderCountUnassigned.textContent = String(unassigned);
        Array.prototype.slice.call(document.querySelectorAll('#folders-chips [data-folder]')).forEach(function (chip) {
            if (chip.parentNode !== customFolders) {
                chip.classList.toggle('active', String(state.folder) === chip.dataset.folder);
            }
        });

        customFolders.innerHTML = '';
        state.folders.forEach(function (folder) {
            var count = 0;
            Object.keys(state.assignments).forEach(function (peerID) {
                if (String(state.assignments[peerID]) === String(folder.id)) count += 1;
            });
            var chip = el('div', 'folder-chip');
            chip.dataset.folder = String(folder.id);
            chip.setAttribute('role', 'button');
            chip.setAttribute('tabindex', '0');
            chip.classList.toggle('active', String(state.folder) === String(folder.id));
            var chipIcon = icon(folder.icon || 'folder');
            chipIcon.classList.add('chip-icon');
            chipIcon.style.color = folder.color || '';
            chip.appendChild(chipIcon);
            chip.appendChild(el('span', 'chip-label', folder.name));
            chip.appendChild(el('span', 'chip-count', count));
            if (canEdit) {
                var actions = el('span', 'chip-actions');
                actions.appendChild(chipAction('edit', msg('edit', 'Edit'), function () {
                    openFolderModal(folder);
                }));
                actions.appendChild(chipAction('delete', msg('delete', 'Delete'), function () {
                    deleteFolder(folder);
                }));
                chip.appendChild(actions);
            }
            function select () { activateFolder(String(folder.id)); }
            chip.addEventListener('keydown', function (event) {
                if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); select(); }
            });
            customFolders.appendChild(chip);
        });
    }

    function renderGroupChips () {
        if (!customGroups) return;
        if (groupCountAll) groupCountAll.textContent = String(state.devices.length);
        var allChip = document.querySelector('#groups-chips [data-group="all"]');
        if (allChip) allChip.classList.toggle('active', state.group === 'all');

        customGroups.innerHTML = '';
        state.groups.forEach(function (group) {
            if (isFolderMirror(group)) return;
            var chip = el('div', 'group-chip');
            if (group.source_type === 'tag') chip.classList.add('dynamic');
            chip.dataset.group = group.guid;
            chip.setAttribute('role', 'button');
            chip.setAttribute('tabindex', '0');
            chip.classList.toggle('active', state.group === group.guid);
            chip.appendChild(icon(group.source_type === 'tag' ? 'label' : 'hub'));
            var chipIcon = chip.querySelector('.material-icons');
            if (chipIcon) chipIcon.classList.add('chip-icon');
            chip.appendChild(el('span', 'chip-label', group.name));
            var count = group.source_type === 'tag'
                ? state.devices.filter(function (device) { return tagMatches(device.tags, group.tag_filter); }).length
                : (group.member_count || 0);
            chip.appendChild(el('span', 'chip-count', count));
            if (canEdit) {
                var actions = el('span', 'chip-actions');
                actions.appendChild(chipAction('edit', msg('edit', 'Edit'), function () {
                    openGroupModal(group);
                }));
                actions.appendChild(chipAction('delete', msg('delete', 'Delete'), function () {
                    deleteGroup(group);
                }));
                chip.appendChild(actions);
            }
            function select () { activateGroup(group.guid); }
            chip.addEventListener('keydown', function (event) {
                if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); select(); }
            });
            customGroups.appendChild(chip);
        });
    }

    // ── Modal plumbing ─────────────────────────────────────────────────

    function openModal (overlay) {
        if (!overlay) return;
        overlay.hidden = false;
        overlay.classList.add('open');
    }

    function closeModal (overlay) {
        if (!overlay) return;
        overlay.hidden = true;
        overlay.classList.remove('open');
    }

    [].forEach.call(document.querySelectorAll('.modal-overlay'), function (overlay) {
        overlay.addEventListener('click', function (event) {
            if (event.target === overlay) closeModal(overlay);
        });
    });

    var folderModal = document.getElementById('folder-modal');
    var folderForm = document.getElementById('folder-form');
    var folderFormError = document.getElementById('folder-form-error');
    var folderTitle = document.getElementById('folder-modal-title');
    var editingFolder = null;

    function aclUsers (input) {
        return String(input && input.value || '').split(',').map(function (value) {
            return value.trim();
        }).filter(Boolean);
    }

    function aclGroups (host) {
        if (!host) return [];
        return Array.prototype.slice.call(host.querySelectorAll('input[type="checkbox"]:checked'))
            .map(function (box) { return box.value; });
    }

    function splitCSV (value) {
        return (Array.isArray(value) ? value : []).join(', ');
    }

    function ensureUsers () {
        if (state.usersReady || !usersDatalist) return;
        state.usersReady = true;
        api('/api/users').then(function (payload) {
            var users = Array.isArray(payload) ? payload : ((payload && payload.data) || []);
            users.forEach(function (user) {
                var option = document.createElement('option');
                option.value = user.username || user.name || '';
                usersDatalist.appendChild(option);
            });
        }).catch(function () {
            state.usersReady = false;
        });
    }

    function renderUserGroupList (host, selected) {
        if (!host) return;
        host.innerHTML = '';
        function build () {
            host.innerHTML = '';
            if (!state.userGroups || !state.userGroups.length) {
                host.appendChild(el('span', 'user-group-empty', msg('noUserGroups', 'No user groups')));
                return;
            }
            state.userGroups.forEach(function (group) {
                var label = el('label', 'group-membership-option compact');
                var box = document.createElement('input');
                box.type = 'checkbox';
                box.value = group.guid;
                box.checked = (selected || []).indexOf(group.guid) !== -1;
                label.appendChild(box);
                label.appendChild(el('span', null, group.name || group.guid));
                host.appendChild(label);
            });
        }
        if (state.userGroups) {
            build();
            return;
        }
        api('/api/user-groups').then(function (payload) {
            state.userGroups = (payload && payload.data) || [];
            build();
        }).catch(function () {
            state.userGroups = [];
            build();
        });
    }

    function selectIcon (name) {
        var picker = document.getElementById('folder-icon-picker');
        var hidden = document.getElementById('folder-icon');
        if (!picker || !hidden) return;
        hidden.value = name;
        Array.prototype.slice.call(picker.querySelectorAll('.icon-option')).forEach(function (option) {
            option.classList.toggle('active', option.dataset.icon === name);
        });
    }

    function selectColor (color) {
        var picker = document.getElementById('folder-color-picker');
        var hidden = document.getElementById('folder-color');
        if (!picker || !hidden) return;
        hidden.value = color;
        Array.prototype.slice.call(picker.querySelectorAll('.color-option')).forEach(function (option) {
            option.classList.toggle('active', option.dataset.color === color);
        });
    }

    function openFolderModal (folder) {
        if (!folderModal || !folderForm) return;
        ensureUsers();
        editingFolder = folder || null;
        folderForm.reset();
        folderFormError.hidden = true;
        document.getElementById('folder-id').value = folder ? String(folder.id) : '';
        document.getElementById('folder-name').value = folder ? folder.name : '';
        selectIcon(folder && folder.icon || 'folder');
        selectColor(folder && folder.color || '#6366f1');
        var mirror = folder ? mirrorForFolder(folder) : null;
        document.getElementById('folder-allowed-users').value = mirror ? splitCSV(mirror.allowed_users) : '';
        renderUserGroupList(document.getElementById('folder-user-groups-list'), mirror ? mirror.allowed_groups : []);
        if (folderTitle) {
            folderTitle.textContent = folder ? msg('edit', 'Edit') : msg('create', 'Create');
        }
        openModal(folderModal);
        document.getElementById('folder-name').focus();
    }

    function folderFormSubmit (event) {
        event.preventDefault();
        folderFormError.hidden = true;
        var name = document.getElementById('folder-name').value.trim();
        if (!name) {
            folderFormError.textContent = msg('folderNameRequired', 'Folder name is required');
            folderFormError.hidden = false;
            return;
        }
        var body = {
            name: name,
            color: document.getElementById('folder-color').value || '#6366f1',
            icon: document.getElementById('folder-icon').value || 'folder'
        };
        var users = aclUsers(document.getElementById('folder-allowed-users'));
        var groups = aclGroups(document.getElementById('folder-user-groups-list'));
        var submit = document.getElementById('folder-form-submit');
        submit.disabled = true;
        var saving = editingFolder
            ? api('/api/panel/folders/' + editingFolder.id, { method: 'PUT', body: body })
            : api('/api/panel/folders', { method: 'POST', body: body });
        saving.then(function (saved) {
            var folder = editingFolder || saved;
            return api('/api/panel/device-groups', {
                method: 'POST',
                body: {
                    guid: 'folder_' + folder.id,
                    name: body.name,
                    note: 'BetterDesk folder access scope',
                    source_type: 'manual',
                    allowed_users: users,
                    allowed_groups: groups
                }
            }).then(function () {
                toast(editingFolder ? msg('folderUpdated', 'Folder updated successfully') : msg('folderCreated', 'Folder created successfully'));
            }, function (error) {
                toast(error.message, 'error');
            });
        }).then(function () {
            closeModal(folderModal);
            loadGrouping();
        }).catch(function (error) {
            folderFormError.textContent = error.message;
            folderFormError.hidden = false;
        }).then(function () {
            submit.disabled = false;
        });
    }

    function deleteFolder (folder) {
        if (!window.confirm(msg('deleteConfirm', 'Are you sure you want to delete this folder? Devices will be unassigned.'))) return;
        api('/api/panel/folders/' + folder.id, { method: 'DELETE' }).then(function () {
            toast(msg('folderDeleted', 'Folder deleted successfully'));
            if (String(state.folder) === String(folder.id)) state.folder = 'all';
            loadGrouping();
        }).catch(function (error) {
            toast(error.message, 'error');
        });
    }

    var groupModal = document.getElementById('group-modal');
    var groupForm = document.getElementById('group-form');
    var groupFormError = document.getElementById('group-form-error');
    var groupTitle = document.getElementById('group-modal-title');
    var groupTagSection = document.getElementById('group-tag-section');
    var groupMembersSection = document.getElementById('group-members-section');
    var groupMembersList = document.getElementById('group-members-list');
    var editingGroup = null;

    function groupType () {
        var checked = document.querySelector('input[name="group-type"]:checked');
        return checked ? checked.value : 'manual';
    }

    function renderMembers (guid) {
        if (!groupMembersList) return;
        function build () {
            groupMembersList.innerHTML = '';
            if (!state.devices.length) {
                groupMembersList.appendChild(el('span', 'user-group-empty', '-'));
                return;
            }
            var current = state.members[guid] || {};
            state.devices.forEach(function (device) {
                var label = el('label', 'group-membership-option');
                var box = document.createElement('input');
                box.type = 'checkbox';
                box.value = device.id;
                box.checked = !!current[device.id];
                label.appendChild(box);
                label.appendChild(el('span', null, device.display_name || device.hostname || device.note || device.id));
                groupMembersList.appendChild(label);
            });
        }
        if (Object.prototype.hasOwnProperty.call(state.members, guid)) {
            build();
            return;
        }
        api('/api/panel/device-groups/' + encodeURIComponent(guid) + '/peers').then(function (payload) {
            var map = {};
            ((payload && payload.peers) || []).forEach(function (id) { map[id] = true; });
            state.members[guid] = map;
            build();
        }).catch(function () {
            state.members[guid] = {};
            build();
        });
    }

    function syncGroupTypeSections () {
        var tag = groupType() === 'tag';
        if (groupTagSection) groupTagSection.hidden = !tag;
        if (groupMembersSection) groupMembersSection.hidden = tag || !editingGroup;
    }

    function openGroupModal (group) {
        if (!groupModal || !groupForm) return;
        ensureUsers();
        editingGroup = group || null;
        groupForm.reset();
        groupFormError.hidden = true;
        document.getElementById('group-guid').value = group ? group.guid : '';
        document.getElementById('group-name').value = group ? group.name : '';
        document.getElementById('group-note').value = group ? group.note || '' : '';
        document.getElementById('group-tag-filter').value = group ? group.tag_filter || '' : '';
        var type = group && group.source_type === 'tag' ? 'tag' : 'manual';
        Array.prototype.slice.call(document.querySelectorAll('input[name="group-type"]')).forEach(function (radio) {
            radio.checked = radio.value === type;
            radio.disabled = !!group;
        });
        document.getElementById('group-allowed-users').value = group ? splitCSV(group.allowed_users) : '';
        renderUserGroupList(document.getElementById('group-user-groups-list'), group ? group.allowed_groups : []);
        syncGroupTypeSections();
        if (group && group.source_type !== 'tag') renderMembers(group.guid);
        if (groupTitle) {
            groupTitle.textContent = group ? msg('edit', 'Edit group') : msg('createGroup', 'Create group');
        }
        openModal(groupModal);
        document.getElementById('group-name').focus();
    }

    function groupFormSubmit (event) {
        event.preventDefault();
        groupFormError.hidden = true;
        var name = document.getElementById('group-name').value.trim();
        if (!name) {
            groupFormError.textContent = msg('groupNameRequired', 'Name is required');
            groupFormError.hidden = false;
            return;
        }
        var type = groupType();
        var tagFilter = document.getElementById('group-tag-filter').value.trim();
        if (type === 'tag' && !tagFilter) {
            groupFormError.textContent = msg('groupTagRequired', 'Tag filter is required for dynamic groups');
            groupFormError.hidden = false;
            return;
        }
        var guid = document.getElementById('group-guid').value;
        var body = {
            name: name,
            note: document.getElementById('group-note').value.trim(),
            source_type: type,
            tag_filter: type === 'tag' ? tagFilter : '',
            allowed_users: aclUsers(document.getElementById('group-allowed-users')),
            allowed_groups: aclGroups(document.getElementById('group-user-groups-list'))
        };
        if (guid) body.guid = guid;
        var submit = document.getElementById('group-form-submit');
        submit.disabled = true;
        api('/api/panel/device-groups', { method: 'POST', body: body }).then(function (saved) {
            var groupGUID = guid || (saved && saved.guid);
            delete state.members[groupGUID];
            if (groupGUID && type === 'manual' && editingGroup && groupMembersList) {
                var peers = Array.prototype.slice.call(groupMembersList.querySelectorAll('input[type="checkbox"]:checked'))
                    .map(function (box) { return box.value; });
                return api('/api/panel/device-groups/' + encodeURIComponent(groupGUID) + '/peers', {
                    method: 'PUT',
                    body: { peers: peers }
                });
            }
            return null;
        }).then(function () {
            toast(msg('groupSaved', 'Device group saved'));
            closeModal(groupModal);
            loadGrouping();
        }).catch(function (error) {
            groupFormError.textContent = error.message;
            groupFormError.hidden = false;
        }).then(function () {
            submit.disabled = false;
        });
    }

    function deleteGroup (group) {
        if (!window.confirm(msg('deleteGroupConfirm', 'Delete device group {name}?', { name: group.name }))) return;
        api('/api/panel/device-groups/' + encodeURIComponent(group.guid), { method: 'DELETE' }).then(function () {
            toast(msg('groupDeleted', 'Device group deleted'));
            delete state.members[group.guid];
            if (state.group === group.guid) activateGroup('all');
            loadGrouping();
        }).catch(function (error) {
            toast(error.message, 'error');
        });
    }

    // ── Move to folder ─────────────────────────────────────────────────

    var moveModal = document.getElementById('move-modal');
    var moveForm = document.getElementById('move-form');
    var moveList = document.getElementById('move-folder-list');
    var moveSummary = document.getElementById('move-summary');
    var moveTargets = [];

    function openMoveModal (ids) {
        if (!moveModal || !moveList) return;
        moveTargets = ids.slice();
        if (!moveTargets.length) return;
        moveSummary.textContent = moveTargets.length + ' ' + msg('selected', 'selected');
        moveList.innerHTML = '';
        var current = moveTargets.length === 1 ? String(state.assignments[moveTargets[0]] || '0') : null;

        function addOption (value, label, iconName, color) {
            var row = el('label', 'folder-pick');
            var radio = document.createElement('input');
            radio.type = 'radio';
            radio.name = 'move-folder';
            radio.value = value;
            radio.checked = current !== null && current === String(value);
            row.appendChild(radio);
            var rowIcon = icon(iconName);
            if (color) rowIcon.style.color = color;
            row.appendChild(rowIcon);
            row.appendChild(el('span', null, label));
            moveList.appendChild(row);
            return radio;
        }

        var unassigned = addOption('0', msg('unassigned', 'Unassigned'), 'folder_off');
        state.folders.forEach(function (folder) {
            addOption(String(folder.id), folder.name, folder.icon || 'folder', folder.color);
        });
        if (current === null) unassigned.checked = true;
        openModal(moveModal);
    }

    function moveFormSubmit (event) {
        event.preventDefault();
        var checked = moveList.querySelector('input[name="move-folder"]:checked');
        if (!checked || !moveTargets.length) return;
        var folderID = parseInt(checked.value, 10) || 0;
        var submit = document.getElementById('move-form-submit');
        submit.disabled = true;
        var batches = [];
        for (var i = 0; i < moveTargets.length; i += 6) batches.push(moveTargets.slice(i, i + 6));
        var chain = Promise.resolve();
        batches.forEach(function (batch) {
            chain = chain.then(function () {
                return Promise.all(batch.map(function (id) {
                    return api('/api/panel/devices/' + encodeURIComponent(id) + '/folder', {
                        method: 'PUT',
                        body: { folder_id: folderID }
                    });
                }));
            });
        });
        chain.then(function () {
            toast(msg('moved', 'Devices moved successfully'));
            state.selected = {};
            closeModal(moveModal);
            loadGrouping();
            render();
        }).catch(function (error) {
            toast(error.message, 'error');
            loadGrouping();
        }).then(function () {
            submit.disabled = false;
        });
    }

    // ── Table ──────────────────────────────────────────────────────────

    function selectedCount () {
        return Object.keys(state.selected).length;
    }

    function selectedIDs () {
        return Object.keys(state.selected);
    }

    function updateSelectionBar () {
        var total = selectedCount();
        if (selectionBar) selectionBar.hidden = total === 0;
        if (selectionCount) selectionCount.textContent = total + ' ' + msg('selected', 'selected');
        if (selectAll) {
            var visible = filtered();
            var selectedOnPage = visible.filter(function (device) { return state.selected[device.id]; }).length;
            selectAll.checked = visible.length > 0 && selectedOnPage === visible.length;
            selectAll.indeterminate = selectedOnPage > 0 && selectedOnPage < visible.length;
        }
    }

    function toggleSelection (id, checked) {
        if (checked) state.selected[id] = true; else delete state.selected[id];
        updateSelectionBar();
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

    function menuItem (label, iconName, className, onClick) {
        var button = el('button', 'kebab-menu-item ' + (className || ''));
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

    function actionMenu (device) {
        var wrapper = el('div', 'kebab-wrapper');
        var button = el('button', 'kebab-btn');
        button.type = 'button';
        button.title = msg('actions', 'Actions');
        button.appendChild(icon('more_vert'));
        var menu = el('div', 'kebab-menu');

        button.addEventListener('click', function (event) {
            event.stopPropagation();
            var open = menu.classList.contains('open');
            closeMenus();
            if (!open) menu.classList.add('open');
        });

        menu.appendChild(menuItem(msg('devices.details', 'Details'), 'info', 'info', function () {
            openDetail(device.id);
        }));
        menu.appendChild(menuItem(msg('copyId', 'Copy ID'), 'content_copy', 'info', function () {
            copy(device.id).then(function () { toast(msg('copied', 'Copied to clipboard')); });
        }));
        if (canEdit) {
            menu.appendChild(menuItem(msg('moveTo', 'Move to'), 'drive_file_move', 'info', function () {
                var ids = state.selected[device.id] && selectedCount() > 1 ? selectedIDs() : [device.id];
                openMoveModal(ids);
            }));
        }
        if (canWake && device.live_online === false && !device.soft_deleted) {
            menu.appendChild(menuItem('Wake on LAN', 'power_settings_new', 'connect', function () {
                return act(device, 'POST', '/api/peers/' + encodeURIComponent(device.id) + '/wol', msg('wolSent', 'Wake signal sent'));
            }));
        }
        if (canEdit && !device.soft_deleted) {
            menu.appendChild(menuItem(msg('devices.change_id', 'Change ID'), 'badge', 'info', function () {
                window.UI.modal.prompt({
                    title: msg('devices.change_id_title', 'Change device ID'),
                    label: msg('devices.new_id', 'New ID'),
                    confirmLabel: msg('devices.change_id', 'Change ID')
                }).then(function (value) {
                    if (!value) return;
                    return api('/api/peers/' + encodeURIComponent(device.id) + '/change-id', {
                        method: 'POST',
                        body: { new_id: value }
                    }).then(function () {
                        toast(msg('devices.change_id_success', 'Device ID changed'));
                        load();
                    }).catch(function (error) { toast(error.message, 'error'); });
                });
            }));
        }
        if (canBan && !device.soft_deleted) {
            menu.appendChild(menuItem(device.banned ? 'Unban' : 'Ban', device.banned ? 'lock_open' : 'block', 'ban', function () {
                window.UI.modal.confirm({
                    title: msg(device.banned ? 'devices.unban_title' : 'devices.ban_title', device.banned ? 'Unban device' : 'Ban device'),
                    message: msg(device.banned ? 'devices.unban_confirm' : 'devices.ban_confirm', 'Are you sure?'),
                    confirmLabel: msg(device.banned ? 'actions.unban' : 'actions.ban', device.banned ? 'Unban' : 'Ban'),
                    danger: !device.banned
                }).then(function (ok) {
                    if (!ok) return;
                    return act(device, 'POST', '/api/peers/' + encodeURIComponent(device.id) + (device.banned ? '/unban' : '/ban'),
                        device.banned ? msg('unbanSuccess', 'Device unbanned') : msg('banSuccess', 'Device banned'));
                });
            }));
        }
        if (canDelete) {
            menu.appendChild(menuItem(device.soft_deleted ? 'Restore' : 'Delete', device.soft_deleted ? 'restore' : 'delete', 'ban', function () {
                window.UI.modal.confirm({
                    title: msg(device.soft_deleted ? 'devices.restore_title' : 'devices.delete_title', 'Confirm'),
                    message: msg(device.soft_deleted ? 'devices.restore_confirm' : 'devices.delete_confirm', 'Are you sure?'),
                    confirmLabel: msg(device.soft_deleted ? 'devices.restore_action' : 'actions.delete', 'Confirm'),
                    danger: !device.soft_deleted
                }).then(function (ok) {
                    if (!ok) return;
                    var path = '/api/peers/' + encodeURIComponent(device.id);
                    if (device.soft_deleted) {
                        return act(device, 'POST', path + '/restore', msg('restoreSuccess', 'Device restored'));
                    }
                    return act(device, 'DELETE', path, msg('deleteSuccess', 'Device deleted'));
                });
            }));
        }
        wrapper.appendChild(button);
        wrapper.appendChild(menu);
        return wrapper;
    }

    function openDetail (deviceId) {
        if (window.DeviceDetail) window.DeviceDetail.open(deviceId);
    }

    // ── Live status push ────────────────────────────────────────────────
    // The Node console owns /ws/device-status; the Go console proxies it there
    // (handler.go carve-out), so the browser connects to the same path whatever
    // PANEL_UI says. Status dots update in place instead of reloading the table.
    function initDeviceStatusWS () {
        if (typeof WebSocket !== 'function') return;
        var proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
        var url = proto + '//' + window.location.host + '/ws/device-status';
        var socket = null;
        var retryDelay = 3000;

        function updateInPlace (deviceId, status) {
            var row = tbody && tbody.querySelector('tr[data-id="' + deviceId + '"]');
            var device = null;
            state.devices.forEach(function (item) { if (item.id === deviceId) device = item; });
            if (device) {
                device.live_online = String(status).toLowerCase() === 'online';
            }
            if (!row) return;
            var normalized = ['online', 'offline', 'no_signal', 'degraded', 'critical'].indexOf(String(status).toLowerCase()) !== -1
                ? String(status).toLowerCase() : 'offline';
            var dot = row.querySelector('.device-status-dot');
            if (dot) {
                dot.className = 'device-status-dot ' + normalized;
            }
            var badge = row.querySelector('[data-column="status"] .status-badge');
            if (badge) {
                badge.className = 'status-badge ' + normalized;
                badge.innerHTML = '';
                badge.appendChild(el('span', 'status-dot'));
                badge.appendChild(document.createTextNode(msg('status.' + normalized, normalized)));
            }
        }

        function handle (payload) {
            if (!payload) return;
            if (payload.type === 'device_status') {
                updateInPlace(payload.device_id, payload.status);
                return;
            }
            if (payload.type === 'device_id_changed') {
                load();
            }
        }

        function connect () {
            try {
                socket = new WebSocket(url);
            } catch (e) {
                return;
            }
            socket.onopen = function () { retryDelay = 3000; };
            socket.onmessage = function (event) {
                try { handle(JSON.parse(event.data)); } catch (e) { /* ignore */ }
            };
            socket.onclose = function () {
                window.setTimeout(connect, retryDelay);
                retryDelay = Math.min(retryDelay * 2, 60000);
            };
            socket.onerror = function () { if (socket) socket.close(); };
        }

        connect();
    }

    // Right-click on a row opens the shared context menu with the same actions
    // the kebab exposes, so the operator can work without hunting for the menu.
    function rowContextMenu (device) {
        var items = [
            { label: msg('devices.details', 'Details'), icon: 'info', onSelect: function () { openDetail(device.id); } },
            { label: msg('copyId', 'Copy ID'), icon: 'content_copy', onSelect: function () {
                copy(device.id).then(function () { toast(msg('copied', 'Copied to clipboard')); });
            } }
        ];
        if (canEdit) {
            items.push({ label: msg('moveTo', 'Move to'), icon: 'drive_file_move', onSelect: function () {
                var ids = state.selected[device.id] && selectedCount() > 1 ? selectedIDs() : [device.id];
                openMoveModal(ids);
            } });
        }
        if (canWake && device.live_online === false && !device.soft_deleted) {
            items.push({ label: 'Wake on LAN', icon: 'power_settings_new', onSelect: function () {
                return act(device, 'POST', '/api/peers/' + encodeURIComponent(device.id) + '/wol', msg('wolSent', 'Wake signal sent'));
            } });
        }
        if (canBan && !device.soft_deleted) {
            items.push({ separator: true });
            items.push({
                label: device.banned ? 'Unban' : 'Ban',
                icon: device.banned ? 'lock_open' : 'block',
                danger: !device.banned,
                onSelect: function () {
                    window.UI.modal.confirm({
                        title: msg(device.banned ? 'devices.unban_title' : 'devices.ban_title', device.banned ? 'Unban device' : 'Ban device'),
                        message: msg(device.banned ? 'devices.unban_confirm' : 'devices.ban_confirm', 'Are you sure?'),
                        confirmLabel: msg(device.banned ? 'actions.unban' : 'actions.ban', device.banned ? 'Unban' : 'Ban'),
                        danger: !device.banned
                    }).then(function (ok) {
                        if (!ok) return;
                        return act(device, 'POST', '/api/peers/' + encodeURIComponent(device.id) + (device.banned ? '/unban' : '/ban'),
                            device.banned ? msg('unbanSuccess', 'Device unbanned') : msg('banSuccess', 'Device banned'));
                    });
                }
            });
        }
        if (canDelete) {
            items.push({
                label: device.soft_deleted ? 'Restore' : 'Delete',
                icon: device.soft_deleted ? 'restore' : 'delete',
                danger: !device.soft_deleted,
                onSelect: function () {
                    window.UI.modal.confirm({
                        title: msg(device.soft_deleted ? 'devices.restore_title' : 'devices.delete_title', 'Confirm'),
                        message: msg(device.soft_deleted ? 'devices.restore_confirm' : 'devices.delete_confirm', 'Are you sure?'),
                        confirmLabel: msg(device.soft_deleted ? 'devices.restore_action' : 'actions.delete', 'Confirm'),
                        danger: !device.soft_deleted
                    }).then(function (ok) {
                        if (!ok) return;
                        var path = '/api/peers/' + encodeURIComponent(device.id);
                        if (device.soft_deleted) {
                            return act(device, 'POST', path + '/restore', msg('restoreSuccess', 'Device restored'));
                        }
                        return act(device, 'DELETE', path, msg('deleteSuccess', 'Device deleted'));
                    });
                }
            });
        }
        return items;
    }

    function act (device, method, path, successMessage) {
        return api(path, { method: method }).then(function () {
            toast(successMessage);
            load();
        }).catch(function (error) {
            toast(error.message || 'Action failed', 'error');
        });
    }

    function selectionCell (device) {
        var cell = el('td', 'col-select');
        var box = document.createElement('input');
        box.type = 'checkbox';
        box.checked = !!state.selected[device.id];
        box.setAttribute('aria-label', msg('selectDevice', 'Select device'));
        box.addEventListener('change', function () { toggleSelection(device.id, box.checked); });
        cell.appendChild(box);
        return cell;
    }

    function renderRow (device) {
        var info = statusInfo(device);
        var row = el('tr');
        row.dataset.id = device.id;
        if (device.banned) row.classList.add('banned-row');
        if (device.soft_deleted) row.classList.add('deleted-row');

        if (canEdit) row.appendChild(selectionCell(device));

        var idCell = el('td');
        idCell.dataset.column = 'id';
        var idWrap = el('div', 'device-id');
        idWrap.appendChild(el('span', 'device-status-dot ' + info.className));
        idWrap.appendChild(el('span', 'device-id-text', device.id));
        if (device.soft_deleted) idWrap.appendChild(el('span', 'device-deleted-badge', 'Deleted'));
        var copyBtn = el('button', 'copy-btn');
        copyBtn.type = 'button';
        copyBtn.title = msg('copyId', 'Copy ID');
        copyBtn.appendChild(icon('content_copy'));
        copyBtn.addEventListener('click', function (event) {
            event.stopPropagation();
            copy(device.id).then(function () { toast(msg('copied', 'Copied to clipboard')); });
        });
        idWrap.appendChild(copyBtn);
        idCell.appendChild(idWrap);

        var hostCell = el('td', null, device.display_name || device.hostname || device.note || '-');
        hostCell.dataset.column = 'hostname';
        if (String(device.device_type || '').toLowerCase() === 'betterrdp') {
            hostCell.appendChild(el('span', 'device-type-badge', 'BetterRDP'));
        }

        var platformCell = el('td');
        platformCell.dataset.column = 'platform';
        var platform = el('div', 'platform-icon');
        platform.appendChild(icon(device.os ? 'computer' : 'devices_other'));
        platform.appendChild(el('span', null, device.os || '-'));
        platformCell.appendChild(platform);

        var seenCell = el('td');
        seenCell.dataset.column = 'last_online';
        var seen = el('span', 'last-seen-text', relativeTime(device.last_online));
        seen.title = device.last_online ? new Date(device.last_online).toLocaleString() : '';
        seenCell.appendChild(seen);

        var statusCell = el('td');
        statusCell.dataset.column = 'status';
        var badge = el('span', 'status-badge ' + info.className);
        badge.appendChild(el('span', 'status-dot'));
        badge.appendChild(document.createTextNode(info.label));
        statusCell.appendChild(badge);

        var actionsCell = el('td');
        actionsCell.dataset.column = 'actions';
        actionsCell.appendChild(actionMenu(device));

        row.appendChild(idCell);
        row.appendChild(hostCell);
        row.appendChild(platformCell);
        row.appendChild(seenCell);
        row.appendChild(statusCell);
        row.appendChild(actionsCell);

        // Row affordances: click opens the detail drawer, double-click too, and
        // right-click opens the shared context menu. Interactive children
        // (checkbox, copy button, kebab) keep their own behaviour.
        row.addEventListener('click', function (event) {
            if (event.target.closest('button, input, a, .kebab-wrapper')) return;
            openDetail(device.id);
        });
        row.addEventListener('dblclick', function (event) {
            if (event.target.closest('button, input, a, .kebab-wrapper')) return;
            openDetail(device.id);
        });
        row.addEventListener('contextmenu', function (event) {
            if (event.target.closest('button, input, a, .kebab-wrapper')) return;
            event.preventDefault();
            window.UI.contextMenu.open(event, rowContextMenu(device));
        });
        return row;
    }

    function render () {
        var devices = filtered();
        if (countEl) countEl.textContent = String(devices.length);
        var pages = Math.max(1, Math.ceil(devices.length / state.pageSize));
        if (state.page > pages) state.page = pages;
        var start = (state.page - 1) * state.pageSize;
        var slice = devices.slice(start, start + state.pageSize);

        tbody.innerHTML = '';
        slice.forEach(function (device) { tbody.appendChild(renderRow(device)); });
        if (emptyState) emptyState.classList.toggle('hidden', devices.length > 0);

        if (pagerInfo) pagerInfo.textContent = devices.length === 0 ? '0 of 0' : (start + 1) + '-' + (start + slice.length) + ' of ' + devices.length;
        if (pagerControls) {
            pagerControls.innerHTML = '';
            var prev = el('button', 'btn btn-secondary btn-sm', 'Previous');
            prev.disabled = state.page <= 1;
            prev.addEventListener('click', function () { state.page -= 1; render(); });
            var next = el('button', 'btn btn-secondary btn-sm', 'Next');
            next.disabled = state.page >= pages;
            next.addEventListener('click', function () { state.page += 1; render(); });
            pagerControls.appendChild(prev);
            pagerControls.appendChild(el('span', 'pagination-page', state.page + ' / ' + pages));
            pagerControls.appendChild(next);
        }
        updateSelectionBar();
        renderFolderChips();
        renderGroupChips();
    }

    function loadGrouping () {
        return Promise.all([
            api('/api/panel/folders').then(function (payload) {
                state.folders = (payload && payload.folders) || [];
                state.assignments = (payload && payload.assignments) || {};
            }).catch(function () {
                state.folders = [];
                state.assignments = {};
            }),
            api('/api/panel/device-groups').then(function (payload) {
                state.groups = (payload && payload.groups) || [];
                state.members = {};
            }).catch(function () {
                state.groups = [];
            })
        ]).then(function () {
            if (state.group !== 'all' && !groupByGUID(state.group)) state.group = 'all';
            render();
        });
    }

    function load () {
        if (state.loading) return;
        state.loading = true;
        if (refreshBtn) refreshBtn.disabled = true;
        var query = showDeleted && showDeleted.checked ? '?include_deleted=true&limit=500' : '?limit=500';
        api('/api/peers' + query).then(function (payload) {
            state.devices = Array.isArray(payload) ? payload : ((payload && payload.data) || []);
            state.page = 1;
            var present = {};
            state.devices.forEach(function (device) { present[device.id] = true; });
            Object.keys(state.selected).forEach(function (id) {
                if (!present[id]) delete state.selected[id];
            });
            return loadGrouping();
        }).catch(function (error) {
            tbody.innerHTML = '';
            var row = el('tr');
            var cell = el('td', null, error.status === 403 ? 'No device permission.' : 'Could not load devices: ' + error.message);
            cell.colSpan = canEdit ? 7 : 6;
            cell.style.textAlign = 'center';
            cell.style.padding = '32px';
            row.appendChild(cell);
            tbody.appendChild(row);
            if (emptyState) emptyState.classList.add('hidden');
        }).finally(function () {
            state.loading = false;
            if (refreshBtn) refreshBtn.disabled = false;
        });
    }

    // ── Wiring ─────────────────────────────────────────────────────────

    var searchTimer = null;
    if (searchInput) {
        searchInput.addEventListener('input', function () {
            window.clearTimeout(searchTimer);
            searchTimer = window.setTimeout(function () { state.page = 1; render(); }, 120);
        });
    }
    if (statusFilter) statusFilter.addEventListener('change', function () { state.page = 1; render(); });
    if (showDeleted) showDeleted.addEventListener('change', load);
    if (refreshBtn) refreshBtn.addEventListener('click', load);
    if (selectAll) {
        selectAll.addEventListener('change', function () {
            var visible = filtered();
            if (selectAll.checked) {
                visible.forEach(function (device) { state.selected[device.id] = true; });
            } else {
                visible.forEach(function (device) { delete state.selected[device.id]; });
            }
            render();
        });
    }
    if (selectionMoveBtn) {
        selectionMoveBtn.addEventListener('click', function () { openMoveModal(selectedIDs()); });
    }
    if (selectionClearBtn) {
        selectionClearBtn.addEventListener('click', function () {
            state.selected = {};
            render();
        });
    }
    var addFolderBtn = document.getElementById('add-folder-btn');
    if (addFolderBtn) addFolderBtn.addEventListener('click', function () { openFolderModal(null); });
    var addGroupBtn = document.getElementById('add-group-btn');
    if (addGroupBtn) addGroupBtn.addEventListener('click', function () { openGroupModal(null); });

    var foldersChipsHost = document.getElementById('folders-chips');
    if (foldersChipsHost) {
        foldersChipsHost.addEventListener('click', function (event) {
            if (event.target.closest('.chip-action')) return;
            var chip = event.target.closest('[data-folder]');
            if (chip) activateFolder(chip.dataset.folder);
        });
    }
    var groupsChipsHost = document.getElementById('groups-chips');
    if (groupsChipsHost) {
        groupsChipsHost.addEventListener('click', function (event) {
            if (event.target.closest('.chip-action')) return;
            var chip = event.target.closest('[data-group]');
            if (chip) activateGroup(chip.dataset.group);
        });
    }

    var folderClose = document.getElementById('folder-modal-close');
    var folderCancel = document.getElementById('folder-form-cancel');
    if (folderClose) folderClose.addEventListener('click', function () { closeModal(folderModal); });
    if (folderCancel) folderCancel.addEventListener('click', function () { closeModal(folderModal); });
    if (folderForm) folderForm.addEventListener('submit', folderFormSubmit);

    var groupClose = document.getElementById('group-modal-close');
    var groupCancel = document.getElementById('group-form-cancel');
    if (groupClose) groupClose.addEventListener('click', function () { closeModal(groupModal); });
    if (groupCancel) groupCancel.addEventListener('click', function () { closeModal(groupModal); });
    if (groupForm) groupForm.addEventListener('submit', groupFormSubmit);
    Array.prototype.slice.call(document.querySelectorAll('input[name="group-type"]')).forEach(function (radio) {
        radio.addEventListener('change', syncGroupTypeSections);
    });

    var moveClose = document.getElementById('move-modal-close');
    var moveCancel = document.getElementById('move-form-cancel');
    if (moveClose) moveClose.addEventListener('click', function () { closeModal(moveModal); });
    if (moveCancel) moveCancel.addEventListener('click', function () { closeModal(moveModal); });
    if (moveForm) moveForm.addEventListener('submit', moveFormSubmit);

    var folderIconPicker = document.getElementById('folder-icon-picker');
    if (folderIconPicker) {
        folderIconPicker.addEventListener('click', function (event) {
            var option = event.target.closest('.icon-option');
            if (option) selectIcon(option.dataset.icon);
        });
    }
    var folderColorPicker = document.getElementById('folder-color-picker');
    if (folderColorPicker) {
        folderColorPicker.addEventListener('click', function (event) {
            var option = event.target.closest('.color-option');
            if (option) selectColor(option.dataset.color);
        });
    }

    document.addEventListener('click', closeMenus);
    document.addEventListener('keydown', function (event) {
        if (event.key === 'Escape') {
            closeMenus();
            closeModal(folderModal);
            closeModal(groupModal);
            closeModal(moveModal);
        }
    });

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', function () { load(); initDeviceStatusWS(); });
    } else {
        load();
        initDeviceStatusWS();
    }
})();