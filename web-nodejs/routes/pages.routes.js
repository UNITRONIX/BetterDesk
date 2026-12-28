/**
 * BetterDesk Console — Page Render Routes
 *
 * Serves HTML pages for management modules. API endpoints are in separate route files.
 *
 * @module routes/pages.routes
 */

'use strict';

const express = require('express');
const router = express.Router();
const { requireAuth, requirePermission, requireRole, requestHasPermission } = require('../middleware/auth');
const rustDeskPublicEndpoints = require('../services/rustDeskPublicEndpointsService');
const clientConfigHost = require('../services/clientConfigHost');
const betterdeskApi = require('../services/betterdeskApi');
const genericAgentReleases = require('../services/genericAgentReleaseService');

// ── Inventory ──

router.get('/inventory', requireAuth, (req, res) => {
    res.render('inventory', {
        title: req.t('inventory.title'),
        activePage: 'inventory',
    });
});

// ── Tickets (Helpdesk) — module tabs: overview | tickets | help-requests ──

const HELPDesk_VIEW_TABS = new Set(['all', 'my', 'unassigned', 'open', 'in_progress', 'resolved', 'closed', 'escalated']);

router.get('/helpdesk', requireAuth, (req, res) => {
    const { accessAllows } = require('../services/panelAccessPolicyService');
    if (!accessAllows(req.panelAccessPolicy, 'tickets', 'read')) {
        return res.status(403).render('errors/403', { title: 'Forbidden', message: 'You do not have permission to access this panel section' });
    }
    res.render('helpdesk-overview', {
        title: req.t('helpdesk.overview_title') || 'Helpdesk overview',
        activePage: 'helpdesk',
        currentPage: 'helpdesk',
        helpdeskTab: 'overview',
    });
});

router.get('/tickets', requireAuth, (req, res) => {
    const { accessAllows } = require('../services/panelAccessPolicyService');
    const canTickets = accessAllows(req.panelAccessPolicy, 'tickets', 'read');
    const canHelp = accessAllows(req.panelAccessPolicy, 'help-requests', 'read');
    const requestedTab = String(req.query.tab || 'all');
    let tab = requestedTab === 'help-requests'
        ? 'help-requests'
        : (HELPDesk_VIEW_TABS.has(requestedTab) ? requestedTab : 'all');
    if (tab === 'help-requests' && !canHelp && canTickets) tab = 'all';
    if (tab !== 'help-requests' && !canTickets && canHelp) tab = 'help-requests';
    if (tab === 'help-requests') {
        return res.render('help-requests', {
            title: req.t('help_request.title'),
            activePage: 'tickets',
            currentPage: 'tickets',
            helpdeskTab: 'help-requests',
        });
    }
    res.render('tickets', {
        title: req.t('tickets.title'),
        activePage: 'tickets',
        currentPage: 'tickets',
        helpdeskTab: 'tickets',
        helpdeskView: tab,
    });
});

// ── Automation (Alerts + Remote Commands) ──

router.get('/automation', requireAuth, (req, res) => {
    res.render('automation', {
        title: req.t('automation.title'),
        activePage: 'automation',
    });
});

// ── Network Monitoring ──

router.get('/network', requireAuth, (req, res) => {
    res.render('network', {
        title: req.t('network.title'),
        activePage: 'network',
    });
});

// ── Access control strategies (RustDesk Pro) ──
// Moved out of the Devices page: a card halfway down a device list is not a
// place anybody looks for a security rule. The API is unchanged.

router.get('/strategies', requireAuth, requirePermission('device.view'), (req, res) => {
    res.render('strategies', {
        title: req.t('devices.strategies_title'),
        activePage: 'strategies',
    });
});

// ── Hybrid client builds (Next 4.0 package 5) ──

router.get('/client-builds', requireAuth, requirePermission('device.view'), (req, res) => {
    res.render('client-builds', {
        title: req.t('generator_agents.title') || 'Agent Generator',
        activePage: 'client-builds',
        currentPage: 'client-builds',
        releasePageUrl: genericAgentReleases.releasePageUrl(),
        canManageGenerator: requestHasPermission(req, 'enrollment.manage'),
    });
});

// ── Activity Monitoring ──

router.get('/activity', requireAuth, (req, res) => {
    res.render('activity', {
        title: req.t('activity.title'),
        activePage: 'activity',
    });
});

// ── Reports ──

router.get('/reports', requireAuth, requirePermission('metrics.view'), (req, res) => {
    res.render('reports', {
        title: req.t('reports.title'),
        activePage: 'reports',
    });
});

// ── DataGuard (DLP) — admin only ──

router.get('/dataguard', requireAuth, requirePermission('server.config'), (req, res) => {
    res.render('dataguard', {
        title: req.t('dataguard.title'),
        activePage: 'dataguard',
    });
});

// ── Tenants — redirect to Organizations (merged) ──

router.get('/tenants', requireAuth, requireRole('admin'), (req, res) => {
    res.redirect('/organizations');
});

// ── Help Requests — compatibility entry (merged into /tickets tabs) ──

router.get('/help-requests', requireAuth, (req, res) => {
    res.redirect(302, '/tickets?tab=help-requests');
});


// ── Lab landing ──────────────────────────────────────────────────────────────

router.get('/lab', requireAuth, (req, res) => {
    res.render('lab', {
        title: req.t('nav.lab'),
        activePage: 'lab',
        currentPage: 'lab',
    });
});

// ── Deployment wizard (simple configurator) ──────────────────────────────────

router.get('/setup', requireAuth, requirePermission('server.config'), async (req, res, next) => {
    try {
        const endpoints = rustDeskPublicEndpoints.getPublicEndpointSettings();
        let enrollmentMode = 'managed';
        try {
            const modeResult = await betterdeskApi.getEnrollmentMode();
            if (modeResult.success && modeResult.data && modeResult.data.mode) {
                enrollmentMode = modeResult.data.mode;
            }
        } catch (_) { /* default stays managed */ }
        let suggestedHost = '';
        try {
            suggestedHost = clientConfigHost.resolveClientFacingHost(req) || '';
        } catch (_) { /* display hint only */ }
        if (!suggestedHost) suggestedHost = String(req.hostname || '').replace(/^\[|\]$/g, '');
        res.render('setup', {
            title: req.t('nav.setup'),
            activePage: 'setup',
            currentPage: 'setup',
            setupData: {
                endpoints: {
                    public_server_id: endpoints.public_server_id || '',
                    public_relay_server: endpoints.public_relay_server || '',
                    public_api_url: endpoints.public_api_url || '',
                },
                enrollmentMode,
                suggestedHost,
                canPairing: requestHasPermission(req, 'enrollment.approve'),
            },
        });
    } catch (err) {
        next(err);
    }
});

module.exports = router;
