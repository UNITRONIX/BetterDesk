/* BetterDesk Browser Support Agent — Web Push service worker */

'use strict';

self.addEventListener('install', function () {
    self.skipWaiting();
});

self.addEventListener('activate', function (event) {
    event.waitUntil(self.clients.claim());
});

self.addEventListener('push', function (event) {
    var payload = {};
    try {
        payload = event.data ? event.data.json() : {};
    } catch (_) {
        payload = { message: event.data ? event.data.text() : '' };
    }
    var message = payload.message || 'Support is requesting your screen';
    var body = message;
    if (payload.requested_by) body += ' — ' + payload.requested_by;
    var options = {
        body: body,
        icon: '/branding/favicon.svg',
        badge: '/branding/favicon.svg',
        tag: payload.request_id ? ('support-request-' + payload.request_id) : 'support-request',
        renotify: true,
        requireInteraction: true,
        data: {
            url: payload.url || '/browser-agent?pending=1',
        },
    };
    event.waitUntil(self.registration.showNotification('Support request', options));
});

self.addEventListener('notificationclick', function (event) {
    event.notification.close();
    var data = event.notification.data || {};
    var targetUrl = data.url || '/browser-agent?pending=1';
    var target;
    try {
        target = new URL(targetUrl, self.location.origin).href;
    } catch (_) {
        target = self.location.origin + '/browser-agent?pending=1';
    }
    event.waitUntil(self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then(function (clientList) {
        for (var i = 0; i < clientList.length; i++) {
            var client = clientList[i];
            if (client.url && client.url.indexOf('/browser-agent') !== -1) {
                return client.focus();
            }
        }
        if (self.clients.openWindow) return self.clients.openWindow(target);
        return null;
    }));
});
