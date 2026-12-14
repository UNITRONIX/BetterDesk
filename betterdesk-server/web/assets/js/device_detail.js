/* BetterDesk Go console — device detail drawer.
 *
 * The Node console's deviceDetail.js is ~2 100 lines across ten tabs. This is
 * the Go console's equivalent, backed by the endpoints the Go API already
 * serves: /api/peers/{id}, /api/peers/{id}/metrics, /api/panel/activity/{id},
 * PATCH /api/peers/{id} and the peer action routes.
 *
 * Public API:
 *   DeviceDetail.open(deviceId)   open the drawer for one device
 *   DeviceDetail.close()          close it
 *   DeviceDetail.refresh()        reload the open device
 */
(function () {
    'use strict';

    var TABS = [
        { id: 'overview', icon: 'info', key: 'device_detail.tab_overview', fallback: 'Overview' },
        { id: 'hardware', icon: 'memory', key: 'device_detail.tab_hardware', fallback: 'Hardware' },
        { id: 'metrics', icon: 'monitoring', key: 'device_detail.tab_metrics', fallback: 'Metrics' },
        { id: 'activity', icon: 'timeline', key: 'device_detail.tab_activity', fallback: 'Activity' },
        { id: 'tags', icon: 'sell', key: 'device_detail.tab_tags', fallback: 'Tags' },
        { id: 'actions', icon: 'play_arrow', key: 'device_detail.tab_actions', fallback: 'Actions' }
    ];

    var state = {
        deviceId: null,
        device: null,
        activeTab: 'overview',
        drawer: null,
        loaded: {}
    };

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
                var payload = null;
                try { payload = raw ? JSON.parse(raw) : null; } catch (e) { payload = null; }
                if (!response.ok) {
                    var error = new Error((payload && (payload.error || payload.message)) || ('HTTP ' + response.status));
                    error.status = response.status;
                    throw error;
                }
                return payload;
            });
        });
    }

    function el (tag, className, text) {
        var node = document.createElement(tag);
        if (className) node.className = className;
        if (text != null) node.textContent = text;
        return node;
    }

    function icon (name) {
        var span = el('span', 'material-icons');
        span.setAttribute('aria-hidden', 'true');
        span.textContent = name;
        return span;
    }

    function toast (message, kind) {
        if (window.UI && window.UI.toast) {
            return window.UI.toast[kind === 'error' ? 'error' : 'success'](message);
        }
        return null;
    }

    function relativeTime (timestamp) {
        if (!timestamp) return '-';
        var then = new Date(timestamp).getTime();
        if (isNaN(then)) return '-';
        var seconds = Math.round((Date.now() - then) / 1000);
        if (seconds < 60) return seconds + 's';
        if (seconds < 3600) return Math.round(seconds / 60) + 'm';
        if (seconds < 86400) return Math.round(seconds / 3600) + 'h';
        return Math.round(seconds / 86400) + 'd';
    }

    function absoluteTime (timestamp) {
        if (!timestamp) return '-';
        var date = new Date(timestamp);
        return isNaN(date.getTime()) ? '-' : date.toLocaleString();
    }

    function statusInfo (device) {
        if (device.soft_deleted) return { className: 'deleted', label: msg('devices.deleted_badge', 'Deleted') };
        if (device.banned) return { className: 'banned', label: msg('status.banned', 'Banned') };
        if (device.live_online) return { className: 'online', label: msg('status.online', 'Online') };
        return { className: 'offline', label: msg('status.offline', 'Offline') };
    }

    function section (titleKey, fallback) {
        var wrap = el('section', 'device-detail-section');
        wrap.appendChild(el('h3', 'device-detail-section-title', msg(titleKey, fallback)));
        return wrap;
    }

    function field (labelKey, fallback, value) {
        var row = el('div', 'device-detail-field');
        row.appendChild(el('span', 'device-detail-label', msg(labelKey, fallback)));
        var valueEl = el('span', 'device-detail-value');
        if (value instanceof Node) {
            valueEl.appendChild(value);
        } else {
            valueEl.textContent = value == null || value === '' ? '-' : String(value);
        }
        row.appendChild(valueEl);
        return row;
    }

    /* ── Tabs ─────────────────────────────────────────────────────────── */

    function renderOverview (device) {
        var fragment = document.createDocumentFragment();

        var identity = section('device_detail.section_identity', 'Identity');
        identity.appendChild(field('devices.id', 'ID', device.id));
        identity.appendChild(field('devices.hostname', 'Hostname', device.display_name || device.hostname));
        identity.appendChild(field('devices.username', 'User', device.user));
        identity.appendChild(field('devices.platform', 'Platform', device.os));
        identity.appendChild(field('devices.version', 'Version', device.version));
        identity.appendChild(field('devices.device_type', 'Device type', device.device_type));
        fragment.appendChild(identity);

        var network = section('device_detail.section_network', 'Network');
        network.appendChild(field('devices.ip_address', 'IP address', device.ip));
        network.appendChild(field('devices.note', 'Note', device.note));
        fragment.appendChild(network);

        var timestamps = section('device_detail.section_timestamps', 'Timestamps');
        timestamps.appendChild(field('devices.last_online', 'Last online', absoluteTime(device.last_online)));
        timestamps.appendChild(field('devices.created', 'Created', absoluteTime(device.created_at)));
        if (device.banned && device.ban_reason) {
            timestamps.appendChild(field('devices.ban_reason', 'Ban reason', device.ban_reason));
        }
        fragment.appendChild(timestamps);

        return fragment;
    }

    function renderHardware (device) {
        var fragment = document.createDocumentFragment();
        var hasSysinfo = device.os || device.version || device.hostname;
        if (!hasSysinfo) {
            var empty = el('p', 'device-detail-empty', msg('device_detail.no_sysinfo', 'No system information reported yet.'));
            empty.appendChild(el('span', 'device-detail-hint', msg('device_detail.no_sysinfo_hint', 'The device reports it on the next heartbeat.')));
            fragment.appendChild(empty);
            return fragment;
        }
        var system = section('device_detail.section_system', 'System');
        system.appendChild(field('device_detail.os', 'Operating system', device.os));
        system.appendChild(field('device_detail.version', 'Version', device.version));
        system.appendChild(field('devices.hostname', 'Hostname', device.hostname));
        fragment.appendChild(system);
        return fragment;
    }

    function renderMetrics (device) {
        var fragment = document.createDocumentFragment();
        var loading = el('p', 'device-detail-empty', msg('common.loading', 'Loading…'));
        fragment.appendChild(loading);

        api('/api/peers/' + encodeURIComponent(device.id) + '/metrics?limit=100').then(function (payload) {
            var metrics = (payload && payload.metrics) || [];
            loading.remove();
            if (!metrics.length) {
                var empty = el('p', 'device-detail-empty', msg('device_detail.no_metrics', 'No metrics recorded yet.'));
                empty.appendChild(el('span', 'device-detail-hint', msg('device_detail.no_metrics_hint', 'Metrics arrive with each heartbeat.')));
                fragment.appendChild(empty);
                return;
            }
            var latest = metrics[metrics.length - 1];
            var current = section('device_detail.section_current_usage', 'Current usage');
            current.appendChild(metricBar('device_detail.metric_cpu', 'CPU', latest.cpu));
            current.appendChild(metricBar('device_detail.metric_memory', 'Memory', latest.memory));
            current.appendChild(metricBar('device_detail.metric_disk', 'Disk', latest.disk));
            fragment.appendChild(current);

            var history = section('device_detail.section_usage_history', 'Usage history');
            history.appendChild(renderSparkline(metrics, 'cpu'));
            history.appendChild(renderSparkline(metrics, 'memory'));
            history.appendChild(renderSparkline(metrics, 'disk'));
            fragment.appendChild(history);
        }).catch(function (error) {
            loading.remove();
            fragment.appendChild(el('p', 'device-detail-empty', error.message));
        });

        return fragment;
    }

    function metricBar (labelKey, fallback, value) {
        var percent = Math.max(0, Math.min(100, Number(value) || 0));
        var wrap = el('div', 'device-detail-metric');
        var head = el('div', 'device-detail-metric-head');
        head.appendChild(el('span', null, msg(labelKey, fallback)));
        head.appendChild(el('span', 'device-detail-metric-value', percent.toFixed(1) + '%'));
        wrap.appendChild(head);
        var track = el('div', 'device-detail-metric-track');
        var fill = el('div', 'device-detail-metric-fill');
        fill.style.width = percent + '%';
        if (percent >= 90) fill.classList.add('is-danger');
        else if (percent >= 75) fill.classList.add('is-warning');
        track.appendChild(fill);
        wrap.appendChild(track);
        return wrap;
    }

    function renderSparkline (metrics, key) {
        var values = metrics.map(function (item) { return Number(item[key]) || 0; });
        var max = Math.max.apply(null, values.concat([1]));
        var row = el('div', 'device-detail-spark');
        row.appendChild(el('span', 'device-detail-spark-label', key));
        var bars = el('div', 'device-detail-spark-bars');
        values.slice(-40).forEach(function (value) {
            var bar = el('span', 'device-detail-spark-bar');
            bar.style.height = Math.max(2, Math.round((value / max) * 100)) + '%';
            bar.title = value.toFixed(1) + '%';
            bars.appendChild(bar);
        });
        row.appendChild(bars);
        return row;
    }

    function renderActivity (device) {
        var fragment = document.createDocumentFragment();
        var loading = el('p', 'device-detail-empty', msg('common.loading', 'Loading…'));
        fragment.appendChild(loading);

        api('/api/panel/activity/' + encodeURIComponent(device.id) + '?limit=50').then(function (payload) {
            loading.remove();
            var sessions = (payload && payload.sessions) || [];
            if (!sessions.length) {
                fragment.appendChild(el('p', 'device-detail-empty', msg('device_detail.sessions_empty', 'No activity recorded.')));
                return;
            }
            var table = el('table', 'device-detail-table');
            var head = el('thead');
            var headRow = el('tr');
            ['device_detail.sessions_col_when', 'device_detail.sessions_col_who', 'device_detail.sessions_col_duration']
                .forEach(function (key, index) {
                    headRow.appendChild(el('th', null, msg(key, ['When', 'Who', 'Duration'][index])));
                });
            head.appendChild(headRow);
            table.appendChild(head);
            var body = el('tbody');
            sessions.forEach(function (session) {
                var row = el('tr');
                row.appendChild(el('td', null, absoluteTime(session.started_at || session.reported_at)));
                row.appendChild(el('td', null, session.username || session.user || '-'));
                row.appendChild(el('td', null, session.duration_seconds != null ? session.duration_seconds + 's' : '-'));
                body.appendChild(row);
            });
            table.appendChild(body);
            fragment.appendChild(table);
        }).catch(function (error) {
            loading.remove();
            fragment.appendChild(el('p', 'device-detail-empty', error.message));
        });

        return fragment;
    }

    function renderTags (device) {
        var fragment = document.createDocumentFragment();
        var wrap = section('device_detail.tags', 'Tags');
        var list = el('div', 'device-detail-tags');
        var tags = String(device.tags || '').split(',').map(function (tag) { return tag.trim(); }).filter(Boolean);

        function paint () {
            list.innerHTML = '';
            if (!tags.length) {
                list.appendChild(el('span', 'device-detail-hint', msg('device_detail.no_tags', 'No tags.')));
                return;
            }
            tags.forEach(function (tag) {
                var chip = el('span', 'device-detail-tag');
                chip.appendChild(el('span', null, tag));
                var remove = el('button', 'device-detail-tag-remove');
                remove.type = 'button';
                remove.setAttribute('aria-label', msg('actions.delete', 'Remove'));
                remove.appendChild(icon('close'));
                remove.addEventListener('click', function () {
                    tags = tags.filter(function (value) { return value !== tag; });
                    saveTags();
                });
                chip.appendChild(remove);
                list.appendChild(chip);
            });
        }

        function saveTags () {
            api('/api/peers/' + encodeURIComponent(device.id), {
                method: 'PATCH',
                body: { tags: tags.join(',') }
            }).then(function () {
                device.tags = tags.join(',');
                paint();
                toast(msg('devices.tags', 'Tags') + ' ' + msg('common.saved', 'saved'));
            }).catch(function (error) {
                toast(error.message, 'error');
            });
        }

        var form = el('form', 'device-detail-tag-form');
        var input = el('input', 'form-input');
        input.type = 'text';
        input.placeholder = msg('device_detail.tag_placeholder', 'Add a tag');
        var add = el('button', 'btn btn-secondary btn-sm', msg('device_detail.add_tag', 'Add'));
        add.type = 'submit';
        form.appendChild(input);
        form.appendChild(add);
        form.addEventListener('submit', function (event) {
            event.preventDefault();
            var value = input.value.trim();
            if (!value) return;
            if (tags.indexOf(value) !== -1) {
                toast(msg('device_detail.tag_exists', 'Tag already present'), 'error');
                return;
            }
            tags.push(value);
            input.value = '';
            saveTags();
        });

        paint();
        wrap.appendChild(list);
        wrap.appendChild(form);
        fragment.appendChild(wrap);
        return fragment;
    }

    function renderActions (device) {
        var fragment = document.createDocumentFragment();
        var wrap = section('device_detail.section_manage', 'Manage');

        function action (labelKey, fallback, iconName, handler, danger) {
            var button = el('button', 'device-detail-action' + (danger ? ' is-danger' : ''));
            button.type = 'button';
            button.appendChild(icon(iconName));
            button.appendChild(el('span', null, msg(labelKey, fallback)));
            button.addEventListener('click', handler);
            return button;
        }

        if (device.live_online) {
            wrap.appendChild(action('device_detail.action_connect_web', 'Connect (web)', 'connected_tv', function () {
                window.open('/remote/' + encodeURIComponent(device.id), '_blank', 'noopener');
            }));
        }
        wrap.appendChild(action('devices.change_id', 'Change ID', 'badge', function () {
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
                    close();
                }).catch(function (error) { toast(error.message, 'error'); });
            });
        }));
        wrap.appendChild(action(device.banned ? 'actions.unban' : 'actions.ban', device.banned ? 'Unban' : 'Ban',
            device.banned ? 'lock_open' : 'block', function () {
                window.UI.modal.confirm({
                    title: msg(device.banned ? 'devices.unban_title' : 'devices.ban_title', device.banned ? 'Unban device' : 'Ban device'),
                    message: msg(device.banned ? 'devices.unban_confirm' : 'devices.ban_confirm', 'Are you sure?'),
                    confirmLabel: msg(device.banned ? 'actions.unban' : 'actions.ban', device.banned ? 'Unban' : 'Ban'),
                    danger: !device.banned
                }).then(function (ok) {
                    if (!ok) return;
                    return api('/api/peers/' + encodeURIComponent(device.id) + (device.banned ? '/unban' : '/ban'), { method: 'POST' })
                        .then(function () {
                            toast(msg(device.banned ? 'devices.unban_success' : 'devices.ban_success', 'Done'));
                            refresh();
                        }).catch(function (error) { toast(error.message, 'error'); });
                });
            }, !device.banned));
        wrap.appendChild(action(device.soft_deleted ? 'devices.restore_action' : 'actions.delete',
            device.soft_deleted ? 'Restore' : 'Delete', device.soft_deleted ? 'restore' : 'delete', function () {
                window.UI.modal.confirm({
                    title: msg(device.soft_deleted ? 'devices.restore_title' : 'devices.delete_title', 'Confirm'),
                    message: msg(device.soft_deleted ? 'devices.restore_confirm' : 'devices.delete_confirm', 'Are you sure?'),
                    confirmLabel: msg(device.soft_deleted ? 'devices.restore_action' : 'actions.delete', 'Confirm'),
                    danger: !device.soft_deleted
                }).then(function (ok) {
                    if (!ok) return;
                    var path = '/api/peers/' + encodeURIComponent(device.id);
                    var request = device.soft_deleted
                        ? api(path + '/restore', { method: 'POST' })
                        : api(path, { method: 'DELETE' });
                    return request.then(function () {
                        toast(msg(device.soft_deleted ? 'devices.restore_success' : 'devices.delete_success', 'Done'));
                        close();
                    }).catch(function (error) { toast(error.message, 'error'); });
                });
            }, !device.soft_deleted));

        fragment.appendChild(wrap);
        return fragment;
    }

    var RENDERERS = {
        overview: renderOverview,
        hardware: renderHardware,
        metrics: renderMetrics,
        activity: renderActivity,
        tags: renderTags,
        actions: renderActions
    };

    /* ── Drawer ───────────────────────────────────────────────────────── */

    function drawerElement () {
        var existing = document.getElementById('device-detail-drawer');
        if (existing) return existing;

        var drawer = el('aside', 'device-detail-drawer');
        drawer.id = 'device-detail-drawer';
        drawer.setAttribute('role', 'dialog');
        drawer.setAttribute('aria-modal', 'false');
        drawer.hidden = true;

        var header = el('div', 'device-detail-header');
        var titleWrap = el('div', 'device-detail-title-wrap');
        var title = el('h2', 'device-detail-title');
        title.id = 'device-detail-title';
        var subtitle = el('span', 'device-detail-subtitle');
        subtitle.id = 'device-detail-subtitle';
        titleWrap.appendChild(title);
        titleWrap.appendChild(subtitle);
        var closeBtn = el('button', 'device-detail-close');
        closeBtn.type = 'button';
        closeBtn.setAttribute('aria-label', msg('actions.close', 'Close'));
        closeBtn.appendChild(icon('close'));
        closeBtn.addEventListener('click', close);
        header.appendChild(titleWrap);
        header.appendChild(closeBtn);

        var tabs = el('div', 'device-detail-tabs');
        tabs.id = 'device-detail-tabs';
        tabs.setAttribute('role', 'tablist');

        var content = el('div', 'device-detail-content');
        content.id = 'device-detail-content';

        drawer.appendChild(header);
        drawer.appendChild(tabs);
        drawer.appendChild(content);
        document.body.appendChild(drawer);
        return drawer;
    }

    function renderTabs () {
        var tabs = document.getElementById('device-detail-tabs');
        if (!tabs) return;
        tabs.innerHTML = '';
        TABS.forEach(function (tab) {
            var button = el('button', 'device-detail-tab' + (tab.id === state.activeTab ? ' active' : ''));
            button.type = 'button';
            button.setAttribute('role', 'tab');
            button.dataset.tab = tab.id;
            button.appendChild(icon(tab.icon));
            button.appendChild(el('span', null, msg(tab.key, tab.fallback)));
            button.addEventListener('click', function () { switchTab(tab.id); });
            tabs.appendChild(button);
        });
    }

    function switchTab (tabId) {
        state.activeTab = tabId;
        renderTabs();
        renderContent();
    }

    function renderContent () {
        var content = document.getElementById('device-detail-content');
        if (!content || !state.device) return;
        content.innerHTML = '';
        var renderer = RENDERERS[state.activeTab] || renderOverview;
        content.appendChild(renderer(state.device));
    }

    function paint () {
        var drawer = drawerElement();
        var title = document.getElementById('device-detail-title');
        var subtitle = document.getElementById('device-detail-subtitle');
        if (title) title.textContent = state.device.display_name || state.device.hostname || state.device.id;
        if (subtitle) {
            var info = statusInfo(state.device);
            subtitle.textContent = state.device.id + ' · ' + info.label;
            subtitle.className = 'device-detail-subtitle status-' + info.className;
        }
        renderTabs();
        renderContent();
        drawer.hidden = false;
        document.body.classList.add('device-detail-open');
    }

    function open (deviceId) {
        state.deviceId = deviceId;
        state.activeTab = 'overview';
        var drawer = drawerElement();
        drawer.hidden = false;
        document.body.classList.add('device-detail-open');
        var content = document.getElementById('device-detail-content');
        if (content) content.innerHTML = '<p class="device-detail-empty">' + msg('common.loading', 'Loading…') + '</p>';
        return refresh();
    }

    function refresh () {
        if (!state.deviceId) return Promise.resolve();
        return api('/api/peers/' + encodeURIComponent(state.deviceId)).then(function (device) {
            state.device = device;
            paint();
            return device;
        }).catch(function (error) {
            var content = document.getElementById('device-detail-content');
            if (content) content.innerHTML = '';
            if (content) content.appendChild(el('p', 'device-detail-empty', error.message));
            return null;
        });
    }

    function close () {
        var drawer = document.getElementById('device-detail-drawer');
        if (drawer) drawer.hidden = true;
        document.body.classList.remove('device-detail-open');
        state.deviceId = null;
        state.device = null;
    }

    document.addEventListener('keydown', function (event) {
        if (event.key === 'Escape' && state.deviceId) close();
    });

    window.DeviceDetail = {
        open: open,
        close: close,
        refresh: refresh,
        isOpen: function () { return !!state.deviceId; }
    };
})();
