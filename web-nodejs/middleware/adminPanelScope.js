/**
 * Administrator-panel local-network guard.
 *
 * Applied at the very top of the Node console pipeline so a request from a
 * public address is rejected before sessions, uploads or API handlers run.
 * The check uses the socket peer (never req.ip alone), so TRUST_PROXY cannot be
 * used to spoof a local origin.
 */

'use strict';

const { isAdminRequestAllowed } = require('../lib/networkScope');

const ERROR_MESSAGE = 'Administrator panel is restricted to the local network.';

function createAdminPanelScopeMiddleware(options = {}) {
    const localOnly = options.localOnly !== false;
    const trustProxy = options.trustProxy || false;

    return function adminPanelScope(req, res, next) {
        if (isAdminRequestAllowed(req, { localOnly, trustProxy })) {
            return next();
        }
        res.setHeader('Cache-Control', 'no-store');
        const wantsJson = (req.path || req.url || '').startsWith('/api/')
            || String(req.headers.accept || '').includes('application/json');
        if (wantsJson) {
            return res.status(403).json({
                success: false,
                error: ERROR_MESSAGE,
                code: 'admin_panel_local_only',
            });
        }
        res.status(403).type('text/plain; charset=utf-8').send(`${ERROR_MESSAGE}\n`);
    };
}

module.exports = {
    ERROR_MESSAGE,
    createAdminPanelScopeMiddleware,
};
