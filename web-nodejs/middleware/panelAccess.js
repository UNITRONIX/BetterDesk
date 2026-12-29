'use strict';

const { accessAllows } = require('../services/panelAccessPolicyService');
const { ACCESS_LEVELS } = require('../lib/panelAccessCatalog');

const ROUTE_RULES = [
    { path: '/', section: 'dashboard' },
    { prefix: '/inventory', section: 'devices' },
    { prefix: '/tickets', section: 'tickets' },
    { prefix: '/help-requests', section: 'help-requests' },
    { prefix: '/automation', section: 'automation' },
    { prefix: '/network', section: 'network' },
    { prefix: '/registrations', section: 'registrations' },
    { prefix: '/cdap', section: 'cdap' },
    { prefix: '/fleet', section: 'fleet' },
    { prefix: '/chat', section: 'chat' },
    { prefix: '/scaling', section: 'scaling' },
    { prefix: '/cross-platform', section: 'cross-platform' },
    { prefix: '/reports', section: 'reports' },
    { prefix: '/agents', section: 'agents' },
    // Quick Support replaces the retired in-panel generator; it reuses the
    // "agents" section so no new Go catalog entry is required.
    { prefix: '/quick-support', section: 'agents' },
    { prefix: '/api/quick-support', section: 'agents' },
    { prefix: '/toolkit', section: 'toolkit' },
    { prefix: '/keys', section: 'settings' },
    { prefix: '/tokens', section: 'settings' },
    { prefix: '/policies', section: 'settings' },
    { prefix: '/attestation', section: 'server-attestation' },
    { prefix: '/server-attestation', section: 'server-attestation' },
    { prefix: '/dataguard', section: 'dataguard' },
    { prefix: '/security-audit', section: 'security-audit' },
    { prefix: '/permissions', section: 'permissions' },
    { prefix: '/languages', section: 'languages' },
    { prefix: '/resource-control', section: 'resource-control' },
    { prefix: '/server-management', section: 'server-management' },
    { prefix: '/client-branding', section: 'settings' },
    { prefix: '/cdap-studio', section: 'cdap' },
    { prefix: '/users', section: 'users' },
    { prefix: '/api/users', section: 'users' },
    { prefix: '/api/panel/user-groups', section: 'users' },
    { prefix: '/api/panel/access', section: 'users' },
    { prefix: '/api/guest', section: 'guests' },
    { prefix: '/api/folders', section: 'folders' },
    { prefix: '/organizations', section: 'organizations' },
    { prefix: '/api/organizations', section: 'organizations' },
    { prefix: '/account/passwords', section: 'devices' },
    { prefix: '/api/account/peer-passwords', section: 'devices' },
    { prefix: '/api/account/betterrdp-credentials', section: 'devices' },
    { prefix: '/devices', section: 'devices' },
    { prefix: '/api/devices', section: 'devices' },
    { prefix: '/api/device-groups', section: 'devices' },
    { prefix: '/api/panel/company-groups', section: 'devices' },
    { prefix: '/api/panel/client-builds', section: 'devices' },
    { prefix: '/client-builds', section: 'devices' },
    { prefix: '/api/tags', section: 'devices' },
    { prefix: '/api/panel/strategies', section: 'strategies' },
    { prefix: '/strategies', section: 'strategies' },
    { prefix: '/folders', section: 'folders' },
    { prefix: '/remote', section: 'remote' },
    { prefix: '/api/remote', section: 'remote' },
    { prefix: '/api/tickets', section: 'tickets' },
    { prefix: '/api/automation', section: 'automation' },
    { prefix: '/api/network', section: 'network' },
    { prefix: '/api/dataguard', section: 'dataguard' },
    { prefix: '/api/reports', section: 'reports' },
    { prefix: '/api/activity', section: 'activity' },
    { prefix: '/api/files', section: 'files' },
    { prefix: '/api/scaling', section: 'scaling' },
    { prefix: '/api/cross-platform', section: 'cross-platform' },
    { prefix: '/api/toolkit', section: 'toolkit' },
    { prefix: '/api/security-audit', section: 'security-audit' },
    { prefix: '/api/languages', section: 'languages' },
    { prefix: '/api/resource-control', section: 'resource-control' },
    { prefix: '/api/server-management', section: 'server-management' },
    { prefix: '/api/server-attestation', section: 'server-attestation' },
    { prefix: '/api/registrations', section: 'registrations' },
    { prefix: '/api/settings', section: 'settings' },
    { prefix: '/settings', section: 'settings' },
    { prefix: '/setup', section: 'settings' },
    { prefix: '/lab', section: 'dashboard' },
    { prefix: '/api/panel/billing', section: 'commercialization' },
    { prefix: '/commercialization', section: 'commercialization' },
    { prefix: '/reports', section: 'reports' },
    { prefix: '/activity', section: 'activity' },
];

