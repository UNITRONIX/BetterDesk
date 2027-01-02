/* BetterDesk Go console — hardware and software inventory. */
(function () {
    'use strict';

    var root = document.getElementById('inventory-page');
    if (!root) return;

    var canCollect = root.getAttribute('data-can-collect') === 'true';

    var catalog = {};
    try {
        catalog = JSON.parse(document.getElementById('inventory-i18n').textContent || '{}') || {};
    } catch (e) { catalog = {}; }

    var common = {};
    try {
        common = JSON.parse(document.getElementById('inventory-common-i18n').textContent || '{}') || {};
    } catch (e) { common = {}; }

    var state = {
        devices: [],
        search: '',
        activeDevice: '',
        loaded: false
    };

    function t (key, fallback) {
        return catalog[key] || fallback;
    }

    function tc (key, fallback) {
        return common[key] || fallback;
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
        window.setTimeout(function () { item.remove(); }, 3600);
    }

    function el (tag, className, text) {
        var node = document.createElement(tag);
        if (className) node.className = className;
        if (text !== undefined && text !== null) node.textContent = String(text);
        return node;
    }

    // ------------------------------------------------------------------
    //  Formatting helpers
    // ------------------------------------------------------------------
    function formatBytes (mb) {
        var value = Number(mb);
        if (!isFinite(value) || value <= 0) return '—';
        var units = ['MB', 'GB', 'TB'];
        var i = 0;
        while (value >= 1024 && i < units.length - 1) {
            value = value / 1024;
            i++;
        }
        return (i === 0 && value < 1 ? value.toFixed(0) : value.toFixed(1)) + ' ' + units[i];
    }

    function formatMemory (totalMB, usedMB) {
        var total = Number(totalMB) || 0;
        if (total <= 0) return '—';
        var used = Number(usedMB) || 0;
        var pct = Math.max(0, Math.min(100, Math.round((used / total) * 100)));
        return formatBytes(used) + ' / ' + formatBytes(total) + ' (' + pct + '%)';
    }

    function formatDuration (seconds) {
        var value = Number(seconds);
        if (!isFinite(value) || value <= 0) return '—';
        var days = Math.floor(value / 86400);
        var hours = Math.floor((value % 86400) / 3600);
        var minutes = Math.floor((value % 3600) / 60);
        var parts = [];
        if (days) parts.push(days + 'd');
        if (hours) parts.push(hours + 'h');
        if (minutes || !parts.length) parts.push(minutes + 'm');
        return parts.join(' ');
    }

    function formatTimeAgo (value) {
        if (!value) return '—';
        var date = new Date(value);
        if (isNaN(date.getTime()) || date.getFullYear() < 2000) return '—';
        var diff = Math.max(0, Math.floor((Date.now() - date.getTime()) / 1000));
        if (diff < 60) return tc('seconds_ago', '{count}s ago').replace('{count}', diff);
        if (diff < 3600) return tc('minutes_ago', '{count}m ago').replace('{count}', Math.floor(diff / 60));
        if (diff < 86400) return tc('hours_ago', '{count}h ago').replace('{count}', Math.floor(diff / 3600));
        if (diff < 86400 * 30) return tc('days_ago', '{count}d ago').replace('{count}', Math.floor(diff / 86400));
        try {
            var lang = (window.BetterDesk && window.BetterDesk.lang) || undefined;
            return date.toLocaleDateString(lang);
        } catch (e) {
            return date.toLocaleDateString();
        }
    }

    function truncate (value, limit) {
        var text = (value === undefined || value === null || value === '') ? '—' : String(value);
        return text.length > limit ? text.slice(0, limit - 1) + '…' : text;
    }

    // ------------------------------------------------------------------
    //  Inventory list
    // ------------------------------------------------------------------
    function loadInventory () {
        var body = byId('inventory-body');
        if (body) {
            body.textContent = '';
            var loadingRow = el('tr', 'inventory-loading-row');
            var loadingCell = el('td', null, tc('loading', 'Loading...'));
            loadingCell.colSpan = 8;
            loadingRow.appendChild(loadingCell);
            body.appendChild(loadingRow);
        }
        return api('GET', '/api/panel/inventory').then(function (payload) {
            state.devices = (payload && payload.devices) || [];
            state.loaded = true;
            updateSourceNote();
            updateStats();
            renderTable();
        }).catch(function (error) {
            state.devices = [];
            state.loaded = false;
            updateSourceNote();
            updateStats();
            if (!body) return;
            body.textContent = '';
            var row = el('tr', 'inventory-empty-row');
            var cell = el('td', 'inventory-detail-message is-error',
                tc('error', 'Error') + ': ' + (error.message || 'Could not load inventory'));
            cell.colSpan = 8;
            row.appendChild(cell);
            body.appendChild(row);
        });
    }

    function filteredDevices () {
        var query = state.search.trim().toLowerCase();
        if (!query) return state.devices;
        return state.devices.filter(function (device) {
            return String(device.device_id || '').toLowerCase().indexOf(query) >= 0 ||
                String(device.hostname || '').toLowerCase().indexOf(query) >= 0 ||
                String(device.os || '').toLowerCase().indexOf(query) >= 0 ||
                String(device.cpu || '').toLowerCase().indexOf(query) >= 0;
        });
    }

    function updateSourceNote () {
        var note = byId('inventory-source-note');
        if (!note) return;
        var peerList = state.devices.length > 0 && state.devices.every(function (device) {
            return device.source === 'peer_list';
        });
        note.hidden = !peerList;
    }

    function updateStats () {
        var devices = state.devices;
        setText('stat-devices', devices.length ? String(devices.length) : '—');

        var cpuValues = [];
        var memoryTotal = 0;
        var diskCount = 0;
        devices.forEach(function (device) {
            if (typeof device.cpu_usage === 'number' && isFinite(device.cpu_usage)) cpuValues.push(device.cpu_usage);
            memoryTotal += Number(device.memory_total_mb) || 0;
            diskCount += Number(device.disk_count) || 0;
        });

        if (cpuValues.length) {
            var avg = cpuValues.reduce(function (sum, value) { return sum + value; }, 0) / cpuValues.length;
            setText('stat-cpu', avg.toFixed(1) + '%');
        } else {
            setText('stat-cpu', '—');
        }
        setText('stat-memory', memoryTotal > 0 ? formatBytes(memoryTotal) : '—');
        setText('stat-disks', diskCount > 0 ? String(diskCount) : '—');
    }

    function setText (id, value) {
        var node = byId(id);
        if (node) node.textContent = value;
    }

    function renderTable () {
        var body = byId('inventory-body');
        if (!body) return;
        var devices = filteredDevices();
        body.textContent = '';

        if (!devices.length) {
            var emptyRow = el('tr', 'inventory-empty-row');
            var emptyCell = el('td', 'inventory-detail-message', t('no_devices', 'No devices with inventory data found'));
            emptyCell.colSpan = 8;
            emptyRow.appendChild(emptyCell);
            body.appendChild(emptyRow);
            return;
        }

        devices.forEach(function (device) {
            var row = document.createElement('tr');
            row.appendChild(el('td', 'inventory-device-id', truncate(device.device_id, 40)));
            row.appendChild(el('td', 'cell-primary', truncate(device.hostname || device.device_id, 60)));
            row.appendChild(el('td', null, truncate(device.os, 60)));
            row.appendChild(el('td', 'inventory-cpu-cell', truncate(device.cpu, 30)));
            row.appendChild(el('td', null, formatMemory(device.memory_total_mb, device.memory_used_mb)));
            row.appendChild(el('td', 'numeric', Number(device.disk_count) > 0 ? String(device.disk_count) : '—'));

            var seen = device.collected_at || device.last_seen;
            var seenCell = el('td', 'inventory-time-cell', formatTimeAgo(seen));
            if (seen) seenCell.title = String(seen);
            row.appendChild(seenCell);

            var actions = document.createElement('td');
            actions.className = 'col-actions';
            var button = el('button', 'btn btn-sm btn-secondary view-detail-btn');
            button.type = 'button';
            button.setAttribute('data-id', device.device_id || '');
            button.setAttribute('aria-label', t('view_detail', 'View Detail'));
            var icon = el('span', 'material-icons', 'visibility');
            icon.setAttribute('aria-hidden', 'true');
            button.appendChild(icon);
            button.appendChild(document.createTextNode(t('view_detail', 'View Detail')));
            button.addEventListener('click', function () { openDetail(device.device_id); });
            actions.appendChild(button);
            row.appendChild(actions);

            body.appendChild(row);
        });
    }

    // ------------------------------------------------------------------
    //  Detail modal
    // ------------------------------------------------------------------
    function openModal (id) {
        var modal = byId(id);
        if (!modal) return;
        modal.hidden = false;
        modal.classList.add('open');
        modal.classList.add('is-open');
    }

    function closeModal (id) {
        var modal = byId(id);
        if (!modal) return;
        modal.hidden = true;
        modal.classList.remove('open');
        modal.classList.remove('is-open');
    }

    function setModalMessage (message, isError) {
        var body = byId('detail-modal-body');
        if (!body) return;
        body.textContent = '';
        body.appendChild(el('p', 'inventory-detail-message' + (isError ? ' is-error' : ''), message));
    }

    function hideCollectButton () {
        var button = byId('detail-collect-btn');
        if (button) {
            button.hidden = true;
            button.removeAttribute('data-device-id');
        }
    }

    function showCollectButton (deviceId) {
        var button = byId('detail-collect-btn');
        if (!button || !canCollect) return;
        button.setAttribute('data-device-id', deviceId);
        button.hidden = false;
        button.disabled = false;
    }

    function detailSection (title) {
        var section = el('section', 'inventory-detail-section');
        section.appendChild(el('h3', 'inventory-detail-section-title', title));
        return section;
    }

    function detailGrid () {
        return el('div', 'inventory-detail-grid');
    }

    function detailItem (label, value) {
        var item = el('div', 'inventory-detail-item');
        item.appendChild(el('span', 'inventory-detail-label', label));
        item.appendChild(el('span', 'inventory-detail-value', value === undefined || value === null || value === '' ? '—' : value));
        return item;
    }

    function usageBar (percent) {
        var pct = Math.max(0, Math.min(100, Number(percent) || 0));
        var bar = el('div', 'inventory-usage-bar');
        var fill = el('div', 'inventory-usage-fill' + (pct > 90 ? ' is-bad' : (pct > 70 ? ' is-warn' : '')));
        fill.style.width = pct + '%';
        bar.appendChild(fill);
        return bar;
    }

    function meter (label, percent) {
        var wrap = el('div', 'inventory-meter');
        wrap.appendChild(el('span', 'inventory-meter-label', label));
        wrap.appendChild(usageBar(percent));
        return wrap;
    }

    function renderDetail (data) {
        var body = byId('detail-modal-body');
        if (!body) return;
        body.textContent = '';

        var telemetry = data.telemetry || {};
        var cpuUsage = (telemetry.cpu_usage !== undefined && telemetry.cpu_usage !== null) ? telemetry.cpu_usage : data.cpu_usage;
        var memoryTotal = Number(data.memory_total_mb) || Number(telemetry.memory_total_mb) || 0;
        var memoryUsed = Number(data.memory_used_mb) || Number(telemetry.memory_used_mb) || 0;

        // System
        var system = detailSection(t('system', 'System'));
        var systemGrid = detailGrid();
        systemGrid.appendChild(detailItem(t('device_id', 'Device ID'), data.device_id));
        systemGrid.appendChild(detailItem(t('hostname', 'Hostname'), data.hostname));
        systemGrid.appendChild(detailItem(t('os', 'Operating System'), data.os));
        systemGrid.appendChild(detailItem(t('architecture', 'Architecture'), data.architecture));
        systemGrid.appendChild(detailItem(t('kernel', 'Kernel'), data.kernel));
        systemGrid.appendChild(detailItem(t('uptime', 'Uptime'), formatDuration(data.uptime !== undefined && data.uptime !== null ? data.uptime : telemetry.uptime)));
        system.appendChild(systemGrid);
        body.appendChild(system);

        // CPU
        var cpu = detailSection('CPU');
        var cpuGrid = detailGrid();
        cpuGrid.appendChild(detailItem(t('model', 'Model'), data.cpu));
        cpuGrid.appendChild(detailItem(t('cpu_cores', 'CPU Cores'), data.cpu_cores));
        cpu.appendChild(cpuGrid);
        if (cpuUsage !== undefined && cpuUsage !== null && isFinite(Number(cpuUsage))) {
            var cpuPct = Number(cpuUsage);
            cpu.appendChild(meter(t('cpu_usage', 'CPU Usage') + ': ' + cpuPct.toFixed(1) + '%', cpuPct));
        }
        body.appendChild(cpu);

        // Memory
        var memory = detailSection(t('memory', 'Memory'));
        var memoryGrid = detailGrid();
        memoryGrid.appendChild(detailItem(t('total', 'Total'), memoryTotal > 0 ? formatBytes(memoryTotal) : '—'));
        memoryGrid.appendChild(detailItem(t('used', 'Used'), memoryUsed > 0 ? formatBytes(memoryUsed) : '—'));
        memory.appendChild(memoryGrid);
        if (memoryTotal > 0) {
            var memPct = Math.round((memoryUsed / memoryTotal) * 100);
            memory.appendChild(meter(t('memory_usage', 'Memory Usage') + ': ' + memPct + '%', memPct));
        }
        body.appendChild(memory);

        // Disks
        var disks = Array.isArray(data.disks) ? data.disks : [];
        if (disks.length) {
            var diskSection = detailSection(t('disks', 'Disks'));
            disks.forEach(function (disk) {
                var total = Number(disk.total_gb) || 0;
                var used = Number(disk.used_gb) || 0;
                var pct = total > 0 ? Math.round((used / total) * 100) : (Number(disk.usage_percent) || 0);
                var row = el('div', 'inventory-disk-row');
                var mount = String(disk.mount_point || disk.device || '?');
                if (mount.slice(-1) !== ':') mount += ':';
                var label = mount + ' ' + pct + '% (' + used.toFixed(1) + ' / ' + total.toFixed(1) + ' GB)';
                row.appendChild(el('span', 'inventory-meter-label', label));
                row.appendChild(usageBar(pct));
                diskSection.appendChild(row);
            });
            body.appendChild(diskSection);
        }

        // Network interfaces
        var nics = Array.isArray(data.network_interfaces) ? data.network_interfaces : [];
        if (nics.length) {
            var nicSection = detailSection(t('network_interfaces', 'Network Interfaces'));
            nics.forEach(function (nic) {
                var row = el('div', 'inventory-nic-row');
                row.appendChild(el('span', 'inventory-nic-name', nic.name || nic.interface || '—'));
                if (nic.mac_address || nic.mac) {
                    row.appendChild(el('span', 'inventory-nic-detail', t('mac_address', 'MAC Address') + ': ' + (nic.mac_address || nic.mac)));
                }
                var ips = Array.isArray(nic.ip_addresses) ? nic.ip_addresses : (Array.isArray(nic.ipv4) ? nic.ipv4 : []);
                if (ips.length) {
                    row.appendChild(el('span', 'inventory-nic-detail', t('ip_addresses', 'IP Addresses') + ': ' + ips.join(', ')));
                }
                nicSection.appendChild(row);
            });
            body.appendChild(nicSection);
        }

        // Software
        var software = data.software || {};
        var apps = Array.isArray(software.apps) ? software.apps : [];
        if (apps.length) {
            var softwareSection = detailSection(t('software', 'Software') + ' (' + apps.length + ')');
            var list = el('ul', 'inventory-software-list');
            apps.forEach(function (app) {
                var item = el('li', 'inventory-software-item');
                item.appendChild(el('span', 'inventory-software-name', app.name || app.display_name || '—'));
                item.appendChild(el('span', 'inventory-software-version', app.version || ''));
                list.appendChild(item);
            });
            softwareSection.appendChild(list);
            body.appendChild(softwareSection);
        }
    }

    function syncDeviceParam (deviceId) {
        try {
            var url = new URL(window.location.href);
            if (deviceId) url.searchParams.set('device', deviceId);
            else url.searchParams.delete('device');
            window.history.replaceState({}, '', url.toString());
        } catch (e) { /* history is best-effort */ }
    }

    function openDetail (deviceId) {
        var id = String(deviceId || '').trim();
        if (!id) return;
        state.activeDevice = id;
        hideCollectButton();
        setModalMessage(tc('loading', 'Loading...'), false);
        openModal('detail-modal');
        syncDeviceParam(id);
        return api('GET', '/api/panel/inventory/' + encodeURIComponent(id)).then(function (data) {
            if (state.activeDevice !== id) return;
            renderDetail(data || {});
            showCollectButton(id);
        }).catch(function (error) {
            if (state.activeDevice !== id) return;
            if (error.status === 404) {
                setModalMessage(t('no_inventory', 'No inventory data for this device yet.'), false);
            } else {
                setModalMessage(tc('error', 'Error') + ': ' + (error.message || 'Could not load inventory detail'), true);
            }
            if (error.status !== 404) hideCollectButton();
        });
    }

    function closeDetail () {
        state.activeDevice = '';
        closeModal('detail-modal');
        hideCollectButton();
        syncDeviceParam('');
    }

    function collectNow (deviceId) {
        var id = String(deviceId || '').trim();
        if (!id || !canCollect) return;
        var button = byId('detail-collect-btn');
        if (button) button.disabled = true;
        api('POST', '/api/panel/inventory/' + encodeURIComponent(id) + '/collect', {}).then(function () {
            toast(t('collect_queued', 'Inventory refresh command queued.'), 'success');
        }).catch(function (error) {
            toast(t('collect_failed', 'Could not queue the inventory refresh.') + ': ' + (error.message || ''), 'error');
        }).finally(function () {
            if (button) button.disabled = false;
        });
    }

    // ------------------------------------------------------------------
    //  Wiring
    // ------------------------------------------------------------------
    function initialDeviceId () {
        var fromAttr = String(root.getAttribute('data-active-device') || '').trim();
        if (fromAttr) return fromAttr;
        try {
            return String(new URLSearchParams(window.location.search).get('device') || '').trim();
        } catch (e) {
            return '';
        }
    }

    function applyInitialSearch () {
        var initial = '';
        try {
            initial = String(new URLSearchParams(window.location.search).get('q') || '').trim();
        } catch (e) { initial = ''; }
        if (!initial) return;
        var input = byId('search-input');
        if (input) input.value = initial;
        state.search = initial;
    }

    function bind () {
        var refresh = byId('refresh-btn');
        if (refresh) refresh.addEventListener('click', loadInventory);

        var search = byId('search-input');
        if (search) {
            var timer = null;
            search.addEventListener('input', function () {
                if (timer) window.clearTimeout(timer);
                timer = window.setTimeout(function () {
                    state.search = search.value || '';
                    renderTable();
                }, 200);
            });
        }

        var collect = byId('detail-collect-btn');
        if (collect) {
            collect.addEventListener('click', function () {
                collectNow(collect.getAttribute('data-device-id') || state.activeDevice);
            });
        }

        Array.prototype.forEach.call(root.querySelectorAll('[data-close="detail-modal"]'), function (button) {
            button.addEventListener('click', closeDetail);
        });

        var modal = byId('detail-modal');
        if (modal) {
            modal.addEventListener('click', function (event) {
                if (event.target === modal) closeDetail();
            });
        }
        document.addEventListener('keydown', function (event) {
            if (event.key === 'Escape' && modal && !modal.hidden) closeDetail();
        });
    }

    bind();
    applyInitialSearch();
    var initialDevice = initialDeviceId();
    loadInventory().then(function () {
        if (initialDevice) openDetail(initialDevice);
    });

    window.InventoryPage = {
        reload: loadInventory,
        openDetail: openDetail,
        closeDetail: closeDetail
    };
})();
