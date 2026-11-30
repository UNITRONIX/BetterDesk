'use strict';

const express = require('express');
const router = express.Router();
const path = require('path');
const fs = require('fs');
const multer = require('multer');
const { requireAuth, requirePermission } = require('../middleware/auth');
const { uploadLimiter, fileAccessLimiter } = require('../middleware/rateLimiter');
const {
    manager,
    isValidLangCode,
    sanitizeTranslationTree,
    listCustomLanguageCodes,
    customLangFileExists
} = require('../services/i18nService');
const config = require('../config/config');
const db = require('../services/database');

const LANG_DIR = path.resolve(config.langDir || path.join(__dirname, '..', 'lang'));
const REFERENCE_FILES = ['en.json', 'pl.json'];

const upload = multer({
    storage: multer.memoryStorage(),
    limits: { fileSize: 1024 * 1024 },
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

function safeLangFilePath(code, rootDir = LANG_DIR) {
    const sanitized = String(code || '').replace(/[^a-zA-Z0-9-]/g, '');
    if (!sanitized || !isValidLangCode(sanitized)) {
        throw new Error('Invalid language code');
    }
    const langPath = path.resolve(rootDir, `${sanitized}.json`);
    if (langPath !== path.resolve(rootDir) && !langPath.startsWith(path.resolve(rootDir) + path.sep)) {
        throw new Error('Invalid language path');
    }
    return langPath;
}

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
 * Recursively flatten nested JSON object into dot-notation keys.
 * Skip root `meta` / `_meta` so locale filebookkeeping does not inflate
 * translation key counts or mark languages as having "extra" keys.
 */
function flattenKeys(obj, prefix = '') {
    const result = new Map();
    for (const [key, value] of Object.entries(obj)) {
        if (!prefix && (key === 'meta' || key === '_meta')) continue;
        const fullKey = prefix ? `${prefix}.${key}` : key;
        if (value && typeof value === 'object' && !Array.isArray(value)) {
            for (const [k, v] of flattenKeys(value, fullKey)) {
                result.set(k, v);
            }
        } else {
            result.set(fullKey, String(value ?? ''));
        }
    }
    return result;
}

function loadReferenceKeys() {
    const references = new Map();
    const keySet = new Set();

    for (const file of REFERENCE_FILES) {
        const refPath = path.join(LANG_DIR, file);
        if (!fs.existsSync(refPath)) continue;

        const code = file.replace('.json', '');
        const data = JSON.parse(fs.readFileSync(refPath, 'utf8'));
        const keys = flattenKeys(data);
        references.set(code, keys);
        for (const key of keys.keys()) keySet.add(key);
    }

    return { references, keySet };
}

function collectLanguageCodes() {
    const codes = new Set();
    if (fs.existsSync(LANG_DIR)) {
        for (const file of fs.readdirSync(LANG_DIR)) {
            if (!file.endsWith('.json')) continue;
            const code = file.replace(/\.json$/i, '');
            if (isValidLangCode(code)) codes.add(code);
        }
    }
    for (const code of listCustomLanguageCodes()) {
        codes.add(code);
    }
    // Prefer manager's loaded set so overlays without stray disk noise are included
    for (const code of Object.keys(manager.getAvailable() || {})) {
        if (isValidLangCode(code)) codes.add(code);
    }
    return [...codes].sort();
}

function readLanguageData(code) {
    if (customLangFileExists(code)) {
        const customDir = config.customLangDir;
        const filePath = safeLangFilePath(code, customDir);
        return {
            data: JSON.parse(fs.readFileSync(filePath, 'utf8')),
            is_custom: true,
            filePath
        };
    }
    const filePath = safeLangFilePath(code, LANG_DIR);
    if (!fs.existsSync(filePath)) {
        return null;
    }
    return {
        data: JSON.parse(fs.readFileSync(filePath, 'utf8')),
        is_custom: false,
        filePath
    };
}

// --- Page Route ---

router.get('/languages', requireAuth, requirePermission('server.config'), (req, res) => {
    res.render('languages', {
        title: req.t('nav.languages'),
        pageStyles: ['languages'],
        pageScripts: ['languages'],
        currentPage: 'languages',
        breadcrumb: [{ label: req.t('nav.languages') }]
    });
});

// --- API Routes ---

/**
 * GET /api/panel/languages — List all languages with coverage stats
 */
router.get('/api/panel/languages', fileAccessLimiter, requireAuth, requirePermission('server.config'), (req, res) => {
    try {
        const { keySet: refKeySet } = loadReferenceKeys();
        if (refKeySet.size === 0) {
            return res.json({ languages: [], refKeyCount: 0 });
        }

        const languages = [];

        for (const code of collectLanguageCodes()) {
            let loaded;
            try {
                loaded = readLanguageData(code);
            } catch (e) {
                languages.push({
                    code,
                    name: code,
                    native: code,
                    flag: '',
                    rtl: false,
                    needs_review: true,
                    is_reference: code === 'en' || code === 'pl',
                    is_custom: customLangFileExists(code),
                    total_keys: 0,
                    missing_keys: refKeySet.size,
                    extra_keys: 0,
                    empty_keys: 0,
                    coverage: 0,
                    error: e.message
                });
                continue;
            }

            if (!loaded) continue;

            const { data, is_custom: isCustom } = loaded;
            const meta = data._meta || data.meta || {};
            const langKeys = flattenKeys(data);
            const langKeySet = new Set(langKeys.keys());

            const missing = [...refKeySet].filter(k => !langKeySet.has(k));
            const extra = [...langKeySet].filter(k => !refKeySet.has(k) && !k.startsWith('_meta') && !k.startsWith('meta.'));
            const empty = [...langKeySet].filter(k => refKeySet.has(k) && langKeys.get(k) === '');

            const coverage = code === 'en' ? 100
                : refKeySet.size > 0
                    ? Math.round(((refKeySet.size - missing.length) / refKeySet.size) * 100)
                    : 100;

            languages.push({
                code,
                name: meta.name || code,
                native: meta.native_name || meta.native || meta.name || code,
                flag: meta.flag || '',
                rtl: meta.rtl || false,
                needs_review: meta.needs_review || false,
                is_reference: code === 'en' || code === 'pl',
                is_custom: isCustom,
                total_keys: langKeySet.size,
                missing_keys: code === 'en' || code === 'pl' ? 0 : missing.length,
                extra_keys: extra.length,
                empty_keys: empty.length,
                coverage,
                error: null
            });
        }

        res.json({ languages, refKeyCount: refKeySet.size });
    } catch (err) {
        res.status(500).json({ error: 'Failed to load languages' });
    }
});

/**
 * GET /api/panel/languages/:code/missing — Get missing keys for a language
 */
router.get('/api/panel/languages/:code/missing', fileAccessLimiter, requireAuth, requirePermission('server.config'), (req, res) => {
    try {
        const code = req.params.code;
        if (!isValidLangCode(code)) {
            return res.status(400).json({ error: 'Invalid language code' });
        }

        const loaded = readLanguageData(code);
        if (!loaded) {
            return res.status(404).json({ error: 'Language not found' });
        }

        const { references, keySet: refKeySet } = loadReferenceKeys();
        const langData = loaded.data;

        const langKeys = flattenKeys(langData);
        const langKeySet = new Set(langKeys.keys());

        const missing = [...refKeySet].filter(k => !langKeySet.has(k)).map(k => ({
            key: k,
            en_value: references.get('en')?.get(k) || '',
            pl_value: references.get('pl')?.get(k) || ''
        }));

        const extra = [...langKeySet].filter(k => !refKeySet.has(k) && !k.startsWith('_meta') && !k.startsWith('meta.'));

        res.json({ code, missing, extra, total: refKeySet.size, is_custom: loaded.is_custom });
    } catch (err) {
        res.status(500).json({ error: 'Failed to analyze language' });
    }
});

/**
 * POST /api/panel/languages/upload — Upload community language JSON
 */
router.post(
    '/api/panel/languages/upload',
    uploadLimiter,
    requireAuth,
    requirePermission('server.config'),
    upload.single('file'),
    async (req, res) => {
        try {
            if (!req.file) {
                return res.status(400).json({ success: false, error: 'No file uploaded' });
            }

            let translations;
            try {
                translations = sanitizeTranslationTree(JSON.parse(req.file.buffer.toString('utf8')));
            } catch (_e) {
                return res.status(400).json({ success: false, error: 'Invalid JSON file' });
            }

            if (!translations || typeof translations !== 'object' || Array.isArray(translations)) {
                return res.status(400).json({ success: false, error: 'Invalid JSON file' });
            }

            const code = resolveUploadLanguageCode(translations, req.body, req.file.originalname);
            if (!code) {
                return res.status(400).json({ success: false, error: 'Invalid language code' });
            }

            const result = manager.saveLanguage(code, translations);
            if (!result.success) {
                return res.status(400).json({ success: false, error: result.error });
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
            console.error('Panel language upload error:', err);
            res.status(500).json({ success: false, error: 'Failed to upload language' });
        }
    }
);

/**
 * DELETE /api/panel/languages/:code — Delete community language overlay
 */
router.delete(
    '/api/panel/languages/:code',
    uploadLimiter,
    requireAuth,
    requirePermission('server.config'),
    async (req, res) => {
        try {
            const code = req.params.code;
            if (!isValidLangCode(code)) {
                return res.status(400).json({ success: false, error: 'Invalid language code' });
            }

            const result = manager.deleteLanguage(code);
            if (!result.success) {
                return res.status(400).json({ success: false, error: result.error });
            }

            if (typeof db.logAction === 'function') {
                await db.logAction(req.session.userId, 'language_deleted', `Language ${code} deleted`, req.ip);
            }

            res.json({ success: true });
        } catch (err) {
            console.error('Panel language delete error:', err);
            res.status(500).json({ success: false, error: 'Failed to delete language' });
        }
    }
);

/**
 * POST /api/panel/languages/:code/fix — Disabled by strict i18n policy
 */
router.post('/api/panel/languages/:code/fix', uploadLimiter, requireAuth, requirePermission('server.config'), (req, res) => {
    res.status(410).json({
        error: 'Automatic language fixing is disabled. Missing keys must be translated manually in the target language.'
    });
});

module.exports = router;
