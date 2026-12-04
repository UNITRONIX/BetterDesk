(function () {
    'use strict';

    var listEl = document.getElementById('password-list');
    var form = document.getElementById('password-add-form');
    if (!listEl || !form || !window.Utils) return;

    function text(key, fallback) {
        if (typeof window._ === 'function') {
            var value = window._(key);
            if (value && value !== key) return value;
        }
        return fallback;
    }

    function row(item) {
        var peer = String(item.peer_id || '');
        var wrap = document.createElement('div');
        wrap.style.cssText = 'display:flex;gap:12px;align-items:center;justify-content:space-between;padding:8px 0;border-bottom:1px solid var(--border, rgba(255,255,255,.08));';
        var meta = document.createElement('div');
        var id = document.createElement('strong');
        id.textContent = peer;
        var when = document.createElement('div');
        when.textContent = item.updated_at || '';
        when.style.opacity = '0.7';
        meta.appendChild(id);
        meta.appendChild(when);

        var actions = document.createElement('div');
        actions.style.display = 'flex';
        actions.style.gap = '8px';

        var reveal = document.createElement('button');
        reveal.type = 'button';
        reveal.className = 'btn btn-sm';
        reveal.textContent = text('passwords.reveal', 'Show');
        reveal.addEventListener('click', function () {
            window.Utils.api('/api/account/peer-passwords/' + encodeURIComponent(peer))
                .then(function (body) {
                    var secret = body && body.password ? String(body.password) : '';
                    reveal.textContent = secret || text('passwords.empty', 'No saved passwords');
                    reveal.disabled = true;
                })
                .catch(function (err) {
                    if (window.Notifications) window.Notifications.error(err.message || text('passwords.load_failed', 'Could not load passwords'));
                });
        });

        var clear = document.createElement('button');
        clear.type = 'button';
        clear.className = 'btn btn-sm';
        clear.textContent = text('passwords.clear', 'Remove');
        clear.addEventListener('click', function () {
            window.Utils.api('/api/account/peer-passwords/' + encodeURIComponent(peer), { method: 'DELETE' })
                .then(load)
                .catch(function (err) {
                    if (window.Notifications) window.Notifications.error(err.message || text('passwords.load_failed', 'Could not load passwords'));
                });
        });

        actions.appendChild(reveal);
        actions.appendChild(clear);
        wrap.appendChild(meta);
        wrap.appendChild(actions);
        return wrap;
    }

    function load() {
        listEl.textContent = text('common.loading', 'Loading...');
        window.Utils.api('/api/account/peer-passwords')
            .then(function (body) {
                var items = body && Array.isArray(body.credentials) ? body.credentials : [];
                listEl.textContent = '';
                if (!items.length) {
                    listEl.textContent = text('passwords.empty', 'No saved passwords');
                    return;
                }
                items.forEach(function (item) { listEl.appendChild(row(item)); });
            })
            .catch(function (err) {
                listEl.textContent = err.message || text('passwords.load_failed', 'Could not load passwords');
            });
    }

    form.addEventListener('submit', function (event) {
        event.preventDefault();
        var peer = String(form.elements.peer_id.value || '').trim();
        var password = String(form.elements.password.value || '');
        if (!/^[A-Za-z0-9_-]{6,16}$/.test(peer)) {
            if (window.Notifications) window.Notifications.error(text('passwords.invalid_id', 'Enter a device ID'));
            return;
        }
        window.Utils.api('/api/account/peer-passwords/' + encodeURIComponent(peer), {
            method: 'PUT',
            body: { password: password }
        }).then(function () {
            form.elements.password.value = '';
            if (window.Notifications) window.Notifications.success(text('passwords.saved', 'Password saved to your account'));
            load();
        }).catch(function (err) {
            if (window.Notifications) window.Notifications.error(err.message || text('passwords.load_failed', 'Could not load passwords'));
        });
    });

    load();
})();
