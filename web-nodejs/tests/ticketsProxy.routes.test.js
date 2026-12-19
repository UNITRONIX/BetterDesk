'use strict';

const { Readable } = require('stream');
const request = require('supertest');
jest.mock('../services/betterdeskApi', () => ({ apiClient: jest.fn() }));
const { apiClient } = require('../services/betterdeskApi');
const { createTestApp, withAuth } = require('./helpers');
const routes = require('../routes/tickets.routes');

const testSecret = 'tickets-proxy-test-secret';
const uuid = '3f2a6d18-9c4b-4e7a-8d21-0b6f5a4c3d9e';

function buildApp(user) {
    const app = createTestApp();
    if (user) withAuth(app, user);
    app.use('/api/tickets', routes);
    return app;
}

function signedStatement(call) {
    const value = call[0].headers['X-BetterDesk-Panel'];
    if (!value) return null;
    return Buffer.from(value.split('.')[0], 'base64url').toString('utf8').split('\n');
}

describe('operator ticket proxy bridge (package 7)', () => {
    const previousSecret = process.env.PANEL_TRUST_SECRET;
    beforeAll(() => { process.env.PANEL_TRUST_SECRET = testSecret; });
    afterAll(() => {
        if (previousSecret === undefined) delete process.env.PANEL_TRUST_SECRET;
        else process.env.PANEL_TRUST_SECRET = previousSecret;
    });
    beforeEach(() => jest.clearAllMocks());

    test('requires authentication before proxying', async () => {
        const result = await request(buildApp()).get('/api/tickets');
        expect(result.status).toBe(401);
        expect(apiClient).not.toHaveBeenCalled();
    });

    test('refuses to fall back to the shared administrator key', async () => {
        delete process.env.PANEL_TRUST_SECRET;
        const result = await request(buildApp({ username: 'boss', role: 'admin' })).get('/api/tickets');
        expect(result.status).toBe(503);
        expect(apiClient).not.toHaveBeenCalled();
        process.env.PANEL_TRUST_SECRET = testSecret;
    });

    test('rejects org-bound accounts on the operator surface', async () => {
        const result = await request(buildApp({ username: 'orgop', role: 'admin', orgId: 'org-9' }))
            .get('/api/tickets');
        expect(result.status).toBe(403);
        expect(result.body.error).toBe('Operator console account required');
        expect(apiClient).not.toHaveBeenCalled();
    });

    test('proxies list filters and signs the exact Go path', async () => {
        apiClient.mockResolvedValueOnce({ status: 200, data: { success: true, tickets: [], total: 0 } });
        const result = await request(buildApp({ username: 'admin', role: 'admin' }))
            .get('/api/tickets?status=open&company_guid=c-1&search=vpn');
        expect(result.status).toBe(200);
        const call = apiClient.mock.calls.at(-1);
        expect(call[0]).toEqual(expect.objectContaining({
            method: 'get',
            url: '/panel/tickets',
            params: { status: 'open', company_guid: 'c-1', search: 'vpn' },
        }));
        expect(signedStatement(call).slice(1, 4)).toEqual(['GET', '/api/panel/tickets', 'admin']);
    });

    test('flattens the Go detail envelope for the legacy Node UI', async () => {
        apiClient.mockResolvedValueOnce({
            status: 200,
            data: {
                success: true,
                ticket: { id: 7, title: 'Mail quota', status: 'in_progress', lead: 'hd2', helpers: ['admin'] },
                comments: [{ id: 1, body: 'note', is_internal: true }],
                attachments: [{ id: 2, public_id: uuid }],
                history: [{ field: 'lead' }],
                capabilities: { write: true, start: true },
                time: { elapsed_ms: 4200 },
            },
        });
        const result = await request(buildApp({ username: 'admin', role: 'admin' })).get('/api/tickets/7');
        expect(result.status).toBe(200);
        expect(result.body).toEqual(expect.objectContaining({
            id: 7, lead: 'hd2',
            comments: [{ id: 1, body: 'note', is_internal: true }],
            history: [{ field: 'lead' }],
            capabilities: { write: true, start: true },
            time: { elapsed_ms: 4200 },
        }));
        expect(result.body.ticket).toBeUndefined();
        expect(apiClient.mock.calls.at(-1)[0].url).toBe('/panel/tickets/7');
    });

    test('routes start, helpers and operators endpoints with write statements', async () => {
        apiClient.mockResolvedValue({ status: 200, data: { success: true, ticket: { id: 7 } } });
        const agent = request.agent(buildApp({ username: 'admin', role: 'admin' }));
        const csrf = { 'x-csrf-token': 'ignored-in-test' };
        await agent.post('/api/tickets/7/start').set(csrf).send({});
        expect(apiClient.mock.calls.at(-1)[0]).toEqual(expect.objectContaining({ method: 'post', url: '/panel/tickets/7/start' }));
        expect(signedStatement(apiClient.mock.calls.at(-1)).slice(1, 3)).toEqual(['POST', '/api/panel/tickets/7/start']);

        await agent.post('/api/tickets/7/helpers').set(csrf).send({ username: 'hd3', remove: true });
        expect(apiClient.mock.calls.at(-1)[0]).toEqual(expect.objectContaining({
            method: 'post', url: '/panel/tickets/7/helpers', data: { username: 'hd3', remove: true },
        }));

        apiClient.mockResolvedValueOnce({ status: 200, data: { success: true, operators: [{ username: 'hd2' }] } });
        await agent.get('/api/tickets/operators');
        expect(apiClient.mock.calls.at(-1)[0].url).toBe('/panel/tickets/operators');
    });

    test('streams UUID attachment downloads with safe headers', async () => {
        apiClient.mockResolvedValueOnce({
            status: 200,
            headers: {
                'content-type': 'application/pdf',
                'content-disposition': 'attachment; filename="report.pdf"',
                'content-length': '4',
            },
            data: Readable.from([Buffer.from('data')]),
        });
        const result = await request(buildApp({ username: 'admin', role: 'admin' }))
            .get(`/api/tickets/attachments/${uuid}/download`)
            .set('Range', 'bytes=0-3');
        expect(result.status).toBe(200);
        expect(result.headers['content-type']).toBe('application/pdf');
        expect(result.headers['content-disposition']).toBe('attachment; filename="report.pdf"');
        expect(result.headers['x-content-type-options']).toBe('nosniff');
        expect(result.headers['cache-control']).toBe('private, no-store');
        expect(result.body.toString()).toBe('data');
        const call = apiClient.mock.calls.at(-1);
        expect(call[0]).toEqual(expect.objectContaining({
            method: 'get',
            url: `/panel/ticket-attachments/${uuid}/download`,
            responseType: 'stream',
            headers: expect.objectContaining({ range: 'bytes=0-3' }),
        }));
        expect(signedStatement(call).slice(1, 3)).toEqual(['GET', `/api/panel/ticket-attachments/${uuid}/download`]);
    });

    test('surfaces Go 404s for attachment downloads without leaking bodies', async () => {
        apiClient.mockRejectedValueOnce({
            response: { status: 404, data: { error: 'Attachment not found' } },
        });
        const result = await request(buildApp({ username: 'admin', role: 'admin' }))
            .get(`/api/tickets/attachments/${uuid}/download`);
        expect(result.status).toBe(404);
        expect(String(result.body)).not.toMatch(/storage|path/i);
    });

    test('passes through Go permission and conflict responses', async () => {
        apiClient.mockRejectedValueOnce({ response: { status: 409, data: { error: 'Ticket workflow conflict' } } });
        const result = await request(buildApp({ username: 'admin', role: 'admin' }))
            .post('/api/tickets/7/start').send({});
        expect(result.status).toBe(409);
        expect(result.body.error).toBe('Ticket workflow conflict');

        apiClient.mockRejectedValueOnce({ response: { status: 403, data: { error: 'Insufficient permissions' } } });
        const forbidden = await request(buildApp({ username: 'admin', role: 'admin' }))
            .patch('/api/tickets/7').send({ status: 'resolved' });
        expect(forbidden.status).toBe(403);
    });

    test('unknown subroutes 404 without reaching Go', async () => {
        const result = await request(buildApp({ username: 'admin', role: 'admin' })).get('/api/tickets/7/events');
        expect(result.status).toBe(404);
        expect(result.body.error).toBe('Ticket route not found');
        expect(apiClient).not.toHaveBeenCalled();
    });

    test.each(['helpdesk', 'pro'])('%s principals never reach the Go bridge', async (role) => {
        const result = await request(buildApp({ username: 'blocked', role })).get('/api/tickets');
        expect(result.status).toBe(403);
        expect(apiClient).not.toHaveBeenCalled();
    });

    test('plain users fail closed without a panel access policy', async () => {
        const result = await request(buildApp({ username: 'hd-user', role: 'user' })).post('/api/tickets/7/start').send({});
        expect(result.status).toBe(403);
        expect(apiClient).not.toHaveBeenCalled();
    });

    test('legacy device ticket traffic (/bd) bypasses the operator proxy', async () => {
        const result = await request(buildApp()).get('/api/tickets/bd');
        expect(result.status).not.toBe(403);
        expect(apiClient).not.toHaveBeenCalled();
    });
});
