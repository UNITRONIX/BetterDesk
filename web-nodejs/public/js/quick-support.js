/* BetterDesk Quick Support — agent wizard + list. */

(function () {
    'use strict';

    const log = window.console || { info() {}, warn() {}, error() {} };

    function t(key, fallback) {
        const dict = (window.BetterDesk && window.BetterDesk.translations) || {};
        return dict[key] || fallback || key;
    }

    const csrf = () => (window.BetterDesk && window.BetterDesk.csrfToken) || '';

    async function api(method, url, body) {
        const headers = { Accept: 'application/json' };
        if (method !== 'GET' && method !== 'HEAD') {
            headers['Content-Type'] = 'application/json';
            headers['X-CSRF-Token'] = csrf();
        }
        const res = await fetch(url, {
            method,
            headers,
            credentials: 'same-origin',
            body: body === undefined ? undefined : JSON.stringify(body),
        });
        let payload = null;
        try {
            payload = await res.json();
        } catch (_) {
            payload = null;
        }
        return { ok: res.ok, status: res.status, payload };
    }

    function $(id) {
        return document.getElementById(id);
    }

    function setStatus(message, isError) {
        const node = $('qs-form-status');
        if (!node) return;
        node.textContent = message || '';
        node.classList.toggle('is-error', Boolean(isError));
    }

    // ---------------------------------------------------------------- signing

    async function loadSigningStatus() {
        const banner = $('qs-signing-banner');
        if (!banner) return null;
        const { ok, payload } = await api('GET', '/api/quick-support/signing');
        const data = (payload && payload.data) || {};
        if (ok && data.ready) {
            banner.hidden = true;
            return data;
        }
        banner.hidden = false;
        const title = $('qs-signing-title');
        const detail = $('qs-signing-detail');
        const reason = data.error || 'signing_seed_missing';
        if (title) title.textContent = t('quick_support.signing_blocked', 'Signing is not ready');
        if (detail) {
            detail.textContent = t(
                `quick_support.signing_${reason}`,
                t(
                    'quick_support.signing_generic',
                    'Profiles signed by this console would be rejected by the client, so agent creation is disabled.'
                )
            );
        }
        log.warn('[quick-support] signing not ready:', reason);
        return data;
    }

    // ------------------------------------------------------------------ form

    function collectForm() {
        const body = {
            name: ($('qs-name') || {}).value || '',
            client_tag: ($('qs-client-tag') || {}).value || '',
            connection: {
                server_host: ($('qs-server-host') || {}).value || '',
                relay_host: ($('qs-relay-host') || {}).value || '',
                api_port: ($('qs-api-port') || {}).value || '',
                use_https: Boolean($('qs-use-https') && $('qs-use-https').checked),
                public_key: ($('qs-public-key') || {}).value || '',
            },
            session: {},
        };

        const approveMode = ($('qs-approve-mode') || {}).value;
        if (approveMode) body.session.approve_mode = approveMode;
        const verification = ($('qs-verification-method') || {}).value;
        if (verification) body.session.verification_method = verification;

        // An empty relay falls back to the server host on the console side.
        if (!body.connection.relay_host) delete body.connection.relay_host;
        if (!body.connection.api_port) delete body.connection.api_port;
        return body;
    }

    function fillDefaults() {
        // The server renders the connection defaults (PUBLIC_* or the request's
        // public host/scheme), so only fill an empty host from the page origin.
        const host = window.location.hostname || '';
        if ($('qs-server-host') && !$('qs-server-host').value && host) {
            $('qs-server-host').value = host;
        }
    }

    async function submitForm(event) {
        event.preventDefault();
        const button = $('qs-create');
        if (button) button.disabled = true;
        setStatus(t('quick_support.creating', 'Creating agent…'), false);
        try {
            const { ok, payload } = await api('POST', '/api/quick-support/agents', collectForm());
            if (!ok || !payload || payload.success !== true) {
                const code = (payload && payload.code) || 'create_failed';
                const message = (payload && payload.error) || code;
                const details = (payload && payload.details) || [];
                setStatus(details.length ? `${message}: ${details.join(', ')}` : message, true);
                return;
            }
            const agent = payload.data && payload.data.agent;
            setStatus(
                `${t('quick_support.created', 'Agent created')}: ${agent.client_version} — ${agent.agent_id}`,
                false
            );
            if ($('qs-form') && $('qs-form').reset) $('qs-form').reset();
            fillDefaults();
            await loadAgents();
        } catch (err) {
            setStatus(String(err.message || err), true);
        } finally {
            if (button) button.disabled = false;
        }
    }

    // ------------------------------------------------------------------ list

    function renderBuild(build) {
        const label = `${build.platform}/${build.arch}/${build.format}`;
        const state = build.status || 'queued';
        const error = build.error ? ` — ${build.error}` : '';
        return `<li class="qs-build qs-build-${state}">
            <span>${escapeHtml(label)}</span>
            <span class="qs-build-state">${escapeHtml(state)}${escapeHtml(error)}</span>
        </li>`;
    }

    function renderAgent(agent) {
        const builds = (agent.builds || []).map(renderBuild).join('');
        const revoked = agent.revoked ? ' qs-agent-revoked' : '';
        return `<article class="qs-agent${revoked}" data-agent-id="${escapeHtml(agent.agent_id)}">
            <header class="qs-agent-head">
                <div>
                    <h3>${escapeHtml(agent.name)}</h3>
                    <p class="qs-agent-meta">
                        <code>${escapeHtml(agent.agent_id)}</code>
                        <span class="qs-version">${escapeHtml(agent.client_version)}</span>
                        <span class="qs-rev">rev ${Number(agent.profile_revision || 0)}</span>
                    </p>
                </div>
                <div class="qs-agent-actions">
                    <a class="btn btn-secondary btn-sm" href="${escapeHtml(agent.download_url)}"
                        target="_blank" rel="noopener">${t('quick_support.download_page', 'Download page')}</a>
                    <button type="button" class="btn btn-secondary btn-sm qs-toggle-revoke"
                        data-agent-id="${escapeHtml(agent.agent_id)}"
                        data-revoked="${agent.revoked ? '1' : '0'}">
                        ${agent.revoked
                            ? t('quick_support.enable', 'Enable')
                            : t('quick_support.disable', 'Disable')}
                    </button>
                </div>
            </header>
            <p class="qs-agent-conn">
                ${escapeHtml((agent.connection && agent.connection.server_host) || '')}
                — ${escapeHtml((agent.connection && agent.connection.api_server) || '')}
            </p>
            <ul class="qs-builds">${builds || `<li class="qs-build">${t('quick_support.no_builds', 'No packages built yet')}</li>`}</ul>
        </article>`;
    }

    function escapeHtml(value) {
        return String(value === null || value === undefined ? '' : value).replace(
            /[&<>"']/g,
            (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch])
        );
    }

    async function loadAgents() {
        const list = $('qs-list');
        if (!list) return;
        const { ok, payload } = await api('GET', '/api/quick-support/agents?includeRevoked=1');
        const agents = (ok && payload && payload.data && payload.data.agents) || [];
        if (!agents.length) {
            list.innerHTML = `<span class="text-muted">${t('quick_support.list_empty', 'No agents yet')}</span>`;
            return;
        }
        list.innerHTML = agents.map(renderAgent).join('');
        list.querySelectorAll('.qs-toggle-revoke').forEach((button) => {
            button.addEventListener('click', () => toggleRevoked(button));
        });
    }

    async function toggleRevoked(button) {
        const agentId = button.getAttribute('data-agent-id');
        const revoked = button.getAttribute('data-revoked') === '1';
        button.disabled = true;
        try {
            await api('PUT', `/api/quick-support/agents/${encodeURIComponent(agentId)}`, {
                revoked: !revoked,
            });
            await loadAgents();
        } finally {
            button.disabled = false;
        }
    }

    // ------------------------------------------------------------------ init

    document.addEventListener('DOMContentLoaded', () => {
        const form = $('qs-form');
        if (form) form.addEventListener('submit', submitForm);
        const defaults = $('qs-use-defaults');
        if (defaults) defaults.addEventListener('click', fillDefaults);
        const refresh = $('qs-refresh');
        if (refresh) refresh.addEventListener('click', loadAgents);

        fillDefaults();
        loadSigningStatus();
        loadAgents();
    });
})();
