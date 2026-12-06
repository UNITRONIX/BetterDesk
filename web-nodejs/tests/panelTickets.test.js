'use strict';

const mockApi = {
    listPanelTickets: jest.fn(),
    getPanelTicket: jest.fn(),
    createPanelTicket: jest.fn(),
    updatePanelTicket: jest.fn(),
    deletePanelTicket: jest.fn(),
    getPanelTicketStats: jest.fn(),
    listPanelTicketComments: jest.fn(),
    createPanelTicketComment: jest.fn(),
    listPanelTicketAttachments: jest.fn(),
    createPanelTicketAttachment: jest.fn(),
    getPanelTicketAttachment: jest.fn(),
};

jest.mock('../services/betterdeskApi', () => mockApi);
jest.mock('../services/panelTrust', () => ({
    panelTrustEnabled: () => false,
    identityFromRequest: () => null,
    panelTrustHeaders: () => ({}),
}));

const panelTickets = require('../services/panelTickets');

describe('panel ticket owner switch', () => {
    const original = process.env.BACKEND_PANEL_TICKETS;

    afterEach(() => {
        jest.clearAllMocks();
        if (original === undefined) delete process.env.BACKEND_PANEL_TICKETS;
        else process.env.BACKEND_PANEL_TICKETS = original;
    });

    it('defaults to Go and supports the Node rollback flag', () => {
        delete process.env.BACKEND_PANEL_TICKETS;
        expect(panelTickets.panelTicketsOwner()).toBe('go');
        expect(panelTickets.writesGoToGo()).toBe(true);

        process.env.BACKEND_PANEL_TICKETS = 'node';
        expect(panelTickets.panelTicketsOwner()).toBe('node');
        expect(panelTickets.writesGoToGo()).toBe(false);
    });

    it('treats unknown values as Go', () => {
        process.env.BACKEND_PANEL_TICKETS = 'sqlite';
        expect(panelTickets.panelTicketsOwner()).toBe('go');
    });

    it.each([404, 501, 503])('falls back for Go endpoint status %s', async (status) => {
        mockApi.getPanelTicketStats.mockResolvedValue({
            success: false,
            error: 'Go endpoint is unavailable',
            status,
        });
        expect(await panelTickets.getTicketStatsFromGo()).toBeNull();
    });

    it('surfaces permission and validation errors without fallback', async () => {
        mockApi.createPanelTicket.mockResolvedValue({
            success: false,
            error: 'Insufficient permissions',
            status: 403,
        });
        await expect(panelTickets.createTicketInGo({ title: 'Denied' })).rejects.toMatchObject({
            message: 'Insufficient permissions',
            status: 403,
            fromGo: true,
        });
    });

    it('does not fallback for ambiguous transport failures', async () => {
        mockApi.createPanelTicket.mockRejectedValue(new Error('timeout'));
        await expect(panelTickets.createTicketInGo({ title: 'May have reached Go' })).rejects.toMatchObject({
            message: 'timeout',
            status: 502,
            fromGo: true,
        });
    });

    it('returns the Go ticket with panel-compatible details', async () => {
        mockApi.getPanelTicket.mockResolvedValue({
            success: true,
            data: {
                ticket: { id: 8, title: 'Printer' },
                comments: [{ id: 2 }],
                attachments: [],
            },
        });
        expect(await panelTickets.getTicketFromGo(8)).toEqual({
            id: 8,
            title: 'Printer',
            comments: [{ id: 2 }],
            attachments: [],
        });
    });
});
