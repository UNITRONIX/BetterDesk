(function () {
    'use strict';

    var grid = document.getElementById('installer-grid');

    function showMessage(message) {
        var empty = document.createElement('div');
        empty.className = 'portal-empty';
        empty.textContent = message;
        grid.replaceChildren(empty);
    }

    function emptyMessage(data) {
        if (data && data.reason === 'configured_windows_qs_missing') {
            return 'Windows QuickSupport is not available yet. Contact your administrator.';
        }
        if (data && data.reason === 'no_release_imported') {
            return 'No agent package has been published by your administrator yet. '
                + 'Ask them to import the latest Support Agent release in the console, then reload this page.';
        }
        if (data && data.reason === 'release_cache_incomplete') {
            return 'An agent package was imported but its files are incomplete. '
                + 'Ask your administrator to import the latest release again.';
        }
        return 'No installers available yet.';
    }

    fetch('/api/portal/installers', { credentials: 'omit' })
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
            var windowsConfigured = false;
            var windowsGeneric = false;
            var cards = data.installers.map(function (installer) {
                var url = new URL(installer.url, window.location.origin);
                var localConfigured = url.pathname.startsWith('/downloads/configured-agent/');
                var configured = localConfigured || installer.configured === true;
                if (url.origin !== window.location.origin
                    || !(localConfigured || url.pathname.startsWith('/downloads/generic-agent/'))) {
                    throw new Error('Invalid installer URL');
                }
                if (installer.platform === 'windows') {
                    if (configured) windowsConfigured = true;
                    else windowsGeneric = true;
                }
                var card = document.createElement('div');
                card.className = 'portal-card';
                var heading = document.createElement('h3');
                heading.textContent = Object.prototype.hasOwnProperty.call(labels, installer.platform)
                    ? labels[installer.platform]
                    : installer.platform;
                var arch = document.createElement('div');
                arch.className = 'arch';
                var format = configured
                    ? (installer.format === 'setup-exe' ? 'Installer EXE' : 'Portable EXE')
                    : (installer.format || '');
                arch.textContent = (installer.arch || '') + ' · ' + format;
                var link = document.createElement('a');
                link.className = 'portal-btn';
                link.href = url.href;
                link.textContent = 'Download';
                card.append(heading, arch, link);
                return card;
            });
            grid.replaceChildren.apply(grid, cards);
            document.getElementById('windows-quicksupport-instructions').hidden = !windowsConfigured;
            document.getElementById('windows-generic-instructions').hidden = !windowsGeneric;
        })
        .catch(function () {
            showMessage('Failed to load installers.');
        });
})();
