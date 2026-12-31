/* BetterDesk Go console — public downloads portal (P11 port). */
(function () {
    'use strict';

    var grid = document.getElementById('installer-grid');
    if (!grid) return;

    var catalog = {};
    try {
        catalog = JSON.parse((document.getElementById('portal-i18n') || {}).textContent || '{}') || {};
    } catch (_) {
        catalog = {};
    }

    function t (key, fallback) {
        return Object.prototype.hasOwnProperty.call(catalog, key) && catalog[key] ? catalog[key] : (fallback || key);
    }

    function showMessage (message) {
        var empty = document.createElement('div');
        empty.className = 'portal-empty';
        empty.textContent = message;
        grid.replaceChildren(empty);
    }

    function emptyMessage (data) {
        if (data && data.reason === 'configured_windows_qs_missing') {
            return t('empty_configured_missing', 'Windows QuickSupport is not available yet. Contact your administrator.');
        }
        if (data && data.reason === 'no_release_imported') {
            return t('empty_no_release', 'No agent package has been published by your administrator yet. Ask them to import the latest Support Agent release in the console, then reload this page.');
        }
        if (data && data.reason === 'release_cache_incomplete') {
            return t('empty_cache_incomplete', 'An agent package was imported but its files are incomplete. Ask your administrator to import the latest release again.');
        }
        return t('empty_none', 'No installers available yet.');
    }

    fetch('/api/portal/installers', { credentials: 'omit', headers: { 'Accept': 'application/json' } })
        .then(function (response) {
            if (!response.ok) throw new Error('Installer request failed');
            return response.json();
        })
        .then(function (data) {
            if (!data || !data.success || !Array.isArray(data.installers)) {
                throw new Error('Invalid installer response');
            }
            if (data.installers.length === 0) {
                showMessage(emptyMessage(data));
                return;
            }
            var labels = { windows: 'Windows', linux: 'Linux', macos: 'macOS' };
            var installerFormats = ['setup-exe', 'msi', 'deb', 'rpm', 'arch', 'dmg', 'pkg'];
            var portableCards = new Map();
            var installerCards = new Map();
            var windowsConfigured = false;
            data.installers.forEach(function (installer, index) {
                var url = new URL(installer.url, window.location.origin);
                var localConfigured = url.pathname.indexOf('/downloads/configured-agent/') === 0;
                var configured = localConfigured || installer.configured === true;
                if (url.origin !== window.location.origin
                    || !(localConfigured || url.pathname.indexOf('/downloads/generic-agent/') === 0)) {
                    throw new Error('Invalid installer URL');
                }
                if (installer.platform === 'windows') {
                    if (configured) windowsConfigured = true;
                }
                var card = document.createElement('div');
                card.className = 'portal-card';
                var heading = document.createElement('h3');
                heading.textContent = Object.prototype.hasOwnProperty.call(labels, installer.platform)
                    ? labels[installer.platform]
                    : installer.platform;
                var arch = document.createElement('div');
                arch.className = 'arch';
                var format = installer.format === 'setup-exe' ? t('installer_exe', 'Installer EXE')
                    : installer.format === 'exe' ? t('portable_exe', 'Portable EXE') : (installer.format || '');
                arch.textContent = (installer.arch || '') + ' · ' + format;
                var link = document.createElement('a');
                link.className = 'portal-btn';
                link.href = url.href;
                link.textContent = t('download', 'Download');
                card.append(heading, arch, link);
                var group = installerFormats.indexOf(installer.format) !== -1 ? installerCards : portableCards;
                var key = installer.platform === 'windows' ? installer.arch : index;
                var preferred = installer.format === 'exe' || installer.format === 'setup-exe';
                var priority = (configured ? 2 : 0) + (preferred ? 1 : 0);
                var current = group.get(key);
                if (!current || priority > current.priority) {
                    group.set(key, {
                        card: card,
                        priority: priority,
                        windowsZip: installer.platform === 'windows' && !configured && installer.format === 'portable'
                    });
                }
            });

            var portableButton = document.getElementById('show-portable');
            var installersButton = document.getElementById('show-installers');
            var switcher = document.getElementById('package-switch');
            var genericInstructions = document.getElementById('windows-generic-instructions');
            function showPackages (showPortable) {
                var packages = Array.from((showPortable ? portableCards : installerCards).values());
                grid.replaceChildren.apply(grid, packages.map(function (item) { return item.card; }));
                portableButton.setAttribute('aria-pressed', String(showPortable));
                installersButton.setAttribute('aria-pressed', String(!showPortable));
                if (genericInstructions) {
                    genericInstructions.hidden = !packages.some(function (item) { return item.windowsZip; });
                }
            }

            var qsInstructions = document.getElementById('windows-quicksupport-instructions');
            if (qsInstructions) qsInstructions.hidden = !windowsConfigured;
            portableButton.addEventListener('click', function () { showPackages(true); });
            installersButton.addEventListener('click', function () { showPackages(false); });
            switcher.hidden = !portableCards.size || !installerCards.size;
            showPackages(portableCards.size > 0);
        })
        .catch(function () {
            showMessage(t('load_failed', 'Failed to load installers.'));
        });
})();
