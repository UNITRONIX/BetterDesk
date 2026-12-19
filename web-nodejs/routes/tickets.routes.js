/**
 * BetterDesk Console — Helpdesk / Ticketing API Routes
 *
 * Full CRUD for tickets, comments, attachments, and statistics.
 * Tickets can be created from the web console (admin/operator) or
 * from the desktop agent (via bearer token).
 *
 * Endpoints:
 *   GET    /api/tickets           — List tickets (with filters)
 *   GET    /api/tickets/stats     — Ticket statistics
 *   POST   /api/tickets           — Create ticket
 *   GET    /api/tickets/:id       — Get ticket detail (+ comments + attachments)
 *   PATCH  /api/tickets/:id       — Update ticket (status, priority, assign, etc.)
 *   DELETE /api/tickets/:id       — Delete ticket
 *   POST   /api/tickets/:id/comments   — Add comment
 *   GET    /api/tickets/:id/comments   — List comments
 *   POST   /api/tickets/:id/attachments — Upload attachment
 *   GET    /api/tickets/:id/attachments — List attachments
 *   GET    /api/tickets/attachments/:aid — Download attachment
 *
 * Device-facing (agent creates ticket via token):
 *   POST   /api/bd/tickets        — Create ticket from agent
 *   GET    /api/bd/tickets        — List own tickets
 *
 * @author UNITRONIX
 * @version 1.0.0
 */

'use strict';

const express = require('express');
const { resolveChildPath, resolvePathWithinRoot } = require('../lib/safePath');
const router = express.Router();
const path = require('path');
const fs = require('fs');
const crypto = require('crypto');
const { getAdapter } = require('../services/dbAdapter');
const { uploadLimiter, fileAccessLimiter } = require('../middleware/rateLimiter');
const panelTickets = require('../services/panelTickets');

function respondTicketError(res, err, label) {
    if (err && err.fromGo) {
        return res.status(err.status || 502).json({ error: err.message || 'Ticket service request failed' });
    }
    console.error(`[Tickets] ${label}:`, err.message);
    return res.status(500).json({ error: 'Internal server error' });
}

// ---------------------------------------------------------------------------
//  Config
// ---------------------------------------------------------------------------

const UPLOAD_DIR = path.join(__dirname, '..', 'data', 'attachments');

function confinedAttachmentPath(storagePath) {
    return resolvePathWithinRoot(storagePath, UPLOAD_DIR);
}

// Ensure upload directory exists
if (!fs.existsSync(UPLOAD_DIR)) {
    fs.mkdirSync(UPLOAD_DIR, { recursive: true });
}

// Max attachment size: 25 MB
const MAX_ATTACHMENT_SIZE = 25 * 1024 * 1024;

// Valid statuses and priorities
const VALID_STATUSES = ['open', 'in_progress', 'resolved', 'closed'];
const VALID_PRIORITIES = ['low', 'medium', 'high', 'critical'];
const VALID_CATEGORIES = ['general', 'hardware', 'software', 'network', 'access', 'other'];

// ---------------------------------------------------------------------------
//  SLA defaults (hours per priority)
// ---------------------------------------------------------------------------

const SLA_HOURS = {
    critical: 4,
    high: 8,
    medium: 24,
    low: 72,
};

function calculateSlaDue(priority) {
    const hours = SLA_HOURS[priority] || SLA_HOURS.medium;
    const due = new Date();
    due.setHours(due.getHours() + hours);
    return due.toISOString();
}

// ---------------------------------------------------------------------------
//  Auth middleware
// ---------------------------------------------------------------------------

function requireAuth(req, res, next) {
    if (req.session && req.session.user) {
        const permission = ['GET', 'HEAD', 'OPTIONS'].includes(req.method) ? 'helpdesk.read' : 'helpdesk.write';
        if (require('../middleware/auth').requestHasPermission(req, permission)) return next();
        return res.status(403).json({ error: 'Insufficient permissions' });
    }
    return res.status(401).json({ error: 'Authentication required' });
}

function requireAdminOrOperator(req, res, next) {
    if (!req.session || !req.session.user) {
        return res.status(401).json({ error: 'Authentication required' });
    }
    if (require('../middleware/auth').requestHasPermission(req, 'helpdesk.write')) {
        return next();
    }
    return res.status(403).json({ error: 'Insufficient permissions' });
}

