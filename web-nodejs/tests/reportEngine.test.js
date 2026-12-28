'use strict';

const mockAdapter = {
    getAllActivitySummaries: jest.fn(),
    getTopApps: jest.fn(),
    getAllTickets: jest.fn(),
    getAlertRules: jest.fn(),
    getAlertHistory: jest.fn(),
    getDlpEventStats: jest.fn(),
    getDlpEvents: jest.fn(),
    getAllPeers: jest.fn(),
    getAuditLogs: jest.fn(),
};

jest.mock('../services/dbAdapter', () => ({
    getAdapter: () => mockAdapter,
}));

jest.mock('../services/panelReports', () => ({
    useGo: () => false,
    listFromGo: jest.fn(),
    getFromGo: jest.fn(),
    createInGo: jest.fn(),
    updateInGo: jest.fn(),
    deleteInGo: jest.fn(),
}));

const request = require('supertest');
const { generateReport } = require('../services/reportEngine');
const { createTestApp, withAuth } = require('./helpers');

beforeEach(() => {
    jest.clearAllMocks();
    mockAdapter.getAllActivitySummaries.mockResolvedValue([]);
    mockAdapter.getTopApps.mockResolvedValue([]);
    mockAdapter.getAllTickets.mockResolvedValue([]);
    mockAdapter.getAlertRules.mockResolvedValue([]);
    mockAdapter.getAlertHistory.mockResolvedValue([]);
    mockAdapter.getDlpEventStats.mockResolvedValue({ total: 0, blocked: 0, logged: 0, usb_events: 0, file_events: 0 });
    mockAdapter.getDlpEvents.mockResolvedValue([]);
    mockAdapter.getAllPeers.mockResolvedValue([]);
    mockAdapter.getAuditLogs.mockResolvedValue([]);
});

describe('report engine date filters', () => {
    test('activity report forwards the normalized range and uses real summary fields', async () => {
        mockAdapter.getAllActivitySummaries.mockResolvedValue([
            { device_id: 'dev-1', total_active_secs: 120, idle_seconds: 30, top_apps: null },
        ]);
        mockAdapter.getTopApps.mockResolvedValue([
            { app_name: 'Editor', total_secs: 90, session_count: 2 },
        ]);

        const report = await generateReport('activity', { from: '2026-12-01', to: '2026-12-02' });

        expect(mockAdapter.getAllActivitySummaries).toHaveBeenCalledWith({
            from: '2026-12-01T00:00:00.000Z',
            to: '2026-12-02T23:59:59.999Z',
        });
        expect(report.data.total_active_ms).toBe(120000);
        expect(report.data.total_idle_ms).toBe(30000);
        expect(report.data.top_applications).toEqual([{ name: 'Editor', total_ms: 90000 }]);
    });

    test('ticket report filters rows by creation date and recomputes stats', async () => {
        mockAdapter.getAllTickets.mockResolvedValue([
            { id: 1, status: 'open', category: 'general', priority: 'normal', created_at: '2026-11-20 10:00:00' },
            { id: 2, status: 'closed', category: 'network', priority: 'high', created_at: '2026-12-05T10:00:00Z' },
            { id: 3, status: 'in_progress', category: 'general', priority: 'low', created_at: '2026-12-10T10:00:00Z' },
        ]);

        const report = await generateReport('tickets', { from: '2026-12-01', to: '2026-12-31' });

        expect(report.data.total_tickets).toBe(2);
        expect(report.data.stats).toEqual({ total: 2, open: 0, closed: 1, in_progress: 1 });
        expect(report.data.category_distribution).toEqual({ network: 1, general: 1 });
    });

    test('alert report filters history by triggered_at', async () => {
        mockAdapter.getAlertRules.mockResolvedValue([{ id: 1, enabled: true }]);
        mockAdapter.getAlertHistory.mockResolvedValue([
            { id: 1, rule_id: 1, triggered_at: '2026-11-01 08:00:00' },
            { id: 2, rule_id: 1, triggered_at: '2026-12-10T15:00:00Z' },
        ]);

        const report = await generateReport('alerts', { from: '2026-12-01', to: '2026-12-31' });

        expect(report.data.total_alerts).toBe(1);
        expect(report.data.alerts_per_rule).toEqual({ 1: 1 });
        expect(report.data.recent_alerts).toHaveLength(1);
        expect(report.data.recent_alerts[0].id).toBe(2);
    });

    test('security report filters DLP events and audit logs by date', async () => {
        mockAdapter.getDlpEvents.mockResolvedValue([
            { id: 1, created_at: '2026-12-10T10:00:00Z', details: '{}' },
        ]);
        mockAdapter.getAuditLogs.mockResolvedValue([
            { id: 1, action: 'old', created_at: '2026-11-10T10:00:00Z' },
            { id: 2, action: 'new', created_at: '2026-12-10T10:00:00Z' },
        ]);

        const report = await generateReport('security', { from: '2026-12-01', to: '2026-12-31' });

        expect(mockAdapter.getDlpEvents).toHaveBeenCalledWith(expect.objectContaining({
            from: '2026-12-01T00:00:00.000Z',
            to: '2026-12-31T23:59:59.999Z',
        }));
        expect(report.data.audit_log_count).toBe(1);
        expect(report.data.recent_audit.map((row) => row.action)).toEqual(['new']);
    });
});

describe('reports route permissions', () => {
    const reportsRoutes = require('../routes/reports.routes');

    function grant(perms) {
        return (req, _res, next) => {
            req.permissionContextLoaded = true;
            req.effectivePermissions = new Set(perms);
            next();
        };
    }

    test('read endpoints require metrics.view and write endpoints require report.manage', async () => {
        const app = createTestApp();
        withAuth(app, { id: 2, username: 'viewer1', role: 'viewer' });
        app.use(grant(['metrics.view']));
        app.use('/api/reports', reportsRoutes);

        const readRes = await request(app).get('/api/reports/types');
        expect(readRes.status).toBe(200);

        const writeRes = await request(app).post('/api/reports/save').send({ type: 'devices' });
        expect(writeRes.status).toBe(403);
    });

    test('a user without metrics.view cannot read reports', async () => {
        const app = createTestApp();
        withAuth(app, { id: 3, username: 'nobody', role: 'viewer' });
        app.use(grant(['device.view']));
        app.use('/api/reports', reportsRoutes);

        const res = await request(app).get('/api/reports/types');
        expect(res.status).toBe(403);
    });

    test('global admin has report.manage in the fallback permission map', () => {
        const { roleHasPermission } = require('../middleware/auth');
        expect(roleHasPermission('global_admin', 'report.manage')).toBe(true);
        expect(roleHasPermission('viewer', 'report.manage')).toBe(false);
    });
});
