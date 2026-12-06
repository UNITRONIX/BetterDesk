/**
 * BetterDesk Console — Reports API Routes
 *
 * Generates on-demand and saved reports from aggregated data across
 * all modules: devices, activity, security/DLP, tickets, network,
 * inventory, and alerts.
 *
 * Endpoints:
 *
 * Admin-facing (web console session):
 *   GET    /api/reports/types            — List available report types
 *   POST   /api/reports/generate         — Generate a report on-demand
 *   POST   /api/reports/generate/csv     — Generate and download CSV
 *   GET    /api/reports/saved            — List saved reports
 *   GET    /api/reports/saved/:id        — Get a saved report
 *   POST   /api/reports/save             — Generate and save a report
 *   DELETE /api/reports/saved/:id        — Delete a saved report
 *
 * @author  UNITRONIX
 * @version 1.0.0
 */

'use strict';

const express = require('express');
const router = express.Router();
const { getAdapter } = require('../services/dbAdapter');
const { generateReport, listReportTypes, toCsv } = require('../services/reportEngine');
const { isSuperAdminRole } = require('../middleware/auth');
const panelReports = require('../services/panelReports');

function respondReportsError(res, err, label) {
    if (err && err.fromGo) {
        return res.status(err.status || 502).json({ error: err.message || 'Reports service request failed' });
    }
    console.error(`[Reports] ${label}:`, err.message);
    return res.status(500).json({ error: 'Failed to process report request' });
}

// ---------------------------------------------------------------------------
//  Auth middleware
// ---------------------------------------------------------------------------

function requireSession(req, res, next) {
    if (req.session && req.session.user) return next();
    return res.status(401).json({ error: 'Authentication required' });
}

function requireAdmin(req, res, next) {
    const role = req.session && req.session.user && req.session.user.role;
    if (isSuperAdminRole(role) || role === 'global_admin') return next();
    return res.status(403).json({ error: 'Admin access required' });
}

// =========================================================================
//  Report types
// =========================================================================

/**
 * GET /api/reports/types
 */
router.get('/types', requireSession, (_req, res) => {
    res.json(listReportTypes());
});

// =========================================================================
//  On-demand generation
// =========================================================================

/**
 * POST /api/reports/generate
 * Body: { type, from?, to?, device_id?, limit? }
 */
router.post('/generate', requireSession, async (req, res) => {
    try {
        const { type, from, to, device_id, limit } = req.body;
        if (!type) return res.status(400).json({ error: 'Report type is required' });
        const report = await generateReport(type, { from, to, device_id, limit });
        res.json(report);
    } catch (err) {
        console.error('[Reports] generate error:', err.message);
        if (err.message.startsWith('Unknown report type')) {
            return res.status(400).json({ error: err.message });
        }
        res.status(500).json({ error: 'Failed to generate report' });
    }
});

/**
 * POST /api/reports/generate/csv
 * Body: { type, from?, to?, device_id?, limit?, section? }
 * section: key inside data to flatten for CSV (e.g. "targets", "top_applications")
 */
router.post('/generate/csv', requireSession, async (req, res) => {
    try {
        const { type, from, to, device_id, limit, section } = req.body;
        if (!type) return res.status(400).json({ error: 'Report type is required' });
        const report = await generateReport(type, { from, to, device_id, limit });

        // Determine rows to export
        let rows;
        if (section && report.data[section] && Array.isArray(report.data[section])) {
            rows = report.data[section];
        } else {
            // Flatten top-level scalars into a single row
            const flat = {};
            for (const [k, v] of Object.entries(report.data)) {
                if (typeof v !== 'object' || v === null) {
                    flat[k] = v;
                }
            }
            rows = Object.keys(flat).length > 0 ? [flat] : [];
        }

        const csv = toCsv(rows);
        const filename = `betterdesk_${type}_${new Date().toISOString().slice(0, 10)}.csv`;
        res.setHeader('Content-Type', 'text/csv; charset=utf-8');
        res.setHeader('Content-Disposition', `attachment; filename="${filename}"`);
        res.send(csv);
    } catch (err) {
        console.error('[Reports] CSV export error:', err.message);
        res.status(500).json({ error: 'Failed to export CSV' });
    }
});

// =========================================================================
//  Saved reports
// =========================================================================

/**
 * GET /api/reports/saved
 */
router.get('/saved', requireSession, async (req, res) => {
    try {
        if (panelReports.useGo()) {
            const fromGo = await panelReports.listFromGo(req);
            if (fromGo !== null) return res.json(fromGo);
        }
        const db = getAdapter();
        const reports = await db.getSavedReports();
        res.json(reports);
    } catch (err) {
        respondReportsError(res, err, 'get saved error');
    }
});