async function proxyOperatorTicket(req, res, next) {
    if (req.path === '/bd') return next();
    return requireAuth(req, res, async () => {
        const panelTrust = require('../services/panelTrust');
        if (!panelTrust.panelTrustEnabled()) return res.status(503).json({ error: 'Panel trust bridge is not configured' });
        const identity = panelTrust.identityFromRequest(req);
        if (!identity || identity.orgId) return res.status(403).json({ error: 'Operator console account required' });
        let url;
        let download = false;
        if (req.path === '/' || req.path === '/stats' || req.path === '/operators') {
            url = '/panel/tickets' + (req.path === '/' ? '' : req.path);
        } else if (/^\/\d+(?:\/(?:start|helpers|comments|attachments))?$/.test(req.path)) {
            url = '/panel/tickets' + req.path;
        } else if (/^\/attachments\/[0-9a-f-]{36}\/download$/.test(req.path) && req.method === 'GET') {
            url = '/panel/ticket-attachments/' + req.path.split('/')[2] + '/download';
            download = true;
        } else if (/^\/attachments\/\d+$/.test(req.path) && req.method === 'GET') {
            return next();
        } else {
            return res.status(404).json({ error: 'Ticket route not found' });
        }
        const options = {
            method: req.method.toLowerCase(), url,
            headers: panelTrust.panelTrustHeaders(identity, req.method, `/api${url}`),
            params: req.method === 'GET' ? req.query : undefined,
            data: req.method === 'GET' ? undefined : req.body,
            responseType: download ? 'stream' : 'json'
        };
        if (download) {
            for (const header of ['range', 'if-range']) if (req.headers[header]) options.headers[header] = req.headers[header];
        }
        try {
            const response = await require('../services/betterdeskApi').apiClient(options);
            if (download) {
                res.status(response.status);
                for (const name of ['content-type', 'content-disposition', 'content-length', 'content-range', 'accept-ranges']) {
                    if (response.headers[name]) res.setHeader(name, response.headers[name]);
                }
                res.setHeader('X-Content-Type-Options', 'nosniff');
                res.setHeader('Cache-Control', 'private, no-store');
                response.data.on('error', () => res.destroy());
                res.on('close', () => response.data.destroy());
                return response.data.pipe(res);
            }
            const data = response.data;
            if (data?.ticket && req.method === 'GET') return res.status(response.status).json({ ...data.ticket, comments: data.comments, attachments: data.attachments, history: data.history, capabilities: data.capabilities, time: data.time });
            return res.status(response.status).json(data);
        } catch (error) {
            error.response?.data?.destroy?.();
            const data = !download && error.response?.data;
            return res.status(error.response?.status || 502).json(data && typeof data === 'object' ? data : { error: 'Ticket service request failed' });
        }
    });
}

router.use(proxyOperatorTicket);

// ---------------------------------------------------------------------------
//  Admin/Operator endpoints
// ---------------------------------------------------------------------------

/**
 * GET /api/tickets — List tickets (with filters).
 * Query params: status, priority, category, assigned_to, device_id, search
 */
router.get('/', requireAuth, async (req, res) => {
    try {
        const filters = {};
        for (const key of ['status', 'priority', 'category', 'assigned_to', 'device_id', 'search']) {
            if (req.query[key]) filters[key] = req.query[key];
        }
        // Viewers can only see tickets assigned to them
        if (req.session.user.role === 'viewer') {
            filters.assigned_to = req.session.user.username;
        }
        if (panelTickets.writesGoToGo()) {
            const fromGo = await panelTickets.listTicketsFromGo(filters, req);
            if (fromGo !== null) return res.json(fromGo);
        }
        const adapter = getAdapter();
        const tickets = await adapter.getAllTickets(filters);
        res.json({ tickets, total: tickets.length });
    } catch (err) {
        respondTicketError(res, err, 'List error');
    }
});

/**
 * GET /api/tickets/stats — Ticket statistics.
 */
router.get('/stats', requireAuth, async (req, res) => {
    try {
        if (panelTickets.writesGoToGo()) {
            const fromGo = await panelTickets.getTicketStatsFromGo(req);
            if (fromGo !== null) return res.json(fromGo);
        }
        const adapter = getAdapter();
        const stats = await adapter.getTicketStats();
        res.json(stats);
    } catch (err) {
        respondTicketError(res, err, 'Stats error');
    }
});

/**
 * POST /api/tickets — Create ticket.
 */
