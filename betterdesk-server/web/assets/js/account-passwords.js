/* BetterDesk Go console — saved device passwords (P11 port). */
(function () {
    'use strict';

    var root = document.getElementById('account-passwords-page');
    var listEl = document.getElementById('password-list');
    var form = document.getElementById('password-add-form');
    if (!root || !listEl || !form) return;

    var catalog = {};
    var common = {};
    try {
        catalog = JSON.parse((document.getElementById('account-passwords-i18n') || {}).textContent || '{}') || {};
        common = JSON.parse((document.getElementById('account-passwords-common-i18n') || {}).textContent || '{}') || {};
    } catch (_) {
        catalog = {};
        common = {};
    }

    function msg (key, fallback) {
        if (Object.prototype.hasOwnProperty.call(catalog, key) && catalog[key]) return catalog[key];
        if (Object.prototype.hasOwnProperty.call(common, key) && common[key]) return common[key];
        return fallback || key;
    }

    function csrf () {
        return (window.BetterDesk && window.BetterDesk.csrfToken) || '';
    }

    function api (method, path, body) {
        var options = {
            method: method,
            credentials: 'same-origin',
            headers: { 'Accept': 'application/json' }
        };
        if (method !== 'GET' && method !== 'HEAD') options.headers['X-CSRF-Token'] = csrf();
        if (body !== undefined) {
            options.headers['Content-Type'] = 'application/json';
            options.body = JSON.stringify(body);
        }
        return fetch(path, options).then(function (response) {
            return response.text().then(function (raw) {
                var data = null;
                try { data = raw ? JSON.parse(raw) : null; } catch (_) { data = null; }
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

    function row (item) {
        var peer = String(item.peer_id || '');
        var wrap = document.createElement('div');
        wrap.className = 'account-password-row';
        wrap.setAttribute('data-peer-id', peer);

        var meta = document.createElement('div');
        meta.className = 'account-password-meta';
        var id = document.createElement('strong');
        id.textContent = peer;
        var when = document.createElement('div');
        when.className = 'account-password-when';
        when.textContent = item.updated_at || '';
        meta.appendChild(id);
        meta.appendChild(when);

        var actions = document.createElement('div');
        actions.className = 'account-password-actions';

        var reveal = document.createElement('button');
        reveal.type = 'button';
        reveal.className = 'btn btn-sm account-password-reveal';
        reveal.textContent = msg('reveal', 'Show');
        reveal.addEventListener('click', function () {
            api('GET', '/api/account/peer-passwords/' + encodeURIComponent(peer))
                .then(function (body) {
                    var secret = body && body.password ? String(body.password) : '';
                    reveal.textContent = secret || msg('empty', 'No saved passwords');
                    reveal.disabled = true;
                })
                .catch(function (error) {
                    toast(error.message || msg('load_failed', 'Could not load passwords'), 'error');
                });
        });

        var clear = document.createElement('button');
        clear.type = 'button';
        clear.className = 'btn btn-sm account-password-clear';
        clear.textContent = msg('clear', 'Remove');
        clear.addEventListener('click', function () {
            api('DELETE', '/api/account/peer-passwords/' + encodeURIComponent(peer))
                .then(load)
                .catch(function (error) {
                    toast(error.message || msg('load_failed', 'Could not load passwords'), 'error');
                });
        });

        actions.appendChild(reveal);
        actions.appendChild(clear);
        wrap.appendChild(meta);
        wrap.appendChild(actions);
        return wrap;
    }

    function load () {
        listEl.textContent = msg('loading', 'Loading...');
        api('GET', '/api/account/peer-passwords')
            .then(function (body) {
                var items = body && Array.isArray(body.credentials) ? body.credentials : [];
                listEl.textContent = '';
                if (!items.length) {
                    listEl.textContent = msg('empty', 'No saved passwords');
                    return;
                }
                items.forEach(function (item) { listEl.appendChild(row(item)); });
            })
            .catch(function (error) {
                listEl.textContent = error.message || msg('load_failed', 'Could not load passwords');
            });
    }

    form.addEventListener('submit', function (event) {
        event.preventDefault();
        var peer = String(form.elements.peer_id.value || '').trim();
        var password = String(form.elements.password.value || '');
        if (!/^[A-Za-z0-9_-]{6,16}$/.test(peer)) {
            toast(msg('invalid_id', 'Enter a device ID'), 'error');
            return;
        }
        api('PUT', '/api/account/peer-passwords/' + encodeURIComponent(peer), { password: password })
            .then(function () {
                form.elements.password.value = '';
                toast(msg('saved', 'Password saved to your account'), 'success');
                load();
            })
            .catch(function (error) {
                toast(error.message || msg('load_failed', 'Could not load passwords'), 'error');
            });
    });

    load();
})();