/**
 * GET /api/reports/saved/:id
 */
router.get('/saved/:id', requireSession, async (req, res) => {
    try {
        let report = null;
        if (panelReports.useGo()) report = await panelReports.getFromGo(Number(req.params.id), req);
        if (report === null) {
            const db = getAdapter();
            report = await db.getSavedReportById(Number(req.params.id));
        }
        if (!report) return res.status(404).json({ error: 'Saved report not found' });
        // Parse payload
        report.payload = typeof report.payload === 'string'
            ? JSON.parse(report.payload) : (report.payload || {});
        res.json(report);
    } catch (err) {
        respondReportsError(res, err, 'get saved/:id error');
    }
});

/**
 * POST /api/reports/save
 * Body: { type, title?, from?, to?, device_id?, limit? }
 * Generates the report and saves it.
 */
router.post('/save', requireAdmin, async (req, res) => {
    try {
        const { type, title, from, to, device_id, limit } = req.body;
        if (!type) return res.status(400).json({ error: 'Report type is required' });
        const report = await generateReport(type, { from, to, device_id, limit });

        const payload = {
            title: title || `${report.label} — ${report.generated_at}`,
            report_type: type,
            filters: JSON.stringify(report.filters || {}),
            payload: JSON.stringify(report.data),
            created_by: req.session.user.username,
        };
        let saved = null;
        if (panelReports.useGo()) saved = await panelReports.createInGo(payload, req);
        if (saved === null) {
            const db = getAdapter();
            saved = await db.createSavedReport(payload);
        }
        if (!saved || !saved.id) {
            const error = new Error('Reports service returned an invalid save response');
            error.status = 502;
            error.fromGo = true;
            throw error;
        }

        res.status(201).json(saved);
    } catch (err) {
        respondReportsError(res, err, 'save error');
    }
});

/**
 * PATCH /api/reports/saved/:id — Update a saved report snapshot.
 */
router.patch('/saved/:id', requireAdmin, async (req, res) => {
    try {
        const id = Number(req.params.id);
        if (!Number.isSafeInteger(id) || id < 1) return res.status(400).json({ error: 'Invalid report id' });
        const payload = {};
        for (const key of ['title', 'report_type', 'filters', 'payload']) {
            if (req.body && req.body[key] !== undefined) {
                const value = req.body[key];
                if (key === 'title' || key === 'report_type') {
                    if (typeof value !== 'string' || !value.trim() || value.length > (key === 'title' ? 200 : 100)) {
                        return res.status(400).json({ error: `${key} is invalid` });
                    }
                    payload[key] = value.trim();
                } else {
                    try {
                        const serialized = typeof value === 'string' ? value : JSON.stringify(value);
                        JSON.parse(serialized);
                        payload[key] = serialized;
                    } catch (_) {
                        return res.status(400).json({ error: `${key} must contain valid JSON` });
                    }
                }
            }
        }
        if (!Object.keys(payload).length) return res.status(400).json({ error: 'At least one field is required' });
        if (panelReports.useGo()) {
            const fromGo = await panelReports.updateInGo(id, payload, req);
            if (fromGo !== null) return res.json({ ok: true });
        }
        const db = getAdapter();
        const current = await db.getSavedReportById(id);
        if (!current) return res.status(404).json({ error: 'Saved report not found' });
        // Keep the rollback writer restricted to the same explicit fields.
        if (typeof db.updateSavedReport === 'function') {
            const updated = await db.updateSavedReport(id, payload);
            if (!updated) return res.status(404).json({ error: 'Saved report not found' });
        } else {
            return res.status(501).json({ error: 'Saved report updates are not supported by this database adapter' });
        }
        res.json({ ok: true });
    } catch (err) {
        respondReportsError(res, err, 'update saved report error');
    }
});

/**
 * DELETE /api/reports/saved/:id
 */
router.delete('/saved/:id', requireAdmin, async (req, res) => {
    try {
        if (panelReports.useGo()) {
            const fromGo = await panelReports.deleteInGo(Number(req.params.id), req);
            if (fromGo !== null) {
                if (fromGo && fromGo.success === false) return res.status(500).json({ error: 'Failed to delete report' });
                return res.json({ ok: true });
            }
        }
        const db = getAdapter();
        const ok = await db.deleteSavedReport(Number(req.params.id));
        if (!ok) return res.status(404).json({ error: 'Report not found' });
        res.json({ ok: true });
    } catch (err) {
        respondReportsError(res, err, 'delete saved error');
    }
});

module.exports = router;