router.post('/', uploadLimiter, requireAdminOrOperator, async (req, res) => {
    try {
        const { title, description, priority, category, device_id, assigned_to } = req.body;

        if (!title || !title.trim()) {
            return res.status(400).json({ error: 'Title is required' });
        }
        if (priority && !VALID_PRIORITIES.includes(priority)) {
            return res.status(400).json({ error: `Invalid priority. Valid: ${VALID_PRIORITIES.join(', ')}` });
        }
        if (category && !VALID_CATEGORIES.includes(category)) {
            return res.status(400).json({ error: `Invalid category. Valid: ${VALID_CATEGORIES.join(', ')}` });
        }

        const effectivePriority = priority || 'medium';
        const payload = {
            title: title.trim(),
            description: description || '',
            priority: effectivePriority,
            category: category || 'general',
            device_id: device_id || null,
            assigned_to: assigned_to || null,
            sla_due_at: calculateSlaDue(effectivePriority),
        };
        let adapter = null;
        let ticket = null;
        if (panelTickets.writesGoToGo()) {
            ticket = await panelTickets.createTicketInGo(payload, req);
        }
        if (ticket === null) {
            adapter = getAdapter();
            ticket = await adapter.createTicket({
                title: payload.title,
                description: payload.description,
                priority: payload.priority,
                category: payload.category,
                deviceId: payload.device_id,
                createdBy: req.session.user.username,
                assignedTo: payload.assigned_to,
                slaDueAt: payload.sla_due_at,
            });
        }
        // Log audit
        try {
            adapter = adapter || getAdapter();
            await adapter.logAction(
                req.session.user.id,
                'ticket_created',
                `Ticket #${ticket.id}: ${title}`,
                req.ip
            );
        } catch (_) { /* ignore */ }

        console.log(`[Tickets] #${ticket.id} created by ${req.session.user.username}: ${title}`);
        res.status(201).json({ success: true, ticket });
    } catch (err) {
        respondTicketError(res, err, 'Create error');
    }
});

/**
 * GET /api/tickets/:id — Get ticket detail (with comments and attachments).
 */
router.get('/:id(\\d+)', requireAuth, async (req, res) => {
    try {
        if (panelTickets.writesGoToGo()) {
            const fromGo = await panelTickets.getTicketFromGo(+req.params.id, req);
            if (fromGo !== null) {
                if (req.session.user.role === 'viewer') {
                    fromGo.comments = (fromGo.comments || []).filter(c => !c.is_internal);
                }
                return res.json(fromGo);
            }
        }
        const adapter = getAdapter();
        const ticket = await adapter.getTicketById(+req.params.id);
        if (!ticket) {
            return res.status(404).json({ error: 'Ticket not found' });
        }

        const comments = await adapter.getTicketComments(ticket.id);
        const attachments = await adapter.getTicketAttachments(ticket.id);

        // Filter internal comments for viewers
        const filteredComments = req.session.user.role === 'viewer'
            ? comments.filter(c => !c.is_internal)
            : comments;

        res.json({
            ...ticket,
            comments: filteredComments,
            attachments: attachments.map(a => ({
                id: a.id,
                filename: a.filename,
                mimetype: a.mimetype,
                size_bytes: a.size_bytes,
                uploaded_by: a.uploaded_by,
                created_at: a.created_at,
            })),
        });
    } catch (err) {
        respondTicketError(res, err, 'Detail error');
    }
});

/**
 * PATCH /api/tickets/:id — Update ticket.
 */
