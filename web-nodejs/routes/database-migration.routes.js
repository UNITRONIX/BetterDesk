'use strict';

const express = require('express');
const router = express.Router();
const { requireAuth, requirePermission } = require('../middleware/auth');
const betterdeskApi = require('../services/betterdeskApi');

router.get(
    '/api/settings/database-status',
    requireAuth,
    requirePermission('server.config'),
    async (req, res) => {
        res.set('Cache-Control', 'no-store');
        const result = await betterdeskApi.getDatabaseStatus();
        if (!result.success) {
            return res.status(result.status || 502).json({
                success: false,
                error: req.t('database_migration.migrate_unavailable'),
            });
        }
        return res.json({ success: true, data: result.data });
    },
);

router.post(
    '/api/settings/database/migrate-postgres',
    requireAuth,
    requirePermission('server.config'),
    async (req, res) => {
        try {
            const data = await betterdeskApi.startDatabaseMigration(req.body || {});
            console.info('[Database migration] SQLite to PostgreSQL migration completed');
            return res.json({ success: true, data });
        } catch (err) {
            const status = Number(err && err.statusCode) || 500;
            if (err?.code === 'database_migration_unsupported_sqlite_data') {
                console.warn('[Database migration] blocked: populated SQLite data is outside the migrator supported schema.');
            }
            const translationKey = err?.code === 'database_migration_target_not_empty'
                ? 'database_migration.migrate_target_not_empty'
                : err?.code === 'database_migration_in_progress'
                    ? 'database_migration.migrate_busy'
                    : err?.code === 'database_migration_broker_update_required'
                        ? 'database_migration.migrate_unavailable'
                        : 'database_migration.migrate_failed';
            return res.status(status).json({
                success: false,
                code: err?.code || 'database_migration_failed',
                error: req.t(translationKey),
            });
        }
    },
);

module.exports = router;
