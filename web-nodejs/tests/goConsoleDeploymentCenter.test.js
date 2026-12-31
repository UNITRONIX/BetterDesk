'use strict';

const fs = require('fs');
const path = require('path');

const goWeb = path.join(__dirname, '..', '..', 'betterdesk-server', 'web');
const D = require(path.join(goWeb, 'assets', 'js', 'deployment.js'));

describe('Go console Deployment Center hub — pure helpers', () => {
    test('parses the ?wizard= deep link query parameter', () => {
        expect(D.parseWizardQuery('?wizard=first-start')).toBe('first-start');
        expect(D.parseWizardQuery('?foo=1&wizard=security&bar=2')).toBe('security');
        expect(D.parseWizardQuery('wizard=updates-backup')).toBe('updates-backup');
        expect(D.parseWizardQuery('?wizard=managed%2Dinstance')).toBe('managed-instance');
        expect(D.parseWizardQuery('?wizard=+email+')).toBe('email');
        expect(D.parseWizardQuery('?wizard=')).toBe('');
        expect(D.parseWizardQuery('?foo=1')).toBe('');
        expect(D.parseWizardQuery('')).toBe('');
        expect(D.parseWizardQuery(undefined)).toBe('');
    });

    test('derives status from completion and drafts', () => {
        expect(D.wizardStatus({ status: 'completed', completed: true })).toBe('completed');
        expect(D.wizardStatus({ status: 'draft', draft: { smtp_host: 'mail.example' } })).toBe('draft');
        expect(D.wizardStatus({ draft: { enrollment_mode: 'managed' } })).toBe('draft');
        expect(D.wizardStatus({ status: 'not_started', draft: {} })).toBe('not_started');
        expect(D.wizardStatus(null)).toBe('not_started');
        // Completion wins over a stale draft payload.
        expect(D.wizardStatus({ status: 'completed', draft: { a: 1 } })).toBe('completed');
    });

    test('maps statuses to badge keys and English fallbacks', () => {
        expect(D.statusBadgeKey('completed')).toBe('deployment.status_done');
        expect(D.statusBadgeKey('draft')).toBe('deployment.status_draft');
        expect(D.statusBadgeKey('not_started')).toBe('deployment.status_not_configured');
        expect(D.statusBadgeFallback('completed')).toBe('Done');
        expect(D.statusBadgeFallback('draft')).toBe('Draft');
        expect(D.statusBadgeFallback('not_started')).toBe('Not configured');
    });

    test('groups wizards into to-configure, completed and draft buckets', () => {
        const wizards = [
            { id: 'first-start', status: 'not_started' },
            { id: 'security', status: 'draft', draft: { enrollment_mode: 'managed' } },
            { id: 'email', status: 'completed', completed: true },
            { id: 'updates-backup', status: 'not_started' },
            { id: 'managed-instance', draft: { server_address: 'bd.example' } }
        ];
        const groups = D.groupWizards(wizards);
        expect(groups.toConfigure.map((w) => w.id)).toEqual(['first-start', 'updates-backup']);
        expect(groups.drafts.map((w) => w.id)).toEqual(['security', 'managed-instance']);
        expect(groups.completed.map((w) => w.id)).toEqual(['email']);
        expect(D.groupWizards(null)).toEqual({ toConfigure: [], completed: [], drafts: [] });
    });

    test('findWizard resolves only known ids', () => {
        const wizards = [{ id: 'first-start' }, { id: 'security' }];
        expect(D.findWizard(wizards, 'security')).toEqual({ id: 'security' });
        expect(D.findWizard(wizards, ' unknown ')).toBeNull();
        expect(D.findWizard(wizards, '')).toBeNull();
        expect(D.findWizard(null, 'security')).toBeNull();
    });

    test('registers openers per wizard id and validates arguments', () => {
        const openers = [];
        D.registerWizard('custom', () => openers.push('custom'));
        D.registerWizard('', () => openers.push('invalid'));
        D.registerWizard('bad', 'not-a-function');
        expect(typeof D.openWizard).toBe('function');
        expect(typeof D.reload).toBe('function');
        expect(openers).toEqual([]);
    });
});

