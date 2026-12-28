/**
 * BetterDesk Console — wizard shell for simple configurators and advanced wizards.
 * Controls inside steps use console-kit.css classes only.
 */
(function () {
    'use strict';

    function t(key, fallback) {
        const fn = window._;
        if (typeof fn === 'function') {
            const value = fn(key);
            if (value && value !== key) return value;
        }
        return fallback || key;
    }

    function esc(value) {
        return String(value == null ? '' : value)
            .replace(/&/g, '&amp;')
            .replace(/</g, '&lt;')
            .replace(/>/g, '&gt;')
            .replace(/"/g, '&quot;')
            .replace(/'/g, '&#39;');
    }

    function fieldValue(host, name, fallback) {
        const checked = host.querySelector(`input[name="${name}"]:checked`);
        if (checked) return checked.value;
        const el = host.querySelector(`[name="${name}"]`);
        if (!el) return fallback;
        if (el.type === 'checkbox') return !!el.checked;
        return el.value;
    }

    function Wizard(container, config) {
        this.container = container;
        this.config = config || {};
        this.steps = Array.isArray(this.config.steps) ? this.config.steps : [];
        this.state = Object.assign({}, this.config.initialState || {});
        this.stepIndex = 0;
        this.finished = false;
        this.busy = false;
        this.result = null;
        this.render();
    }

    Wizard.prototype.escape = esc;

    Wizard.prototype.state = null;

    Wizard.prototype.render = function () {
        const c = this.config;
        if (this.finished) return this.renderDone();
        const step = this.steps[this.stepIndex];
        const summary = typeof c.summary === 'function' ? (c.summary(this.state, this.stepIndex) || []) : [];
        const isLast = this.stepIndex === this.steps.length - 1;
        const nextLabel = step.nextLabel || (isLast
            ? (c.applyLabel || t('wizard.apply', 'Apply settings'))
            : t('wizard.next', 'Next'));
        const backLabel = t('wizard.back', 'Back');
        const cancelLabel = t('wizard.cancel', 'Cancel');
        const stepTitle = typeof step.title === 'function' ? step.title(this.state) : step.title;

        this.container.innerHTML = `
            <div class="wizard">
                <div class="wizard-main wizard-content">
                    <ol class="wizard-steps" aria-label="${esc(t('wizard.progress', 'Progress'))}">
                        ${this.steps.map((s, i) => {
                            const title = typeof s.title === 'function' ? s.title(this.state) : s.title;
                            const cls = i === this.stepIndex ? 'is-active' : (i < this.stepIndex ? 'is-done' : '');
                            const current = i === this.stepIndex ? ' aria-current="step"' : '';
                            return `<li class="wizard-step ${cls}"${current}><span class="wizard-step-index">${i + 1}</span>${esc(title)}</li>`;
                        }).join('')}
                    </ol>
                    <p class="wizard-progress-text">${esc(t('wizard.step_of', 'Step {n} of {total}')
                        .replace('{n}', String(this.stepIndex + 1)).replace('{total}', String(this.steps.length)))}: ${esc(stepTitle || '')}</p>
                    <h2 class="wizard-step-title">${esc(stepTitle || '')}</h2>
                    <div class="wizard-step-body" data-wizard-step="${esc(step.id || String(this.stepIndex))}">
                        ${typeof step.render === 'function' ? step.render(this.state, this) : ''}
                    </div>
                    <p class="form-error wizard-error" role="alert" hidden></p>
                    <div class="wizard-actions">
                        <button type="button" class="btn btn-ghost" data-wizard-back ${this.stepIndex === 0 ? 'disabled' : ''}>${esc(backLabel)}</button>
                        <div class="wizard-actions-right">
                            <button type="button" class="btn btn-ghost" data-wizard-cancel>${esc(cancelLabel)}</button>
                            <button type="button" class="btn btn-primary" data-wizard-next>${esc(nextLabel)}</button>
                        </div>
                    </div>
                </div>
                <aside class="wizard-aside" aria-label="${esc(t('wizard.summary', 'Summary'))}">
                    <h3 class="wizard-aside-title">${esc(t('wizard.summary', 'Summary'))}</h3>
                    <div class="summary-list" data-wizard-summary>
                        ${summary.map((item) => `<div class="summary-list-item"><span class="summary-list-label">${esc(item.label)}</span><span class="summary-list-value">${esc(item.value)}</span></div>`).join('')}
                    </div>
                </aside>
            </div>`;

        this.bindCommon();
        const body = this.container.querySelector('.wizard-step-body');
        if (typeof step.bind === 'function') {
            step.bind(body, this, this.state);
        }
        if (typeof step.onEnter === 'function') {
            Promise.resolve(step.onEnter(body, this, this.state)).catch((err) => {
                this.showError(err && err.message ? err.message : String(err));
            });
        }
        if (typeof this.config.onRender === 'function') {
            this.config.onRender(this.container, this);
        }
        const focusTarget = this.container.querySelector('.wizard-step-title');
        if (focusTarget && typeof focusTarget.focus === 'function') {
            focusTarget.setAttribute('tabindex', '-1');
            focusTarget.focus({ preventScroll: true });
        }
    };

    Wizard.prototype.bindCommon = function () {
        this.container.querySelector('[data-wizard-back]')?.addEventListener('click', () => {
            if (this.busy || this.stepIndex === 0) return;
            const step = this.steps[this.stepIndex];
            if (typeof step.onLeave === 'function') step.onLeave(this.state, this);
            this.stepIndex -= 1;
            this.render();
        });
        this.container.querySelector('[data-wizard-next]')?.addEventListener('click', () => this.next());
        this.container.querySelector('[data-wizard-cancel]')?.addEventListener('click', () => {
            if (typeof this.config.onCancel === 'function') this.config.onCancel(this);
            else this.close();
        });
        const handleFieldEvent = (event) => {
            const target = event.target;
            const name = target && target.name;
            if (name && typeof this.config.onChange === 'function') {
                this.config.onChange(name, target, this.state, this);
            }
            // Step bind handlers run after this bubble listener, so refresh the
            // summary once they have updated the state object.
            queueMicrotask(() => {
                if (!this.finished) this.updateSummary();
            });
        };
        this.container.querySelector('.wizard-step-body')?.addEventListener('change', handleFieldEvent);
        this.container.querySelector('.wizard-step-body')?.addEventListener('input', handleFieldEvent);
    };

    Wizard.prototype.updateSummary = function () {
        const box = this.container.querySelector('[data-wizard-summary]');
        if (!box) return;
        const summary = typeof this.config.summary === 'function' ? (this.config.summary(this.state, this.stepIndex) || []) : [];
        box.innerHTML = summary.map((item) => (
            `<div class="summary-list-item"><span class="summary-list-label">${esc(item.label)}</span><span class="summary-list-value">${esc(item.value)}</span></div>`
        )).join('');
    };

    Wizard.prototype.showError = function (message) {
        const el = this.container.querySelector('.wizard-error');
        if (!el) return;
        el.textContent = message || '';
        el.hidden = !message;
    };

    Wizard.prototype.next = async function () {
        if (this.busy) return;
        const step = this.steps[this.stepIndex];
        if (!step) return;
        this.showError('');
        if (typeof step.collect === 'function') {
            step.collect(this.container.querySelector('.wizard-step-body'), this.state, this);
        }
        if (typeof step.validate === 'function') {
            const err = step.validate(this.state, this);
            if (err) { this.showError(err); return; }
        }
        if (typeof this.config.validateStep === 'function') {
            const err = this.config.validateStep(step.id || this.stepIndex, this.state, this);
            if (err) { this.showError(err); return; }
        }
        if (this.stepIndex < this.steps.length - 1) {
            if (typeof step.onLeave === 'function') step.onLeave(this.state, this);
            this.stepIndex += 1;
            this.render();
            return;
        }
        if (typeof this.config.apply !== 'function') return;
        this.busy = true;
        const btn = this.container.querySelector('[data-wizard-next]');
        if (btn) { btn.disabled = true; btn.setAttribute('aria-busy', 'true'); }
        try {
            const result = await this.config.apply(this.state, this);
            this.result = result || {};
            this.finished = true;
            if (typeof this.config.onApplied === 'function') this.config.onApplied(this.result, this.state, this);
            this.renderDone();
        } catch (err) {
            this.showError(err && err.message ? err.message : String(err));
            if (btn) { btn.disabled = false; btn.removeAttribute('aria-busy'); }
        } finally {
            this.busy = false;
        }
    };

    Wizard.prototype.renderDone = function () {
        const c = this.config;
        const result = this.result || {};
        const title = result.doneTitle || c.doneTitle || t('wizard.done_title', 'Done');
        const text = result.doneText || c.doneText || t('wizard.done_text', 'Settings applied.');
        const summary = typeof c.summary === 'function' ? (c.summary(this.state, this.steps.length) || []) : [];
        const actions = typeof c.doneActions === 'function' ? (c.doneActions(result, this.state, this) || []) : (result.actions || []);
        this.container.innerHTML = `
            <div class="wizard">
                <div class="wizard-main wizard-content wizard-done">
                    <h2 class="wizard-done-title">${esc(title)}</h2>
                    <p class="wizard-done-text">${esc(text)}</p>
                    <div class="wizard-done-body">${result.html || ''}</div>
                    <div class="summary-list">
                        ${summary.map((item) => `<div class="summary-list-item"><span class="summary-list-label">${esc(item.label)}</span><span class="summary-list-value">${esc(item.value)}</span></div>`).join('')}
                    </div>
                    <div class="wizard-done-actions">
                        ${actions.map((a, i) => a.href
                            ? `<a class="btn ${a.primary ? 'btn-primary' : 'btn-secondary'}" href="${esc(a.href)}">${esc(a.label)}</a>`
                            : `<button type="button" class="btn ${a.primary ? 'btn-primary' : 'btn-secondary'}" data-wizard-done-action="${i}">${esc(a.label)}</button>`).join('')}
                    </div>
                </div>
            </div>`;
        this.container.querySelectorAll('[data-wizard-done-action]').forEach((btn) => {
            btn.addEventListener('click', () => {
                const action = actions[Number(btn.getAttribute('data-wizard-done-action'))];
                if (action && typeof action.onClick === 'function') action.onClick(this);
                else this.close();
            });
        });
        if (typeof c.onDoneRender === 'function') c.onDoneRender(this.container, this);
    };

    Wizard.prototype.close = function () {
        if (typeof this.config.onClose === 'function') {
            this.config.onClose(this);
        } else if (this.container._wizardOverlay && this.container._wizardOverlay.parentNode) {
            this.container._wizardOverlay.parentNode.removeChild(this.container._wizardOverlay);
        }
    };

    function create(container, config) {
        return new Wizard(container, config);
    }

    function openModal(options) {
        const opts = options || {};
        const overlay = document.createElement('div');
        overlay.className = 'modal-overlay wizard-overlay open';
        overlay.setAttribute('role', 'dialog');
        overlay.setAttribute('aria-modal', 'true');
        overlay.setAttribute('aria-labelledby', 'wizard-modal-title');
        overlay.innerHTML = `
            <div class="modal wizard-modal">
                <div class="modal-header">
                    <h2 class="modal-title" id="wizard-modal-title">${esc(opts.title || '')}</h2>
                    <button type="button" class="modal-close" data-wizard-close aria-label="${esc(t('actions.close', 'Close'))}">
                        <span class="material-icons" aria-hidden="true">close</span>
                    </button>
                </div>
                <div class="modal-body"><div data-wizard-host></div></div>
            </div>`;
        document.body.appendChild(overlay);
        const host = overlay.querySelector('[data-wizard-host]');
        const close = () => {
            if (overlay.parentNode) overlay.parentNode.removeChild(overlay);
            document.removeEventListener('keydown', onKey);
        };
        const onKey = (event) => {
            if (event.key === 'Escape') close();
        };
        document.addEventListener('keydown', onKey);
        overlay.querySelector('[data-wizard-close]')?.addEventListener('click', close);
        overlay.addEventListener('mousedown', (event) => {
            if (event.target === overlay) close();
        });
        const config = Object.assign({}, opts, {
            onClose: close,
            onCancel: (w) => { close(); }
        });
        const wizard = create(host, config);
        return { overlay, host, wizard, close };
    }

    window.BetterDeskWizard = { create, openModal, esc, t };
})();
