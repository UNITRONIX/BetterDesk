(function () {
    'use strict';

    var user = window.BetterDesk && window.BetterDesk.user;
    if (!user || !['admin', 'super_admin'].includes(user.role)) return;

    // English fallbacks: the Go console shell does not load i18n-client.js, so
    // window._ may not exist there.
    var FALLBACK = {
        'users.next_migration_notice': 'The account migration to Administrator, User and Pro is complete. Passwords and other account data were preserved. User permissions can now be configured separately for each area.',
        'users.title': 'User Management',
        'users.access_none': 'None',
        'users.access_read': 'Read',
        'users.access_write': 'Full',
        'actions.close': 'Close'
    };

    function text (key) {
        if (typeof window._ === 'function') {
            var translated = window._(key);
            if (translated && translated !== key) return translated;
        }
        return FALLBACK[key] || key;
    }

    fetch('/api/panel/access/migration', { credentials: 'same-origin', headers: { Accept: 'application/json' } }).then(function (response) {
        if (!response.ok) return null;
        return response.json();
    }).then(function (payload) {
        var summary = payload && payload.data;
        if (!summary || !summary.mappings || !summary.mappings.length) return;
        if (summary.needs_acknowledgement === false) return;
        var key = 'bd-account-migration:' + user.username + ':' + summary.version;
        if (summary.needs_acknowledgement !== true) {
            try { if (localStorage.getItem(key)) return; } catch (_) {}
        }
        var body = document.createElement('div');
        var description = document.createElement('p');
        description.textContent = text('users.next_migration_notice');
        body.appendChild(description);
        var list = document.createElement('ul');
        summary.mappings.forEach(function (mapping) {
            var row = document.createElement('li');
            row.textContent = mapping.old_role + ' → ' + mapping.new_role + ' (' + mapping.count + ')';
            list.appendChild(row);
        });
        body.appendChild(list);
        var hint = document.createElement('p');
        hint.textContent = '0 — ' + text('users.access_none') + '; 1 — ' + text('users.access_read') + '; 2 — ' + text('users.access_write');
        body.appendChild(hint);
        var acknowledged = false;
        function acknowledge () {
            if (acknowledged) return;
            acknowledged = true;
            try { localStorage.setItem(key, '1'); } catch (_) {}
            var token = (window.BetterDesk && window.BetterDesk.csrfToken) || '';
            fetch('/api/panel/access/migration/ack', {
                method: 'POST', credentials: 'same-origin',
                headers: { Accept: 'application/json', 'Content-Type': 'application/json', 'X-CSRF-Token': token },
                body: '{}'
            }).catch(function () {});
        }
        acknowledge();
        if (window.UI && window.UI.modal) {
            window.UI.modal.open({
                title: text('users.title'), body: body,
                actions: [{ label: text('actions.close'), className: 'btn-primary', onClick: acknowledge }]
            });
        } else if (window.Modal) {
            window.Modal.show({
                title: text('users.title'), content: body.outerHTML,
                buttons: [{ label: text('actions.close'), class: 'btn-primary', onClick: function () { acknowledge(); window.Modal.close(); } }]
            });
        }
    }).catch(function () {});
})();