router.patch('/:id(\\d+)', requireAdminOrOperator, async (req, res) => {
    try {
        if (panelTickets.writesGoToGo()) {
            const fromGo = await panelTickets.updateTicketInGo(+req.params.id, req.body || {}, req);
            if (fromGo !== null) {
                try {
                    await getAdapter().logAction(
                        req.session.user.id,
                        'ticket_updated',
                        `Ticket #${req.params.id} updated: ${Object.keys(req.body || {}).join(', ')}`,
                        req.ip
                    );
                } catch (_) { /* audit is best-effort, as on the Node writer */ }
                return res.json({ success: true });
            }
        }
        const adapter = getAdapter();
        const ticket = await adapter.getTicketById(+req.params.id);
        if (!ticket) {
            return res.status(404).json({ error: 'Ticket not found' });
        }

        const { title, description, status, priority, category, assigned_to, sla_due_at } = req.body;

        if (status && !VALID_STATUSES.includes(status)) {
            return res.status(400).json({ error: `Invalid status. Valid: ${VALID_STATUSES.join(', ')}` });
        }
        if (priority && !VALID_PRIORITIES.includes(priority)) {
            return res.status(400).json({ error: `Invalid priority. Valid: ${VALID_PRIORITIES.join(', ')}` });
        }

        const updates = {};
        if (title !== undefined) updates.title = title.trim();
        if (description !== undefined) updates.description = description;
        if (status !== undefined) updates.status = status;
        if (priority !== undefined) updates.priority = priority;
        if (category !== undefined) updates.category = category;
        if (assigned_to !== undefined) updates.assigned_to = assigned_to;
        if (sla_due_at !== undefined) updates.sla_due_at = sla_due_at;

        await adapter.updateTicket(ticket.id, updates);

        // Log audit
        try {
            const changes = Object.keys(updates).join(', ');
            await adapter.logAction(
                req.session.user.id,
                'ticket_updated',
                `Ticket #${ticket.id} updated: ${changes}`,
                req.ip
            );
        } catch (_) { /* ignore */ }

        console.log(`[Tickets] #${ticket.id} updated by ${req.session.user.username}`);
        res.json({ success: true });
    } catch (err) {
        respondTicketError(res, err, 'Update error');
    }
});

/**
 * DELETE /api/tickets/:id — Delete ticket.
 */
router.delete('/:id(\\d+)', uploadLimiter, requireAdminOrOperator, async (req, res) => {
    try {
        const id = +req.params.id;
        if (panelTickets.writesGoToGo()) {
            const goTicket = await panelTickets.getTicketFromGo(id, req);
            if (goTicket !== null) {
                const adapter = getAdapter();
                const attachments = await adapter.getTicketAttachments(id);
                for (const att of attachments) {
                    try {
                        fs.unlinkSync(confinedAttachmentPath(att.storage_path));
                    } catch (_) { /* ignore */ }
                }
                const deleted = await panelTickets.deleteTicketInGo(id, req);
                if (deleted !== null) {
                    try {
                        await adapter.logAction(
                            req.session.user.id,
                            'ticket_deleted',
                            `Ticket #${id}: ${goTicket.title}`,
                            req.ip
                        );
                    } catch (_) { /* ignore */ }
                    return res.json({ success: true });
                }
            }
        }
        const adapter = getAdapter();
        const ticket = await adapter.getTicketById(id);
        if (!ticket) {
            return res.status(404).json({ error: 'Ticket not found' });
        }

        // Delete attachment files from disk
        const attachments = await adapter.getTicketAttachments(ticket.id);
        for (const att of attachments) {
            try {
                fs.unlinkSync(confinedAttachmentPath(att.storage_path));
            } catch (_) { /* ignore */ }
        }

        await adapter.deleteTicket(ticket.id);

        try {
            await adapter.logAction(req.session.user.id, 'ticket_deleted', `Ticket #${ticket.id}: ${ticket.title}`, req.ip);
        } catch (_) { /* ignore */ }

        console.log(`[Tickets] #${ticket.id} deleted by ${req.session.user.username}`);
        res.json({ success: true });
    } catch (err) {
        respondTicketError(res, err, 'Delete error');
    }
});

// ---------------------------------------------------------------------------
//  Comments
// ---------------------------------------------------------------------------

/**
 * POST /api/tickets/:id/comments — Add comment to ticket.
 */
router.post('/:id(\\d+)/comments', uploadLimiter, requireAuth, async (req, res) => {
    try {
        const { body, is_internal } = req.body;
        if (!body || !body.trim()) {
            return res.status(400).json({ error: 'Comment body is required' });
        }
        const internal = req.session.user.role === 'viewer' ? false : !!is_internal;
        if (panelTickets.writesGoToGo()) {
            const fromGo = await panelTickets.createCommentInGo(
                +req.params.id,
                { body: body.trim(), is_internal: internal },
                req,
            );
            if (fromGo !== null) return res.status(201).json(fromGo);
        }
        const adapter = getAdapter();
        const ticket = await adapter.getTicketById(+req.params.id);
        if (!ticket) {
            return res.status(404).json({ error: 'Ticket not found' });
        }

        // Viewers cannot post internal comments
        const comment = await adapter.addTicketComment(
            ticket.id,
            req.session.user.username,
            body.trim(),
            internal
        );

        res.status(201).json({ success: true, comment });
    } catch (err) {
        respondTicketError(res, err, 'Comment error');
    }
});

