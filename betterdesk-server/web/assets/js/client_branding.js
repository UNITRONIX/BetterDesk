/* BetterDesk Go console — client branding. */
(function () {
    'use strict';

    var page = document.getElementById('client-branding-page');
    if (!page) return;
    if (page.getAttribute('data-can-edit') !== 'true') return;

    var MAX_LOGO = 512 * 1024;
    var state = { logo: null, clearLogo: false, revision: '' };

    var catalog = {};
    try {
        catalog = JSON.parse(document.getElementById('client-branding-i18n').textContent || '{}') || {};
    } catch (e) { catalog = {}; }

    function msg (key, fallback) {
        return catalog[key] || fallback;
    }

    function byId (id) {
        return document.getElementById(id);
    }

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

    function normalizeColor (raw) {
        var value = String(raw || '').trim();
        return /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.test(value) ? value : '#4f6ef7';
    }

    function contactLines () {
        var parts = [];
        ['cb-phone', 'cb-email', 'cb-website', 'cb-support'].forEach(function (id) {
            var field = byId(id);
            var value = field ? field.value.trim() : '';
            if (value) parts.push(value);
        });
        return parts;
    }

    function syncAccent (fromPicker) {
        var picker = byId('cb-accent-picker');
        var text = byId('cb-accent');
        if (!picker || !text) return;
        if (fromPicker) {
            text.value = picker.value;
        } else {
            var color = normalizeColor(text.value);
            text.value = color;
            picker.value = color.length === 4
                ? '#' + color[1] + color[1] + color[2] + color[2] + color[3] + color[3]
                : color;
        }
        updatePreview();
    }

    function updatePreview () {
        var companyField = byId('cb-company');
        var accentField = byId('cb-accent');
        var company = (companyField ? companyField.value.trim() : '') || 'BetterDesk';
        var accent = normalizeColor(accentField ? accentField.value : '');

        var companyEl = byId('cb-preview-company');
        if (companyEl) companyEl.textContent = company;
        var contactEl = byId('cb-preview-contact');
        if (contactEl) contactEl.textContent = contactLines().join(' · ');
        var pane = byId('cb-preview-bd');
        if (pane) pane.style.setProperty('--cb-accent', accent);

        var logoImg = byId('cb-preview-logo');
        var fallback = byId('cb-preview-logo-fallback');
        var src = '';
        if (state.logo && state.logo.data_base64) {
            src = 'data:' + state.logo.mime + ';base64,' + state.logo.data_base64;
        } else if (state.logo && state.logo.url) {
            src = state.logo.url;
        }
        if (logoImg && fallback) {
            if (src && !state.clearLogo) {
                logoImg.src = src;
                logoImg.hidden = false;
                fallback.hidden = true;
            } else {
                logoImg.removeAttribute('src');
                logoImg.hidden = true;
                fallback.hidden = false;
            }
        }

        var rdOptions = {};
        if (company && company.toLowerCase() !== 'betterdesk') {
            rdOptions['display-name'] = company;
        }
        var rdEl = byId('cb-preview-rd');
        if (rdEl) {
            rdEl.textContent = JSON.stringify({ config_options: rdOptions }, null, 2);
        }
        var revisionEl = byId('cb-revision');
        if (revisionEl) {
            revisionEl.textContent = state.revision
                ? msg('revision', 'Revision') + ': ' + state.revision
                : '';
        }
    }

    function fillForm (data) {
        data = data || {};
        byId('cb-company').value = data.company_name || '';
        byId('cb-phone').value = data.phone || '';
        byId('cb-email').value = data.email || '';
        byId('cb-website').value = data.website || '';
        byId('cb-support').value = data.support_contact || '';
        byId('cb-accent').value = data.accent_color || '#4f6ef7';
        state.revision = data.revision || '';
        state.clearLogo = false;
        state.logo = data.logo || null;
        syncAccent(false);
        updatePreview();
    }

    function readFileAsLogo (file) {
        return new Promise(function (resolve, reject) {
            if (!file) { resolve(null); return; }
            if (file.size <= 0 || file.size > MAX_LOGO) {
                reject(new Error(msg('logoTooLarge', 'Logo must be at most 512 KiB')));
                return;
            }
            var mime = (file.type || '').toLowerCase();
            if (['image/png', 'image/jpeg', 'image/jpg', 'image/webp'].indexOf(mime) === -1) {
                reject(new Error(msg('logoInvalid', 'Invalid logo format')));
                return;
            }
            var reader = new FileReader();
            reader.onload = function () {
                var result = String(reader.result || '');
                var comma = result.indexOf(',');
                resolve({
                    mime: mime === 'image/jpg' ? 'image/jpeg' : mime,
                    data_base64: comma >= 0 ? result.slice(comma + 1) : result
                });
            };
            reader.onerror = function () { reject(new Error(msg('logoInvalid', 'Invalid logo format'))); };
            reader.readAsDataURL(file);
        });
    }

    function load () {
        return api('/api/panel/branding').then(function (data) {
            fillForm(data || {});
        }).catch(function (error) {
            toast(error.message || msg('loadFailed', 'Failed to load branding'), 'error');
            updatePreview();
        });
    }

    function save () {
        var payload = {
            company_name: byId('cb-company').value.trim(),
            phone: byId('cb-phone').value.trim(),
            email: byId('cb-email').value.trim(),
            website: byId('cb-website').value.trim(),
            support_contact: byId('cb-support').value.trim(),
            accent_color: normalizeColor(byId('cb-accent').value)
        };
        if (state.clearLogo) {
            payload.clear_logo = true;
        } else if (state.logo && (state.logo.data_base64 || state.logo.url)) {
            payload.logo = state.logo;
        }
        return api('/api/panel/branding', { method: 'POST', body: payload }).then(function (result) {
            var branding = (result && result.branding) || {};
            if (result && result.revision) branding.revision = result.revision;
            fillForm(branding);
            toast(msg('saved', 'Client branding saved'), 'success');
        });
    }

    function bind () {
        ['cb-company', 'cb-phone', 'cb-email', 'cb-website', 'cb-support'].forEach(function (id) {
            byId(id).addEventListener('input', updatePreview);
        });
        byId('cb-accent').addEventListener('input', function () { syncAccent(false); });
        byId('cb-accent-picker').addEventListener('input', function () { syncAccent(true); });
        byId('cb-logo-file').addEventListener('change', function (event) {
            var file = event.target.files && event.target.files[0];
            readFileAsLogo(file).then(function (logo) {
                if (!logo) return;
                state.logo = logo;
                state.clearLogo = false;
                updatePreview();
            }).catch(function (error) {
                toast(error.message, 'error');
                event.target.value = '';
            });
        });
        byId('cb-clear-logo').addEventListener('click', function () {
            state.logo = null;
            state.clearLogo = true;
            byId('cb-logo-file').value = '';
            updatePreview();
        });
        byId('cb-save').addEventListener('click', function () {
            save().catch(function (error) {
                toast(error.message || msg('saveFailed', 'Failed to save branding'), 'error');
            });
        });
    }

    bind();
    load();
})();
