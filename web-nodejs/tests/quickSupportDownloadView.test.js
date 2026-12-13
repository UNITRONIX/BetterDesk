'use strict';

const path = require('path');
const express = require('express');
const request = require('supertest');

/**
 * The public download page is the one screen a non-technical end user sees.
 * It is deliberately minimal: branding logo + a single line saying the download
 * started. Contact details, per-package lists and a "powered by" footer were
 * removed on purpose, so this suite also guards against them creeping back.
 */
function buildApp({ branding: brandingOverride, builds, agent } = {}) {
    const app = express();
    app.set('views', path.join(__dirname, '..', 'views'));
    app.set('view engine', 'ejs');
    app.locals.safeJsonScript = (value) => JSON.stringify(value === undefined ? null : value)
        .replace(/</g, '\\u003c')
        .replace(/>/g, '\\u003e')
        .replace(/&/g, '\\u0026');

    app.get('/', (req, res) => {
        res.render('quick-support-download', {
            branding: {
                company_name: 'ACME Support',
                logo_type: 'image',
                logo_url: '/img/acme.png',
                logo_svg: '',
                logo_icon: 'support_agent',
                logo_text: '',
                logo_text_accent: '',
                primary_color: '#2563eb',
                background: '',
                client_version: '1.5.2',
                ...(brandingOverride || {}),
            },
            agent: agent || {
                agent_id: 'acme-support-abc123',
                name: 'ACME Support',
                client_version: '1.5.2',
                profile_revision: 1,
                revoked: false,
                builds: [],
            },
            builds: builds || [
                { platform: 'windows', arch: 'x64', format: 'exe', status: 'ready' },
                { platform: 'linux', arch: 'x64', format: 'deb', status: 'ready' },
                { platform: 'linux', arch: 'x64', format: 'rpm', status: 'queued' },
            ],
            platforms: [],
            layout: false,
        });
    });
    return app;
}

describe('quick-support download page', () => {
    test('renders the branding logo and the download statement', async () => {
        const app = buildApp();
        const res = await request(app).get('/').expect(200);

        expect(res.text).toContain('/img/acme.png');
        expect(res.text).toContain('Quick Support download started');
        expect(res.text).toContain('noindex');
        expect(res.text).toContain('acme-support-abc123');
    });

    test('advertises only installers that are ready', async () => {
        const app = buildApp();
        const res = await request(app).get('/').expect(200);

        expect(res.text).toContain('windows/x64/exe');
        expect(res.text).toContain('linux/x64/deb');
        // A queued build must never be offered.
        expect(res.text).not.toContain('linux/x64/rpm');
        // Archives are gone on purpose: only installers are shipped.
        expect(res.text).not.toContain('portable');
        expect(res.text).not.toContain('/tar');
    });

    test('has no contact block and no powered-by footer', async () => {
        const app = buildApp();
        const res = await request(app).get('/').expect(200);

        // These were removed from the page on purpose.
        expect(res.text).not.toContain('Powered by');
        expect(res.text).not.toContain('mailto:');
        expect(res.text).not.toContain('Other systems');
    });

    test('falls back to a text logo when branding uses one', async () => {
        const app = buildApp({
            branding: {
                logo_type: 'text',
                logo_url: '',
                logo_text: 'ACME',
                logo_text_accent: 'Support',
            },
        });
        const res = await request(app).get('/').expect(200);

        expect(res.text).toContain('ACME');
        expect(res.text).toContain('qs-logo-text');
        expect(res.text).not.toContain('/img/acme.png');
    });

    test('falls back to an icon when branding has no logo at all', async () => {
        const app = buildApp({
            branding: { logo_type: 'icon', logo_url: '', logo_icon: 'support_agent' },
        });
        const res = await request(app).get('/').expect(200);

        expect(res.text).toContain('qs-logo-icon');
        expect(res.text).toContain('support_agent');
    });

    test('says so when no package is ready instead of offering a link', async () => {
        const app = buildApp({ builds: [] });
        const res = await request(app).get('/').expect(200);

        expect(res.text).toContain('No package is available');
        expect(res.text).not.toContain('windows/x64/exe');
    });

    test('escapes a hostile company name in the document title', async () => {
        const app = buildApp({ branding: { company_name: '<script>alert(1)</script>' } });
        const res = await request(app).get('/').expect(200);

        expect(res.text).not.toContain('<script>alert(1)</script>');
        expect(res.text).toContain('&lt;script&gt;');
    });
});
