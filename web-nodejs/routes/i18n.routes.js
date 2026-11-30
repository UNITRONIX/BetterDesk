/**
 * BetterDesk Console - i18n API Routes
 */

const express = require('express');
const router = express.Router();
const multer = require('multer');
const path = require('path');
const {
    manager,
    isValidLangCode,
    sanitizeTranslationTree
} = require('../services/i18nService');
const { requireAuth, requirePermission } = require('../middleware/auth');
const db = require('../services/database');

const upload = multer({
    storage: multer.memoryStorage(),
    limits: {
        fileSize: 1024 * 1024 // 1MB max
    },
    fileFilter: (req, file, cb) => {
        const mime = String(file.mimetype || '').toLowerCase();
        const ext = path.extname(file.originalname || '').toLowerCase();
        const okMime = mime === 'application/json'
            || mime === 'application/octet-stream'
            || mime === 'text/plain'
            || mime === '';
        if (okMime && ext === '.json') {
            cb(null, true);
        } else {
            cb(new Error('Only JSON files allowed'), false);
        }
    }
});

/**
 * Resolve language code from upload payload / filename.
 */
function resolveUploadLanguageCode(translations, body, originalname) {
    const meta = translations?._meta || translations?.meta || {};
    const candidates = [
        meta.lang,
        meta.code,
        body?.code,
        typeof originalname === 'string' ? originalname.replace(/\.json$/i, '') : ''
    ];
    for (const raw of candidates) {
        const code = String(raw || '').trim();
        if (isValidLangCode(code)) return code;
    }
    return null;
}

/**
 * GET /languages - Languages list (available)
 */
router.get('/languages', (req, res) => {
    try {
        const languages = manager.getAvailable();
        res.json({
            success: true,
            data: languages,
            list: manager.getAvailableList()
        });
    } catch (err) {
        console.error('Get languages error:', err);
        res.status(500).json({
            success: false,
            error: 'Failed to get languages'
        });
    }
});

/**
 * GET /translations/:code - Get translations for a language
 */
router.get('/translations/:code', (req, res) => {
    try {
        const { code } = req.params;
        if (!isValidLangCode(code)) {
            return res.status(400).json({
                success: false,
                error: 'Invalid language code'
            });
        }

        const translations = manager.getMergedTranslations(code);

        if (!manager.hasLanguage(code)) {
            return res.status(404).json({
                success: false,
                error: 'Language not found'
            });
        }

        res.json({
            success: true,
            data: translations
        });
    } catch (err) {
        console.error('Get translations error:', err);
        res.status(500).json({
            success: false,
            error: 'Failed to get translations'
        });
    }
});

/**
 * POST /set/:code - Set current language (cookie)
 */
router.post('/set/:code', (req, res) => {
    try {
        const { code } = req.params;

        if (!isValidLangCode(code) || !manager.hasLanguage(code)) {
            return res.status(400).json({
                success: false,
                error: 'Language not supported'
            });
        }

        res.cookie('betterdesk_lang', code, {
            maxAge: 365 * 24 * 60 * 60 * 1000, // 1 year
            httpOnly: false, // Intentionally accessible to JS for client-side i18n
            sameSite: 'lax',
            secure: process.env.NODE_ENV === 'production' || process.env.HTTPS_ENABLED === 'true'
        });

        if (req.session?.userId && typeof db.updateUserLanguage === 'function') {
            db.updateUserLanguage(req.session.userId, code).catch(err => {
                console.warn(`[i18n] Failed to persist language for user ${req.session.userId}:`, err.message);
            });
            req.session.user = req.session.user || {};
            req.session.user.preferred_language = code;
        }

        res.json({ success: true });
    } catch (err) {
        console.error('Set language error:', err);
        res.status(500).json({
            success: false,
            error: 'Failed to set language'
        });
    }
});

/**
 * GET /validate/:code - Validate a language file
 */
router.get('/validate/:code', requireAuth, (req, res) => {
    try {
        const { code } = req.params;
        const result = manager.validateLanguage(code);

        res.json({
            success: true,
            data: result
        });
    } catch (err) {
        console.error('Validate language error:', err);
        res.status(500).json({
            success: false,
            error: 'Failed to validate language'
        });
    }
});

/**
 * POST /upload - Upload a community language overlay
 */
router.post(
    '/upload',
    requireAuth,
    requirePermission('server.config'),
    upload.single('file'),
    async (req, res) => {
        try {
            if (!req.file) {
                return res.status(400).json({
                    success: false,
                    error: 'No file uploaded'
                });
            }

            const content = req.file.buffer.toString('utf8');
            let translations;

            try {
                translations = sanitizeTranslationTree(JSON.parse(content));
            } catch (e) {
                return res.status(400).json({
                    success: false,
                    error: 'Invalid JSON file'
                });
            }

            if (!translations || typeof translations !== 'object' || Array.isArray(translations)) {
                return res.status(400).json({
                    success: false,
                    error: 'Invalid JSON file'
                });
            }

            const code = resolveUploadLanguageCode(translations, req.body, req.file.originalname);
            if (!code) {
                return res.status(400).json({
                    success: false,
                    error: 'Invalid language code'
                });
            }

            const result = manager.saveLanguage(code, translations);

            if (!result.success) {
                return res.status(400).json({
                    success: false,
                    error: result.error
                });
            }

            if (typeof db.logAction === 'function') {
                await db.logAction(req.session.userId, 'language_uploaded', `Language ${code} uploaded`, req.ip);
            }

            res.json({
                success: true,
                data: {
                    code,
                    is_custom: true,
                    meta: manager.getLanguageMeta(code)
                }
            });
        } catch (err) {
            console.error('Upload language error:', err);
            res.status(500).json({
                success: false,
                error: 'Failed to upload language'
            });
        }
    }
);

/**
 * DELETE /:code - Delete a community language overlay
 */
router.delete('/:code', requireAuth, requirePermission('server.config'), async (req, res) => {
    try {
        const { code } = req.params;

        if (!isValidLangCode(code)) {
            return res.status(400).json({
                success: false,
                error: 'Invalid language code'
            });
        }

        const result = manager.deleteLanguage(code);

        if (!result.success) {
            return res.status(400).json({
                success: false,
                error: result.error
            });
        }

        if (typeof db.logAction === 'function') {
            await db.logAction(req.session.userId, 'language_deleted', `Language ${code} deleted`, req.ip);
        }

        res.json({ success: true });
    } catch (err) {
        console.error('Delete language error:', err);
        res.status(500).json({
            success: false,
            error: 'Failed to delete language'
        });
    }
});

module.exports = router;
