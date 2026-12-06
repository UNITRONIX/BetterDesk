'use strict';

const express = require('express');
const request = require('supertest');

jest.mock('../services/betterdeskApi', () => ({
    getDatabaseStatus: jest.fn(),
    startDatabaseMigration: jest.fn(),
}));
jest.mock('../services/database', () => ({
    logAction: jest.fn().mockResolvedValue(undefined),
}));

const betterdeskApi = require('../services/betterdeskApi');
const migrationRoutes = require('../routes/database-migration.routes');

function createApp(role) {
    const app = express();
    app.use(express.json());
    app.use((req, _res, next) => {
        req.session = role ? { userId: 7, user: { role } } : null;
        req.t = (key) => key;
        next();
    });
    app.use(migrationRoutes);
    return app;
}

describe('database migration routes', () => {
    beforeEach(() => jest.clearAllMocks());

    it('requires authentication for database status', async () => {
        const response = await request(createApp(null)).get('/api/settings/database-status');
        expect(response.status).toBe(401);
        expect(betterdeskApi.getDatabaseStatus).not.toHaveBeenCalled();
    });

    it('requires server configuration permission for status and migration', async () => {
        const app = createApp('viewer');
        const statusResponse = await request(app).get('/api/settings/database-status');
        const migrationResponse = await request(app)
            .post('/api/settings/database/migrate-postgres')
            .send({ host: 'db.example', port: 5432, user: 'operator', database: 'betterdesk' });

        expect(statusResponse.status).toBe(403);
        expect(migrationResponse.status).toBe(403);
        expect(betterdeskApi.getDatabaseStatus).not.toHaveBeenCalled();
        expect(betterdeskApi.startDatabaseMigration).not.toHaveBeenCalled();
    });

    it('proxies status for an authorized server administrator', async () => {
        betterdeskApi.getDatabaseStatus.mockResolvedValue({
            success: true,
            data: {
                engine: 'sqlite',
                activeDevices: 10,
                limit: 10,
                migrationRequired: true,
                migrationAvailable: true,
            },
        });

        const response = await request(createApp('server_admin')).get('/api/settings/database-status');

        expect(response.status).toBe(200);
        expect(response.body.data.migrationRequired).toBe(true);
    });

    it('starts migration only after the permission gate passes', async () => {
        betterdeskApi.startDatabaseMigration.mockResolvedValue({
            backupCreated: true,
            consoleRestartScheduled: true,
        });

        const response = await request(createApp('server_admin'))
            .post('/api/settings/database/migrate-postgres')
            .send({ host: 'db.example', port: 5432, user: 'operator', database: 'betterdesk' });

        expect(response.status).toBe(200);
        expect(betterdeskApi.startDatabaseMigration).toHaveBeenCalledTimes(1);
        expect(response.body.data.backupCreated).toBe(true);
    });
});
