/**
 * BetterDesk Console - BetterRDP Gateway Proxy
 *
 * Bridges the browser viewer WebSocket to the Go BetterRDP hub:
 *   Browser  <-WS->  Node console (:5000)  <-WS->  Go API (betterrdp session relay)  <-WS->  BetterRDP host
 *
 * The Go side pairs this viewer with the paired host and forwards opaque,
 * end-to-end encrypted frames. The Node side only authorizes the upgrade.
 */

const WebSocket = require('ws');
const config = require('../config/config');
const logger = require('../lib/logger').child('BETTERRDP');
const { enforceOrigin } = require('../middleware/wsOrigin');
const { requestHasPermission } = require('../middleware/auth');
const { registerUpgradeHandler } = require('./wsUpgradeRouter');

const DEVICE_ID_PATTERN = /^[A-Za-z0-9_-]{3,64}$/;
const IDLE_TIMEOUT_MS = 120000;
const MAX_FRAME_BYTES = 16 * 1024 * 1024;

function initBetterRdpGateway(server, sessionMiddleware) {
    const wss = new WebSocket.Server({ noServer: true, maxPayload: MAX_FRAME_BYTES });
    const pattern = /^\/ws\/betterrdp\/([A-Za-z0-9_-]{3,64})$/;

    registerUpgradeHandler(
        server,
        (pathname) => pattern.test(pathname),
        (request, socket, head) => {
            if (!config.betterrdpEnabled) {
                socket.write('HTTP/1.1 503 Service Unavailable\r\n\r\n');
                socket.destroy();
                return;
            }
            if (!enforceOrigin(request, socket, 'betterrdp-ws')) return;
            if (typeof sessionMiddleware !== 'function') {
                socket.write('HTTP/1.1 503 Service Unavailable\r\n\r\n');
                socket.destroy();
                return;
            }

            sessionMiddleware(request, {}, () => {
                void (async () => {
                    if (!request.session || !request.session.userId) {
                        socket.write('HTTP/1.1 401 Unauthorized\r\n\r\n');
                        socket.destroy();
                        return;
                    }
                    if (!requestHasPermission(request, 'device.connect')) {
                        socket.write('HTTP/1.1 403 Forbidden\r\n\r\n');
                        socket.destroy();
                        return;
                    }

                    const match = new URL(request.url, `http://${request.headers.host}`).pathname.match(pattern);
                    const deviceId = match ? match[1] : '';
                    if (!DEVICE_ID_PATTERN.test(deviceId)) {
                        socket.write('HTTP/1.1 400 Bad Request\r\n\r\n');
                        socket.destroy();
                        return;
                    }

                    try {
                        const db = require('./database');
                        const deviceGroupService = require('./deviceGroupService');
                        const scope = await deviceGroupService.authorizeUserDeviceAccess(
                            db,
                            request.session.user || request.session,
                            deviceId
                        );
                        if (!scope || scope.allowed === false) {
                            socket.write('HTTP/1.1 404 Not Found\r\n\r\n');
                            socket.destroy();
                            return;
                        }
                    } catch (error) {
                        logger.warn('Device scope check failed:', error.message || error);
                        socket.write('HTTP/1.1 403 Forbidden\r\n\r\n');
                        socket.destroy();
                        return;
                    }

                    wss.handleUpgrade(request, socket, head, (ws) => {
                        wss.emit('connection', ws, request, deviceId);
                    });
                })();
            });
        }
    );

    wss.on('connection', (browserWs, req, deviceId) => {
        const sessUser = req.session?.user || {};
        const username = sessUser.username || req.session?.username || `user#${req.session?.userId}`;
        const role = sessUser.role || req.session?.role || 'operator';
        const goApiBase = String(config.betterdeskApiUrl || 'http://localhost:21121/api').replace(/\/+$/, '');
        const goWsUrl = goApiBase.replace(/^http/, 'ws').replace(/\/api$/, '')
            + `/api/betterrdp/devices/${encodeURIComponent(deviceId)}/session`;

        const goWs = new WebSocket(goWsUrl, {
            headers: {
                'X-API-Key': config.betterdeskApiKey || '',
                'X-Username': username,
                'X-Role': role
            },
            rejectUnauthorized: !config.allowSelfSignedCerts
        });

        const pendingBrowserMessages = [];
        let browserClosed = false;
        let idleTimer = null;

        const resetIdle = () => {
            if (idleTimer) clearTimeout(idleTimer);
            idleTimer = setTimeout(() => {
                try { browserWs.close(1000, 'idle timeout'); } catch (_) { /* ignore */ }
                try { goWs.close(1000, 'idle timeout'); } catch (_) { /* ignore */ }
            }, IDLE_TIMEOUT_MS);
            idleTimer.unref?.();
        };
        resetIdle();

        const closeBoth = (code, reason) => {
            try { browserWs.close(code, reason); } catch (_) { /* ignore */ }
            try { goWs.close(code, reason); } catch (_) { /* ignore */ }
        };

        goWs.on('open', () => {
            for (const item of pendingBrowserMessages.splice(0)) {
                if (goWs.readyState === WebSocket.OPEN) {
                    goWs.send(item.data, { binary: item.binary });
                }
            }
        });

        browserWs.on('message', (data, isBinary) => {
            resetIdle();
            const binary = !!isBinary;
            if (goWs.readyState === WebSocket.OPEN) {
                goWs.send(data, { binary });
            } else if (goWs.readyState === WebSocket.CONNECTING) {
                pendingBrowserMessages.push({ data, binary });
            }
        });

        goWs.on('message', (data, isBinary) => {
            resetIdle();
            if (browserWs.readyState === WebSocket.OPEN) {
                browserWs.send(data, { binary: !!isBinary });
            }
        });

        browserWs.on('close', () => {
            browserClosed = true;
            if (idleTimer) clearTimeout(idleTimer);
            try { goWs.close(); } catch (_) { /* ignore */ }
        });

        browserWs.on('error', () => {
            try { goWs.close(); } catch (_) { /* ignore */ }
        });

        goWs.on('close', (code, reason) => {
            if (idleTimer) clearTimeout(idleTimer);
            if (!browserClosed && browserWs.readyState === WebSocket.OPEN) {
                browserWs.close(code >= 1000 && code <= 4999 ? code : 1000, reason?.toString() || 'host closed');
            }
        });

        goWs.on('error', (error) => {
            logger.warn(`Go hub connection failed for ${deviceId}:`, error.message || error);
            closeBoth(1011, 'hub unavailable');
        });
    });
}

module.exports = { initBetterRdpGateway };
