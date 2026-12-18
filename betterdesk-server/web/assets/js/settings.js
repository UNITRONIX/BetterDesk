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

    /* Updates / Advanced: report the current version and the update owner so the
       placeholder is honest about what is missing and who owns it today. */

    function loadUpdaterStatus () {
        api('/api/system/control-plane/status').then(function (status) {
            status = status || {};
            text('settings-update-version', status.version || '-');
            text('settings-update-owner', status.updater_owner || status.owner || '-');
            text('settings-update-native', status.native_install ? 'yes' : 'no');
        }).catch(function () {
            text('settings-update-version', '-');
            text('settings-update-owner', '-');
            text('settings-update-native', '-');
        });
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
    } else if (tab === 'updates' || tab === 'advanced') {
        loadUpdaterStatus();
    }
})();