const PUBLIC_ENDPOINTS = new Set([
    'GET /health', 'GET /login', 'GET /login/lookup', 'GET /login/reset',
    'POST /api/auth/login', 'POST /api/auth/logout', 'GET /logout', 'POST /logout',
    'GET /api/auth/oidc/status', 'GET /api/auth/oidc/authorize', 'GET /api/auth/oidc/callback',
    'GET /api/oidc/callback', 'GET /api/auth/oidc/session', 'POST /api/auth/oidc/2fa',
    'POST /api/auth/totp/verify', 'POST /api/auth/email/verify', 'POST /api/auth/email/resend',
    'POST /api/auth/forgot-password', 'POST /api/auth/reset-password', 'GET /api/auth/email-policy',
    'GET /browser-agent', 'POST /api/browser-agents/enroll', 'GET /api/browser-agents/push/key',
    'POST /api/browser-agents/push/subscribe', 'POST /api/browser-agents/push/unsubscribe',
    'POST /api/browser-agents/pending', 'POST /api/browser-agents/pending/ack',
    'GET /portal', 'GET /api/portal/installers',
    'GET /api/i18n/languages', 'GET /api/public/server-attestation',
]);
const SESSION_ENDPOINTS = new Set([
    'GET /api/auth/verify', 'GET /api/auth/sessions', 'POST /api/auth/password',
    'POST /api/auth/totp/setup', 'POST /api/auth/totp/enable', 'POST /api/auth/totp/disable',
    'GET /api/auth/totp/status', 'GET /api/users/me/profile', 'PUT /api/users/me/profile',
    'GET /api/panel/access/effective', 'GET /api/ui-shell', 'POST /api/ui-shell',
    'GET /api/desktop/layout', 'POST /api/desktop/layout', 'GET /api/desktop/wallpapers',
]);
ROUTE_RULES.push(
    { prefix: '/helpdesk', section: 'tickets' },
    { prefix: '/pairing', section: 'registrations' },
    { prefix: '/api/panel/pairing', section: 'registrations' },
    { prefix: '/api/panel/helpdesk-accounts', section: 'users' },
    { prefix: '/api/panel/org', section: 'organizations' },
    { prefix: '/api/panel/roles', section: 'permissions' },
    { prefix: '/api/panel/role-permissions', section: 'permissions' },
    { prefix: '/api/keys', section: 'settings' },
    { prefix: '/api/panel/tokens', section: 'settings' },
    { prefix: '/api/panel/policies', section: 'settings' },
    { prefix: '/api/inventory', section: 'devices' },
    { prefix: '/api/tenants', section: 'organizations' },
    { prefix: '/api/browser-agents', section: 'agents' },
    { prefix: '/api/agent-templates', section: 'agents' },
    { prefix: '/api/agent-releases', section: 'agents' },
    { prefix: '/api/agent-pairing', section: 'registrations' },
    { prefix: '/api/cdap-studio', section: 'cdap' },
    { prefix: '/api/system', section: 'system' },
    { prefix: '/api/logs', section: 'system' },
    { prefix: '/api/database', section: 'system' },
    { prefix: '/api/docker', section: 'system' },
    { prefix: '/api/speed-test', section: 'system' },
    { prefix: '/api/desktop', section: 'dashboard' },
    { prefix: '/api/betterdesk/live-ws', section: 'remote' },
    { prefix: '/api/meshcentral', section: 'cdap' },
    { prefix: '/api/dashboard', section: 'dashboard' },
    { prefix: '/api/stats', section: 'dashboard' },
    { path: '/api/server/status', section: 'dashboard' },
    { path: '/api/server/bandwidth', section: 'dashboard' },
    { path: '/api/sync-status', section: 'devices' },
    { prefix: '/api/fleet', section: 'fleet' },
    { prefix: '/api/i18n', section: 'languages' },
    { prefix: '/api/cdap', section: 'cdap' },
    { prefix: '/api/chat', section: 'chat' },
    { prefix: '/api/client-branding', section: 'settings' },
    { prefix: '/api/commercialization', section: 'commercialization' },
    { prefix: '/api/remote-targets', section: 'remote' },
    { prefix: '/api/generator', section: 'agents' },
    { prefix: '/api/mesh', section: 'cdap' },
    { prefix: '/api/session/recordings', section: 'remote' },
    { prefix: '/api/attestation', section: 'server-attestation' },
    { prefix: '/api/enrollment', section: 'registrations' },
    { prefix: '/api/help/requests', section: 'help-requests' },
);

