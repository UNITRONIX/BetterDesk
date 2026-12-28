/**
 * Compatibility shim. The canonical implementation lives in notifications.js;
 * this file only keeps old pages that load toast.js explicitly working when
 * notifications.js is loaded later (or not at all).
 */
(function () {
    'use strict';

    function call(type, title, message, duration) {
        const N = window.Notifications;
        if (!N || typeof N.show !== 'function') return null;
        return N.show({
            type,
            title: title != null ? title : '',
            message: message != null ? message : '',
            duration,
        });
    }

    window.Toast = {
        show: (type, title, message, duration) => call(type, title, message, duration),
        success: (title, message, duration) => call('success', title, message, duration),
        error: (title, message, duration) => call('error', title, message, duration),
        warning: (title, message, duration) => call('warning', title, message, duration),
        info: (title, message, duration) => call('info', title, message, duration),
        dismiss: (id) => window.Notifications && window.Notifications.dismiss(id),
        dismissAll: () => window.Notifications && window.Notifications.dismissAll(),
    };
})();