describe('Go console Deployment Center hub — markup contracts', () => {
    const js = fs.readFileSync(path.join(goWeb, 'assets', 'js', 'deployment.js'), 'utf8');
    const css = fs.readFileSync(path.join(goWeb, 'assets', 'css', 'deployment.css'), 'utf8');
    const template = fs.readFileSync(path.join(goWeb, 'templates', 'pages', 'deployment.html'), 'utf8');
    const sidebar = fs.readFileSync(path.join(goWeb, 'templates', 'partials', 'sidebar.html'), 'utf8');

    test('renders boxes from the state API and opens the shared wizard shell', () => {
        expect(js).toContain('/api/panel/deployment/state');
        expect(js).toContain('window.BetterDeskWizard');
        expect(js).toContain('api.openModal(');
        expect(js).not.toContain('modal-overlay');
        expect(js).toContain('deployment-box');
        expect(js).toContain('deployment-badge');
        ['Not configured', 'Draft', 'Done'].forEach((label) => {
            expect(D.statusBadgeFallback('not_started')).toBe('Not configured');
        });
        expect(js).toContain('deployment.continue_draft');
        expect(js).toContain('deployment.wizard_not_found');
        expect(js).toContain('deployment.go_to_tab');
    });

    test('template and sidebar wire the pinned button above the user box', () => {
        expect(template).toContain('deployment_page');
        expect(template).toContain('data-state-url="/api/panel/deployment/state"');
        expect(template).toContain('deployment-notice');
        expect(template).toContain('deployment-state');
        const footerAt = sidebar.indexOf('class="ux35-sidebar-footer"');
        const linkAt = sidebar.indexOf('href="/deployment"');
        const userAt = sidebar.indexOf('class="ux35-sidebar-user"');
        expect(footerAt).toBeGreaterThan(-1);
        expect(linkAt).toBeGreaterThan(footerAt);
        expect(userAt).toBeGreaterThan(linkAt);
        expect(sidebar).toContain('rocket_launch');
        expect(sidebar).toContain(`eq .ActivePage "deployment"`);
    });

    test('page stylesheet stays on console-kit controls and flat surfaces', () => {
        expect(css).toContain('.deployment-grid');
        expect(css).toContain('.deployment-box');
        expect(css).toContain('.deployment-badge');
        expect(css).not.toMatch(/gradient\s*\(/i);
        expect(css).not.toMatch(/backdrop-filter/i);
    });
});

describe('Node console optional Deployment Center link', () => {
    const nodeRoot = path.join(__dirname, '..');
    const sidebar = fs.readFileSync(path.join(nodeRoot, 'views', 'partials', 'ux35-sidebar.ejs'), 'utf8');
    const config = fs.readFileSync(path.join(nodeRoot, 'config', 'config.js'), 'utf8');
    const server = fs.readFileSync(path.join(nodeRoot, 'server.js'), 'utf8');

    test('is gated by GO_CONSOLE_URL and server.config permission', () => {
        expect(config).toContain('GO_CONSOLE_URL');
        expect(config).toContain('goConsoleUrl');
        expect(server).toContain('res.locals.goConsoleUrl = config.goConsoleUrl');
        expect(sidebar).toContain('goConsoleUrl %>/deployment');
        expect(sidebar).toContain("hasPermission('server.config')");
        expect(sidebar).toContain('rel="noopener noreferrer"');
        const footerAt = sidebar.indexOf('class="ux35-sidebar-footer"');
        const linkAt = sidebar.indexOf('goConsoleUrl %>/deployment');
        const userAt = sidebar.indexOf('class="ux35-sidebar-user"');
        expect(footerAt).toBeGreaterThan(-1);
        expect(linkAt).toBeGreaterThan(footerAt);
        expect(userAt).toBeGreaterThan(linkAt);
    });

    test('has no second Deployment Center hub in the Node console', () => {
        const routesDir = path.join(nodeRoot, 'routes');
        const routeFiles = fs.readdirSync(routesDir).filter((name) => name.endsWith('.routes.js'));
        for (const file of routeFiles) {
            const source = fs.readFileSync(path.join(routesDir, file), 'utf8');
            expect(source).not.toMatch(/router\.get\(\s*['"]\/deployment/);
        }
    });

    test('ships the sidebar label key in every Node locale', () => {
        const langDir = path.join(nodeRoot, 'lang');
        for (const file of fs.readdirSync(langDir).filter((name) => name.endsWith('.json'))) {
            const data = JSON.parse(fs.readFileSync(path.join(langDir, file), 'utf8'));
            expect(typeof data.nav.deployment).toBe('string');
            expect(data.nav.deployment.length).toBeGreaterThan(0);
        }
    });
});
