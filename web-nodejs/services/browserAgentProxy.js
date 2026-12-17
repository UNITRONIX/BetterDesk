/**
 * BetterDesk Console — Browser Support Agent WebSocket Relay
 *
 * The public /browser-agent page has no panel session. It authenticates to the
 * Go CDAP gateway with the device credential issued at enrollment, so this
 * relay only forwards frames after same-host Origin validation.
 *
 * Browser  ←WS→  Node.js (:5000)  ←WS→  Go CDAP gateway (:21122/cdap)
 */

'use strict';

const WebSocket = require('ws');
const config = require('../config/config');

const PATH = '/ws/browser-agent';

function initBrowserAgentProxy(server) {
    const wss = new WebSocket.Server({ noServer: true });
    const { enforceOrigin } = require('../middleware/wsOrigin');
    const { registerUpgradeHandler } = require('./wsUpgradeRouter');

    registerUpgradeHandler(
        server,
        (pathname) => pathname === PATH,
        (req, socket, head) => {
            const url = new URL(req.url, `http://${req.headers.host}`);
            if (url.pathname !== PATH) return;

            // Public page, no cookie auth, but still reject cross-site upgrades
            // so another origin cannot use a visitor's page as a relay.
            if (!enforceOrigin(req, socket, 'browser-agent')) return;

            wss.handleUpgrade(req, socket, head, (ws) => {
                wss.emit('connection', ws, req);
            });
        }
    );

    wss.on('connection', (browserWs) => {
        const upstream = config.cdapUrl || 'ws://127.0.0.1:21122/cdap';
        const goWs = new WebSocket(upstream, ['cdap-v1'], {
            rejectUnauthorized: !config.allowSelfSignedCerts,
        });

        const pending = [];
        let upstreamOpen = false;

        goWs.on('open', () => {
            upstreamOpen = true;
            while (pending.length) {
                const item = pending.shift();
                if (goWs.readyState === WebSocket.OPEN) {
                    goWs.send(item.data, { binary: item.binary });
                }
            }
        });

        browserWs.on('message', (data, isBinary) => {
            if (upstreamOpen && goWs.readyState === WebSocket.OPEN) {
                goWs.send(data, { binary: isBinary });
            } else if (goWs.readyState === WebSocket.CONNECTING) {
                pending.push({ data, binary: isBinary });
            }
        });

        goWs.on('message', (data, isBinary) => {
            if (browserWs.readyState === WebSocket.OPEN) {
                browserWs.send(data, { binary: isBinary });
            }
        });

        browserWs.on('close', () => {
            if (goWs.readyState === WebSocket.OPEN || goWs.readyState === WebSocket.CONNECTING) {
                goWs.close();
            }
        });

        goWs.on('close', () => {
            if (browserWs.readyState === WebSocket.OPEN) {
                browserWs.close();
            }
        });

        browserWs.on('error', () => {
            if (goWs.readyState === WebSocket.OPEN) goWs.close();
        });

        goWs.on('error', (err) => {
            console.warn('[BrowserAgent] CDAP gateway error:', err.message);
            if (browserWs.readyState === WebSocket.OPEN) {
                browserWs.send(JSON.stringify({
                    type: 'error',
                    payload: { code: 0, message: 'Support server connection failed' },
                }));
                browserWs.close();
            }
        });
    });

    console.log('[BrowserAgent] WebSocket relay initialized (/ws/browser-agent)');
    return wss;
}

module.exports = { initBrowserAgentProxy, BROWSER_AGENT_WS_PATH: PATH };
