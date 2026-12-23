/* BetterDesk Go console — settings hub. */
(function () {
    'use strict';

    var page = document.getElementById('settings-page');
    if (!page) return;

    var tab = page.getAttribute('data-tab') || 'general';
    var canWrite = page.getAttribute('data-can-write') === 'true';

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
                    error.data = data;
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

    function text (id, value) {
        var node = document.getElementById(id);
        if (node) node.textContent = value === undefined || value === null || value === '' ? '-' : String(value);
    }

    function showError (id, message) {
        var node = document.getElementById(id);
        if (!node) return;
        node.textContent = message || '';
        node.hidden = !message;
    }

    function showSuccess (id, message) {
        var node = document.getElementById(id);
        if (!node) return;
        node.textContent = message || '';
        node.hidden = !message;
    }

    function humanDuration (seconds) {
        seconds = Math.max(0, Math.floor(seconds || 0));
        var days = Math.floor(seconds / 86400);
        var hours = Math.floor((seconds % 86400) / 3600);
        var minutes = Math.floor((seconds % 3600) / 60);
        var parts = [];
        if (days) parts.push(days + 'd');
        if (hours) parts.push(hours + 'h');
        parts.push(minutes + 'm');
        return parts.join(' ');
    }

    function formatSize (bytes) {
        if (!bytes) return '0 B';
        var units = ['B', 'KB', 'MB', 'GB'];
        var value = bytes;
        var index = 0;
        while (value >= 1024 && index < units.length - 1) { value /= 1024; index++; }
        return (index === 0 ? value : value.toFixed(1)) + ' ' + units[index];
    }

    function formatDate (value) {
        if (!value) return '-';
        var date = new Date(value);
        return isNaN(date.getTime()) ? '-' : date.toLocaleString();
    }

    /* ── General + time (shared overview) ───────────────── */

    function loadOverview () {
        return api('/api/panel/settings').then(function (data) {
            var server = data.server || {};
            var devices = data.devices || {};
            var ports = server.ports || {};

            text('settings-version', server.version);
            text('settings-host', server.host);
            text('settings-console-ui', server.console_ui === 'go' ? 'Go (embedded)' : 'Node');
            text('settings-uptime', humanDuration(server.uptime_seconds));
            var assignments = Object.keys(ports).map(function (key) { return key + ' ' + ports[key]; });
            text('settings-ports', assignments.join('  \u00b7  '));

            text('settings-db-engine', server.database_engine === 'sqlite' ? 'SQLite' : 'PostgreSQL');
            text('settings-db-devices', (devices.total || 0) + ' (' + (devices.online || 0) + ' online)');
            if (devices.limit) {
                text('settings-db-limit', devices.total + ' / ' + devices.limit);
            } else {
                text('settings-db-limit', 'Unlimited');
            }

            var banner = document.getElementById('settings-db-banner');
            if (banner && devices.limit) {
                var usage = devices.limit ? Math.round((devices.total / devices.limit) * 100) : 0;
                if (usage >= 80) {
                    var percentage = usage > 100 ? 100 : usage;
                    document.getElementById('settings-db-banner-text').textContent =
                        devices.total + ' of ' + devices.limit + ' SQLite device slots are in use (' + percentage + '%). ' +
                        'Install PostgreSQL before the ceiling blocks new enrollments.';
                    banner.hidden = false;
                } else {
                    banner.hidden = true;
                }
            }

            var migrateBlock = document.getElementById('settings-migrate-block');
            if (migrateBlock) {
                migrateBlock.hidden = server.database_engine !== 'sqlite' || !canWrite;
            }

            if (tab === 'time') startClock(data.time || {});
        });
    }

    /* ── SQLite → PostgreSQL migration ──────────────────── */

    function bindDatabaseMigration () {
        var button = document.getElementById('settings-migrate-start');
        if (!button) return;
        var input = document.getElementById('settings-migrate-dsn');
        var status = document.getElementById('settings-migrate-status');
        var steps = document.getElementById('settings-migrate-steps');

        function setBusy (busy) {
            button.disabled = busy;
            if (input) input.disabled = busy;
        }

        function showStatus (message) {
            if (!status) return;
            status.textContent = message || '';
            status.hidden = !message;
        }

        function showSteps (list) {
            if (!steps) return;
            steps.innerHTML = '';
            (list || []).forEach(function (step) {
                var item = document.createElement('li');
                item.textContent = step;
                steps.appendChild(item);
            });
            steps.hidden = !(list && list.length);
        }

        function poll (jobID) {
            api('/api/system/database/migrate-postgres/' + encodeURIComponent(jobID)).then(function (job) {
                if (job.status === 'running') {
                    showStatus('Migration is running. You can keep working in another tab.');
                    window.setTimeout(function () { poll(jobID); }, 1500);
                    return;
                }
                setBusy(false);
                var report = job.report || {};
                if (job.status === 'failed') {
                    var failedTables = (report.tables || []).filter(function (table) {
                        return table.error || table.failed;
                    }).map(function (table) {
                        return table.name + (table.error ? ' (' + table.error + ')' : ' (' + table.failed + ' failed)');
                    }).join(', ');
                    showStatus('Migration failed: ' + (job.error || 'unknown error') +
                        (failedTables ? ' — ' + failedTables : ''));
                    return;
                }
                var missing = (report.tables || []).filter(function (table) { return table.missingInTarget; }).length;
                showStatus('Migration completed: ' + (report.totalCopied || 0) + ' rows copied' +
                    (report.totalSkipped ? ', ' + report.totalSkipped + ' duplicates skipped' : '') +
                    (missing ? '; ' + missing + ' source tables were not present in the target' : '') + '.');
                if (job.restart_required) showSteps(job.steps || []);
                if (input) input.value = '';
            }).catch(function (error) {
                setBusy(false);
                showStatus(error.message || 'Could not read the migration status.');
            });
        }

        button.addEventListener('click', function () {
            var dsn = input ? (input.value || '').trim() : '';
            showError('settings-migrate-error', '');
            showSteps(null);
            if (!/^postgres(ql)?:\/\//i.test(dsn)) {
                showError('settings-migrate-error', 'Enter a postgres:// or postgresql:// DSN.');
                return;
            }
            setBusy(true);
            showStatus('Starting migration…');
            api('/api/system/database/migrate-postgres', { method: 'POST', body: { target_dsn: dsn } })
                .then(function (job) {
                    if (!job || !job.job_id) throw new Error('Migration job was not created.');
                    poll(job.job_id);
                })
                .catch(function (error) {
                    setBusy(false);
                    showError('settings-migrate-error', error.message || 'Could not start the migration.');
                });
        });
    }

    var clock = null;
    function startClock (payload) {
        if (clock) window.clearInterval(clock);
        var baseUnix = Number(payload.unix || Math.floor(Date.now() / 1000));
        var startedAt = Date.now();
        text('settings-time-zone', payload.timezone);
        var update = function () {
            var now = new Date((baseUnix * 1000) + (Date.now() - startedAt));
            text('settings-time-local', now.toLocaleString());
            text('settings-time-utc', now.toISOString().replace('T', ' ').replace('Z', ' UTC'));
        };
        update();
        clock = window.setInterval(update, 1000);
    }

    /* ── Authentication ─────────────────────────────────── */

    function loadSecurity () {
        api('/api/panel/settings/security').then(function (policy) {
            var toggle = document.getElementById('settings-require-totp');
            if (toggle) toggle.checked = Boolean(policy && policy.require_totp_admins);
        }).catch(function (error) {
            showError('settings-security-error', error.message || 'Could not load the security policy.');
        });
        api('/api/enrollment/mode').then(function (data) {
            text('settings-enrollment-mode', data && data.mode ? String(data.mode) : '-');
        }).catch(function (error) {
            text('settings-enrollment-mode', error.status === 403 ? 'Administrator role required' : '-');
        });
    }

    function bindSecurity () {
        var form = document.getElementById('settings-security-form');
        if (!form) return;
        form.addEventListener('submit', function (event) {
            event.preventDefault();
            var toggle = document.getElementById('settings-require-totp');
            showError('settings-security-error', '');
            api('/api/panel/settings/security', {
                method: 'PUT',
                body: { require_totp_admins: Boolean(toggle && toggle.checked) }
            }).then(function () {
                toast('Security policy saved');
            }).catch(function (error) {
                showError('settings-security-error', error.message || 'Could not save the policy.');
            });
        });
    }

    /* ── Email ──────────────────────────────────────────── */

    function loadMail () {
        api('/api/panel/settings/mail').then(function (cfg) {
            cfg = cfg || {};
            document.getElementById('settings-mail-enabled').checked = Boolean(cfg.enabled);
            document.getElementById('settings-mail-host').value = cfg.host || '';
            document.getElementById('settings-mail-port').value = cfg.port || 587;
            document.getElementById('settings-mail-username').value = cfg.username || '';
            document.getElementById('settings-mail-from').value = cfg.from || '';
            document.getElementById('settings-mail-alert-email').value = cfg.alert_email || '';
            document.getElementById('settings-mail-secure').checked = Boolean(cfg.secure);
            document.getElementById('settings-mail-tls-verify').checked = cfg.tls_verify !== false;
            document.getElementById('settings-mail-password').value = '';
            var hint = document.getElementById('settings-mail-password-hint');
            if (hint) hint.hidden = !cfg.has_password;
            var recipient = document.getElementById('settings-mail-test-to');
            if (recipient && !recipient.value && cfg.alert_email) recipient.value = cfg.alert_email;
        }).catch(function (error) {
            showError('settings-mail-error', error.message || 'Could not load SMTP settings.');
        });
    }

    function mailPayload () {
        return {
            enabled: Boolean(document.getElementById('settings-mail-enabled').checked),
            host: document.getElementById('settings-mail-host').value.trim(),
            port: parseInt(document.getElementById('settings-mail-port').value, 10) || 587,
            username: document.getElementById('settings-mail-username').value.trim(),
            password: document.getElementById('settings-mail-password').value,
            from: document.getElementById('settings-mail-from').value.trim(),
            alert_email: document.getElementById('settings-mail-alert-email').value.trim(),
            secure: Boolean(document.getElementById('settings-mail-secure').checked),
            tls_verify: Boolean(document.getElementById('settings-mail-tls-verify').checked)
        };
    }

    function bindMail () {
        var form = document.getElementById('settings-mail-form');
        if (!form) return;
        form.addEventListener('submit', function (event) {
            event.preventDefault();
            showError('settings-mail-error', '');
            showSuccess('settings-mail-success', '');
            api('/api/panel/settings/mail', { method: 'PUT', body: mailPayload() })
                .then(function (cfg) {
                    var hint = document.getElementById('settings-mail-password-hint');
                    if (hint) hint.hidden = !(cfg && cfg.has_password);
                    document.getElementById('settings-mail-password').value = '';
                    showSuccess('settings-mail-success', 'SMTP settings saved.');
                })
                .catch(function (error) {
                    showError('settings-mail-error', error.message || 'Could not save SMTP settings.');
                });
        });
        var test = document.getElementById('settings-mail-test');
        if (!test) return;
        test.addEventListener('click', function () {
            showError('settings-mail-error', '');
            showSuccess('settings-mail-success', '');
            var to = document.getElementById('settings-mail-test-to').value.trim();
            test.disabled = true;
            api('/api/panel/settings/mail/test', { method: 'POST', body: { to: to } })
                .then(function (result) {
                    showSuccess('settings-mail-success', 'Test message sent to ' + ((result && result.to) || to || 'the configured recipient') + '.');
                })
                .catch(function (error) {
                    showError('settings-mail-error', error.message || 'Could not send the test message.');
                })
                .finally(function () {
                    test.disabled = false;
                });
        });
    }

    /* ── Backup ─────────────────────────────────────────── */

    function renderBackups (items) {
        var body = document.getElementById('settings-backup-body');
        if (!body) return;
        body.innerHTML = '';
        if (!items.length) {
            var row = document.createElement('tr');
            var cell = document.createElement('td');
            cell.colSpan = 3;
            cell.style.textAlign = 'center';
            cell.style.padding = '24px';
            cell.className = 'settings-muted';
            cell.textContent = 'No backups yet.';
            row.appendChild(cell);
            body.appendChild(row);
            return;
        }
        items.forEach(function (item) {
            var row = document.createElement('tr');
            var name = document.createElement('td');
            name.textContent = item.name;
            var size = document.createElement('td');
            size.textContent = formatSize(item.size);
            var created = document.createElement('td');
            created.textContent = formatDate(item.createdAt);
            row.appendChild(name);
            row.appendChild(size);
            row.appendChild(created);
            body.appendChild(row);
        });
    }

    function loadBackups () {
        showError('settings-backup-error', '');
        api('/api/system/backup/list').then(function (payload) {
            renderBackups((payload && payload.backups) || []);
        }).catch(function (error) {
            renderBackups([]);
            showError('settings-backup-error', error.message || 'Could not list backups.');
        });
    }

    function bindBackup () {
        var create = document.getElementById('settings-backup-create');
        if (!create) return;
        create.addEventListener('click', function () {
            showError('settings-backup-error', '');
            create.disabled = true;
            api('/api/system/backup/create', { method: 'POST', body: {} })
                .then(function () {
                    toast('Backup created');
                    loadBackups();
                })
                .catch(function (error) {
                    showError('settings-backup-error', error.message || 'Could not create a backup.');
                })
                .finally(function () {
                    create.disabled = false;
                });
        });
        var refresh = document.getElementById('settings-backup-refresh');
        if (refresh) refresh.addEventListener('click', loadBackups);
        loadBackups();
    }

    /* ── Branding ───────────────────────────────────────── */

    var brandingMsgs = {};
    try {
        brandingMsgs = JSON.parse(document.getElementById('settings-branding-i18n').textContent || '{}') || {};
    } catch (e) { brandingMsgs = {}; }

    function bMsg (key, fallback) {
        return brandingMsgs[key] || fallback;
    }

    var COLOR_KEYS = ['accent', 'sidebar', 'topbar', 'background'];
    var HEX_COLOR = /^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$/;
    var FALLBACK_COLORS = { accent: '#4f6ef7', sidebar: '#161b22', topbar: '#161b22', background: '#0d1117' };
    var brandingState = { logo: '', cleared: false, revision: '0' };

    function bEl (id) {
        return document.getElementById(id);
    }

    function bValue (id) {
        var node = bEl(id);
        return node ? String(node.value || '').trim() : '';
    }

    function bColor (key) {
        var value = bValue('branding-color-' + key);
        return value && HEX_COLOR.test(value) ? value.toLowerCase() : '';
    }

    function bTexts () {
        return {
            powered_by: bValue('branding-text-powered'),
            login_tagline: bValue('branding-text-tagline'),
            login_footer: bValue('branding-text-footer')
        };
    }

    function renderLogoPreview () {
        var src = brandingState.logo;
        ['branding-logo-img', 'branding-preview-logo'].forEach(function (id) {
            var img = bEl(id);
            if (!img) return;
            if (src) {
                img.src = src;
                img.hidden = false;
            } else {
                img.removeAttribute('src');
                img.hidden = true;
            }
        });
        ['branding-logo-fallback', 'branding-preview-logo-icon'].forEach(function (id) {
            var fallback = bEl(id);
            if (fallback) fallback.hidden = !!src;
        });
    }

    function renderPreview () {
        var preview = bEl('branding-preview');
        if (preview) {
            COLOR_KEYS.forEach(function (key) {
                preview.style.setProperty('--branding-' + key, bColor(key) || FALLBACK_COLORS[key]);
            });
        }
        var texts = bTexts();
        var powered = bEl('branding-preview-powered');
        if (powered) powered.textContent = texts.powered_by || bMsg('poweredDefault', 'Powered by BetterDesk');
        var tagline = bEl('branding-preview-tagline');
        if (tagline) {
            tagline.textContent = texts.login_tagline || '';
            tagline.hidden = !texts.login_tagline;
        }
        var footer = bEl('branding-preview-footer');
        if (footer) {
            footer.textContent = texts.login_footer || '';
            footer.hidden = !texts.login_footer;
        }
        renderLogoPreview();
    }

    function hasCustomBranding (branding) {
        if (brandingState.logo) return true;
        var colors = branding.colors || {};
        for (var i = 0; i < COLOR_KEYS.length; i++) {
            if (colors[COLOR_KEYS[i]]) return true;
        }
        var texts = branding.texts || {};
        return !!(texts.powered_by || texts.login_tagline || texts.login_footer);
    }

    function renderBrandingMeta (branding) {
        var custom = hasCustomBranding(branding);
        var revision = bEl('branding-revision');
        if (revision) revision.textContent = custom ? bMsg('revision', 'Revision') + ' ' + branding.revision : '';
        var status = bEl('branding-status');
        if (status) {
            status.textContent = custom ? '' : bMsg('empty', 'No custom branding — the shipped theme is active.');
            status.hidden = custom;
        }
    }

    function populateBranding (payload) {
        var branding = (payload && payload.branding) || {};
        var colors = branding.colors || {};
        COLOR_KEYS.forEach(function (key) {
            var input = bEl('branding-color-' + key);
            var value = String(colors[key] || '');
            if (input) input.value = value;
            var pick = bEl('branding-color-' + key + '-pick');
            if (pick && HEX_COLOR.test(value)) pick.value = value.toLowerCase();
        });
        var texts = branding.texts || {};
        var powered = bEl('branding-text-powered');
        if (powered) powered.value = texts.powered_by || '';
        var tagline = bEl('branding-text-tagline');
        if (tagline) tagline.value = texts.login_tagline || '';
        var footer = bEl('branding-text-footer');
        if (footer) footer.value = texts.login_footer || '';
        brandingState.revision = String(branding.revision || '0');
        brandingState.logo = branding.logo && branding.logo.url ? branding.logo.url : '';
        brandingState.cleared = false;
        renderPreview();
        renderBrandingMeta(branding);
    }

    function loadBranding () {
        showError('branding-error', '');
        return api('/api/panel/settings/branding').then(function (payload) {
            populateBranding(payload);
        }).catch(function (error) {
            showError('branding-error', error.message || 'Could not load the console branding.');
        });
    }

    function onLogoPicked () {
        var input = bEl('branding-logo-file');
        var file = input && input.files && input.files[0];
        if (!file) return;
        if (!/^image\/(png|jpeg|webp)$/.test(file.type) || file.size > 256 * 1024) {
            showError('branding-error', bMsg('logoInvalid', 'Choose a PNG, JPEG or WebP image up to 256 KB.'));
            input.value = '';
            return;
        }
        var reader = new FileReader();
        reader.onload = function () {
            brandingState.logo = String(reader.result || '');
            brandingState.cleared = false;
            renderPreview();
            showError('branding-error', '');
        };
        reader.onerror = function () {
            showError('branding-error', bMsg('logoInvalid', 'Choose a PNG, JPEG or WebP image up to 256 KB.'));
        };
        reader.readAsDataURL(file);
        input.value = '';
    }

    function saveBranding () {
        var colors = {};
        var invalid = false;
        COLOR_KEYS.forEach(function (key) {
            var raw = bValue('branding-color-' + key);
            if (raw && !HEX_COLOR.test(raw)) invalid = true;
            colors[key] = raw ? raw.toLowerCase() : '';
        });
        if (invalid) {
            showError('branding-error', bMsg('colorInvalid', 'Use a hex colour such as #123456.'));
            return;
        }
        var body = { colors: colors, texts: bTexts() };
        if (brandingState.cleared) {
            body.clear_logo = true;
        } else if (brandingState.logo.indexOf('data:') === 0) {
            var semi = brandingState.logo.indexOf(';');
            var comma = brandingState.logo.indexOf(',');
            if (semi > 5 && comma > semi) {
                body.logo = {
                    mime: brandingState.logo.slice(5, semi),
                    data_base64: brandingState.logo.slice(comma + 1)
                };
            }
        }
        showError('branding-error', '');
        var save = bEl('branding-save');
        if (save) save.disabled = true;
        api('/api/panel/settings/branding', { method: 'PUT', body: body }).then(function () {
            toast(bMsg('saved', 'Console branding saved'), 'success');
            return loadBranding();
        }).catch(function (error) {
            showError('branding-error', error.message || bMsg('saveFailed', 'Could not save the console branding'));
        }).finally(function () {
            if (save) save.disabled = false;
        });
    }

    function resetBranding () {
        if (!window.confirm(bMsg('resetConfirm', 'Remove the logo, colours and micro-texts and restore the shipped theme?'))) return;
        showError('branding-error', '');
        var save = bEl('branding-save');
        var reset = bEl('branding-reset');
        if (save) save.disabled = true;
        if (reset) reset.disabled = true;
        api('/api/panel/settings/branding', {
            method: 'PUT',
            body: {
                colors: { accent: '', sidebar: '', topbar: '', background: '' },
                texts: { powered_by: '', login_tagline: '', login_footer: '' },
                clear_logo: true
            }
        }).then(function () {
            toast(bMsg('saved', 'Console branding saved'), 'success');
            return loadBranding();
        }).catch(function (error) {
            showError('branding-error', error.message || bMsg('saveFailed', 'Could not save the console branding'));
        }).finally(function () {
            if (save) save.disabled = false;
            if (reset) reset.disabled = false;
        });
    }

    function bindBranding () {
        COLOR_KEYS.forEach(function (key) {
            var input = bEl('branding-color-' + key);
            var pick = bEl('branding-color-' + key + '-pick');
            if (input) {
                input.addEventListener('input', function () {
                    var raw = String(input.value || '').trim();
                    if (HEX_COLOR.test(raw) && pick) pick.value = raw.toLowerCase();
                    renderPreview();
                });
            }
            if (pick) {
                pick.addEventListener('input', function () {
                    if (input) input.value = pick.value;
                    renderPreview();
                });
            }
        });
        ['branding-text-powered', 'branding-text-tagline', 'branding-text-footer'].forEach(function (id) {
            var node = bEl(id);
            if (node) node.addEventListener('input', renderPreview);
        });
        var file = bEl('branding-logo-file');
        if (file) file.addEventListener('change', onLogoPicked);
        var clear = bEl('branding-logo-clear');
        if (clear) {
            clear.addEventListener('click', function () {
                brandingState.logo = '';
                brandingState.cleared = true;
                renderPreview();
            });
        }
        var save = bEl('branding-save');
        if (save) save.addEventListener('click', saveBranding);
        var reset = bEl('branding-reset');
        if (reset) reset.addEventListener('click', resetBranding);
        loadBranding();
    }

    /* ── Init ───────────────────────────────────────────── */

    /* LDAP / OIDC */

    function ldapPayload () {
        return {
            enabled: Boolean(document.getElementById('settings-ldap-enabled').checked),
            host: document.getElementById('settings-ldap-host').value.trim(),
            port: parseInt(document.getElementById('settings-ldap-port').value, 10) || 389,
            use_tls: Boolean(document.getElementById('settings-ldap-tls').checked),
            start_tls: Boolean(document.getElementById('settings-ldap-starttls').checked),
            bind_dn: document.getElementById('settings-ldap-bind-dn').value.trim(),
            bind_password: document.getElementById('settings-ldap-bind-password').value,
            base_dn: document.getElementById('settings-ldap-base-dn').value.trim(),
            user_filter: document.getElementById('settings-ldap-user-filter').value.trim()
        };
    }

    function loadLDAP () {
        api('/api/auth/ldap/config').then(function (cfg) {
            cfg = cfg || {};
            document.getElementById('settings-ldap-enabled').checked = Boolean(cfg.enabled);
            document.getElementById('settings-ldap-host').value = cfg.host || '';
            document.getElementById('settings-ldap-port').value = cfg.port || 389;
            document.getElementById('settings-ldap-tls').checked = Boolean(cfg.use_tls);
            document.getElementById('settings-ldap-starttls').checked = Boolean(cfg.start_tls);
            document.getElementById('settings-ldap-bind-dn').value = cfg.bind_dn || '';
            document.getElementById('settings-ldap-base-dn').value = cfg.base_dn || '';
            document.getElementById('settings-ldap-user-filter').value = cfg.user_filter || '';
        }).catch(function (error) {
            showError('settings-ldap-error', error.message || 'Could not load the LDAP configuration.');
        });
    }

    function bindLDAP () {
        var form = document.getElementById('settings-ldap-form');
        if (!form) return;
        form.addEventListener('submit', function (event) {
            event.preventDefault();
            showError('settings-ldap-error', '');
            api('/api/auth/ldap/config', { method: 'PUT', body: ldapPayload() }).then(function () {
                toast('LDAP configuration saved');
            }).catch(function (error) {
                showError('settings-ldap-error', error.message || 'Could not save the LDAP configuration.');
            });
        });
        var test = document.getElementById('settings-ldap-test');
        if (test) {
            test.addEventListener('click', function () {
                showError('settings-ldap-error', '');
                showSuccess('settings-ldap-status', '');
                api('/api/auth/ldap/test', { method: 'POST', body: ldapPayload() }).then(function (result) {
                    showSuccess('settings-ldap-status', (result && result.message) || 'Connection succeeded');
                }).catch(function (error) {
                    showError('settings-ldap-error', error.message || 'Connection failed');
                });
            });
        }
    }

    function oidcPayload () {
        return {
            enabled: Boolean(document.getElementById('settings-oidc-enabled').checked),
            display_name: document.getElementById('settings-oidc-display-name').value.trim(),
            issuer_url: document.getElementById('settings-oidc-issuer').value.trim(),
            client_id: document.getElementById('settings-oidc-client-id').value.trim(),
            client_secret: document.getElementById('settings-oidc-client-secret').value,
            redirect_url: document.getElementById('settings-oidc-redirect').value.trim(),
            use_pkce: Boolean(document.getElementById('settings-oidc-pkce').checked),
            auto_discovery: Boolean(document.getElementById('settings-oidc-discovery').checked)
        };
    }

    function loadOIDC () {
        api('/api/auth/oidc/config').then(function (cfg) {
            cfg = cfg || {};
            document.getElementById('settings-oidc-enabled').checked = Boolean(cfg.enabled);
            document.getElementById('settings-oidc-display-name').value = cfg.display_name || '';
            document.getElementById('settings-oidc-issuer').value = cfg.issuer_url || '';
            document.getElementById('settings-oidc-client-id').value = cfg.client_id || '';
            document.getElementById('settings-oidc-redirect').value = cfg.redirect_url || '';
            document.getElementById('settings-oidc-pkce').checked = Boolean(cfg.use_pkce);
            document.getElementById('settings-oidc-discovery').checked = Boolean(cfg.auto_discovery);
        }).catch(function (error) {
            showError('settings-oidc-error', error.message || 'Could not load the OIDC configuration.');
        });
    }

    function bindOIDC () {
        var form = document.getElementById('settings-oidc-form');
        if (!form) return;
        form.addEventListener('submit', function (event) {
            event.preventDefault();
            showError('settings-oidc-error', '');
            api('/api/auth/oidc/config', { method: 'PUT', body: oidcPayload() }).then(function () {
                toast('OIDC configuration saved');
            }).catch(function (error) {
                showError('settings-oidc-error', error.message || 'Could not save the OIDC configuration.');
            });
        });
        var test = document.getElementById('settings-oidc-test');
        if (test) {
            test.addEventListener('click', function () {
                showError('settings-oidc-error', '');
                showSuccess('settings-oidc-status', '');
                api('/api/auth/oidc/test', { method: 'POST', body: oidcPayload() }).then(function (result) {
                    showSuccess('settings-oidc-status', (result && result.message) || 'Provider reachable');
                }).catch(function (error) {
                    showError('settings-oidc-error', error.message || 'Provider unreachable');
                });
            });
        }
    }

    /* Updates tab: real branch-HEAD check against the tracked GitHub branch,
       real staged apply/rollback through the privileged hostd daemon (stage H2)
       with observable progress, plus the allowlisted service controls. All
       apply mutations are audited server-side; nothing here runs privileged
       code directly. */

    var updMsgs = {};
    try {
        var updNode = document.getElementById('settings-updates-i18n');
        updMsgs = JSON.parse(updNode ? updNode.textContent : '{}') || {};
    } catch (e) { updMsgs = {}; }

    function uMsg (key, fallback) {
        return updMsgs[key] || fallback;
    }

    function updSet (id, value) {
        text('settings-upd-' + id, value);
    }

    function updRenderCheck (result) {
        result = result || {};
        updSet('version', result.version);
        updSet('mode', result.mode);
        updSet('owner', result.owner);
        updSet('branch', result.branch + (result.channel && result.channel !== 'custom' ? ' · ' + result.channel : ''));
        updSet('local', result.localSha ? result.localSha.slice(0, 10) : '');
        updSet('remote', result.remoteSha ? result.remoteSha.slice(0, 10) : '');
        updSet('last', result.checkedAt ? new Date(result.checkedAt).toLocaleString() : uMsg('neverChecked', 'never'));
        var changedBox = document.getElementById('settings-upd-changed');
        if (changedBox) changedBox.hidden = true;
        var commands = document.getElementById('settings-upd-commands');
        if (commands) commands.hidden = true;
        var install = document.getElementById('settings-upd-install');
        if (install) install.hidden = true;

        var message = '';
        if (result.imageBased || result.code === 'image_based_update') {
            message = result.message || uMsg('imageBased', 'This deployment updates by pulling container images on the host.');
            showSuccess('settings-upd-result', message);
            showError('settings-upd-error', '');
            if (install) install.hidden = true;
        } else if (result.code === 'baseline_unknown') {
            showError('settings-upd-error', result.message || uMsg('baselineUnknown', ''));
            showSuccess('settings-upd-result', '');
            if (install) install.hidden = true;
        } else if (!result.ok) {
            showError('settings-upd-error', result.message || uMsg('checkFailed', ''));
            showSuccess('settings-upd-result', '');
            if (install) install.hidden = true;
        } else if (result.upToDate) {
            showSuccess('settings-upd-result', uMsg('upToDate', ''));
            showError('settings-upd-error', '');
            if (install) install.hidden = true;
        } else {
            var behind = uMsg('behind', '%n commits behind the tracked branch.').replace('%n', result.aheadBy || '?');
            if (result.code === 'compare_unavailable') behind += ' ' + uMsg('compareUnavailable', '');
            showSuccess('settings-upd-result', behind);
            showError('settings-upd-error', '');
            if (install) install.hidden = false;
            var counts = result.changed;
            if (counts && changedBox) {
                updSet('changed-server', uMsg('changedServer', 'server') + ': ' + (counts.server || 0));
                updSet('changed-console', uMsg('changedConsole', 'console') + ': ' + (counts.console || 0));
                updSet('changed-scripts', uMsg('changedScripts', 'scripts') + ': ' + (counts.scripts || 0));
                updSet('changed-other', uMsg('changedOther', 'other') + ': ' + (counts.other || 0));
                changedBox.hidden = false;
                var trunc = document.getElementById('settings-upd-truncated');
                if (trunc) trunc.hidden = !result.filesTruncated;
            }
        }
    }

    function updShowCommands (payload) {
        var box = document.getElementById('settings-upd-commands');
        var body = document.getElementById('settings-upd-commands-body');
        if (!box || !body) return;
        var commands = (payload && payload.commands) || {};
        var lines = [];
        Object.keys(commands).forEach(function (key) {
            if (key === 'mode') return;
            lines.push('$ ' + commands[key]);
        });
        body.textContent = lines.join('\n') || uMsg('hostOff', '');
        box.hidden = lines.length === 0;
        var copyBtn = box.querySelector('.settings-upd-copy');
        if (copyBtn) copyBtn.hidden = lines.length === 0;
    }

    var updPollTimer = null;
    var updPollState = { sawJob: false, startedAt: 0 };

    function updStageLabel (stage) {
        switch (stage) {
            case 'staging': return uMsg('stageStaging', 'Downloading the verified build…');
            case 'verified': return uMsg('stageVerified', 'Build verified; staging for the privileged daemon…');
            case 'deploying': return uMsg('stageDeploying', 'Swapping the server binary…');
            case 'swap_done': return uMsg('stageSwapDone', 'Binary swapped; restarting the service…');
            case 'rollback_swap_done': return uMsg('stageRollbackDone', 'Backup restored; restarting the service…');
            case 'restarting': return uMsg('stageRestarting', 'Restarting the service…');
            case 'restart_failed': return uMsg('stageRestartFailed', 'The binary was updated but the restart failed.');
            default: return stage || '';
        }
    }

    function updRenderApply (apply) {
        var box = document.getElementById('settings-upd-progress');
        if (!box) return;
        if (!apply || !apply.stage) { box.hidden = true; box.textContent = ''; return; }
        box.hidden = false;
        if (apply.error) {
            box.className = 'form-error';
            var head = apply.stage === 'failed' ? uMsg('applyError', 'The host operation failed') : updStageLabel(apply.stage);
            box.textContent = head + ' — ' + apply.error;
        } else {
            box.className = 'form-success';
            box.textContent = updStageLabel(apply.stage) + (apply.percent ? ' (' + apply.percent + '%)' : '');
        }
    }

    function updStopPolling (finish) {
        if (updPollTimer) { clearInterval(updPollTimer); updPollTimer = null; }
        updPollState = { sawJob: false, startedAt: 0 };
        if (finish) finish();
    }

    // updPollApply watches the single-flight apply job. The service restart
    // usually kills the panel mid-job: failed polls after the job started are
    // the restarting path, and a clean status without an apply state means the
    // restart completed.
    function updPollApply (finish) {
        updPollState = { sawJob: false, startedAt: Date.now() };
        if (updPollTimer) clearInterval(updPollTimer);
        updPollTimer = setInterval(function () {
            if (Date.now() - updPollState.startedAt > 5 * 60 * 1000) {
                updRenderApply(null);
                showError('settings-upd-error', uMsg('applyError', 'The host operation failed'));
                updStopPolling(finish);
                return;
            }
            api('/api/system/updater/status').then(function (status) {
                var apply = status && status.apply;
                if (apply && apply.stage) {
                    updPollState.sawJob = true;
                    if (apply.stage === 'done') {
                        updRenderApply(null);
                        showError('settings-upd-error', '');
                        showSuccess('settings-upd-result', uMsg('applyDone', 'Update applied.'));
                        updStopPolling(finish);
                        return;
                    }
                    if (apply.stage === 'failed' || apply.stage === 'restart_failed') {
                        updRenderApply(apply);
                        updStopPolling(finish);
                        return;
                    }
                    updRenderApply(apply);
                    return;
                }
                if (updPollState.sawJob) {
                    updRenderApply(null);
                    showSuccess('settings-upd-result', uMsg('applyDoneRestarted', 'The server restarted with the updated binary.'));
                    updStopPolling(finish);
                }
            }).catch(function () {
                if (updPollState.sawJob) updRenderApply({ stage: 'restarting' });
            });
        }, 1500);
    }

    function updApply (path, button, confirmText) {
        if (button.dataset.busy === 'true') return;
        if (confirmText && !window.confirm(confirmText)) return;
        button.dataset.busy = 'true';
        button.disabled = true;
        var rollback = document.getElementById('settings-upd-rollback');
        api(path, { method: 'POST' }).then(function (result) {
            showError('settings-upd-error', '');
            showSuccess('settings-upd-result', uMsg('applying', 'Applying the update…'));
            updRenderApply(result && result.apply);
            if (rollback) rollback.disabled = true;
            updPollApply(function () {
                button.dataset.busy = 'false';
                button.disabled = false;
                if (rollback) rollback.disabled = false;
            });
        }).catch(function (error) {
            var payload = error.data || {};
            var code = payload.code || '';
            if (error.status === 409 && code === 'updater_apply_busy') {
                showError('settings-upd-error', payload.message || uMsg('busy', ''));
            } else if (error.status === 409 && (code.indexOf('pending_h2') >= 0 || code.indexOf('needs_hostd') >= 0 || code === 'image_based_update')) {
                showError('settings-upd-error', payload.message || uMsg('pending', ''));
                updShowCommands(payload);
            } else if (error.status === 503 && code === 'host_mode_off') {
                showError('settings-upd-error', uMsg('hostOff', ''));
            } else {
                showError('settings-upd-error', payload.message || error.message || uMsg('applyError', ''));
            }
            button.dataset.busy = 'false';
            button.disabled = false;
        });
    }

    function bindUpdates () {
        api('/api/system/updater/status').then(function (status) {
            if (status && status.lastCheck) updRenderCheck(status.lastCheck);
            else if (status) {
                updSet('version', status.version);
                updSet('mode', status.mode);
                updSet('owner', status.owner);
                updSet('last', uMsg('neverChecked', 'never'));
            }
            // Rollback is a real host mutation on hostd hosts only; the server
            // answers honestly when the daemon predates the file actions.
            var rollback = document.getElementById('settings-upd-rollback');
            if (rollback) rollback.hidden = !(status && status.mode === 'hostd');
            // Resume progress when the page loads onto a running or stuck job.
            var apply = status && status.apply;
            if (apply && apply.stage && apply.stage !== 'done') {
                if (apply.stage === 'failed' || apply.stage === 'restart_failed') {
                    updRenderApply(apply);
                } else {
                    updPollApply(null);
                }
            }
        }).catch(function () { /* the check button still works standalone */ });

        var check = document.getElementById('settings-upd-check');
        if (check) {
            check.addEventListener('click', function () {
                if (check.dataset.busy === 'true') return;
                check.dataset.busy = 'true';
                check.disabled = true;
                showSuccess('settings-upd-result', uMsg('checking', 'Checking…'));
                showError('settings-upd-error', '');
                api('/api/system/updater/check', { method: 'POST' }).then(function (result) {
                    updRenderCheck(result);
                }).catch(function (error) {
                    var payload = error.data || {};
                    updRenderCheck(payload);
                    showError('settings-upd-error', payload.message || error.message || uMsg('checkFailed', ''));
                }).finally(function () {
                    check.dataset.busy = 'false';
                    check.disabled = false;
                });
            });
        }
        var install = document.getElementById('settings-upd-install');
        if (install) {
            install.addEventListener('click', function () {
                updApply('/api/system/updater/install', install, null);
            });
            install.hidden = true;
        }
        // Stage H2 makes rollback real on hostd hosts: restore the newest
        // timestamped backup and restart, with the same progress polling.
        var rollback = document.getElementById('settings-upd-rollback');
        if (rollback) {
            rollback.addEventListener('click', function () {
                updApply('/api/system/updater/rollback', rollback, uMsg('rollbackConfirm', ''));
            });
            rollback.hidden = true;
        }
        var commands = document.getElementById('settings-upd-commands');
        if (commands) {
            var copy = document.createElement('button');
            copy.type = 'button';
            copy.className = 'btn btn-secondary btn-sm settings-upd-copy';
            copy.textContent = uMsg('copy', 'Copy');
            copy.addEventListener('click', function () {
                var body = document.getElementById('settings-upd-commands-body');
                if (!body || !navigator.clipboard) return;
                navigator.clipboard.writeText(body.textContent).then(function () {
                    toast(uMsg('copied', 'Copied'));
                });
            });
            commands.appendChild(copy);
        }
        bindHostOps();
    }

    function bindHostOps () {
        var card = document.getElementById('settings-hostops');
        if (!card) return;
        api('/api/system/host/status').then(function (host) {
            host = host || {};
            var note = document.getElementById('settings-host-status');
            var actions = document.getElementById('settings-host-actions');
            var select = document.getElementById('settings-host-service');
            var available = host.available && host.applicable;
            var services = host.restartableServices || [];
            if (note) {
                note.textContent = available ? '' : (host.reason || host.message || uMsg('hostUnavailable', ''));
                note.hidden = Boolean(available);
            }
            if (!available || !actions || !select || !services.length) return;
            select.innerHTML = '';
            services.forEach(function (service) {
                var option = document.createElement('option');
                option.value = service;
                option.textContent = service;
                select.appendChild(option);
            });
            actions.hidden = false;
            var restart = document.getElementById('settings-host-restart');
            if (restart) {
                restart.addEventListener('click', function () {
                    api('/api/system/service/restart', { method: 'POST', body: { service: select.value } }).then(function () {
                        toast(uMsg('restarted', 'Service restarted'));
                    }).catch(function (error) {
                        toast((error.data && error.data.message) || error.message, 'error');
                    });
                });
            }
            var reload = document.getElementById('settings-host-reload');
            if (reload) {
                reload.addEventListener('click', function () {
                    api('/api/system/daemon/reload', { method: 'POST' }).then(function () {
                        toast(uMsg('reloaded', 'systemd daemon reloaded'));
                    }).catch(function (error) {
                        toast((error.data && error.data.message) || error.message, 'error');
                    });
                });
            }
        }).catch(function () {
            var note = document.getElementById('settings-host-status');
            if (note) note.textContent = uMsg('hostUnavailable', '');
        });
    }

    /* ── Advanced: registry-driven settings editor ────────────────────────
       Renders the config.Definition catalog from GET /api/settings/registry.
       Go database keys are editable through PUT /api/settings/{key}; Node-
       owned, environment and dynamic pattern keys are listed read-only. */

    var advMsgs = {};
    try {
        var advNode = document.getElementById('settings-advanced-i18n');
        advMsgs = JSON.parse(advNode ? advNode.textContent : '{}') || {};
    } catch (e) { advMsgs = {}; }

    function aMsg (key, fallback) {
        return advMsgs[key] || fallback;
    }

    var advState = { items: [], group: 'all', query: '', loaded: false };

    // Same sentinels the server treats as "keep the stored secret" (config.IsSensitiveMask).
    function advIsMask (value) {
        var trimmed = (value || '').trim();
        return trimmed === '••••••••' || trimmed === '********';
    }

    function advGroupOf (item) {
        if (item.pattern) return 'dynamic';
        if (item.store === 'env') return 'env';
        if (item.owner === 'node' || item.store === 'settings') return 'node';
        return 'db';
    }

    function advMatchesQuery (item, query) {
        if (!query) return true;
        return (item.name + ' ' + (item.description || '')).toLowerCase().indexOf(query) >= 0;
    }

    function advBadge (label, kind) {
        var badge = document.createElement('span');
        badge.className = 'settings-adv-badge settings-adv-badge-' + (kind || 'muted');
        badge.textContent = label;
        return badge;
    }

    function advSourceLabel (item) {
        switch (item.source) {
            case 'db': return aMsg('sourceDb', 'database');
            case 'env': return aMsg('sourceEnv', 'environment');
            case 'node': return aMsg('sourceNode', 'node');
            case 'dynamic': return aMsg('sourceDynamic', 'dynamic');
            default: return aMsg('sourceDefault', 'default');
        }
    }

    function advValidate (item, value) {
        if (value === '' || advIsMask(value)) return '';
        if (item.kind === 'int' && !/^-?\d+$/.test(value.trim())) return aMsg('invalidInt', 'Enter a whole number.');
        if (item.kind === 'json') {
            try { JSON.parse(value); } catch (e) { return aMsg('invalidJson', 'Enter valid JSON.'); }
        }
        // Durations are validated server-side (time.ParseDuration); a lax
        // client check here would reject composite values like 1h30m.
        return '';
    }

    function advBuildEditor (item, row) {
        var editor = document.createElement('div');
        editor.className = 'settings-adv-editor';
        var error = document.createElement('p');
        error.className = 'form-error settings-adv-row-error';
        error.hidden = true;

        var control;
        if (item.kind === 'enum' && item.enum && item.enum.length) {
            control = document.createElement('select');
            control.className = 'form-input';
            var blank = document.createElement('option');
            blank.value = '';
            blank.textContent = aMsg('useDefault', 'Leave empty to use the default');
            control.appendChild(blank);
            item.enum.forEach(function (choice) {
                var opt = document.createElement('option');
                opt.value = choice;
                opt.textContent = choice;
                control.appendChild(opt);
            });
            if (item.value && item.enum.indexOf(item.value) < 0) {
                var keep = document.createElement('option');
                keep.value = item.value;
                keep.textContent = item.value;
                control.appendChild(keep);
            }
            control.value = item.value || '';
        } else if (item.kind === 'bool') {
            control = document.createElement('select');
            control.className = 'form-input';
            [['', aMsg('useDefault', 'Leave empty to use the default')], ['true', 'true'], ['false', 'false']].forEach(function (pair) {
                var opt = document.createElement('option');
                opt.value = pair[0];
                opt.textContent = pair[1];
                control.appendChild(opt);
            });
            var normalized = String(item.value || '').toLowerCase();
            control.value = normalized === 'true' || normalized === '1' ? 'true'
                : normalized === 'false' || normalized === '0' ? 'false' : '';
        } else if (item.kind === 'json') {
            control = document.createElement('textarea');
            control.className = 'form-input settings-adv-json';
            control.rows = 3;
            control.spellcheck = false;
            control.value = item.value || '';
            control.placeholder = item.description || '';
        } else {
            control = document.createElement('input');
            control.className = 'form-input';
            control.type = item.sensitive ? 'password' : 'text';
            control.autocomplete = item.sensitive ? 'new-password' : 'off';
            control.spellcheck = false;
            control.value = item.value || '';
            if (item.default) control.placeholder = aMsg('useDefault', 'Leave empty to use the default') + ' (' + item.default + ')';
        }
        editor.appendChild(control);

        var actions = document.createElement('div');
        actions.className = 'settings-adv-actions';
        var save = document.createElement('button');
        save.type = 'button';
        save.className = 'btn btn-primary btn-sm';
        save.textContent = aMsg('save', 'Save');
        var clear = document.createElement('button');
        clear.type = 'button';
        clear.className = 'btn btn-secondary btn-sm';
        clear.textContent = aMsg('clear', 'Clear');
        clear.hidden = !item.set;
        actions.appendChild(save);
        actions.appendChild(clear);
        editor.appendChild(actions);
        editor.appendChild(error);

        function showRowError (message) {
            error.textContent = message || '';
            error.hidden = !message;
        }

        save.addEventListener('click', function () {
            var value = control.value;
            var invalid = advValidate(item, value);
            if (invalid) {
                showRowError(invalid);
                return;
            }
            showRowError('');
            save.disabled = true;
            api('/api/settings/' + encodeURIComponent(item.name), { method: 'PUT', body: { value: value } })
                .then(function (result) {
                    if (result && result.unchanged) {
                        toast(aMsg('saved', 'Setting saved'), 'success');
                    } else if (result && result.restart_required) {
                        toast(aMsg('restartHint', 'Restart the server for this change to take effect.'), 'info');
                    } else {
                        toast(aMsg('saved', 'Setting saved'), 'success');
                    }
                    return loadAdvanced(true);
                })
                .catch(function (error_) {
                    showRowError(error_.message || String(error_));
                })
                .finally(function () {
                    save.disabled = false;
                });
        });

        clear.addEventListener('click', function () {
            showRowError('');
            clear.disabled = true;
            api('/api/settings/' + encodeURIComponent(item.name), { method: 'PUT', body: { value: '' } })
                .then(function () {
                    toast(aMsg('cleared', 'Setting cleared'), 'success');
                    return loadAdvanced(true);
                })
                .catch(function (error_) {
                    showRowError(error_.message || String(error_));
                })
                .finally(function () {
                    clear.disabled = false;
                });
        });

        return editor;
    }

    function advBuildRow (item) {
        var row = document.createElement('div');
        row.className = 'settings-adv-row settings-adv-group-' + advGroupOf(item);
        row.setAttribute('data-key', item.name);

        var info = document.createElement('div');
        info.className = 'settings-adv-info';
        var name = document.createElement('code');
        name.className = 'settings-adv-name';
        name.textContent = item.name;
        info.appendChild(name);

        var badges = document.createElement('div');
        badges.className = 'settings-adv-badges';
        badges.appendChild(advBadge(item.kind, 'kind'));
        badges.appendChild(advBadge(advSourceLabel(item), item.source === 'db' ? 'ok' : 'muted'));
        if (item.restart_required) badges.appendChild(advBadge(aMsg('restartRequired', 'Restart required'), 'warn'));
        var editable = canWrite && item.settable && advGroupOf(item) === 'db';
        if (!editable) badges.appendChild(advBadge(aMsg('readOnly', 'Read-only'), 'muted'));
        info.appendChild(badges);

        if (item.description) {
            var desc = document.createElement('p');
            desc.className = 'settings-adv-desc';
            desc.textContent = item.description;
            info.appendChild(desc);
        }

        var hint = document.createElement('p');
        hint.className = 'settings-adv-hint';
        if (item.pattern || advGroupOf(item) === 'dynamic') {
            hint.textContent = aMsg('dynamicHint', 'Operational state written by the server.');
        } else if (advGroupOf(item) === 'node') {
            hint.textContent = aMsg('nodeHint', 'Owned by the Node console - edit it there.');
        } else if (advGroupOf(item) === 'env') {
            hint.textContent = aMsg('envHint', 'Environment variable') + ': ' + (item.env_var || item.name);
        } else if (item.hide_value) {
            hint.textContent = aMsg('hiddenValue', 'Value hidden');
        } else if (editable && item.masked) {
            hint.textContent = aMsg('keepMasked', 'A secret is stored. Saving the mask unchanged keeps it.');
        } else {
            hint.hidden = true;
        }
        if (!hint.hidden) info.appendChild(hint);
        row.appendChild(info);

        var value = document.createElement('div');
        value.className = 'settings-adv-value';
        if (editable) {
            value.appendChild(advBuildEditor(item, row));
        } else {
            var display = document.createElement('span');
            display.className = 'settings-adv-display';
            if (item.hide_value || advGroupOf(item) === 'node') {
                display.textContent = item.set ? '•' : aMsg('unset', 'Not set');
            } else if (item.set && item.value) {
                display.textContent = item.value;
            } else {
                display.textContent = aMsg('unset', 'Not set');
            }
            value.appendChild(display);
            if (advGroupOf(item) === 'node' && page.getAttribute('data-node-url')) {
                var link = document.createElement('a');
                link.className = 'btn btn-secondary btn-sm settings-adv-nodelink';
                link.href = page.getAttribute('data-node-url') + '/settings';
                link.target = '_blank';
                link.rel = 'noopener noreferrer';
                link.textContent = aMsg('editNode', 'Open in the Node console');
                value.appendChild(link);
            }
        }
        row.appendChild(value);
        return row;
    }

    function renderAdvanced () {
        var list = document.getElementById('settings-adv-list');
        if (!list) return;
        var empty = document.getElementById('settings-adv-empty');
        list.innerHTML = '';
        var query = advState.query.trim().toLowerCase();
        var shown = 0;
        advState.items.forEach(function (item) {
            if (advState.group !== 'all' && advGroupOf(item) !== advState.group) return;
            if (!advMatchesQuery(item, query)) return;
            list.appendChild(advBuildRow(item));
            shown += 1;
        });
        if (empty) empty.hidden = !(advState.loaded && shown === 0);
        list.hidden = shown === 0;
    }

    function loadAdvanced (keepQuiet) {
        var list = document.getElementById('settings-adv-list');
        if (!list) return Promise.resolve();
        if (!keepQuiet) {
            list.innerHTML = '';
            var skeleton = document.createElement('div');
            skeleton.className = 'settings-adv-row';
            var bar = document.createElement('span');
            bar.className = 'skeleton skeleton-text';
            bar.style.cssText = 'width:280px;display:inline-block';
            skeleton.appendChild(bar);
            list.appendChild(skeleton);
        }
        showError('settings-adv-error', '');
        return api('/api/settings/registry').then(function (payload) {
            payload = payload || {};
            advState.items = payload.settings || [];
            advState.loaded = true;
            var note = document.getElementById('settings-adv-storage-note');
            if (note) note.hidden = payload.settings_storage !== false;
            renderAdvanced();
        }).catch(function (error) {
            advState.loaded = true;
            if (list) list.hidden = true;
            showError('settings-adv-error', error.message || aMsg('loadFailed', 'Could not load the settings registry.'));
        });
    }

    function bindAdvanced () {
        var filter = document.getElementById('settings-adv-filter');
        if (filter) {
            filter.addEventListener('input', function () {
                advState.query = filter.value || '';
                renderAdvanced();
            });
        }
        var groups = document.querySelectorAll('.settings-adv-group');
        Array.prototype.forEach.call(groups, function (button) {
            button.addEventListener('click', function () {
                advState.group = button.getAttribute('data-group') || 'all';
                Array.prototype.forEach.call(groups, function (other) {
                    other.classList.toggle('active', other === button);
                });
                renderAdvanced();
            });
        });
        var refresh = document.getElementById('settings-adv-refresh');
        if (refresh) refresh.addEventListener('click', function () { loadAdvanced(); });
        loadAdvanced();
    }

    /* ── Webhooks (settings?tab=webhooks) ─────────────────── */

    function whMsg (key, fallback) {
        var node = document.getElementById('settings-webhooks-i18n');
        var strings = {};
        try { strings = node ? JSON.parse(node.textContent) : {}; } catch (e) { strings = {}; }
        return strings[key] || fallback;
    }

    function whPercent (template, value) {
        return String(template || '').replace('%n', String(value));
    }

    function bindWebhooks () {
        var state = { endpoints: [], events: [], unrestricted: false, editingId: null, deliveryTarget: null };

        function eventLabel (name) { return whMsg('ev.' + name, name); }

        function renderFormEvents (selected) {
            var host = document.getElementById('settings-wh-events');
            if (!host) return;
            host.textContent = '';
            state.events.forEach(function (name) {
                var label = document.createElement('label');
                label.className = 'settings-wh-event';
                var box = document.createElement('input');
                box.type = 'checkbox';
                box.value = name;
                box.checked = !selected ? false : selected.indexOf(name) !== -1;
                label.appendChild(box);
                label.appendChild(document.createTextNode(' ' + eventLabel(name)));
                host.appendChild(label);
            });
        }

        function selectedFormEvents () {
            return Array.prototype.slice.call(document.querySelectorAll('#settings-wh-events input:checked'))
                .map(function (box) { return box.value; });
        }

        function resetForm () {
            state.editingId = null;
            var title = document.getElementById('settings-wh-form-title');
            if (title) title.textContent = whMsg('createTitle', 'New endpoint');
            var saveLabel = document.getElementById('settings-wh-save-label');
            if (saveLabel) saveLabel.textContent = whMsg('create', 'Create endpoint');
            var cancel = document.getElementById('settings-wh-cancel');
            if (cancel) cancel.hidden = true;
            ['settings-wh-name', 'settings-wh-url'].forEach(function (id) {
                var node = document.getElementById(id);
                if (node) node.value = '';
            });
            var enabled = document.getElementById('settings-wh-enabled');
            if (enabled) enabled.checked = true;
            renderFormEvents(null);
        }

        function showSecret (secret) {
            var panel = document.getElementById('settings-wh-secret');
            if (!panel || !secret) return;
            document.getElementById('settings-wh-secret-value').textContent = secret;
            panel.hidden = false;
        }

        function endpointRow (item) {
            var e = item.endpoint;
            var tr = document.createElement('tr');

            var nameCell = document.createElement('td');
            var strong = document.createElement('strong');
            strong.textContent = e.name;
            nameCell.appendChild(strong);
            var url = document.createElement('div');
            url.className = 'settings-wh-url';
            url.textContent = e.url;
            nameCell.appendChild(url);
            if (state.unrestricted && e.company_guid) {
                var company = document.createElement('div');
                company.className = 'settings-wh-company';
                company.textContent = e.company_guid;
                nameCell.appendChild(company);
            }
            tr.appendChild(nameCell);

            var eventsCell = document.createElement('td');
            (e.events || []).forEach(function (name) {
                var chip = document.createElement('span');
                chip.className = 'settings-wh-chip';
                chip.textContent = eventLabel(name);
                eventsCell.appendChild(chip);
            });
            tr.appendChild(eventsCell);

            var stateCell = document.createElement('td');
            var badge = document.createElement('span');
            badge.className = 'settings-wh-state ' + (e.enabled ? 'is-active' : 'is-off');
            if (!e.enabled && e.disabledReason === 'auto_disabled_failures') {
                badge.textContent = whMsg('stateAutoDisabled', 'Auto-disabled after repeated failures');
            } else if (e.enabled) {
                badge.textContent = whMsg('stateEnabled', 'Active');
            } else {
                badge.textContent = whMsg('stateDisabled', 'Disabled');
            }
            stateCell.appendChild(badge);
            if (e.consecutiveFailures) {
                var fails = document.createElement('div');
                fails.className = 'settings-wh-failures';
                fails.textContent = whPercent(whMsg('failures', '%n consecutive failures'), e.consecutiveFailures);
                stateCell.appendChild(fails);
            }
            var lastLine = document.createElement('div');
            lastLine.className = 'settings-wh-last';
            lastLine.textContent = whMsg('lastSuccess', 'Last success') + ' ' + formatDate(e.lastSuccessAt) +
                ' · ' + whMsg('lastFailure', 'Last failure') + ' ' + formatDate(e.lastFailureAt);
            stateCell.appendChild(lastLine);
            tr.appendChild(stateCell);

            var countsCell = document.createElement('td');
            countsCell.className = 'settings-wh-counts';
            countsCell.textContent = item.pending + ' ' + whMsg('pendingCount', 'pending') + ' · ' +
                item.delivered + ' ' + whMsg('deliveredCount', 'delivered') + ' · ' +
                item.failed + ' ' + whMsg('failedCount', 'failed');
            tr.appendChild(countsCell);

            var actionsCell = document.createElement('td');
            actionsCell.className = 'settings-wh-actions';
            function addButton (label, kind, handler) {
                var btn = document.createElement('button');
                btn.type = 'button';
                btn.className = 'btn btn-secondary btn-sm wh-' + kind;
                btn.textContent = label;
                btn.addEventListener('click', handler);
                actionsCell.appendChild(btn);
            }
            if (canWrite) {
                addButton(whMsg('testAction', 'Test'), 'test', function () {
                    api('/api/panel/webhooks/' + encodeURIComponent(e.id) + '/test', { method: 'POST' }).then(function (result) {
                        if (result && result.success) toast(whMsg('testOk', 'Test delivered') + ' (' + result.code + ')', 'success');
                        else toast(whMsg('testFailed', 'Test ping failed') + ' (' + (result && result.code || '?') + ')', 'error');
                        load();
                    }).catch(function (error) {
                        toast(error.message || whMsg('testFailed', 'Test ping failed'), 'error');
                    });
                });
                addButton(whMsg('rotateAction', 'Rotate secret'), 'rotate', function () {
                    api('/api/panel/webhooks/' + encodeURIComponent(e.id) + '/rotate', { method: 'POST' }).then(function (result) {
                        toast(whMsg('rotated', 'Secret rotated - copy it now'), 'success');
                        showSecret(result && result.secret);
                    }).catch(function (error) { toast(error.message, 'error'); });
                });
            }
            addButton(whMsg('historyAction', 'History'), 'history', function () {
                state.deliveryTarget = { id: e.id, name: e.name };
                loadDeliveries();
            });
            if (canWrite) {
                addButton(whMsg('editAction', 'Edit'), 'edit', function () {
                    state.editingId = e.id;
                    var title = document.getElementById('settings-wh-form-title');
                    if (title) title.textContent = e.name;
                    var saveLabel = document.getElementById('settings-wh-save-label');
                    if (saveLabel) saveLabel.textContent = whMsg('saveEdit', 'Save changes');
                    var cancel = document.getElementById('settings-wh-cancel');
                    if (cancel) cancel.hidden = false;
                    document.getElementById('settings-wh-name').value = e.name;
                    document.getElementById('settings-wh-url').value = e.url;
                    document.getElementById('settings-wh-enabled').checked = !!e.enabled;
                    renderFormEvents(e.events || []);
                    document.getElementById('settings-webhooks-form-card').scrollIntoView({ behavior: 'smooth', block: 'start' });
                });
                addButton(whMsg('deleteAction', 'Delete'), 'delete', function () {
                    if (!window.confirm(whMsg('confirmDelete', 'Delete this endpoint and its delivery history?'))) return;
                    api('/api/panel/webhooks/' + encodeURIComponent(e.id), { method: 'DELETE' }).then(function () {
                        toast(whMsg('deleted', 'Endpoint deleted'), 'success');
                        load();
                    }).catch(function (error) { toast(error.message, 'error'); });
                });
            }
            tr.appendChild(actionsCell);
            return tr;
        }

        function loadDeliveries () {
            var target = state.deliveryTarget;
            var label = document.getElementById('settings-wh-delivery-target');
            if (label) label.textContent = target ? target.name : whMsg('deliveryTargetAll', 'newest across visible endpoints');
            var query = target ? '?endpoint_id=' + encodeURIComponent(target.id) + '&limit=50' : '?limit=50';
            if (!target && !state.unrestricted) {
                target = state.endpoints[0] && state.endpoints[0].endpoint;
                if (!target) return;
                state.deliveryTarget = { id: target.id, name: target.name };
                if (label) label.textContent = target.name;
                query = '?endpoint_id=' + encodeURIComponent(target.id) + '&limit=50';
            }
            api('/api/panel/webhooks/deliveries' + query).then(function (data) {
                var rows = document.getElementById('settings-wh-delivery-rows');
                var empty = document.getElementById('settings-wh-delivery-empty');
                if (!rows) return;
                rows.textContent = '';
                var items = (data && data.deliveries) || [];
                if (empty) empty.hidden = items.length > 0;
                items.forEach(function (d) {
                    var tr = document.createElement('tr');
                    function cell (text, cls) {
                        var td = document.createElement('td');
                        td.textContent = text === undefined || text === null || text === '' ? '-' : String(text);
                        if (cls) td.className = cls;
                        tr.appendChild(td);
                    }
                    cell(d.event);
                    cell(d.status, 'settings-wh-delivery-' + d.status);
                    cell(d.attempts + (d.responseCode ? ' · HTTP ' + d.responseCode : ''));
                    cell(formatDate(d.deliveredAt || d.nextAttemptAt || d.createdAt));
                    cell(d.lastError);
                    rows.appendChild(tr);
                });
            }).catch(function (error) {
                showError('settings-wh-storage', error.message || '');
            });
        }

        function load () {
            return api('/api/panel/webhooks').then(function (data) {
                var storageNote = document.getElementById('settings-wh-storage');
                if (storageNote) storageNote.hidden = true;
                state.endpoints = (data && data.webhooks) || [];
                state.events = (data && data.events) || state.events;
                state.unrestricted = !!(data && data.unrestricted);
                var rows = document.getElementById('settings-wh-rows');
                var empty = document.getElementById('settings-wh-empty');
                if (rows) rows.textContent = '';
                if (empty) empty.hidden = state.endpoints.length > 0;
                if (rows) state.endpoints.forEach(function (item) { rows.appendChild(endpointRow(item)); });
                if (!state.editingId) renderFormEvents(selectedFormEvents());
                loadDeliveries();
            }).catch(function (error) {
                if (error.status === 503) {
                    var note = document.getElementById('settings-wh-storage');
                    if (note) note.hidden = false;
                    return;
                }
                toast(error.message || 'Could not load webhooks', 'error');
            });
        }

        var save = document.getElementById('settings-wh-save');
        if (save) {
            save.addEventListener('click', function () {
                var name = (document.getElementById('settings-wh-name').value || '').trim();
                var url = (document.getElementById('settings-wh-url').value || '').trim();
                var events = selectedFormEvents();
                var enabled = document.getElementById('settings-wh-enabled').checked;
                if (!name) { showError('settings-wh-error', whMsg('nameRequired', 'Name is required')); return; }
                if (!url) { showError('settings-wh-error', whMsg('urlRequired', 'A valid https target is required')); return; }
                if (!events.length) { showError('settings-wh-error', whMsg('eventsRequired', 'Pick at least one event')); return; }
                showError('settings-wh-error', '');
                var body = { name: name, url: url, events: events, enabled: enabled };
                var request = state.editingId
                    ? api('/api/panel/webhooks/' + encodeURIComponent(state.editingId), { method: 'PUT', body: body })
                    : api('/api/panel/webhooks', { method: 'POST', body: body });
                request.then(function (result) {
                    toast(state.editingId ? whMsg('updated', 'Endpoint updated') : whMsg('created', 'Endpoint created'), 'success');
                    if (!state.editingId && result && result.secret) showSecret(result.secret);
                    resetForm();
                    load();
                }).catch(function (error) {
                    showError('settings-wh-error', (error.data && error.data.error) || error.message || '');
                });
            });
        }
        var cancel = document.getElementById('settings-wh-cancel');
        if (cancel) cancel.addEventListener('click', resetForm);
        var copySecret = document.getElementById('settings-wh-secret-copy');
        if (copySecret) {
            copySecret.addEventListener('click', function () {
                var value = document.getElementById('settings-wh-secret-value');
                if (!value || !navigator.clipboard) return;
                navigator.clipboard.writeText(value.textContent).then(function () {
                    toast(whMsg('copied', 'Copied'), 'success');
                });
            });
        }

        resetForm();
        load();
    }

    if (!canWrite && tab !== 'general' && tab !== 'time') {
        // The section gate already enforces read permission; writes stay hidden
        // where the API would reject them.
    }

    if (tab === 'general' || tab === 'time') {
        bindDatabaseMigration();
        loadOverview().catch(function (error) {
            toast(error.message || 'Could not load server settings', 'error');
        });
    } else if (tab === 'auth') {
        loadSecurity();
        bindSecurity();
        loadLDAP();
        bindLDAP();
        loadOIDC();
        bindOIDC();
    } else if (tab === 'email') {
        loadMail();
        bindMail();
    } else if (tab === 'backup') {
        bindBackup();
    } else if (tab === 'branding') {
        bindBranding();
    } else if (tab === 'updates') {
        bindUpdates();
    } else if (tab === 'webhooks') {
        bindWebhooks();
    } else if (tab === 'advanced') {
        bindAdvanced();
    }
})();
