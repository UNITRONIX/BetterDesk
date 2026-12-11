'use strict';

const path = require('path');
const express = require('express');
const request = require('supertest');
const ejs = require('ejs');

/**
 * The public download page is the one screen a non-technical end user sees, and
 * it carries operator-supplied branding. It must render for a minimal agent and
 * must not break when branding fields are empty.
 */
function buildApp() {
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
                logo_url: '',
                primary_color: '#2563eb',
                background: '',
                short_text: '',
                contact_email: 'help@acme.test',
                contact_phone: '',
                contact_url: '',
                show_powered_by: true,
                client_version: '1.5.2',
            },
            agent: {
                agent_id: 'acme-support-abc123',
                name: 'ACME Support',
                client_version: '1.5.2',
                profile_revision: 1,
                revoked: false,
                builds: [
                    { platform: 'windows', arch: 'x64', format: 'portable', status: 'ready' },
                    { platform: 'linux', arch: 'x64', format: 'deb', status: 'ready' },
                ],
            },
            builds: [
                { platform: 'windows', arch: 'x64', format: 'portable', status: 'ready' },
                { platform: 'linux', arch: 'x64', format: 'deb', status: 'queued' },
            ],
            platforms: [],
            layout: false,
        });
    });
    return app;
}

describe('quick-support download page', () => {
    test('renders the branded page with the agent id and ready packages', async () => {
        const app = buildApp();
        const res = await request(app).get('/').expect(200);

        expect(res.text).toContain('ACME Support');
        expect(res.text).toContain('help@acme.test');
        expect(res.text).toContain('noindex');
        // The script needs the agent id and only the packages that are ready.
        expect(res.text).toContain('acme-support-abc123');
        expect(res.text).toContain('windows/x64/portable');
        // A queued build must never be advertised as downloadable.
        expect(res.text).not.toContain('linux/x64/deb');
    });

    test('renders without a logo and without contact details', async () => {
        const app = express();
        app.set('views', path.join(__dirname, '..', 'views'));
        app.set('view engine', 'ejs');
        app.locals.safeJsonScript = (value) => JSON.stringify(value);
        app.get('/', (req, res) => {
            res.render('quick-support-download', {
                branding: {
                    company_name: 'Bare',
                    logo_url: '',
                    primary_color: '#000',
                    background: '',
                    contact_email: '',
                    contact_phone: '',
                    contact_url: '',
                    show_powered_by: false,
                    client_version: '1.5.2',
                },
                agent: {
                    agent_id: 'bare-1',
                    name: 'Bare',
                    client_version: '1.5.2',
                    profile_revision: 1,
                    revoked: false,
                    builds: [],
                },
                builds: [],
                platforms: [],
                layout: false,
            });
        });

        const res = await request(app).get('/').expect(200);
        expect(res.text).toContain('Bare');
        // With no ready package the page must say so instead of offering a link.
        expect(res.text).toContain('No package is available yet');
        expect(res.text).not.toContain('Powered by');
    });

    test('escapes a hostile company name in the document title', async () => {
        const app = express();
        app.set('views', path.join(__dirname, '..', 'views'));
        app.set('view engine', 'ejs');
        app.locals.safeJsonScript = (value) => JSON.stringify(value);
        app.get('/', (req, res) => {
            res.render('quick-support-download', {
                branding: {
                    company_name: '<script>alert(1)</script>',
                    logo_url: '',
                    primary_color: '#000',
                    background: '',
                    show_powered_by: false,
                    client_version: '1.5.2',
                },
                agent: { agent_id: 'x-1', name: 'x', builds: [] },
                builds: [],
                platforms: [],
                layout: false,
            });
        });

        const res = await request(app).get('/').expect(200);
        // The raw tag must not appear; the escaped form is fine.
        expect(res.text).not.toContain('<script>alert(1)</script>');
        expect(res.text).toContain('&lt;script&gt;');
    });
});
