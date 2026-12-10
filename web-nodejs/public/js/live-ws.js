/**
 * BetterDesk Console — live WebSocket channel resolver
 *
 * Device status and panel events are served by the Go server. A browser reaches
 * them one of two ways:
 *
 *   proxy  — /ws/device-status on this console, which relays from Go.
 *            The default; works in every deployment, including split hosts
 *            where the API port is bound to loopback.
 *   direct — wss://<go-origin>/ws/device-status?ticket=...
 *            One hop instead of two. Selected only when the operator declares a
 *            browser-reachable API origin (BETTERDESK_LIVE_WS_URL) and sets
 *            LIVE_WS_MODE=direct (or auto).
 *
 * Either way the caller gets the same message stream on the same socket, so
 * page code does not branch on the mode.
 */

(function () {
    'use strict';

    const CONFIG_PATH = '/api/betterdesk/live-ws';

    /**
     * Ask the console which target to use for a channel.
     * Resolves to { mode, url, ticket, expiresAt } and never rejects: a failed
     * probe must leave the page on the proxied path, not break it.
     */
    async function resolve(channel) {
        const fallback = {
            mode: 'proxy',
            url: `${location.protocol === 'https:' ? 'wss:' : 'ws:'}//${location.host}` +
                (channel === 'panel-events' ? '/ws/panel-events' : '/ws/device-status'),
            ticket: '',
            expiresAt: '',
        };
        try {
            const response = await fetch(`${CONFIG_PATH}?channel=${encodeURIComponent(channel)}`, {
                headers: { Accept: 'application/json' },
                credentials: 'same-origin',
            });
            if (!response.ok) return fallback;
            const body = await response.json();
            const data = body && body.data ? body.data : null;
            if (!data) return fallback;
            if (data.mode !== 'direct' || !data.ws_base || !data.ticket) {
                return fallback;
            }
            const separator = data.path.includes('?') ? '&' : '?';
            return {
                mode: 'direct',
                url: `${data.ws_base}${data.path}${separator}ticket=${encodeURIComponent(data.ticket)}`,
                ticket: data.ticket,
                expiresAt: data.expires_at || '',
            };
        } catch (_) {
            return fallback;
        }
    }

    /**
     * Open a channel, asking for a fresh ticket on every attempt.
     *
     * A direct socket carries a single-use ticket, so a reconnect must mint a
     * new one; the proxied path ignores the ticket and keeps working. Callers
     * register handlers through the returned control object rather than
     * touching the socket directly, which keeps the reconnect logic in one
     * place.
     *
     * @param {string} channel  'device-status' | 'panel-events'
     * @param {object} handlers { onMessage(data), onOpen(mode), shouldConnect() }
     * @returns {{close: Function, mode: Function}}
     */
    function open(channel, handlers) {
        const opts = handlers || {};
        let socket = null;
        let closed = false;
        let retryDelay = 3000;
        let currentMode = 'proxy';

        async function connect() {
            if (closed) return;
            if (typeof opts.shouldConnect === 'function' && !opts.shouldConnect()) return;

            const target = await resolve(channel);
            if (closed) return;
            currentMode = target.mode;

            try {
                socket = new WebSocket(target.url);
            } catch (_) {
                scheduleRetry();
                return;
            }

            socket.onopen = () => {
                retryDelay = 3000;
                if (typeof opts.onOpen === 'function') opts.onOpen(currentMode);
            };

            socket.onmessage = (event) => {
                if (typeof opts.onMessage !== 'function') return;
                try {
                    opts.onMessage(JSON.parse(event.data));
                } catch (_) {
                    // Ignore unparseable frames; the next one may be valid.
                }
            };

            socket.onclose = () => {
                if (closed) return;
                scheduleRetry();
            };

            socket.onerror = () => {
                try {
                    if (socket) socket.close();
                } catch (_) { /* already closing */ }
            };
        }

        function scheduleRetry() {
            if (closed) return;
            if (typeof opts.shouldConnect === 'function' && !opts.shouldConnect()) return;
            setTimeout(connect, retryDelay);
            retryDelay = Math.min(retryDelay * 2, 60000);
        }

        connect();

        return {
            mode: () => currentMode,
            close: () => {
                closed = true;
                try {
                    if (socket) socket.close();
                } catch (_) { /* already closed */ }
            },
        };
    }

    window.BetterDeskLive = { resolve, open };
})();
