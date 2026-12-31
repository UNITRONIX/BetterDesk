/* BetterDesk Go console — cross-platform compatibility (P11 port). */
(function () {
    'use strict';

    var root = document.getElementById('cross-platform-page');
    if (!root) return;

    var catalog = {};
    try {
        catalog = JSON.parse((document.getElementById('cross-platform-i18n') || {}).textContent || '{}') || {};
    } catch (_) {
        catalog = {};
    }

    function t (key) {
        var normalized = String(key || '').replace(/^cross_platform\./, '');
        var parts = normalized.split('.');
        var node = catalog;
        for (var i = 0; i < parts.length; i++) {
            if (node && typeof node === 'object' && Object.prototype.hasOwnProperty.call(node, parts[i])) {
                node = node[parts[i]];
            } else {
                node = null;
                break;
            }
        }
        if (typeof node === 'string' && node) return node;
        return parts[parts.length - 1];
    }

    var PLATFORMS = ['windows', 'linux_x86', 'linux_arm', 'macos', 'android', 'ios', 'web', 'chromeos'];

    var MATRIX = [
        { feature: 'feat_desktop_client',    vals: ['full','full','full','full','planned','planned','partial','partial'] },
        { feature: 'feat_background_agent',  vals: ['full','full','full','partial','partial','none','none','partial'] },
        { feature: 'feat_remote_target',     vals: ['full','full','partial','partial','partial','none','partial','partial'] },
        { feature: 'feat_screen_capture',    vals: ['full','full','full','partial','partial','none','partial','partial'] },
        { feature: 'feat_input_injection',   vals: ['full','full','full','partial','partial','none','partial','none'] },
        { feature: 'feat_file_transfer',     vals: ['full','full','full','full','partial','none','partial','partial'] },
        { feature: 'feat_clipboard_sync',    vals: ['full','full','full','full','partial','none','partial','partial'] },
        { feature: 'feat_audio_streaming',   vals: ['full','full','partial','partial','none','none','partial','none'] },
        { feature: 'feat_chat',              vals: ['full','full','full','full','full','full','full','full'] },
        { feature: 'feat_session_recording', vals: ['full','full','full','partial','none','none','partial','none'] },
        { feature: 'feat_multi_monitor',     vals: ['full','full','full','full','partial','none','partial','none'] },
        { feature: 'feat_unattended_access', vals: ['full','full','full','partial','partial','none','none','none'] },
        { feature: 'feat_h264',              vals: ['full','full','full','full','full','none','partial','full'] },
        { feature: 'feat_vp9',               vals: ['full','full','full','full','partial','none','partial','partial'] },
        { feature: 'feat_av1',               vals: ['partial','partial','none','partial','none','none','partial','none'] },
        { feature: 'feat_cdap_agent',        vals: ['full','full','full','partial','none','none','none','none'] }
    ];

    var LIMITATIONS = [
        { platform: 'windows', icon: 'desktop_windows', status: 'production', items: [
            'limit_win_uac', 'limit_win_service', 'limit_win_firewall', 'limit_win_virtual_account'
        ]},
        { platform: 'linux', icon: 'computer', status: 'production', items: [
            'limit_linux_wayland', 'limit_linux_pipewire', 'limit_linux_arm', 'limit_linux_unprivileged'
        ]},
        { platform: 'macos', icon: 'laptop_mac', status: 'testing', items: [
            'limit_mac_screen', 'limit_mac_signing', 'limit_mac_notarize'
        ]},
        { platform: 'android', icon: 'phone_android', status: 'planned', items: [
            'limit_android_projection', 'limit_android_accessibility', 'limit_android_battery'
        ]},
        { platform: 'ios', icon: 'phone_iphone', status: 'limited', items: [
            'limit_ios_capture', 'limit_ios_input', 'limit_ios_appstore'
        ]},
        { platform: 'web', icon: 'language', status: 'production', items: [
            'limit_web_https', 'limit_web_codec', 'limit_web_performance'
        ]},
        { platform: 'chromeos', icon: 'laptop_chromebook', status: 'experimental', items: [
            'limit_chrome_crostini', 'limit_chrome_pwa', 'limit_chrome_input'
        ]}
    ];

    var BAR_COLORS = ['#58a6ff','#3fb950','#d29922','#f85149','#a371f7','#f0883e','#79c0ff','#56d364'];

    function escapeHtml (str) {
        if (!str) return '';
        var div = document.createElement('div');
        div.textContent = String(str);
        return div.innerHTML;
    }

    function statusIcon (val) {
        var map = { full: '✔', partial: '◐', none: '✖', planned: '◎' };
        return '<span class="cp-status ' + val + '" title="' + escapeHtml(t('legend_' + val)) + '">' + (map[val] || '?') + '</span>';
    }

    function barHtml (label, value, max, color) {
        var pct = max > 0 ? Math.round((value / max) * 100) : 0;
        var safeColor = /^#[0-9a-fA-F]{3,8}$/.test(String(color || '')) ? color : '#58a6ff';
        return '<div class="cp-bar-row">' +
            '<span class="cp-bar-label">' + escapeHtml(label) + '</span>' +
            '<span class="cp-bar-track"><span class="cp-bar-fill" style="width:' + pct + '%;background:' + safeColor + '"></span></span>' +
            '<span class="cp-bar-value">' + value + ' (' + pct + '%)</span>' +
            '</div>';
    }

    function switchTab (tab) {
        var tabs = root.querySelectorAll('.crossplatform-tab');
        Array.prototype.forEach.call(tabs, function (item) {
            item.classList.toggle('active', item.getAttribute('data-tab') === tab);
        });
        var panels = root.querySelectorAll('.crossplatform-panel');
        Array.prototype.forEach.call(panels, function (panel) { panel.style.display = 'none'; });
        var activePanel = document.getElementById('panel-' + tab);
        if (activePanel) activePanel.style.display = 'block';

        var url = new URL(window.location.href);
        url.searchParams.set('tab', tab);
        try { history.replaceState(null, '', url); } catch (_) { /* ignore */ }

        if (tab === 'distribution') loadDistribution();
        if (tab === 'protocols') loadProtocols();
    }

    function renderMatrix () {
        var tbody = document.getElementById('matrix-body');
        if (!tbody) return;
        tbody.innerHTML = MATRIX.map(function (row) {
            var cells = row.vals.map(function (value) { return '<td>' + statusIcon(value) + '</td>'; }).join('');
            return '<tr><td>' + escapeHtml(t('cross_platform.feat_' + row.feature)) + '</td>' + cells + '</tr>';
        }).join('');
    }

    function loadDistribution () {
        fetch('/api/panel/cross-platform/distribution', { credentials: 'same-origin', headers: { 'Accept': 'application/json' } })
            .then(function (response) {
                if (!response.ok) throw new Error(response.statusText || ('HTTP ' + response.status));
                return response.json();
            })
            .then(renderDistribution)
            .catch(function (error) { console.error('Distribution fetch error:', error); });
    }

    function renderDistribution (data) {
        data = data || {};
        var platEl = document.getElementById('platform-chart');
        if (platEl) {
            var platforms = Object.entries(data.platforms || {}).sort(function (a, b) { return b[1] - a[1]; });
            platEl.innerHTML = platforms.length
                ? platforms.map(function (entry, i) { return barHtml(entry[0], entry[1], data.total, BAR_COLORS[i % BAR_COLORS.length]); }).join('')
                : '<p class="crossplatform-empty">' + escapeHtml(t('no_devices')) + '</p>';
        }

        var archEl = document.getElementById('arch-chart');
        if (archEl) {
            var archs = Object.entries(data.archs || {}).sort(function (a, b) { return b[1] - a[1]; });
            archEl.innerHTML = archs.length
                ? archs.map(function (entry, i) { return barHtml(entry[0], entry[1], data.total, BAR_COLORS[(i + 2) % BAR_COLORS.length]); }).join('')
                : '<p class="crossplatform-empty">' + escapeHtml(t('no_devices')) + '</p>';
        }

        var verEl = document.getElementById('version-chart');
        if (verEl) {
            var versions = Object.entries(data.versions || {}).sort(function (a, b) { return b[1] - a[1]; }).slice(0, 8);
            verEl.innerHTML = versions.length
                ? versions.map(function (entry, i) { return barHtml(entry[0], entry[1], data.total, BAR_COLORS[(i + 4) % BAR_COLORS.length]); }).join('')
                : '<p class="crossplatform-empty">' + escapeHtml(t('no_devices')) + '</p>';
        }

        var summaryEl = document.getElementById('summary-grid');
        if (summaryEl) {
            summaryEl.innerHTML =
                '<div class="cp-summary-item"><div class="cp-summary-value">' + (data.total || 0) + '</div><div class="cp-summary-label">' + escapeHtml(t('total_devices')) + '</div></div>' +
                '<div class="cp-summary-item"><div class="cp-summary-value">' + Object.keys(data.platforms || {}).length + '</div><div class="cp-summary-label">' + escapeHtml(t('unique_platforms')) + '</div></div>' +
                '<div class="cp-summary-item"><div class="cp-summary-value">' + Object.keys(data.archs || {}).length + '</div><div class="cp-summary-label">' + escapeHtml(t('unique_archs')) + '</div></div>' +
                '<div class="cp-summary-item"><div class="cp-summary-value">' + Object.keys(data.versions || {}).length + '</div><div class="cp-summary-label">' + escapeHtml(t('unique_versions')) + '</div></div>';
        }
    }

    function loadProtocols () {
        fetch('/api/panel/cross-platform/protocols', { credentials: 'same-origin', headers: { 'Accept': 'application/json' } })
            .then(function (response) {
                if (!response.ok) throw new Error(response.statusText || ('HTTP ' + response.status));
                return response.json();
            })
            .then(renderProtocols)
            .catch(function (error) { console.error('Protocols fetch error:', error); });
        renderProtoDiagram();
    }

    function renderProtocols (data) {
        data = data || {};
        var codecEl = document.getElementById('codec-bars');
        var codecEmpty = document.getElementById('codec-empty');
        if (codecEl) {
            var codecs = Object.entries(data.codecs || {}).sort(function (a, b) { return b[1] - a[1]; });
            if (codecs.length) {
                codecEl.innerHTML = codecs.map(function (entry, i) {
                    return barHtml(String(entry[0]).toUpperCase(), entry[1], data.totalOnline, BAR_COLORS[i % BAR_COLORS.length]);
                }).join('');
                if (codecEmpty) codecEmpty.hidden = true;
            } else {
                codecEl.innerHTML = '';
                if (codecEmpty) codecEmpty.hidden = false;
            }
        }

        var featEl = document.getElementById('feature-bars');
        var featEmpty = document.getElementById('feature-empty');
        if (featEl) {
            var features = Object.entries(data.features || {}).sort(function (a, b) { return b[1] - a[1]; });
            if (features.length) {
                featEl.innerHTML = features.map(function (entry, i) {
                    return barHtml(entry[0], entry[1], data.totalOnline, BAR_COLORS[(i + 3) % BAR_COLORS.length]);
                }).join('');
                if (featEmpty) featEmpty.hidden = true;
            } else {
                featEl.innerHTML = '';
                if (featEmpty) featEmpty.hidden = false;
            }
        }
    }

    function renderProtoDiagram () {
        var svg = document.getElementById('proto-svg');
        if (!svg) return;
        var styles = getComputedStyle(document.documentElement);
        var textColor = styles.getPropertyValue('--text-primary').trim() || '#e6edf3';
        var dimColor = styles.getPropertyValue('--text-secondary').trim() || '#8b949e';
        var accent = styles.getPropertyValue('--accent-blue').trim() || '#58a6ff';
        var borderColor = styles.getPropertyValue('--border-primary').trim() || '#30363d';

        svg.innerHTML =
            '<rect x="20" y="70" width="140" height="60" rx="8" fill="none" stroke="' + borderColor + '" stroke-width="1.5"/>' +
            '<text x="90" y="96" fill="' + textColor + '" text-anchor="middle" font-size="13" font-weight="600">' + escapeHtml(t('diagram_client')) + '</text>' +
            '<text x="90" y="114" fill="' + dimColor + '" text-anchor="middle" font-size="11">Capabilities</text>' +
            '<line x1="160" y1="100" x2="250" y2="100" stroke="' + accent + '" stroke-width="1.5" marker-end="url(#cpArrow)"/>' +
            '<text x="205" y="90" fill="' + dimColor + '" text-anchor="middle" font-size="10">ClientCapabilities</text>' +
            '<rect x="250" y="70" width="160" height="60" rx="8" fill="none" stroke="' + accent + '" stroke-width="1.5"/>' +
            '<text x="330" y="96" fill="' + textColor + '" text-anchor="middle" font-size="13" font-weight="600">' + escapeHtml(t('diagram_server')) + '</text>' +
            '<text x="330" y="114" fill="' + dimColor + '" text-anchor="middle" font-size="11">Negotiation</text>' +
            '<line x1="410" y1="100" x2="500" y2="100" stroke="' + accent + '" stroke-width="1.5" marker-end="url(#cpArrow)"/>' +
            '<text x="455" y="90" fill="' + dimColor + '" text-anchor="middle" font-size="10">SessionConfig</text>' +
            '<rect x="500" y="70" width="140" height="60" rx="8" fill="none" stroke="' + borderColor + '" stroke-width="1.5"/>' +
            '<text x="570" y="96" fill="' + textColor + '" text-anchor="middle" font-size="13" font-weight="600">' + escapeHtml(t('diagram_peer')) + '</text>' +
            '<text x="570" y="114" fill="' + dimColor + '" text-anchor="middle" font-size="11">Adapted stream</text>' +
            '<defs><marker id="cpArrow" markerWidth="8" markerHeight="6" refX="8" refY="3" orient="auto">' +
            '<path d="M0,0 L8,3 L0,6" fill="' + accent + '"/></marker></defs>';
    }

    function renderLimitations () {
        var grid = document.getElementById('limitations-grid');
        if (!grid) return;
        grid.innerHTML = LIMITATIONS.map(function (lim) {
            var items = lim.items.map(function (key) { return '<li>' + escapeHtml(t(key)) + '</li>'; }).join('');
            return '<div class="cp-limit-card">' +
                '<div class="cp-limit-header">' +
                '<div class="cp-limit-icon ' + lim.platform + '"><span class="material-icons">' + lim.icon + '</span></div>' +
                '<span class="cp-limit-name">' + escapeHtml(t('platform_' + lim.platform)) + '</span>' +
                '<span class="cp-limit-status ' + lim.status + '">' + escapeHtml(t('status_' + lim.status)) + '</span>' +
                '</div>' +
                '<ul class="cp-limit-list">' + items + '</ul>' +
                '</div>';
        }).join('');
    }

    function init () {
        renderMatrix();
        renderLimitations();

        var requested = String(root.getAttribute('data-active-tab') || '').trim();
        var known = { matrix: true, distribution: true, protocols: true, limitations: true };
        if (!known[requested]) requested = 'matrix';
        switchTab(requested);

        Array.prototype.forEach.call(root.querySelectorAll('.crossplatform-tab'), function (tab) {
            tab.addEventListener('click', function () { switchTab(tab.getAttribute('data-tab')); });
        });
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }

    window.CrossPlatform = { switchTab: switchTab };
})();
