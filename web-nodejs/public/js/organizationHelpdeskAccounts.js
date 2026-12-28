/**
 * BetterDesk Console — Organization company (helpdesk) accounts tab.
 * Manages accounts bound to the organization's company group, including
 * CSV/XLSX import. All mutations go through the organization-scoped API.
 */
(function () {
    'use strict';

    const root = document.getElementById('tab-company-accounts');
    if (!root) return;
    const orgId = document.querySelector('.org-detail-page')?.dataset.orgId;
    if (!orgId) return;

    const API = `/api/panel/org/${encodeURIComponent(orgId)}/helpdesk-accounts`;
    const canCreate = root.dataset.canCreate === 'true';
    const canEdit = root.dataset.canEdit === 'true';
    const canDelete = root.dataset.canDelete === 'true';
    const isAdmin = root.dataset.isAdmin === 'true';
    const csrfToken = window.BetterDesk?.csrfToken || document.querySelector('meta[name="csrf-token"]')?.content || '';

    const state = {
        company: null,
        accounts: [],
        loaded: false,
        loading: false,
    };

    function tr(key, fallback) {
        const value = typeof window._ === 'function' ? window._(key) : '';
        if (value && value !== key) return value;
        return fallback !== undefined ? fallback : key;
    }

    function esc(value) {
        if (window.Utils && typeof window.Utils.escapeHtml === 'function') {
            return window.Utils.escapeHtml(value == null ? '' : String(value));
        }
        const d = document.createElement('div');
        d.textContent = value == null ? '' : String(value);
        return d.innerHTML;
    }

    function format(template, vars) {
        return String(template || '').replace(/\{(\w+)\}/g, (match, key) => (
            Object.prototype.hasOwnProperty.call(vars, key) ? String(vars[key]) : match
        ));
    }

    function notify(message, type) {
        if (window.Notifications && typeof window.Notifications.show === 'function') {
            return window.Notifications.show({ type: type || 'info', message: String(message == null ? '' : message) });
        }
        return null;
    }

    function localizedError(payload, status) {
        const code = payload && payload.code;
        if (code === 'company_group_missing') {
            return tr('organizations.accounts_no_group', 'This organization has no company group yet.');
        }
        if (code === 'seat_limit_exceeded') {
            return tr('organizations.accounts_seat_limit_exceeded', 'Account seat limit exceeded.');
        }
        if (code === 'file_required') {
            return tr('organizations.accounts_import_no_file', 'Choose a CSV or XLSX file first.');
        }
        if (code === 'too_many_rows') {
            return tr('organizations.accounts_import_too_many', 'The file has too many rows (maximum 500).');
        }
        if (code === 'import_empty') {
            return tr('organizations.accounts_import_empty', 'The file contains no account rows.');
        }
        if (code === 'import_parse_failed') {
            return format(
                tr('organizations.accounts_import_parse_failed', 'Could not read the import file: {error}'),
                { error: (payload && payload.error) || '' }
            );
        }
        if (code === 'file_too_large') {
            return tr('organizations.accounts_import_too_large', 'File is too large (maximum 2 MB).');
        }
        return (payload && payload.error) || (status ? `HTTP ${status}` : 'Request failed');
    }

    async function requestJson(method, url, body, options = {}) {
        const headers = Object.assign({ Accept: 'application/json' }, options.headers || {});
        const init = { method, credentials: 'same-origin', headers };
        if (csrfToken) headers['X-CSRF-Token'] = csrfToken;
        if (options.formData) {
            init.body = options.formData;
        } else if (body !== undefined) {
            headers['Content-Type'] = 'application/json';
            init.body = JSON.stringify(body);
        }
        const response = await fetch(url, init);
        let payload = null;
        try { payload = await response.json(); } catch (_) { /* non-JSON error */ }
        if (!response.ok || (payload && payload.success === false)) {
            const err = new Error(localizedError(payload, response.status));
            err.code = payload && payload.code;
            err.status = response.status;
            throw err;
        }
        return payload;
    }

    function api(method, path, body) {
        return requestJson(method, API + path, body);
    }

    function generatePassword() {
        const bytes = crypto.getRandomValues(new Uint8Array(24));
        return Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('');
    }

    function formatSeats(company) {
        const limit = company && company.account_seat_limit ? String(company.account_seat_limit) : '∞';
        const deviceLimit = company && company.seat_limit ? String(company.seat_limit) : '∞';
        return format(
            tr('organizations.accounts_seats', 'Account seats: {used} / {limit}; device seats: {devices} / {deviceLimit}'),
            {
                used: company && company.account_count != null ? company.account_count : state.accounts.length,
                limit,
                devices: company && company.device_count != null ? company.device_count : 0,
                deviceLimit,
            }
        );
    }

    function roleLabel(role) {
        if (role === 'manager') return tr('users.company_manager', 'Company manager');
        return tr('organizations.accounts_role_user', 'User');
    }

    function renderSeats() {
        const el = document.getElementById('company-accounts-seats');
        if (el) el.textContent = state.company ? formatSeats(state.company) : '';
        const seatsBtn = document.getElementById('edit-company-seats-btn');
        if (seatsBtn) seatsBtn.hidden = !(isAdmin && state.company);
    }

    function renderAccounts() {
        const countEl = document.getElementById('company-accounts-count');
        if (countEl) countEl.textContent = String(state.accounts.length);
        const container = document.getElementById('company-accounts-table');
        if (!container) return;
        if (!state.accounts.length) {
            container.innerHTML = `<p class="text-muted org-accounts-empty">${esc(tr('organizations.accounts_empty', 'No company accounts for this organization yet.'))}</p>`;
            return;
        }
        container.innerHTML = `
            <div class="table-wrap org-accounts-table-wrap">
                <table class="data-table org-accounts-table">
                    <thead>
                        <tr>
                            <th>${esc(tr('users.username', 'Username'))}</th>
                            <th>${esc(tr('organizations.display_name', 'Display name'))}</th>
                            <th>${esc(tr('users.email', 'Email'))}</th>
                            <th>${esc(tr('users.role', 'Role'))}</th>
                            <th class="org-accounts-actions-col">${esc(tr('common.actions', 'Actions'))}</th>
                        </tr>
                    </thead>
                    <tbody>
                        ${state.accounts.map((account) => {
                            const fullName = [account.first_name, account.last_name].filter(Boolean).join(' ');
                            const id = esc(account.user_id);
                            const roleClass = account.company_role === 'manager' ? ' is-manager' : '';
                            return `
                                <tr>
                                    <td><strong>${esc(account.username)}</strong></td>
                                    <td>${esc(fullName || '—')}</td>
                                    <td>${esc(account.email || '—')}</td>
                                    <td><span class="role-badge org-account-role${roleClass}">${esc(roleLabel(account.company_role))}</span></td>
                                    <td class="org-accounts-actions">
                                        ${canEdit ? `
                                            <button type="button" class="btn btn-icon btn-sm" data-account-action="edit" data-account-id="${id}" title="${esc(tr('common.edit', 'Edit'))}" aria-label="${esc(tr('common.edit', 'Edit'))}">
                                                <span class="material-icons" aria-hidden="true">edit</span>
                                            </button>
                                            <button type="button" class="btn btn-icon btn-sm" data-account-action="reset" data-account-id="${id}" title="${esc(tr('users.reset_password', 'Reset password'))}" aria-label="${esc(tr('users.reset_password', 'Reset password'))}">
                                                <span class="material-icons" aria-hidden="true">key</span>
                                            </button>
                                        ` : ''}
                                        ${canDelete ? `
                                            <button type="button" class="btn btn-icon btn-sm org-account-danger" data-account-action="disable" data-account-id="${id}" title="${esc(tr('users.disable_account', 'Disable account'))}" aria-label="${esc(tr('users.disable_account', 'Disable account'))}">
                                                <span class="material-icons" aria-hidden="true">block</span>
                                            </button>
                                        ` : ''}
                                    </td>
                                </tr>`;
                        }).join('')}
                    </tbody>
                </table>
            </div>`;
    }

    async function load() {
        if (state.loading) return;
        state.loading = true;
        try {
            const payload = await api('GET', '');
            state.company = payload.company || null;
            state.accounts = Array.isArray(payload.accounts) ? payload.accounts : [];
            state.loaded = true;
            renderSeats();
            renderAccounts();
        } catch (err) {
            const container = document.getElementById('company-accounts-table');
            if (container) {
                container.innerHTML = `<p class="form-error org-accounts-empty" role="alert">${esc(err.message || tr('organizations.loading_failed', 'Failed to load organization data'))}</p>`;
            }
            notify(err.message || tr('organizations.loading_failed', 'Failed to load organization data'), 'error');
        } finally {
            state.loading = false;
        }
    }

    function setFormError(id, message) {
        const el = document.getElementById(id);
        if (!el) return;
        el.textContent = message || '';
        el.hidden = !message;
    }

    function lastModalButton() {
        const buttons = document.querySelectorAll('.modal-overlay.open .modal-footer .btn');
        return buttons.length ? buttons[buttons.length - 1] : null;
    }

    function setBusy(button, busy, busyLabel) {
        if (!button) return;
        if (busy) {
            button.dataset.originalHtml = button.innerHTML;
            button.disabled = true;
            button.setAttribute('aria-busy', 'true');
            if (busyLabel) button.textContent = busyLabel;
        } else {
            button.disabled = false;
            button.removeAttribute('aria-busy');
            if (button.dataset.originalHtml) {
                button.innerHTML = button.dataset.originalHtml;
                delete button.dataset.originalHtml;
            }
        }
    }

    function accountById(id) {
        return state.accounts.find((account) => String(account.user_id) === String(id));
    }

    function openCreateModal() {
        if (!canCreate) return;
        let submitting = false;
        Modal.show({
            title: tr('users.company_account_create', 'Create company account'),
            size: 'medium',
            content: `
                <form id="org-account-create-form" novalidate>
                    <div class="form-group">
                        <label class="form-label" for="org-account-first">${esc(tr('users.first_name', 'First name'))}</label>
                        <input id="org-account-first" class="form-input" maxlength="100" autocomplete="off" required>
                    </div>
                    <div class="form-group">
                        <label class="form-label" for="org-account-last">${esc(tr('users.last_name', 'Last name'))}</label>
                        <input id="org-account-last" class="form-input" maxlength="100" autocomplete="off" required>
                    </div>
                    <div class="form-group">
                        <label class="form-label" for="org-account-email">${esc(tr('users.email', 'Email'))}</label>
                        <input id="org-account-email" type="email" class="form-input" maxlength="254" autocomplete="off" required>
                    </div>
                    <div class="form-group">
                        <label class="form-label" for="org-account-username">${esc(tr('users.username', 'Username'))}</label>
                        <input id="org-account-username" class="form-input" maxlength="128" autocomplete="off">
                        <span class="form-hint">${esc(tr('organizations.accounts_username_hint', 'Leave empty to use the email address.'))}</span>
                    </div>
                    <div class="form-group">
                        <label class="form-label" for="org-account-password">${esc(tr('users.initial_password', 'Initial password'))}</label>
                        <div class="org-account-password-row">
                            <input id="org-account-password" type="password" class="form-input" minlength="8" maxlength="200" autocomplete="new-password" required>
                            <button type="button" class="btn btn-secondary btn-sm" id="org-account-generate">${esc(tr('users.generate_password', 'Generate password'))}</button>
                        </div>
                    </div>
                    <div class="form-group">
                        <label class="form-label" for="org-account-role">${esc(tr('users.role', 'Role'))}</label>
                        <select id="org-account-role" class="form-select">
                            <option value="user">${esc(tr('organizations.accounts_role_user', 'User'))}</option>
                            <option value="manager">${esc(tr('users.company_manager', 'Company manager'))}</option>
                        </select>
                    </div>
                    ${isAdmin ? `
                    <div class="form-group">
                        <label class="form-check">
                            <input type="checkbox" id="org-account-override">
                            <span>${esc(tr('users.allow_over_limit', 'Allow exceeding account seats (audited)'))}</span>
                        </label>
                    </div>` : ''}
                    <p class="form-error" id="org-account-create-error" role="alert" hidden></p>
                </form>
            `,
            buttons: [
                { label: tr('common.cancel', 'Cancel'), class: 'btn-secondary', onClick: () => Modal.close() },
                { label: tr('users.company_account_create', 'Create company account'), class: 'btn-primary', icon: 'person_add', onClick: () => submitCreate() },
            ],
            onOpen: () => {
                const password = document.getElementById('org-account-password');
                document.getElementById('org-account-generate')?.addEventListener('click', () => {
                    if (!password) return;
                    password.value = generatePassword();
                    password.type = 'text';
                });
                document.getElementById('org-account-create-form')?.addEventListener('submit', (event) => {
                    event.preventDefault();
                    submitCreate();
                });
                document.getElementById('org-account-first')?.focus();
            },
        });

        async function submitCreate() {
            if (submitting) return;
            const first = document.getElementById('org-account-first')?.value.trim() || '';
            const last = document.getElementById('org-account-last')?.value.trim() || '';
            const email = document.getElementById('org-account-email')?.value.trim() || '';
            const username = document.getElementById('org-account-username')?.value.trim() || '';
            const password = document.getElementById('org-account-password')?.value || '';
            const companyRole = document.getElementById('org-account-role')?.value || 'user';
            const override = isAdmin && !!document.getElementById('org-account-override')?.checked;
            if (!first || !last || !email || !password) {
                setFormError('org-account-create-error', tr('organizations.accounts_fill_required', 'Fill in first name, last name, email and password.'));
                return;
            }
            if (password.length < 8) {
                setFormError('org-account-create-error', tr('organizations.accounts_password_short', 'Password must be at least 8 characters.'));
                return;
            }
            submitting = true;
            setFormError('org-account-create-error', '');
            const btn = lastModalButton();
            setBusy(btn, true);
            try {
                await api('POST', '', {
                    first_name: first,
                    last_name: last,
                    email,
                    username,
                    password,
                    company_role: companyRole,
                    must_change_password: true,
                    allow_over_limit: override,
                });
                Modal.close();
                notify(tr('organizations.accounts_created', 'Account created'), 'success');
                await load();
            } catch (err) {
                setBusy(btn, false);
                setFormError('org-account-create-error', err.message || tr('organizations.loading_failed', 'Failed to load organization data'));
                notify(err.message, 'error');
            } finally {
                submitting = false;
            }
        }
    }

    function openEditModal(account) {
        if (!canEdit || !account) return;
        let submitting = false;
        Modal.show({
            title: tr('organizations.accounts_edit_title', 'Edit account'),
            size: 'medium',
            content: `
                <form id="org-account-edit-form" novalidate>
                    <p class="form-hint org-account-edit-username">${esc(account.username)}</p>
                    <div class="form-group">
                        <label class="form-label" for="org-account-edit-first">${esc(tr('users.first_name', 'First name'))}</label>
                        <input id="org-account-edit-first" class="form-input" maxlength="100" value="${esc(account.first_name || '')}" required>
                    </div>
                    <div class="form-group">
                        <label class="form-label" for="org-account-edit-last">${esc(tr('users.last_name', 'Last name'))}</label>
                        <input id="org-account-edit-last" class="form-input" maxlength="100" value="${esc(account.last_name || '')}" required>
                    </div>
                    <div class="form-group">
                        <label class="form-label" for="org-account-edit-email">${esc(tr('users.email', 'Email'))}</label>
                        <input id="org-account-edit-email" type="email" class="form-input" maxlength="254" value="${esc(account.email || '')}" required>
                    </div>
                    <div class="form-group">
                        <label class="form-label" for="org-account-edit-role">${esc(tr('users.role', 'Role'))}</label>
                        <select id="org-account-edit-role" class="form-select">
                            <option value="user" ${account.company_role !== 'manager' ? 'selected' : ''}>${esc(tr('organizations.accounts_role_user', 'User'))}</option>
                            <option value="manager" ${account.company_role === 'manager' ? 'selected' : ''}>${esc(tr('users.company_manager', 'Company manager'))}</option>
                        </select>
                    </div>
                    <p class="form-error" id="org-account-edit-error" role="alert" hidden></p>
                </form>
            `,
            buttons: [
                { label: tr('common.cancel', 'Cancel'), class: 'btn-secondary', onClick: () => Modal.close() },
                { label: tr('common.save', 'Save'), class: 'btn-primary', icon: 'save', onClick: () => submitEdit() },
            ],
            onOpen: () => {
                document.getElementById('org-account-edit-form')?.addEventListener('submit', (event) => {
                    event.preventDefault();
                    submitEdit();
                });
                document.getElementById('org-account-edit-first')?.focus();
            },
        });

        async function submitEdit() {
            if (submitting) return;
            const first = document.getElementById('org-account-edit-first')?.value.trim() || '';
            const last = document.getElementById('org-account-edit-last')?.value.trim() || '';
            const email = document.getElementById('org-account-edit-email')?.value.trim() || '';
            const role = document.getElementById('org-account-edit-role')?.value || 'user';
            if (!first || !last || !email) {
                setFormError('org-account-edit-error', tr('organizations.accounts_fill_required_edit', 'Fill in first name, last name and email.'));
                return;
            }
            submitting = true;
            const btn = lastModalButton();
            setBusy(btn, true);
            try {
                await api('PUT', `/${encodeURIComponent(account.user_id)}`, {
                    first_name: first,
                    last_name: last,
                    email,
                    company_role: role,
                });
                Modal.close();
                notify(tr('organizations.accounts_updated', 'Account updated'), 'success');
                await load();
            } catch (err) {
                setBusy(btn, false);
                setFormError('org-account-edit-error', err.message || 'Request failed');
                notify(err.message, 'error');
            } finally {
                submitting = false;
            }
        }
    }

    function openResetModal(account) {
        if (!canEdit || !account) return;
        let submitting = false;
        Modal.show({
            title: tr('organizations.accounts_reset_title', 'Reset password'),
            size: 'small',
            content: `
                <form id="org-account-reset-form" novalidate>
                    <p class="form-hint org-account-edit-username">${esc(account.username)}</p>
                    <div class="form-group">
                        <label class="form-label" for="org-account-reset-password">${esc(tr('organizations.accounts_new_password', 'New initial password'))}</label>
                        <input id="org-account-reset-password" type="password" class="form-input" minlength="8" maxlength="200" autocomplete="new-password" required>
                    </div>
                    <button type="button" class="btn btn-secondary btn-sm" id="org-account-reset-generate">${esc(tr('users.generate_password', 'Generate password'))}</button>
                    <p class="form-error" id="org-account-reset-error" role="alert" hidden></p>
                </form>
            `,
            buttons: [
                { label: tr('common.cancel', 'Cancel'), class: 'btn-secondary', onClick: () => Modal.close() },
                { label: tr('users.reset_password', 'Reset password'), class: 'btn-primary', icon: 'key', onClick: () => submitReset() },
            ],
            onOpen: () => {
                const input = document.getElementById('org-account-reset-password');
                document.getElementById('org-account-reset-generate')?.addEventListener('click', () => {
                    if (!input) return;
                    input.value = generatePassword();
                    input.type = 'text';
                });
                document.getElementById('org-account-reset-form')?.addEventListener('submit', (event) => {
                    event.preventDefault();
                    submitReset();
                });
                input?.focus();
            },
        });

        async function submitReset() {
            if (submitting) return;
            const password = document.getElementById('org-account-reset-password')?.value || '';
            if (password.length < 8) {
                setFormError('org-account-reset-error', tr('organizations.accounts_password_short', 'Password must be at least 8 characters.'));
                return;
            }
            submitting = true;
            const btn = lastModalButton();
            setBusy(btn, true);
            try {
                await api('POST', `/${encodeURIComponent(account.user_id)}/reset-password`, { password });
                Modal.close();
                notify(tr('organizations.accounts_password_reset', 'Password reset'), 'success');
            } catch (err) {
                setBusy(btn, false);
                setFormError('org-account-reset-error', err.message || 'Request failed');
                notify(err.message, 'error');
            } finally {
                submitting = false;
            }
        }
    }

    async function disableAccount(account) {
        if (!canDelete || !account) return;
        const confirmed = await Modal.confirm({
            title: tr('users.disable_account', 'Disable account'),
            message: format(tr('organizations.accounts_disable_confirm', 'Disable account {username}?'), { username: account.username }),
            danger: true,
            confirmIcon: 'block',
        });
        if (!confirmed) return;
        try {
            await api('POST', `/${encodeURIComponent(account.user_id)}/disable`, {});
            notify(tr('organizations.accounts_disabled', 'Account disabled'), 'success');
            await load();
        } catch (err) {
            notify(err.message, 'error');
        }
    }

    function openImportModal() {
        if (!canCreate) return;
        let submitting = false;
        Modal.show({
            title: tr('organizations.accounts_import_title', 'Import company accounts'),
            size: 'large',
            content: `
                <form id="org-account-import-form" novalidate>
                    <p class="form-hint">${esc(tr('organizations.accounts_import_hint', 'Upload a CSV or XLSX file. Required columns: first_name, last_name, email, password. Optional: username, company_role (user or manager).'))}</p>
                    <div class="form-group">
                        <label class="form-label" for="org-import-file">${esc(tr('organizations.accounts_import_choose', 'Choose file'))}</label>
                        <input id="org-import-file" type="file" class="form-input"
                               accept=".csv,.tsv,.txt,.xlsx,.xlsm,text/csv,application/vnd.openxmlformats-officedocument.spreadsheetml.sheet">
                        <span class="form-hint">${esc(tr('organizations.accounts_import_file_hint', 'CSV or Excel (.xlsx), up to 500 rows.'))}</span>
                        <div>
                            <button type="button" class="btn btn-secondary btn-sm" id="org-import-template">
                                <span class="material-icons" aria-hidden="true">download</span>
                                ${esc(tr('organizations.accounts_import_template', 'Download CSV template'))}
                            </button>
                        </div>
                    </div>
                    ${isAdmin ? `
                    <div class="form-group">
                        <label class="form-check">
                            <input type="checkbox" id="org-import-override">
                            <span>${esc(tr('users.allow_over_limit', 'Allow exceeding account seats (audited)'))}</span>
                        </label>
                    </div>` : ''}
                    <p class="form-error" id="org-account-import-error" role="alert" hidden></p>
                    <div id="org-account-import-result" class="org-import-result" hidden></div>
                </form>
            `,
            buttons: [
                { label: tr('common.close', 'Close'), class: 'btn-secondary', onClick: () => Modal.close() },
                { label: tr('organizations.accounts_import_run', 'Import accounts'), class: 'btn-primary', icon: 'upload', onClick: () => submitImport() },
            ],
            onOpen: () => {
                document.getElementById('org-import-template')?.addEventListener('click', downloadImportTemplate);
                document.getElementById('org-account-import-form')?.addEventListener('submit', (event) => {
                    event.preventDefault();
                    submitImport();
                });
            },
        });

        function downloadImportTemplate() {
            const csv = '\uFEFFfirst_name,last_name,email,username,password,company_role\r\n';
            const blob = new Blob([csv], { type: 'text/csv;charset=utf-8' });
            const url = URL.createObjectURL(blob);
            const link = document.createElement('a');
            link.href = url;
            link.download = 'company-accounts-template.csv';
            document.body.appendChild(link);
            link.click();
            link.remove();
            setTimeout(() => URL.revokeObjectURL(url), 1000);
        }

        function renderImportResult(payload) {
            const container = document.getElementById('org-account-import-result');
            if (!container) return;
            const summary = format(
                tr('organizations.accounts_import_result', 'Imported: {created}, skipped: {skipped}, errors: {failed}'),
                { created: payload.created || 0, skipped: payload.skipped || 0, failed: payload.failed || 0 }
            );
            const rows = Array.isArray(payload.rows) ? payload.rows : [];
            const statusLabel = (status) => {
                if (status === 'created') return tr('organizations.accounts_import_status_created', 'Created');
                if (status === 'skipped') return tr('organizations.accounts_import_status_skipped', 'Skipped');
                return tr('organizations.accounts_import_status_failed', 'Error');
            };
            container.innerHTML = `
                <p class="org-import-summary">${esc(summary)}</p>
                ${rows.length ? `
                <div class="table-wrap">
                    <table class="data-table org-import-table">
                        <thead>
                            <tr>
                                <th>${esc(tr('organizations.accounts_import_row_header', 'Row'))}</th>
                                <th>${esc(tr('users.username', 'Username'))}</th>
                                <th>${esc(tr('users.email', 'Email'))}</th>
                                <th>${esc(tr('organizations.accounts_import_status_header', 'Status'))}</th>
                                <th>${esc(tr('organizations.accounts_import_message_header', 'Details'))}</th>
                            </tr>
                        </thead>
                        <tbody>
                            ${rows.map((entry) => `
                                <tr>
                                    <td>${esc(format(tr('organizations.accounts_import_row', 'Row {row}'), { row: entry.row }))}</td>
                                    <td>${esc(entry.username || '—')}</td>
                                    <td>${esc(entry.email || '—')}</td>
                                    <td><span class="org-import-status is-${esc(entry.status || 'failed')}">${esc(statusLabel(entry.status))}</span></td>
                                    <td>${esc(entry.message || '—')}</td>
                                </tr>`).join('')}
                        </tbody>
                    </table>
                </div>` : ''}
            `;
            container.hidden = false;
        }

        async function submitImport() {
            if (submitting) return;
            const input = document.getElementById('org-import-file');
            const file = input && input.files && input.files[0];
            if (!file) {
                setFormError('org-account-import-error', tr('organizations.accounts_import_no_file', 'Choose a CSV or XLSX file first.'));
                return;
            }
            const formData = new FormData();
            formData.append('file', file);
            const override = isAdmin && !!document.getElementById('org-import-override')?.checked;
            if (override) formData.append('allow_over_limit', 'true');
            submitting = true;
            setFormError('org-account-import-error', '');
            const btn = lastModalButton();
            setBusy(btn, true);
            try {
                const payload = await requestJson('POST', `${API}/import`, undefined, { formData });
                renderImportResult(payload);
                const summary = format(
                    tr('organizations.accounts_import_result', 'Imported: {created}, skipped: {skipped}, errors: {failed}'),
                    { created: payload.created || 0, skipped: payload.skipped || 0, failed: payload.failed || 0 }
                );
                notify(summary, payload.failed ? 'warning' : 'success');
                await load();
            } catch (err) {
                setFormError('org-account-import-error', err.message || tr('organizations.loading_failed', 'Failed to load organization data'));
                notify(err.message, 'error');
            } finally {
                submitting = false;
                setBusy(btn, false);
            }
        }
    }

    function openSeatLimitModal() {
        if (!isAdmin || !state.company) return;
        let submitting = false;
        Modal.show({
            title: tr('organizations.accounts_seat_limit_title', 'Account seat limit'),
            size: 'small',
            content: `
                <form id="org-account-seats-form" novalidate>
                    <div class="form-group">
                        <label class="form-label" for="org-account-seat-limit">${esc(tr('users.account_seats', 'Account seats'))}</label>
                        <input id="org-account-seat-limit" type="number" min="0" max="1000000" class="form-input" value="${esc(state.company.account_seat_limit || 0)}" required>
                        <span class="form-hint">${esc(tr('organizations.accounts_seat_limit_hint', 'Use 0 for no account seat limit.'))}</span>
                    </div>
                    <p class="form-error" id="org-account-seats-error" role="alert" hidden></p>
                </form>
            `,
            buttons: [
                { label: tr('common.cancel', 'Cancel'), class: 'btn-secondary', onClick: () => Modal.close() },
                { label: tr('common.save', 'Save'), class: 'btn-primary', icon: 'save', onClick: () => submitSeats() },
            ],
            onOpen: () => {
                document.getElementById('org-account-seats-form')?.addEventListener('submit', (event) => {
                    event.preventDefault();
                    submitSeats();
                });
                document.getElementById('org-account-seat-limit')?.focus();
            },
        });

        async function submitSeats() {
            if (submitting) return;
            const raw = document.getElementById('org-account-seat-limit')?.value;
            const limit = Number(raw);
            if (!Number.isInteger(limit) || limit < 0 || limit > 1000000) {
                setFormError('org-account-seats-error', tr('organizations.accounts_seat_limit_invalid', 'Enter a number between 0 and 1000000.'));
                return;
            }
            submitting = true;
            const btn = lastModalButton();
            setBusy(btn, true);
            try {
                await requestJson('PUT', `/api/panel/company-groups/${encodeURIComponent(state.company.guid)}`, { account_seat_limit: limit });
                Modal.close();
                notify(tr('organizations.accounts_seat_limit_saved', 'Seat limit saved'), 'success');
                await load();
            } catch (err) {
                setBusy(btn, false);
                setFormError('org-account-seats-error', err.message || 'Request failed');
                notify(err.message, 'error');
            } finally {
                submitting = false;
            }
        }
    }

    function bindEvents() {
        const createBtn = document.getElementById('create-company-account-btn');
        if (createBtn) {
            createBtn.hidden = !canCreate;
            createBtn.addEventListener('click', openCreateModal);
        }
        const importBtn = document.getElementById('import-company-accounts-btn');
        if (importBtn) {
            importBtn.hidden = !canCreate;
            importBtn.addEventListener('click', openImportModal);
        }
        document.getElementById('edit-company-seats-btn')?.addEventListener('click', openSeatLimitModal);
        document.getElementById('company-accounts-table')?.addEventListener('click', (event) => {
            const button = event.target.closest('[data-account-action]');
            if (!button) return;
            const account = accountById(button.dataset.accountId);
            if (!account) return;
            if (button.dataset.accountAction === 'edit') openEditModal(account);
            else if (button.dataset.accountAction === 'reset') openResetModal(account);
            else if (button.dataset.accountAction === 'disable') disableAccount(account);
        });
        document.querySelector('.org-tab[data-tab="company-accounts"]')?.addEventListener('click', () => {
            load();
        });
    }

    bindEvents();
    if (state.loaded === false) load();
})();
