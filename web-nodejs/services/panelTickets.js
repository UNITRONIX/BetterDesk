'use strict';

/**
 * Ticket ownership switch for strangler stage P5.
 *
 * Go is the default writer. BACKEND_PANEL_TICKETS=node restores the console
 * writer. When Go does not yet expose an endpoint (404/501/503), callers may
 * use the existing Node adapter; permission and validation responses are
 * surfaced and never retried through a second writer.
 */

const config = require('../config/config');
const betterdeskApi = require('./betterdeskApi');
const panelTrust = require('./panelTrust');

const OWNER_GO = 'go';
const OWNER_NODE = 'node';

function panelTicketsOwner() {
    const raw = String(process.env.BACKEND_PANEL_TICKETS || config.backendPanelTickets || OWNER_GO)
        .trim()
        .toLowerCase();
    return raw === OWNER_NODE ? OWNER_NODE : OWNER_GO;
}

function writesGoToGo() {
    return panelTicketsOwner() === OWNER_GO;
}

function isUnavailable(result) {
    return !!result && [404, 501, 503].includes(Number(result.status));
}

function panelConfig(method, path, req) {
    if (!req) return undefined;
    const identity = panelTrust.identityFromRequest(req);
    if (!panelTrust.panelTrustEnabled() || !identity) {
        const error = new Error('Panel trust bridge is not configured');
        error.status = 503;
        error.fromGo = true;
        throw error;
    }
    const headers = panelTrust.panelTrustHeaders(identity, method, `/api${path}`);
    return Object.keys(headers).length ? { headers } : undefined;
}

async function callGo(name, ...args) {
    const fn = betterdeskApi[name];
    if (typeof fn !== 'function') return null;
    try {
        return await fn(...args);
    } catch (err) {
        return { success: false, error: err.message, status: err.response?.status };
    }
}

function unwrap(result, fallbackData) {
    if (!result) return null;
    if (isUnavailable(result)) return null;
    if (result.success) return result.data === undefined ? fallbackData : result.data;
    const error = new Error(result.error || 'Go ticket service request failed');
    error.status = result.status || 502;
    error.fromGo = true;
    throw error;
}

async function listTicketsFromGo(filters, req) {
    const result = await callGo(
        'listPanelTickets',
        filters || {},
        panelConfig('GET', '/panel/tickets', req),
    );
    const data = unwrap(result);
    if (data === null) return null;
    if (!data || !Array.isArray(data.tickets)) {
        const error = new Error('Go ticket service returned an invalid list');
        error.status = 502;
        error.fromGo = true;
        throw error;
    }
    return data;
}

async function getTicketFromGo(id, req) {
    const result = await callGo(
        'getPanelTicket',
        id,
        panelConfig('GET', `/panel/tickets/${encodeURIComponent(id)}`, req),
    );
    const data = unwrap(result);
    if (data === null) return null;
    if (data && data.ticket) {
        return {
            ...data.ticket,
            comments: Array.isArray(data.comments) ? data.comments : [],
            attachments: Array.isArray(data.attachments) ? data.attachments : [],
        };
    }
    return data;
}

async function createTicketInGo(payload, req) {
    const result = await callGo(
        'createPanelTicket',
        payload,
        panelConfig('POST', '/panel/tickets', req),
    );
    const data = unwrap(result);
    return data === null ? null : (data && data.ticket ? data.ticket : data);
}

async function updateTicketInGo(id, payload, req) {
    const result = await callGo(
        'updatePanelTicket',
        id,
        payload,
        panelConfig('PATCH', `/panel/tickets/${encodeURIComponent(id)}`, req),
    );
    return unwrap(result);
}

async function deleteTicketInGo(id, req) {
    const result = await callGo(
        'deletePanelTicket',
        id,
        panelConfig('DELETE', `/panel/tickets/${encodeURIComponent(id)}`, req),
    );
    const data = unwrap(result);
    return data === null ? null : true;
}

async function getTicketStatsFromGo(req) {
    const result = await callGo(
        'getPanelTicketStats',
        panelConfig('GET', '/panel/tickets/stats', req),
    );
    return unwrap(result);
}

async function listCommentsFromGo(id, req) {
    const result = await callGo(
        'listPanelTicketComments',
        id,
        panelConfig('GET', `/panel/tickets/${encodeURIComponent(id)}/comments`, req),
    );
    const data = unwrap(result);
    if (data === null) return null;
    return Array.isArray(data.comments) ? data.comments : [];
}

async function createCommentInGo(id, payload, req) {
    const result = await callGo(
        'createPanelTicketComment',
        id,
        payload,
        panelConfig('POST', `/panel/tickets/${encodeURIComponent(id)}/comments`, req),
    );
    return unwrap(result);
}

async function listAttachmentsFromGo(id, req) {
    const result = await callGo(
        'listPanelTicketAttachments',
        id,
        panelConfig('GET', `/panel/tickets/${encodeURIComponent(id)}/attachments`, req),
    );
    const data = unwrap(result);
    if (data === null) return null;
    return Array.isArray(data.attachments) ? data.attachments : [];
}

async function createAttachmentInGo(id, payload, req) {
    const result = await callGo(
        'createPanelTicketAttachment',
        id,
        payload,
        panelConfig('POST', `/panel/tickets/${encodeURIComponent(id)}/attachments`, req),
    );
    const data = unwrap(result);
    return data === null ? null : (data && data.attachment ? data.attachment : data);
}

async function getAttachmentFromGo(id, req) {
    const result = await callGo(
        'getPanelTicketAttachment',
        id,
        panelConfig('GET', `/panel/ticket-attachments/${encodeURIComponent(id)}`, req),
    );
    const data = unwrap(result);
    return data === null ? null : (data && data.attachment ? data.attachment : data);
}

module.exports = {
    OWNER_GO,
    OWNER_NODE,
    panelTicketsOwner,
    writesGoToGo,
    isUnavailable,
    listTicketsFromGo,
    getTicketFromGo,
    createTicketInGo,
    updateTicketInGo,
    deleteTicketInGo,
    getTicketStatsFromGo,
    listCommentsFromGo,
    createCommentInGo,
    listAttachmentsFromGo,
    createAttachmentInGo,
    getAttachmentFromGo,
};
