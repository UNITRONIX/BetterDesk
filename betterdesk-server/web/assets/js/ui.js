/* BetterDesk Go console — shared interaction primitives.
 *
 * One implementation of the toast, modal and context-menu patterns the panel
 * pages share. The Node console grew a copy of each inside devices.js and
 * users.js; the Go console keeps a single module instead of a third copy.
 *
 * Public API:
 *   UI.toast.success(title, message) / .error / .warning / .info
 *   UI.modal.open({title, body, actions}) -> handle {close, root}
 *   UI.modal.confirm({title, message, confirmLabel, danger}) -> Promise<bool>
 *   UI.modal.prompt({title, label, value, inputType}) -> Promise<string|null>
 *   UI.contextMenu.open(event, items) / .close()
 *   UI.escapeHtml(value)
 */
(function () {
    'use strict';

    var ICONS = { success: 'check_circle', error: 'error', warning: 'warning', info: 'info' };
    var MAX_TOASTS = 5;

    function escapeHtml (value) {
        var div = document.createElement('div');
        div.textContent = value == null ? '' : String(value);
        return div.innerHTML;
    }

    function t (key, fallback) {
        if (typeof window._ === 'function') {
            var translated = window._(key);
            if (translated && translated !== key) return translated;
        }
        return fallback;
    }

    /* Toast ------------------------------------------------------------- */

    function toastContainer () {
        var el = document.getElementById('toast-container');
        if (!el) {
            el = document.createElement('div');
            el.id = 'toast-container';
            el.className = 'toast-container';
            document.body.appendChild(el);
        }
        return el;
    }

    function dismissToast (toast) {
        if (!toast || toast._dismissed) return;
        toast._dismissed = true;
        clearTimeout(toast._dismissTimer);
        toast.classList.add('toast-leaving');
        setTimeout(function () { toast.remove(); }, 300);
    }

    function showToast (type, title, message, duration) {
        var container = toastContainer();
        duration = typeof duration === 'number' ? duration : 5000;

        while (container.children.length >= MAX_TOASTS) {
            container.removeChild(container.firstChild);
        }

        var toast = document.createElement('div');
        toast.className = 'toast toast-' + type;
        toast.setAttribute('role', type === 'error' ? 'alert' : 'status');

        var icon = document.createElement('span');
        icon.className = 'material-icons toast-icon';
        icon.setAttribute('aria-hidden', 'true');
        icon.textContent = ICONS[type] || ICONS.info;

        var body = document.createElement('div');
        body.className = 'toast-body';
        var titleEl = document.createElement('div');
        titleEl.className = 'toast-title';
        titleEl.textContent = title || '';
        body.appendChild(titleEl);
        if (message) {
            var messageEl = document.createElement('div');
            messageEl.className = 'toast-message';
            messageEl.textContent = message;
            body.appendChild(messageEl);
        }

        var close = document.createElement('button');
        close.type = 'button';
        close.className = 'toast-close';
        close.setAttribute('aria-label', t('common.close', 'Close'));
        close.textContent = '\u00d7';
        close.addEventListener('click', function () { dismissToast(toast); });

        toast.appendChild(icon);
        toast.appendChild(body);
        toast.appendChild(close);

        if (duration > 0) {
            var progress = document.createElement('div');
            progress.className = 'toast-progress';
            progress.style.setProperty('--toast-duration', duration + 'ms');
            toast.appendChild(progress);
            toast._dismissTimer = setTimeout(function () { dismissToast(toast); }, duration);
        }

        toast.addEventListener('mouseenter', function () {
            clearTimeout(toast._dismissTimer);
            var progress = toast.querySelector('.toast-progress');
            if (progress) progress.style.animationPlayState = 'paused';
        });
        toast.addEventListener('mouseleave', function () {
            if (duration <= 0) return;
            var progress = toast.querySelector('.toast-progress');
            if (progress) progress.style.animationPlayState = 'running';
            toast._dismissTimer = setTimeout(function () { dismissToast(toast); }, 2000);
        });

        container.appendChild(toast);
        return toast;
    }

    /* Modal ------------------------------------------------------------- */

    var openModals = [];

    function modalContainer () {
        var el = document.getElementById('modal-container');
        if (!el) {
            el = document.createElement('div');
            el.id = 'modal-container';
            document.body.appendChild(el);
        }
        return el;
    }

    function closeTopModal () {
        var top = openModals[openModals.length - 1];
        if (top) top.close();
    }

    function openModal (options) {
        options = options || {};
        var overlay = document.createElement('div');
        overlay.className = 'modal-overlay ui-modal-overlay open';

        var dialog = document.createElement('div');
        dialog.className = 'modal ui-modal';
        dialog.setAttribute('role', 'dialog');
        dialog.setAttribute('aria-modal', 'true');

        var header = document.createElement('div');
        header.className = 'modal-header';
        var title = document.createElement('h2');
        title.className = 'modal-title';
        title.textContent = options.title || '';
        var closeBtn = document.createElement('button');
        closeBtn.type = 'button';
        closeBtn.className = 'modal-close';
        closeBtn.setAttribute('aria-label', t('common.close', 'Close'));
        closeBtn.innerHTML = '<span class="material-icons">close</span>';
        header.appendChild(title);
        header.appendChild(closeBtn);

        var body = document.createElement('div');
        body.className = 'modal-body';
        if (typeof options.body === 'string') {
            body.innerHTML = options.body;
        } else if (options.body) {
            body.appendChild(options.body);
        }

        dialog.appendChild(header);
        dialog.appendChild(body);

        var handle = {
            root: dialog,
            body: body,
            close: function () {
                var index = openModals.indexOf(handle);
                if (index >= 0) openModals.splice(index, 1);
                overlay.remove();
                if (options.onClose) options.onClose();
            }
        };

        if (options.actions && options.actions.length) {
            var footer = document.createElement('div');
            footer.className = 'modal-footer';
            options.actions.forEach(function (action) {
                var button = document.createElement('button');
                button.type = 'button';
                button.className = 'btn ' + (action.className || 'btn-secondary');
                button.textContent = action.label;
                button.addEventListener('click', function () {
                    if (action.onClick) action.onClick(handle);
                    if (action.close !== false) handle.close();
                });
                footer.appendChild(button);
            });
            dialog.appendChild(footer);
        }

        closeBtn.addEventListener('click', function () { handle.close(); });
        overlay.addEventListener('mousedown', function (event) {
            if (event.target === overlay) handle.close();
        });

        overlay.appendChild(dialog);
        modalContainer().appendChild(overlay);
        openModals.push(handle);

        var focusTarget = dialog.querySelector('input, select, textarea, .btn-primary, .btn-danger');
        if (focusTarget) focusTarget.focus();

        return handle;
    }

    function confirmDialog (options) {
        options = options || {};
        return new Promise(function (resolve) {
            var settled = false;
            var handle = openModal({
                title: options.title || t('common.confirm', 'Confirm'),
                body: '<p class="modal-text">' + escapeHtml(options.message || '') + '</p>',
                onClose: function () { if (!settled) { settled = true; resolve(false); } },
                actions: [
                    {
                        label: options.cancelLabel || t('common.cancel', 'Cancel'),
                        className: 'btn-secondary',
                        onClick: function () { settled = true; resolve(false); }
                    },
                    {
                        label: options.confirmLabel || t('common.confirm', 'Confirm'),
                        className: options.danger ? 'btn-danger' : 'btn-primary',
                        onClick: function () { settled = true; resolve(true); }
                    }
                ]
            });
            return handle;
        });
    }

    function promptDialog (options) {
        options = options || {};
        return new Promise(function (resolve) {
            var settled = false;
            var wrapper = document.createElement('div');
            wrapper.className = 'form-group';
            var label = document.createElement('label');
            label.className = 'form-label';
            label.textContent = options.label || '';
            var input = document.createElement('input');
            input.className = 'form-input';
            input.type = options.inputType || 'text';
            input.value = options.value == null ? '' : String(options.value);
            if (options.placeholder) input.placeholder = options.placeholder;
            wrapper.appendChild(label);
            wrapper.appendChild(input);

            openModal({
                title: options.title || '',
                body: wrapper,
                onClose: function () { if (!settled) { settled = true; resolve(null); } },
                actions: [
                    {
                        label: options.cancelLabel || t('common.cancel', 'Cancel'),
                        className: 'btn-secondary',
                        onClick: function () { settled = true; resolve(null); }
                    },
                    {
                        label: options.confirmLabel || t('common.save', 'Save'),
                        className: 'btn-primary',
                        onClick: function () { settled = true; resolve(input.value); }
                    }
                ]
            });
            input.addEventListener('keydown', function (event) {
                if (event.key === 'Enter') {
                    event.preventDefault();
                    settled = true;
                    resolve(input.value);
                    closeTopModal();
                }
            });
        });
    }

    /* Context menu ------------------------------------------------------ */

    var contextMenuEl = null;

    function closeContextMenu () {
        if (contextMenuEl) {
            contextMenuEl.remove();
            contextMenuEl = null;
        }
    }

    function openContextMenu (event, items) {
        closeContextMenu();
        if (!items || !items.length) return;

        var menu = document.createElement('div');
        menu.className = 'ui-context-menu';
        menu.setAttribute('role', 'menu');

        items.forEach(function (item) {
            if (item.separator) {
                var divider = document.createElement('div');
                divider.className = 'ui-context-separator';
                menu.appendChild(divider);
                return;
            }
            var button = document.createElement('button');
            button.type = 'button';
            button.className = 'ui-context-item' + (item.danger ? ' is-danger' : '');
            button.setAttribute('role', 'menuitem');
            if (item.disabled) button.disabled = true;
            if (item.icon) {
                var icon = document.createElement('span');
                icon.className = 'material-icons';
                icon.setAttribute('aria-hidden', 'true');
                icon.textContent = item.icon;
                button.appendChild(icon);
            }
            var label = document.createElement('span');
            label.textContent = item.label;
            button.appendChild(label);
            button.addEventListener('click', function () {
                closeContextMenu();
                if (!item.disabled && item.onSelect) item.onSelect();
            });
            menu.appendChild(button);
        });

        document.body.appendChild(menu);
        contextMenuEl = menu;

        // Keep the menu inside the viewport.
        var rect = menu.getBoundingClientRect();
        var left = event.clientX;
        var top = event.clientY;
        if (left + rect.width > window.innerWidth - 8) left = window.innerWidth - rect.width - 8;
        if (top + rect.height > window.innerHeight - 8) top = window.innerHeight - rect.height - 8;
        menu.style.left = Math.max(8, left) + 'px';
        menu.style.top = Math.max(8, top) + 'px';

        return menu;
    }

    document.addEventListener('click', function (event) {
        if (contextMenuEl && !contextMenuEl.contains(event.target)) closeContextMenu();
    });
    document.addEventListener('keydown', function (event) {
        if (event.key === 'Escape') {
            closeContextMenu();
            closeTopModal();
        }
    });
    window.addEventListener('resize', closeContextMenu);
    window.addEventListener('scroll', closeContextMenu, true);

    window.UI = {
        escapeHtml: escapeHtml,
        toast: {
            show: showToast,
            success: function (title, message, duration) { return showToast('success', title, message, duration); },
            error: function (title, message, duration) { return showToast('error', title, message, duration || 8000); },
            warning: function (title, message, duration) { return showToast('warning', title, message, duration || 6000); },
            info: function (title, message, duration) { return showToast('info', title, message, duration); }
        },
        modal: {
            open: openModal,
            confirm: confirmDialog,
            prompt: promptDialog,
            closeTop: closeTopModal
        },
        contextMenu: {
            open: openContextMenu,
            close: closeContextMenu
        }
    };
})();