function findRule(pathname) {
    const normalized = pathname.replace('/api/panel/', '/api/');
    return ROUTE_RULES
        .filter((rule) => {
            const prefix = (rule.prefix || rule.path).replace('/api/panel/', '/api/');
            return rule.path ? normalized === prefix : normalized === prefix || normalized.startsWith(`${prefix}/`);
        })
        .sort((left, right) => (right.prefix || right.path).length - (left.prefix || left.path).length)[0] || null;
}

function getRequiredLevel(req) {
    return ['GET', 'HEAD', 'OPTIONS'].includes(req.method)
        ? ACCESS_LEVELS.READ
        : ACCESS_LEVELS.WRITE;
}

const PUBLIC_READ_PATTERNS = [
    /^\/(css|js|fonts|images|protos|uploads|wallpapers)\//,
    /^\/qs\/[^/]+\/(download(?:\/[^/]+){0,3}|manifest|profile)$/,
    /^\/downloads\/(generic-agent|configured-agent)\//,
    /^\/api\/i18n\/translations\/[^/]+$/,
    /^\/api\/d\/[^/]+\/manifest$/,
    /^\/api\/d\/[^/]+\/download\/[^/]+\/[^/]+\/[^/]+$/,
    /^\/favicon\.ico$/,
    // Mirrors the Go console, which serves the branding favicon without a
    // panel-access rule so login and error pages can render it anonymously.
    /^\/branding\/favicon\.svg$/,
];

function panelAccessGuard(req, res, next) {
    const method = req.method === 'HEAD' ? 'GET' : req.method;
    const endpoint = `${method} ${req.path}`;
    const publicRead = method === 'GET' && PUBLIC_READ_PATTERNS.some(pattern => pattern.test(req.path));
    if (PUBLIC_ENDPOINTS.has(endpoint) || publicRead || req.path.startsWith('/api/bd/') || (method === 'POST' && /^\/api\/i18n\/set\/[^/]+$/.test(req.path))) return next();
    const { nextAccountRole } = require('../lib/nextAccounts');
    const signedIn = Boolean(req.session?.userId && req.session.user);
    if (signedIn && !['admin', 'user'].includes(nextAccountRole(req.session.user.role))) {
        return denyAccess(req, res);
    }
    if (SESSION_ENDPOINTS.has(endpoint)) return next();
    const rule = findRule(req.path);
    if (!rule) return denyAccess(req, res);
    if (!signedIn) return next();
    req.panelAccessSection = rule.section;
    if (req.panelAccessPolicyLoadError) {
        if (req.path.startsWith('/api/')) {
            return res.status(503).json({
                success: false,
                error: 'Panel access policy unavailable',
                code: 'panel_access_policy_unavailable',
            });
        }
        return res.status(503).render('errors/500', {
            title: 'Service unavailable',
            message: 'Panel access policy unavailable',
        });
    }
    const level = getRequiredLevel(req);
    if (accessAllows(req.panelAccessPolicy, rule.section, level)) return next();
    // Helpdesk hub: /tickets hosts both Tickets and Help Requests tabs.
    if (
        rule.section === 'tickets'
        && req.path === '/tickets'
        && accessAllows(req.panelAccessPolicy, 'help-requests', level)
    ) {
        req.panelAccessSection = 'help-requests';
        return next();
    }
    if (req.path.startsWith('/api/')) {
        return res.status(403).json({
            success: false,
            error: `Panel access denied: ${rule.section}`,
            code: 'panel_access_denied',
        });
    }
    return res.status(403).render('errors/403', {
        title: 'Forbidden',
        message: 'You do not have permission to access this panel section',
    });
}

function denyAccess(req, res) {
    if (req.path.startsWith('/api/')) return res.status(403).json({ success: false, error: 'Panel access denied', code: 'panel_access_denied' });
    return res.status(403).render('errors/403', { title: 'Forbidden', message: 'You do not have permission to access this panel section' });
}

module.exports = {
    ROUTE_RULES,
    PUBLIC_ENDPOINTS,
    PUBLIC_READ_PATTERNS,
    SESSION_ENDPOINTS,
    findRule,
    getRequiredLevel,
    panelAccessGuard,
};