/**
 * GET /api/tickets/:id/comments — List ticket comments.
 */
router.get('/:id(\\d+)/comments', requireAuth, async (req, res) => {
    try {
        if (panelTickets.writesGoToGo()) {
            const fromGo = await panelTickets.listCommentsFromGo(+req.params.id, req);
            if (fromGo !== null) return res.json({ comments: fromGo });
        }
        const adapter = getAdapter();
        const comments = await adapter.getTicketComments(+req.params.id);
        const filtered = req.session.user.role === 'viewer'
            ? comments.filter(c => !c.is_internal)
            : comments;
        res.json({ comments: filtered });
    } catch (err) {
        respondTicketError(res, err, 'Comments list error');
    }
});

// ---------------------------------------------------------------------------
//  Attachments
// ---------------------------------------------------------------------------

/**
 * POST /api/tickets/:id/attachments — Upload attachment.
 * Expects multipart/form-data or raw binary with headers.
 * For simplicity, accepts base64-encoded body: { filename, data }
 */
router.post('/:id(\\d+)/attachments', uploadLimiter, requireAdminOrOperator, async (req, res) => {
    let pendingFilePath = null;
    try {
        const id = +req.params.id;
        let adapter = null;
        let ticket = null;
        if (panelTickets.writesGoToGo()) {
            ticket = await panelTickets.getTicketFromGo(id, req);
        }
        if (ticket === null) {
            adapter = getAdapter();
            ticket = await adapter.getTicketById(id);
        }
        if (!ticket) {
            return res.status(404).json({ error: 'Ticket not found' });
        }

        const { filename, data, mimetype } = req.body;
        if (!filename || !data) {
            return res.status(400).json({ error: 'Filename and data (base64) are required' });
        }

        const buffer = Buffer.from(data, 'base64');
        if (buffer.length > MAX_ATTACHMENT_SIZE) {
            return res.status(413).json({ error: `Attachment too large. Max ${MAX_ATTACHMENT_SIZE / 1048576} MB` });
        }

        // Sanitize filename
        const safeName = filename.replace(/[^a-zA-Z0-9._-]/g, '_');
        const uniqueName = `${ticket.id}_${crypto.randomBytes(16).toString('hex')}`;
        const storagePath = resolveChildPath(UPLOAD_DIR, uniqueName);
        pendingFilePath = storagePath;

        fs.writeFileSync(storagePath, buffer);

        const metadata = {
            filename: safeName,
            mimetype: mimetype || 'application/octet-stream',
            size_bytes: buffer.length,
            storage_path: storagePath,
            uploaded_by: req.session.user.username,
        };
        let att = null;
        if (panelTickets.writesGoToGo()) {
            att = await panelTickets.createAttachmentInGo(ticket.id, metadata, req);
        }
        if (att === null) {
            adapter = adapter || getAdapter();
            att = await adapter.addTicketAttachment(ticket.id, {
                filename: metadata.filename,
                mimetype: metadata.mimetype,
                sizeBytes: metadata.size_bytes,
                storagePath: metadata.storage_path,
                uploadedBy: metadata.uploaded_by,
            });
        }
        pendingFilePath = null;

        console.log(`[Tickets] Attachment ${safeName} uploaded to ticket #${ticket.id}`);
        res.status(201).json({
            success: true,
            attachment: { id: att.id, filename: safeName, size_bytes: buffer.length },
        });
    } catch (err) {
        if (pendingFilePath) {
            try { fs.unlinkSync(confinedAttachmentPath(pendingFilePath)); } catch (_) { /* ignore */ }
        }
        respondTicketError(res, err, 'Attachment upload error');
    }
});

/**
 * GET /api/tickets/:id/attachments — List attachments.
 */
