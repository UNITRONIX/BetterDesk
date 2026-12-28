/* BetterDesk Console — Agent Generator (import, configure, build, download). */
(function () {
    'use strict';

    const TARGETS = [
        { os: 'windows', arch: 'x86_64', format: 'msi', label: 'Windows MSI' },
        { os: 'windows', arch: 'x86_64', format: 'zip', label: 'Windows ZIP' },
        { os: 'linux', arch: 'x86_64', format: 'deb', label: 'Linux DEB' },
        { os: 'linux', arch: 'x86_64', format: 'rpm', label: 'Linux RPM' },
        { os: 'linux', arch: 'aarch64', format: 'deb', label: 'Linux ARM DEB' },
        { os: 'linux', arch: 'aarch64', format: 'rpm', label: 'Linux ARM RPM' },
        { os: 'macos', arch: 'x86_64', format: 'portable', label: 'macOS Intel' },
        { os: 'macos', arch: 'aarch64', format: 'portable', label: 'macOS Apple Silicon' }
    ];

    let settings = null;
    let settingsConfigured = false;

    function t(key, fallback) {
        const fn = window.t || window._;
        if (typeof fn === 'function') {
            const value = fn(key);
            if (typeof value === 'string' && value && value !== key) return value;
        }
        return fallback != null ? fallback : key;
    }

    function fmt(text, vars) {
        let out = String(text == null ? '' : text);
        Object.keys(vars || {}).forEach((name) => {
            const value = String(vars[name] == null ? '' : vars[name]);
            out = out.split('{{' + name + '}}').join(value).split('{' + name + '}').join(value);
        });
        return out;
    }

    function esc(value) {
        return String(value == null ? '' : value)
            .replace(/&/g, '&amp;')
            .replace(/</g, '&lt;')
            .replace(/>/g, '&gt;')
            .replace(/"/g, '&quot;')
            .replace(/'/g, '&#39;');
    }

    function $(id) {
        return document.getElementById(id);
    }

    function notify(type, message) {
        if (window.Notifications && typeof window.Notifications[type] === 'function') {
            window.Notifications[type](message);
        }
    }

    function errorMessage(error, fallback) {
        const data = error && error.data;
        const raw = String((data && (data.error || data.code)) || (error && error.message) || '').trim();
        if (!raw) return fallback || t('errors.server_error', 'The request could not be completed.');
        const colon = raw.indexOf(':');
        const code = colon === -1 ? raw : raw.slice(0, colon).trim();
        const detail = colon === -1 ? '' : raw.slice(colon + 1).trim();
        let msg = '';
        if (/^[A-Za-z0-9_.-]+$/.test(code)) {
            msg = t(`generator.errors.${code}`, '');
            if (!msg || msg === `generator.errors.${code}`) msg = t(code, '');
        }
        if (!msg) msg = raw;
        if (detail) {
            if (msg.includes('{{detail}}')) msg = fmt(msg, { detail });
            else if (!msg.includes(detail)) msg = `${msg} (${detail})`;
        }
        return msg;
    }

    async function api(method, url, body) {
        const headers = { Accept: 'application/json' };
        const write = method !== 'GET' && method !== 'HEAD';
        if (write) headers['Content-Type'] = 'application/json';
        if (write) headers['X-CSRF-Token'] = (window.BetterDesk && window.BetterDesk.csrfToken) || '';
        const options = { method, headers, credentials: 'same-origin' };
        if (write) options.body = JSON.stringify(body === undefined ? {} : body);
        const response = await fetch(url, options);
        const type = response.headers.get('content-type') || '';
        let data = null;
        if (type.includes('application/json')) {
            try { data = await response.json(); } catch (_) { data = null; }
        }
        if (!response.ok || (data && data.success === false)) {
            const err = new Error((data && (data.error || data.message)) || `HTTP ${response.status}`);
            err.data = data;
            err.status = response.status;
            throw err;
        }
        return data;
    }

    async function askConfirm(options) {
        if (window.Modal && typeof window.Modal.confirm === 'function') {
            return window.Modal.confirm(options);
        }
        return false;
    }

    // ── Configuration wizard ──────────────────────────────────────────────

    function fieldValue(root, name, fallback) {
        const el = root.querySelector(`[name="${name}"]`);
        if (!el) return fallback;
        if (el.type === 'checkbox') return !!el.checked;
        return el.value;
    }

    function summaryItems(s) {
        return [
            { label: t('generator_agents.field_name', 'Agent name'), value: s.agent_name_suffix ? `BetterDesk - ${s.agent_name_suffix}` : 'BetterDesk Support Agent' },
            { label: t('generator_agents.field_server', 'Server address'), value: s.server_url || '—' },
            { label: t('generator_agents.field_api', 'API address'), value: s.api_url || '—' },
            { label: t('generator_agents.field_relay', 'Relay address'), value: s.relay_url || '—' },
            { label: t('generator_agents.field_release', 'Client release tag'), value: s.client_release || t('generator_agents.value_latest', 'latest imported') },
            { label: t('generator_agents.field_mode', 'Mode'), value: s.incoming_only !== false ? t('generator_agents.value_incoming_only', 'incoming only') : t('generator_agents.value_full', 'full client') }
        ];
    }

    function renderConfigSummary() {
        const details = $('ga-config-details');
        const title = $('ga-config-title');
        const openLabel = $('ga-open-wizard-label');
        if (!details) return;
        if (!settings) {
            details.textContent = t('generator_agents.config_unavailable', 'Configuration could not be loaded.');
            return;
        }
        if (title) title.textContent = settings.app_name || 'BetterDesk Support Agent';
        const parts = [
            `${t('generator_agents.field_server', 'Server')}: ${settings.server_url || '—'}`,
            `${t('generator_agents.field_api', 'API')}: ${settings.api_url || '—'}`,
            `${t('generator_agents.field_relay', 'Relay')}: ${settings.relay_url || '—'}`
        ];
        if (settings.client_release) {
            parts.push(`${t('generator_agents.field_release', 'Release')}: ${settings.client_release}`);
        }
        details.textContent = parts.join(' · ');
        if (openLabel) {
            openLabel.textContent = settingsConfigured
                ? t('generator_agents.edit', 'Edit configuration')
                : t('generator_agents.configure', 'Configure agent');
        }
    }

    function openWizard() {
        const W = window.BetterDeskWizard;
        if (!W || !settings) {
            notify('error', t('errors.server_error', 'The request could not be completed.'));
            return null;
        }
        const initial = {
            agent_name_suffix: settings.agent_name_suffix || '',
            client_release: settings.client_release || '',
            server_url: settings.server_url || '',
            api_url: settings.api_url || '',
            relay_url: settings.relay_url || '',
            incoming_only: settings.incoming_only !== false
        };
        const wizard = W.openModal({
            title: t('generator_agents.wizard_title', 'Configure Agent Generator'),
            initialState: initial,
            steps: [
                {
                    id: 'identity',
                    title: t('generator_agents.wizard_name_title', 'Agent name'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('generator_agents.wizard_name_desc', 'Choose how the agent appears after installation.'))}</p>
                            <div class="form-group">
                                <label class="form-label" for="ga-name-suffix">${esc(t('agents.installer_name', 'Agent name'))}</label>
                                <input class="form-input" id="ga-name-suffix" name="agent_name_suffix" type="text" maxlength="30"
                                       value="${esc(s.agent_name_suffix)}" placeholder="${esc(t('generator_agents.name_placeholder', 'Support'))}">
                                <p class="form-hint">${esc(t('agents.installer_name_hint', 'Up to 30 characters. Leave empty to use BetterDesk.'))}</p>
                            </div>
                            <div class="form-group">
                                <label class="form-label" for="ga-client-release">${esc(t('generator_agents.field_release', 'Client release tag'))}</label>
                                <input class="form-input" id="ga-client-release" name="client_release" type="text" maxlength="80"
                                       value="${esc(s.client_release)}" placeholder="support-v1.5.2">
                                <p class="form-hint">${esc(t('generator_agents.release_hint', 'Optional: tag of the imported release to bake into the configuration.'))}</p>
                            </div>`;
                    },
                    bind(root, w, s) {
                        root.addEventListener('input', (event) => {
                            if (event.target.name === 'agent_name_suffix') s.agent_name_suffix = event.target.value;
                            if (event.target.name === 'client_release') s.client_release = event.target.value;
                        });
                    },
                    collect(root, s) {
                        s.agent_name_suffix = fieldValue(root, 'agent_name_suffix', '');
                        s.client_release = fieldValue(root, 'client_release', '');
                    },
                    validate(s) {
                        const suffix = String(s.agent_name_suffix || '').trim();
                        if (suffix.length > 30 || /[^A-Za-z0-9_ -]/.test(suffix)) {
                            return t('agents.installer_invalid_name', 'Enter up to 30 characters using letters A-Z, numbers, spaces, hyphens or underscores.');
                        }
                        if (/\s/.test(String(s.client_release || '').trim())) {
                            return t('generator_agents.error_release', 'The release tag cannot contain spaces.');
                        }
                        return null;
                    }
                },
                {
                    id: 'connection',
                    title: t('generator_agents.wizard_connection_title', 'Server connection'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('generator_agents.wizard_connection_desc', 'These addresses are written to the configuration file embedded in every installer.'))}</p>
                            <div class="wizard-fields">
                                <div class="form-group">
                                    <label class="form-label" for="ga-server-url">${esc(t('generator_agents.field_server', 'Server address'))}</label>
                                    <input class="form-input" id="ga-server-url" name="server_url" type="text" autocomplete="off"
                                           value="${esc(s.server_url)}" placeholder="desk.example.com">
                                </div>
                                <div class="form-group">
                                    <label class="form-label" for="ga-api-url">${esc(t('generator_agents.field_api', 'API address'))}</label>
                                    <input class="form-input" id="ga-api-url" name="api_url" type="text" autocomplete="off"
                                           value="${esc(s.api_url)}" placeholder="https://desk.example.com">
                                </div>
                                <div class="form-group">
                                    <label class="form-label" for="ga-relay-url">${esc(t('generator_agents.field_relay', 'Relay address'))}</label>
                                    <input class="form-input" id="ga-relay-url" name="relay_url" type="text" autocomplete="off"
                                           value="${esc(s.relay_url)}" placeholder="desk.example.com:21117">
                                    <p class="form-hint">${esc(t('generator_agents.wizard_relay_hint', 'Optional. The server address is used when empty.'))}</p>
                                </div>
                            </div>`;
                    },
                    bind(root, w, s) {
                        root.addEventListener('input', (event) => {
                            if (['server_url', 'api_url', 'relay_url'].includes(event.target.name)) {
                                s[event.target.name] = event.target.value;
                            }
                        });
                    },
                    collect(root, s) {
                        s.server_url = fieldValue(root, 'server_url', '').trim();
                        s.api_url = fieldValue(root, 'api_url', '').trim();
                        s.relay_url = fieldValue(root, 'relay_url', '').trim();
                    },
                    validate(s) {
                        if (!s.server_url || /\s/.test(s.server_url)) {
                            return t('setup.error_server_id_format', 'Enter only a host name or IP address, for example desk.example.com.');
                        }
                        if (!/^https?:\/\/[^\s]+$/i.test(s.api_url || '')) {
                            return t('setup.error_api_url', 'The API address must start with http:// or https://.');
                        }
                        if (s.relay_url && /\s/.test(s.relay_url)) {
                            return t('generator_agents.error_relay', 'The relay address cannot contain spaces.');
                        }
                        return null;
                    }
                },
                {
                    id: 'options',
                    title: t('generator_agents.wizard_options_title', 'Client options'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('generator_agents.wizard_options_desc', 'Support agents are incoming-only by design.'))}</p>
                            <label class="form-check">
                                <input type="checkbox" name="incoming_only"${s.incoming_only !== false ? ' checked' : ''}>
                                <span>
                                    ${esc(t('generator_agents.field_mode', 'Incoming-only agent'))}
                                    <span class="form-check-hint">${esc(t('generator_agents.wizard_incoming_hint', 'End users can only receive remote support; outbound connections are disabled.'))}</span>
                                </span>
                            </label>`;
                    },
                    bind(root, w, s) {
                        root.addEventListener('change', (event) => {
                            if (event.target.name === 'incoming_only') s.incoming_only = event.target.checked;
                        });
                    },
                    collect(root, s) {
                        s.incoming_only = fieldValue(root, 'incoming_only', true);
                    }
                },
                {
                    id: 'summary',
                    title: t('wizard.review_changes', 'Summary'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('generator_agents.wizard_summary_desc', 'Review the configuration before saving it.'))}</p>
                            <div class="summary-list">
                                ${summaryItems(s).map((item) => `<div class="summary-list-item"><span class="summary-list-label">${esc(item.label)}</span><span class="summary-list-value">${esc(item.value)}</span></div>`).join('')}
                            </div>`;
                    }
                }
            ],
            summary(s) {
                return summaryItems(s).slice(0, 4);
            },
            async apply(s) {
                const payload = {
                    agent_name_suffix: String(s.agent_name_suffix || '').trim(),
                    server_url: String(s.server_url || '').trim(),
                    api_url: String(s.api_url || '').trim(),
                    relay_url: String(s.relay_url || '').trim(),
                    rendezvous_server: String(s.server_url || '').trim(),
                    client_release: String(s.client_release || '').trim(),
                    incoming_only: s.incoming_only !== false
                };
                const result = await api('PUT', '/api/generator/settings', payload);
                const saved = (result && result.data && result.data.settings) || payload;
                settings = Object.assign({}, settings, saved);
                settingsConfigured = true;
                renderConfigSummary();
                return {};
            },
            doneTitle: t('generator_agents.saved_title', 'Configuration saved'),
            doneText: t('generator_agents.saved_text', 'The Agent Generator will use these settings for new installers. You can change them at any time.'),
            doneActions() {
                return [{ label: t('wizard.close', 'Close'), primary: true, onClick: () => wizard.close() }];
            }
        });
        return wizard;
    }

    // ── Imported signed releases ──────────────────────────────────────────

    function assetLink(tag, asset) {
        const url = `/downloads/generic-agent/${encodeURIComponent(tag)}/${encodeURIComponent(asset.name || '')}`;
        const label = [asset.platform, asset.arch, asset.format].filter(Boolean).join(' / ') || asset.name || 'download';
        return `<a class="btn-link ga-asset-link" href="${esc(url)}" download>${esc(label)}</a>`;
    }

    async function loadReleases() {
        const list = $('agents-release-list');
        if (!list) return;
        try {
            const data = await api('GET', '/api/agent-releases');
            const releases = ((data && data.releases) || []).slice(0, 3);
            if (!releases.length) {
                list.innerHTML = `<div class="empty-state"><span class="material-icons" aria-hidden="true">inventory_2</span><p>${esc(t('agents.sync_empty', 'No release imported yet.'))}</p></div>`;
                return;
            }
            list.innerHTML = releases.map((release, index) => {
                const tag = String(release.tag || 'release');
                const assets = Array.isArray(release.manifest && release.manifest.assets) ? release.manifest.assets : [];
                const artifacts = fmt(t('agents.sync_artifacts', '{{count}} platform artifacts'), { count: assets.length });
                const imported = release.imported_at
                    ? `<span class="form-hint">${esc(fmt(t('generator_agents.imported_at', 'Imported {date}'), { date: new Date(release.imported_at).toLocaleString() }))}</span>`
                    : '';
                const links = assets.length
                    ? `<div class="ga-asset-list">${assets.map((asset) => assetLink(tag, asset)).join('')}</div>`
                    : '';
                return `<article class="ga-release-item">
                    <div class="ga-release-main">
                        <div class="ga-release-title">
                            <strong class="kit-code">${esc(tag)}</strong>
                            ${index === 0 ? `<span class="badge badge-success">${esc(t('generator_agents.latest_badge', 'Newest'))}</span>` : ''}
                            <span class="badge badge-info">${esc(t('agents.sync_verified', 'verified'))}</span>
                        </div>
                        <div class="ga-release-meta">
                            <span>${esc(artifacts)}</span>
                            ${imported}
                        </div>
                    </div>
                    ${links}
                </article>`;
            }).join('');
        } catch (error) {
            list.innerHTML = `<div class="empty-state"><span class="material-icons" aria-hidden="true">error_outline</span><p>${esc(errorMessage(error))}</p></div>`;
        }
    }

    async function syncRelease() {
        const button = $('agents-sync-release');
        const status = $('agents-release-status');
        if (button) button.disabled = true;
        if (status) status.textContent = t('agents.sync_importing', 'Importing and verifying the latest signed release…');
        try {
            const result = await api('POST', '/api/agent-releases/sync', {});
            let message = fmt(t('agents.sync_imported', 'Imported {{tag}}.'), { tag: (result && result.tag) || '' });
            const pruned = (result && Array.isArray(result.pruned)) ? result.pruned : [];
            if (pruned.length) {
                message += ' ' + fmt(t('agents.sync_pruned', 'Removed older versions: {tags}.'), { tags: pruned.join(', ') });
            }
            if (status) status.textContent = message;
            await loadReleases();
        } catch (error) {
            const message = errorMessage(error);
            if (status) status.textContent = message;
            notify('error', message);
        } finally {
            if (button) button.disabled = false;
        }
    }

    // ── Build and publish installers ──────────────────────────────────────

    function showStatus(message, kind) {
        const box = $('cb-status');
        if (!box) return;
        if (!message) {
            box.hidden = true;
            box.textContent = '';
            box.className = 'inline-note';
            return;
        }
        box.hidden = false;
        box.className = 'inline-note' + (kind === 'error' ? ' inline-note-danger' : (kind === 'warning' ? ' inline-note-warning' : ''));
        box.textContent = message;
    }

    function formatSize(bytes) {
        if (typeof bytes !== 'number' || bytes < 0) return '—';
        const units = ['B', 'KiB', 'MiB', 'GiB'];
        let value = bytes;
        let index = 0;
        while (value >= 1024 && index < units.length - 1) { value /= 1024; index += 1; }
        return value.toFixed(index === 0 ? 0 : 1) + ' ' + units[index];
    }

    function renderKeyValues(rows) {
        return `<div class="summary-list">${rows.map((row) => (
            `<div class="summary-list-item"><span class="summary-list-label">${esc(row[0])}</span><span class="summary-list-value">${esc(row[1])}</span></div>`
        )).join('')}</div>`;
    }

    function renderPublished(info) {
        const box = $('cb-published');
        if (!box) return;
        if (!info || !info.version) {
            box.innerHTML = `<div class="form-hint">${esc(t('client_builds.no_published', 'No update published yet'))}</div>`;
            return;
        }
        const rows = [
            [t('client_builds.version', 'Version'), info.version],
            [t('client_builds.published_at', 'Published at'), info.published_at || '—']
        ];
        let html = renderKeyValues(rows);
        const assets = Array.isArray(info.assets) ? info.assets : [];
        if (assets.length) {
            html += `<div class="table-wrap"><table class="data-table"><thead><tr>
                <th>${esc(t('client_builds.col_os', 'OS'))}</th>
                <th>${esc(t('client_builds.col_arch', 'Arch'))}</th>
                <th>${esc(t('client_builds.col_format', 'Format'))}</th>
                <th>${esc(t('client_builds.col_size', 'Size'))}</th>
            </tr></thead><tbody>${assets.map((asset) => `<tr>
                <td>${esc(asset.os || '—')}</td>
                <td>${esc(asset.arch || '—')}</td>
                <td>${esc(asset.format || '—')}</td>
                <td>${esc(formatSize(asset.size))}</td>
            </tr>`).join('')}</tbody></table></div>`;
        }
        box.innerHTML = html;
    }

    function renderEpoch(info) {
        const box = $('cb-epoch');
        if (!box) return;
        const rows = [[t('client_builds.epoch', 'Epoch'), String((info && info.epoch) || 0)]];
        if (info && info.refreshed_at) rows.push([t('client_builds.refreshed_at', 'Refreshed at'), info.refreshed_at]);
        if (info && info.refreshed_by) rows.push([t('client_builds.refreshed_by', 'Refreshed by'), info.refreshed_by]);
        if (info && info.refresh_reason) rows.push([t('client_builds.reason', 'Reason'), info.refresh_reason]);
        box.innerHTML = renderKeyValues(rows);
    }

    function renderToolchain(status) {
        const box = $('cb-toolchain');
        if (!box) return;
        const tools = status && typeof status === 'object' ? Object.keys(status) : [];
        if (!tools.length) {
            box.innerHTML = `<div class="form-hint">—</div>`;
            return;
        }
        box.innerHTML = renderKeyValues(tools.map((tool) => {
            const ok = !!status[tool];
            return [tool, ok ? t('client_builds.toolchain_ok', 'available') : t('client_builds.toolchain_missing', 'missing')];
        }));
        box.querySelectorAll('.summary-list-value').forEach((value, index) => {
            const ok = !!status[tools[index]];
            value.innerHTML = `<span class="badge ${ok ? 'badge-success' : 'badge-danger'}">${esc(ok ? t('client_builds.toolchain_ok', 'available') : t('client_builds.toolchain_missing', 'missing'))}</span>`;
        });
    }

    function renderBaseReleases(releases) {
        const box = $('cb-base-releases');
        if (!box) return;
        if (!Array.isArray(releases) || !releases.length) {
            box.innerHTML = `<div class="empty-state"><span class="material-icons" aria-hidden="true">inventory_2</span><p>${esc(t('client_builds.no_base_releases', 'No base releases cached yet'))}</p></div>`;
            return;
        }
        box.innerHTML = `<div class="table-wrap"><table class="data-table">
            <thead><tr>
                <th>${esc(t('client_builds.col_tag', 'Tag'))}</th>
                <th>${esc(t('client_builds.col_version', 'Version'))}</th>
                <th>${esc(t('client_builds.col_builds', 'Builds'))}</th>
                <th>${esc(t('client_builds.col_cached', 'Cached'))}</th>
            </tr></thead>
            <tbody>${releases.map((release) => `<tr>
                <td class="mono">${esc(release.tag || '—')}</td>
                <td>${esc(release.version || '—')}</td>
                <td>${esc(String(Array.isArray(release.builds) ? release.builds.length : 0))}</td>
                <td>${esc(release.cached ? t('common.yes', 'Yes') : t('common.no', 'No'))}</td>
            </tr>`).join('')}</tbody></table></div>`;
    }

    function renderPackages(packages) {
        const box = $('cb-packages');
        if (!box) return;
        if (!Array.isArray(packages) || !packages.length) {
            box.innerHTML = `<div class="empty-state"><span class="material-icons" aria-hidden="true">inbox</span><p>${esc(t('client_builds.no_packages', 'No packages built yet'))}</p></div>`;
            return;
        }
        box.innerHTML = `<div class="table-wrap"><table class="data-table">
            <thead><tr>
                <th>${esc(t('client_builds.col_version', 'Version'))}</th>
                <th>${esc(t('client_builds.col_os', 'OS'))}</th>
                <th>${esc(t('client_builds.col_arch', 'Arch'))}</th>
                <th>${esc(t('client_builds.col_format', 'Format'))}</th>
                <th>${esc(t('client_builds.col_size', 'Size'))}</th>
                <th>${esc(t('client_builds.col_status', 'Status'))}</th>
                <th>${esc(t('client_builds.col_published', 'Published'))}</th>
                <th>${esc(t('client_builds.col_actions', 'Actions'))}</th>
            </tr></thead>
            <tbody>${packages.map((pkg, index) => {
                const status = String(pkg.status || '—');
                const statusClass = status === 'published' ? 'badge-success' : (status === 'revoked' ? 'badge-danger' : 'badge-info');
                const action = status === 'cached'
                    ? `<button type="button" class="btn btn-secondary btn-sm" data-publish-index="${index}">${esc(t('client_builds.publish', 'Publish'))}</button>`
                    : '';
                return `<tr>
                    <td class="mono">${esc(pkg.version || '—')}</td>
                    <td>${esc(pkg.os || '—')}</td>
                    <td>${esc(pkg.arch || '—')}</td>
                    <td>${esc(pkg.format || '—')}</td>
                    <td>${esc(formatSize(pkg.size_bytes))}</td>
                    <td><span class="badge ${statusClass}">${esc(status)}</span></td>
                    <td>${esc(pkg.published_at || '—')}</td>
                    <td>${action}</td>
                </tr>`;
            }).join('')}</tbody></table></div>`;
        box.querySelectorAll('[data-publish-index]').forEach((button) => {
            button.addEventListener('click', () => {
                const pkg = packages[Number(button.getAttribute('data-publish-index'))];
                if (pkg) publishVersion(pkg.version);
            });
        });
    }

    function renderTargets() {
        const box = $('cb-targets');
        if (!box) return;
        box.innerHTML = '';
        TARGETS.forEach((target, index) => {
            const label = document.createElement('label');
            label.className = 'choice-card';
            const input = document.createElement('input');
            input.type = 'checkbox';
            input.value = String(index);
            if (target.format === 'msi' || target.format === 'deb') input.checked = true;
            const body = document.createElement('span');
            body.className = 'choice-card-body';
            const title = document.createElement('span');
            title.className = 'choice-card-title';
            title.textContent = target.label;
            body.appendChild(title);
            label.appendChild(input);
            label.appendChild(body);
            box.appendChild(label);
        });
    }

    async function load() {
        try {
            const data = await api('GET', '/api/panel/client-builds');
            renderPublished(data.published_update);
            renderEpoch(data.token_epoch);
            renderToolchain(data.toolchain);
            renderBaseReleases(data.base_releases);
            renderPackages(data.packages);
            showStatus('', 'info');
        } catch (error) {
            showStatus(t('client_builds.load_failed', 'Could not load client builds') + ': ' + errorMessage(error), 'error');
        }
    }

    async function publishVersion(version) {
        if (!version) return;
        const confirmed = await askConfirm({
            title: t('client_builds.publish', 'Publish'),
            message: fmt(t('client_builds.publish_confirm', 'Publish version {version} as the current update?'), { version }),
            confirmLabel: t('client_builds.publish', 'Publish')
        });
        if (!confirmed) return;
        try {
            await api('POST', '/api/panel/client-builds/publish', { version });
            showStatus(t('client_builds.publish_done', 'Update published'), 'info');
            await load();
        } catch (error) {
            showStatus(t('client_builds.publish_failed', 'Publish failed') + ': ' + errorMessage(error), 'error');
        }
    }

    async function syncBase() {
        const tagInput = $('cb-sync-tag');
        const forceInput = $('cb-sync-force');
        const tag = tagInput ? tagInput.value.trim() : '';
        const force = !!(forceInput && forceInput.checked);
        const button = $('cb-sync-btn');
        if (button) button.disabled = true;
        try {
            showStatus(t('client_builds.syncing', 'Syncing base release…'), 'info');
            await api('POST', '/api/panel/client-builds/sync', tag ? { tag, force } : { force });
            showStatus(t('client_builds.sync_done', 'Base release synced'), 'info');
            if (tagInput) tagInput.value = '';
            await load();
        } catch (error) {
            showStatus(t('client_builds.sync_failed', 'Sync failed') + ': ' + errorMessage(error), 'error');
        } finally {
            if (button) button.disabled = false;
        }
    }

    async function buildPackages() {
        const versionInput = $('cb-build-version');
        const version = versionInput ? versionInput.value.trim() : '';
        if (!version) {
            showStatus(t('client_builds.build_version_required', 'Enter a version to build'), 'error');
            return;
        }
        const checked = Array.from(document.querySelectorAll('#cb-targets input:checked'))
            .map((input) => TARGETS[Number(input.value)]);
        if (!checked.length) {
            showStatus(t('client_builds.build_targets_required', 'Select at least one target'), 'error');
            return;
        }
        if (!settings) {
            showStatus(t('generator_agents.config_unavailable', 'Configuration could not be loaded.'), 'error');
            return;
        }
        const button = $('cb-build-btn');
        if (button) button.disabled = true;
        try {
            showStatus(t('generator_agents.building', 'Building installers…'), 'info');
            const result = await api('POST', '/api/panel/client-builds/packages', {
                version,
                targets: checked.map((target) => ({ os: target.os, arch: target.arch, format: target.format })),
                config: {
                    server_url: settings.server_url || '',
                    api_url: settings.api_url || '',
                    relay_url: settings.relay_url || '',
                    rendezvous_server: settings.rendezvous_server || settings.server_url || '',
                    client_release: settings.client_release || '',
                    incoming_only: settings.incoming_only !== false
                }
            });
            const built = Array.isArray(result && result.artifacts) ? result.artifacts.length : 0;
            const failed = Array.isArray(result && result.failures) ? result.failures.length : 0;
            if (failed && !built) {
                const first = result.failures[0] || {};
                showStatus(t('client_builds.build_failed', 'Build failed') + ': ' + (first.error || first.code || 'unknown'), 'error');
            } else {
                let message = t('client_builds.build_done', 'Packages built');
                message += ' (' + built + (failed ? ', ' + fmt(t('generator_agents.build_failures', '{count} failed'), { count: failed }) : '') + ')';
                showStatus(message, failed ? 'warning' : 'info');
            }
            await load();
        } catch (error) {
            showStatus(t('client_builds.build_failed', 'Build failed') + ': ' + errorMessage(error), 'error');
        } finally {
            if (button) button.disabled = false;
        }
    }

    async function refreshTokens() {
        const reasonInput = $('cb-refresh-reason');
        const reason = reasonInput ? reasonInput.value.trim() : '';
        const confirmed = await askConfirm({
            title: t('client_builds.refresh_tokens', 'Refresh client tokens'),
            message: t('client_builds.refresh_confirm', 'Revoke all system-issued client tokens? Devices will need to re-enroll.'),
            confirmLabel: t('client_builds.refresh_tokens', 'Refresh tokens'),
            danger: true
        });
        if (!confirmed) return;
        const button = $('cb-refresh-btn');
        if (button) button.disabled = true;
        try {
            const result = await api('POST', '/api/panel/client-builds/refresh-tokens', reason ? { reason } : {});
            showStatus(t('client_builds.refresh_done', 'Client tokens refreshed') + ' (epoch ' + ((result && result.epoch) || 0) + ')', 'info');
            if (reasonInput) reasonInput.value = '';
            await load();
        } catch (error) {
            showStatus(t('client_builds.refresh_failed', 'Token refresh failed') + ': ' + errorMessage(error), 'error');
        } finally {
            if (button) button.disabled = false;
        }
    }

    async function loadSettings() {
        try {
            const result = await api('GET', '/api/generator/settings');
            const data = (result && result.data) || result || {};
            settings = data.settings || null;
            settingsConfigured = !!(data.configured || (result && result.data && result.data.configured));
            if (!settings) throw new Error('missing_settings');
            renderConfigSummary();
        } catch (error) {
            settings = null;
            renderConfigSummary();
            notify('error', errorMessage(error));
        }
    }

    function init() {
        renderTargets();
        const bindings = [
            ['ga-open-wizard', openWizard],
            ['ga-config-edit', openWizard],
            ['ga-steps-configure', openWizard],
            ['agents-sync-release', syncRelease],
            ['cb-sync-btn', syncBase],
            ['cb-build-btn', buildPackages],
            ['cb-refresh-btn', refreshTokens]
        ];
        bindings.forEach(([id, handler]) => {
            const el = $(id);
            if (el) el.addEventListener('click', handler);
        });
        loadSettings();
        loadReleases();
        load();
    }

    window.GeneratorAgents = { openWizard, load, loadReleases, loadSettings, renderConfigSummary };

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
}());
