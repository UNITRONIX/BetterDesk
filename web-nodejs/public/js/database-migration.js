(function () {
    'use strict';

    const banner = document.getElementById('sqlite-limit-banner');
    const modal = document.getElementById('sqlite-migration-modal');
    const openButton = document.getElementById('sqlite-migration-open');
    const closeButton = document.getElementById('sqlite-migration-close');
    const cancelButton = document.getElementById('sqlite-migration-cancel');
    const form = document.getElementById('sqlite-migration-form');
    const submitButton = document.getElementById('sqlite-migration-submit');
    const status = document.getElementById('sqlite-migration-status');
    if (!banner || !modal || !form) return;

    const translate = (key) => {
        const value = typeof window.t === 'function' ? window.t(key) : key;
        return value && value !== key ? value : key;
    };
    let busy = false;

    function setStatus(message, state) {
        status.textContent = message;
        status.dataset.state = state || '';
        status.hidden = !message;
    }

    function openModal() {
        modal.hidden = false;
        modal.querySelector('section[role="dialog"]')?.focus();
        form.elements.host?.focus();
    }

    function closeModal() {
        if (busy) return;
        modal.hidden = true;
        openButton?.focus();
    }

    async function loadDatabaseStatus() {
        try {
            const response = await fetch('/api/settings/database-status', {
                credentials: 'same-origin',
                cache: 'no-store',
                headers: { Accept: 'application/json' },
            });
            if (!response.ok) return;
            const result = await response.json();
            if (result.success && result.data?.migrationRequired === true) {
                banner.hidden = false;
            }
        } catch (_) {
            // The console remains usable if the Go API is still starting.
        }
    }

    openButton?.addEventListener('click', openModal);
    closeButton?.addEventListener('click', closeModal);
    cancelButton?.addEventListener('click', closeModal);
    modal.addEventListener('click', (event) => {
        if (event.target === modal) closeModal();
    });
    document.addEventListener('keydown', (event) => {
        if (event.key === 'Escape' && !modal.hidden) closeModal();
    });

    form.addEventListener('submit', async (event) => {
        event.preventDefault();
        if (busy || !form.reportValidity()) return;

        busy = true;
        submitButton.disabled = true;
        closeButton.disabled = true;
        cancelButton.disabled = true;
        setStatus(translate('database_migration.migrate_busy'), '');

        const formData = new FormData(form);
        const payload = Object.fromEntries(formData.entries());
        payload.port = Number(payload.port);
        try {
            const response = await fetch('/api/settings/database/migrate-postgres', {
                method: 'POST',
                credentials: 'same-origin',
                headers: {
                    'Content-Type': 'application/json',
                    'X-CSRF-Token': window.BetterDesk?.csrfToken || '',
                },
                body: JSON.stringify(payload),
            });
            const result = await response.json().catch(() => ({}));
            if (!response.ok || !result.success) {
                throw new Error(result.error || translate('database_migration.migrate_failed'));
            }

            setStatus(translate('database_migration.migrate_success'), 'success');
            form.reset();
            window.setTimeout(() => window.location.reload(), 3500);
        } catch (error) {
            setStatus(error.message || translate('database_migration.migrate_failed'), 'error');
            busy = false;
            submitButton.disabled = false;
            closeButton.disabled = false;
            cancelButton.disabled = false;
        }
    });

    loadDatabaseStatus();
})();