router.get('/:id(\\d+)/attachments', fileAccessLimiter, requireAuth, async (req, res) => {
    try {
        if (panelTickets.writesGoToGo()) {
            const fromGo = await panelTickets.listAttachmentsFromGo(+req.params.id, req);
            if (fromGo !== null) {
                return res.json({
                    attachments: fromGo.map(a => ({
                        id: a.id,
                        filename: a.filename,
                        mimetype: a.mimetype,
                        size_bytes: a.size_bytes,
                        uploaded_by: a.uploaded_by,
                        created_at: a.created_at,
                    })),
                });
            }
        }
        const adapter = getAdapter();
        const attachments = await adapter.getTicketAttachments(+req.params.id);
        res.json({
            attachments: attachments.map(a => ({
                id: a.id,
                filename: a.filename,
                mimetype: a.mimetype,
                size_bytes: a.size_bytes,
                uploaded_by: a.uploaded_by,
                created_at: a.created_at,
            })),
        });
    } catch (err) {
        respondTicketError(res, err, 'Attachments list error');
    }
});

/**
 * GET /api/tickets/attachments/:aid — Download attachment file.
 */
router.get('/attachments/:aid(\\d+)', fileAccessLimiter, requireAuth, async (req, res) => {
    try {
        let att = null;
        if (panelTickets.writesGoToGo()) {
            att = await panelTickets.getAttachmentFromGo(+req.params.aid, req);
            if (att !== null) {
                if (att.checksum) return res.status(404).json({ error: 'Use the UUID download endpoint' });
                const localMetadata = await getAdapter().getAttachmentById(+req.params.aid);
                if (!localMetadata) return res.status(404).json({ error: 'Attachment file missing' });
                att.storage_path = localMetadata.storage_path;
            }
        }
        if (att === null) {
            const adapter = getAdapter();
            att = await adapter.getAttachmentById(+req.params.aid);
        }
        if (!att) {
            return res.status(404).json({ error: 'Attachment not found' });
        }
        const filePath = confinedAttachmentPath(att.storage_path);
        if (!fs.existsSync(filePath)) {
            return res.status(404).json({ error: 'Attachment file missing' });
        }
        res.setHeader('X-Content-Type-Options', 'nosniff');
        res.setHeader('Content-Disposition', require('content-disposition')(att.filename));
        res.setHeader('Content-Type', att.mimetype);
        res.sendFile(filePath);
    } catch (err) {
        respondTicketError(res, err, 'Attachment download error');
    }
});

// ---------------------------------------------------------------------------
//  Device-facing endpoints (agent creates/views tickets via token)
// ---------------------------------------------------------------------------

const db = require('../services/database');
const { requireDeviceToken } = require('../middleware/deviceAuth');

/**
 * POST /api/bd/tickets — Create ticket from desktop agent.
 */
router.post('/bd', requireDeviceToken, async (req, res) => {
    try {
        const { title, description, priority, category } = req.body;

        if (!title || !title.trim()) {
            return res.status(400).json({ error: 'Title is required' });
        }

        const effectivePriority = VALID_PRIORITIES.includes(priority) ? priority : 'medium';
        const effectiveCategory = VALID_CATEGORIES.includes(category) ? category : 'general';

        const payload = {
            title: title.trim(),
            description: description || '',
            priority: effectivePriority,
            category: effectiveCategory,
            device_id: req.deviceId,
            created_by: `agent:${req.deviceId}`,
            assigned_to: null,
            sla_due_at: calculateSlaDue(effectivePriority),
        };
        let ticket = null;
        if (panelTickets.writesGoToGo()) {
            ticket = await panelTickets.createTicketInGo(payload);
        }
        if (ticket === null) {
            const adapter = getAdapter();
            ticket = await adapter.createTicket({
                title: payload.title,
                description: payload.description,
                priority: payload.priority,
                category: payload.category,
                deviceId: payload.device_id,
                createdBy: payload.created_by,
                assignedTo: null,
                slaDueAt: payload.sla_due_at,
            });
        }

        console.log(`[Tickets] #${ticket.id} created by agent ${req.deviceId}: ${title}`);
        res.status(201).json({ success: true, ticket_id: ticket.id });
    } catch (err) {
        respondTicketError(res, err, 'Agent create error');
    }
});

/**
 * GET /api/bd/tickets — List own tickets (agent).
 */
router.get('/bd', requireDeviceToken, async (req, res) => {
    try {
        if (panelTickets.writesGoToGo()) {
            const fromGo = await panelTickets.listTicketsFromGo({ device_id: req.deviceId });
            if (fromGo !== null) return res.json(fromGo);
        }
        const adapter = getAdapter();
        const tickets = await adapter.getAllTickets({ device_id: req.deviceId });
        res.json({ tickets, total: tickets.length });
    } catch (err) {
        respondTicketError(res, err, 'Agent list error');
    }
});

module.exports = router;
