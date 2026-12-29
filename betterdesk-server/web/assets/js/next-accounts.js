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
            var token = (window.BetterDesk && window.BetterDesk.csrfToken) || document.querySelector('meta[name="csrf-token"]')?.content || '';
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

(function () {
    'use strict';
    const panel = document.getElementById('company-accounts-panel');
    if (!panel) return;
    const user = window.BetterDesk?.user;
    const admin = ['admin', 'super_admin'].includes(user?.role);
    const companySelect = document.getElementById('company-account-company');
    const form = document.getElementById('company-account-form');
    const errorBox = document.getElementById('company-account-error');
    const password = document.getElementById('company-account-password');
    const csrf = window.BetterDesk?.csrfToken || document.querySelector('meta[name="csrf-token"]')?.content || '';
    const canCreate = panel.dataset.canCreate === 'true';
    const canEdit = panel.dataset.canEdit === 'true';
    const canDelete = panel.dataset.canDelete === 'true';
    form.hidden = !canCreate;
    document.getElementById('company-account-override-group').hidden = !admin;
    let companies = [];
    const fallback = { 'actions.save': 'Save', 'users.reset_password': 'Reset password', 'users.disable_account': 'Disable account', 'users.company_manager': 'Company manager', 'users.account_seats': 'Account seats', 'users.device_seats': 'Device seats', 'users.generate_password': 'Generate password', 'users.no_companies': 'Create a company group before provisioning accounts.' };
    function text(key) { const value = typeof window._ === 'function' ? window._(key) : ''; return value && value !== key ? value : fallback[key] || key; }
    function showError(error) { errorBox.hidden = false; errorBox.textContent = error.message; }
    async function api(method, path, body) {
        const response = await fetch(path, { method, credentials: 'same-origin', headers: { Accept: 'application/json', 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: body === undefined ? undefined : JSON.stringify(body) });
        const payload = await response.json();
        if (!response.ok || payload.success === false) throw new Error(payload.error || payload.code || 'Request failed');
        return payload;
    }
    function generatePassword(input) {
        const bytes = crypto.getRandomValues(new Uint8Array(24));
        input.value = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('');
        input.type = 'text';
    }
    document.getElementById('company-account-generate').addEventListener('click', () => generatePassword(password));
    async function loadCompanies() {
        const selected = companySelect.value;
        const payload = await api('GET', '/api/panel/helpdesk-accounts');
        companies = payload.companies || [];
        companySelect.textContent = '';
        for (const company of companies) { const option = document.createElement('option'); option.value = company.guid; option.textContent = company.name; companySelect.append(option); }
        if (companies.some(company => company.guid === selected)) companySelect.value = selected;
        if (!companies.length) { form.hidden = true; throw new Error(text('users.no_companies')); }
    }
    function inputField(value, label, type = 'text') {
        const input = document.createElement('input'); input.type = type; input.className = 'form-input'; input.value = value || ''; input.setAttribute('aria-label', label); input.maxLength = type === 'email' ? 254 : 100; return input;
    }
    function button(label, handler) {
        const button = document.createElement('button'); button.type = 'button'; button.className = 'btn btn-secondary'; button.textContent = label;
        button.addEventListener('click', async () => { button.disabled = true; errorBox.hidden = true; try { await handler(); } catch (error) { showError(error); } finally { button.disabled = false; } });
        return button;
    }
    async function loadAccounts() {
        const company = companies.find(item => item.guid === companySelect.value);
        if (!company) return;
        document.getElementById('company-account-seats').textContent = `${text('users.account_seats')}: ${company.account_count} / ${company.account_seat_limit || '∞'}; ${text('users.device_seats')}: ${company.device_count} / ${company.seat_limit || '∞'}`;
        const payload = await api('GET', `/api/panel/helpdesk-accounts?company_guid=${encodeURIComponent(company.guid)}`);
        const list = document.getElementById('company-account-list'); list.textContent = '';
        if (admin) {
            const seats = inputField(company.account_seat_limit, text('users.account_seats'), 'number'); seats.value = String(company.account_seat_limit); seats.min = '0'; seats.max = '1000000';
            list.append(seats, button(text('actions.save'), async () => { await api('PUT', `/api/panel/company-groups/${encodeURIComponent(company.guid)}`, { account_seat_limit: Number(seats.value) }); await loadCompanies(); await loadAccounts(); }));
        }
        for (const account of payload.accounts || []) {
            const row = document.createElement('div'); row.className = 'user-form';
            const title = document.createElement('h3'); title.textContent = `${account.username} — ${account.company_role}`; row.append(title);
            const first = inputField(account.first_name, 'First name'); const last = inputField(account.last_name, 'Last name'); const email = inputField(account.email, 'Email', 'email');
            const managerLabel = document.createElement('label'); const manager = document.createElement('input'); manager.type = 'checkbox'; manager.checked = account.company_role === 'manager'; managerLabel.append(manager, document.createTextNode(text('users.company_manager')));
            if (canEdit) {
                row.append(first, last, email, managerLabel, button(text('actions.save'), async () => {
                    await api('PUT', `/api/panel/helpdesk-accounts/${account.user_id}`, { first_name: first.value, last_name: last.value, email: email.value, company_role: manager.checked ? 'manager' : 'user' }); await loadAccounts();
                }));
                const resetPassword = inputField('', 'New initial password', 'password'); resetPassword.maxLength = 200; resetPassword.autocomplete = 'new-password';
                row.append(resetPassword, button(text('users.generate_password'), () => generatePassword(resetPassword)), button(text('users.reset_password'), async () => {
                    await api('POST', `/api/panel/helpdesk-accounts/${account.user_id}/reset-password`, { password: resetPassword.value }); resetPassword.value = ''; resetPassword.type = 'password';
                }));
            } else { const identity = document.createElement('p'); identity.textContent = `${account.first_name} ${account.last_name} — ${account.email}`; row.append(identity); }
            if (canDelete) row.append(button(text('users.disable_account'), async () => { if (!window.confirm(`${text('users.disable_account')}: ${account.username}?`)) return; await api('POST', `/api/panel/helpdesk-accounts/${account.user_id}/disable`, {}); await loadCompanies(); await loadAccounts(); }));
            list.append(row);
        }
    }
    companySelect.addEventListener('change', () => loadAccounts().catch(showError));
    form.addEventListener('submit', async event => {
        event.preventDefault(); const button = form.querySelector('[type="submit"]'); button.disabled = true; errorBox.hidden = true;
        try {
            const override = admin && document.getElementById('company-account-override').checked;
            if (override && !window.confirm('Approve exceeding account seats? This decision is recorded in the audit log.')) return;
            const body = Object.fromEntries(new FormData(form)); body.company_guid = companySelect.value; body.company_role = document.getElementById('company-account-manager').checked ? 'manager' : 'user'; body.allow_over_limit = override;
            await api('POST', '/api/panel/helpdesk-accounts', body); form.reset(); password.type = 'password'; await loadCompanies(); await loadAccounts();
        } catch (error) { showError(error); } finally { button.disabled = false; }
    });
    loadCompanies().then(loadAccounts).catch(showError);
})();