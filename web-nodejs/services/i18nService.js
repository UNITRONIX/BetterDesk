/**
 * BetterDesk Console - i18n Service
 * Translation manager with JSON-based language files
 *
 * Shipped locales live in config.langDir (product tree).
 * Community / operator uploads live in config.customLangDir (dataDir overlay)
 * so they survive panel updates. Custom overlays override shipped files.
 */

const fs = require('fs');
const path = require('path');
const config = require('../config/config');
const { resolveLangFilePath, readLangFileText, langFileExists } = require('../lib/safePath');

// Shipped languages metadata (official package allowlist for discovery)
const LANGUAGE_META = {
    'en': { name: 'English', native: 'English', flag: '🇬🇧', rtl: false },
    'pl': { name: 'Polish', native: 'Polski', flag: '🇵🇱', rtl: false },
    'de': { name: 'German', native: 'Deutsch', flag: '🇩🇪', rtl: false },
    'fr': { name: 'French', native: 'Français', flag: '🇫🇷', rtl: false },
    'es': { name: 'Spanish', native: 'Español', flag: '🇪🇸', rtl: false },
    'it': { name: 'Italian', native: 'Italiano', flag: '🇮🇹', rtl: false },
    'pt': { name: 'Portuguese', native: 'Português', flag: '🇵🇹', rtl: false },
    'nl': { name: 'Dutch', native: 'Nederlands', flag: '🇳🇱', rtl: false },
    'zh': { name: 'Chinese', native: '中文', flag: '🇨🇳', rtl: false },
    'ja': { name: 'Japanese', native: '日本語', flag: '🇯🇵', rtl: false },
    'ko': { name: 'Korean', native: '한국어', flag: '🇰🇷', rtl: false },
    'ar': { name: 'Arabic', native: 'العربية', flag: '🇸🇦', rtl: true },
    'he': { name: 'Hebrew', native: 'עברית', flag: '🇮🇱', rtl: true },
    'ru': { name: 'Russian', native: 'Русский', flag: '🇷🇺', rtl: false },
    'uk': { name: 'Ukrainian', native: 'Українська', flag: '🇺🇦', rtl: false },
    'tr': { name: 'Turkish', native: 'Türkçe', flag: '🇹🇷', rtl: false },
    'hi': { name: 'Hindi', native: 'हिन्दी', flag: '🇮🇳', rtl: false },
    'sv': { name: 'Swedish', native: 'Svenska', flag: '🇸🇪', rtl: false },
    'nb': { name: 'Norwegian', native: 'Norsk', flag: '🇳🇴', rtl: false },
    'da': { name: 'Danish', native: 'Dansk', flag: '🇩🇰', rtl: false },
    'fi': { name: 'Finnish', native: 'Suomi', flag: '🇫🇮', rtl: false },
    'cs': { name: 'Czech', native: 'Čeština', flag: '🇨🇿', rtl: false },
    'hu': { name: 'Hungarian', native: 'Magyar', flag: '🇭🇺', rtl: false },
    'ro': { name: 'Romanian', native: 'Română', flag: '🇷🇴', rtl: false },
    'th': { name: 'Thai', native: 'ไทย', flag: '🇹🇭', rtl: false },
    'vi': { name: 'Vietnamese', native: 'Tiếng Việt', flag: '🇻🇳', rtl: false },
    'id': { name: 'Indonesian', native: 'Bahasa Indonesia', flag: '🇮🇩', rtl: false },
    'zh-TW': { name: 'Chinese (Traditional)', native: '繁體中文', flag: '🇹🇼', rtl: false },
};

const CORE_LANGS = new Set(['en', 'pl']);

// ISO 639-1 base tag, optional BCP 47 region/script subtag (e.g. en, zh-TW).
const LANG_BASE = '[a-z]{2,8}';
const LANG_SUBTAG = '-[A-Z][a-zA-Z]{1,7}';
const VALID_LANG_CODE = new RegExp(`^${LANG_BASE}(${LANG_SUBTAG})?$`);

/**
 * Validate language code format to prevent path traversal attacks.
 * @param {string} code - Language code to validate
 * @returns {boolean} - True if valid
 */
function isValidLangCode(code) {
    return typeof code === 'string' && VALID_LANG_CODE.test(code);
}

function stripBom(content) {
    return typeof content === 'string' && content.charCodeAt(0) === 0xFEFF
        ? content.slice(1)
        : content;
}

function isUnsafeObjectKey(key) {
    return key === '__proto__' || key === 'prototype' || key === 'constructor';
}

function sanitizeLogValue(value) {
    return String(value || '')
        .replace(/[\r\n\x00]/g, ' ')
        .slice(0, 120);
}

function sanitizeTranslationTree(value) {
    if (!value || typeof value !== 'object' || Array.isArray(value)) {
        return value;
    }
    const out = {};
    for (const [key, child] of Object.entries(value)) {
        if (isUnsafeObjectKey(key)) continue;
        out[key] = (child && typeof child === 'object' && !Array.isArray(child))
            ? sanitizeTranslationTree(child)
            : child;
    }
    return out;
}

function deepMerge(base, overlay) {
    if (!base || typeof base !== 'object') return overlay;
    if (!overlay || typeof overlay !== 'object') return base;
    const merged = Array.isArray(base) ? [...base] : { ...base };
    for (const [key, value] of Object.entries(overlay)) {
        if (isUnsafeObjectKey(key)) continue;
        if (value && typeof value === 'object' && !Array.isArray(value) && base[key] && typeof base[key] === 'object' && !Array.isArray(base[key])) {
            merged[key] = deepMerge(base[key], value);
        } else {
            merged[key] = value;
        }
    }
    return merged;
}

function getCustomLangDir() {
    return config.customLangDir || path.join(config.dataDir || '', 'custom-lang');
}

function ensureCustomLangDir() {
    const dir = getCustomLangDir();
    if (!fs.existsSync(dir)) {
        fs.mkdirSync(dir, { recursive: true });
    }
    return dir;
}

function customLangFileExists(code) {
    if (!isValidLangCode(code)) return false;
    try {
        return langFileExists(getCustomLangDir(), code);
    } catch (_err) {
        return false;
    }
}

function shippedLangFileExists(code) {
    if (!isValidLangCode(code)) return false;
    try {
        return langFileExists(config.langDir, code);
    } catch (_err) {
        return false;
    }
}

function listCustomLanguageCodes() {
    const dir = getCustomLangDir();
    if (!fs.existsSync(dir)) return [];
    try {
        return fs.readdirSync(dir)
            .filter((f) => f.endsWith('.json'))
            .map((f) => f.replace(/\.json$/i, ''))
            .filter((code) => isValidLangCode(code))
            .sort();
    } catch (_err) {
        return [];
    }
}

class TranslationManager {
    constructor() {
        this.translations = {};
        this.availableLanguages = {};
        this.customLanguageCodes = new Set();
        this.defaultLang = config.defaultLanguage || 'en';
    }

    /**
     * Initialize - load all language files
     */
    init() {
        this.loadAll();
        console.log('i18n: Loaded languages', Object.keys(this.availableLanguages).length);
    }

    /**
     * Load shipped allowlist, then community overlays from customLangDir.
     */
    loadAll() {
        this.translations = {};
        this.availableLanguages = {};
        this.customLanguageCodes = new Set();

        const langDir = config.langDir;
        if (!fs.existsSync(langDir)) {
            console.warn('Language directory not found', sanitizeLogValue(langDir));
        } else {
            for (const code of Object.keys(LANGUAGE_META)) {
                this.loadLanguage(code, { preferCustom: false, fromDir: langDir, isCustom: false });
            }
        }

        const customDir = getCustomLangDir();
        if (!fs.existsSync(customDir)) {
            return;
        }

        for (const code of listCustomLanguageCodes()) {
            this.loadLanguage(code, { preferCustom: true, fromDir: customDir, isCustom: true });
        }
    }

    /**
     * Load a single language file from shipped and/or custom dir.
     * @param {string} code
     * @param {{ preferCustom?: boolean, fromDir?: string, isCustom?: boolean }} [options]
     */
    loadLanguage(code, options = {}) {
        if (!isValidLangCode(code)) {
            console.warn('i18n: Invalid language code rejected', sanitizeLogValue(code));
            return false;
        }

        const preferCustom = options.preferCustom !== false;
        let dir = options.fromDir;
        let isCustom = options.isCustom === true;

        if (!dir) {
            if (preferCustom && customLangFileExists(code)) {
                dir = getCustomLangDir();
                isCustom = true;
            } else if (shippedLangFileExists(code)) {
                dir = config.langDir;
                isCustom = false;
            } else {
                return false;
            }
        }

        try {
            if (!langFileExists(dir, code)) {
                return false;
            }

            const content = stripBom(readLangFileText(dir, code));
            const data = sanitizeTranslationTree(JSON.parse(content));

            this.translations[code] = data;

            const fileMeta = data._meta || data.meta || {};
            const fallback = LANGUAGE_META[code] || {
                name: code.toUpperCase(),
                native: code.toUpperCase(),
                flag: '🌐',
                rtl: false
            };
            const meta = {
                name: fileMeta.name || fallback.name,
                native: fileMeta.native || fileMeta.native_name || fallback.native,
                flag: fileMeta.flag || fallback.flag,
                rtl: fileMeta.rtl != null ? !!fileMeta.rtl : !!fallback.rtl
            };

            if (isCustom) {
                this.customLanguageCodes.add(code);
            } else {
                this.customLanguageCodes.delete(code);
            }

            this.availableLanguages[code] = {
                code,
                name: meta.name,
                native: meta.native,
                flag: meta.flag,
                rtl: meta.rtl || false,
                is_custom: isCustom
            };

            return true;
        } catch (err) {
            console.warn('Failed to load language', sanitizeLogValue(code), err.message);
            return false;
        }
    }

    /**
     * True when an overlay exists in customLangDir for this code.
     */
    isCustomLanguage(code) {
        return this.customLanguageCodes.has(code) || customLangFileExists(code);
    }

    getCustomLanguageCodes() {
        return [...this.customLanguageCodes].sort();
    }

    /**
     * Get a translation value by dot-separated key
     */
    translate(lang, key, vars = {}) {
        let value = this._getNestedValue(this.translations[lang], key);

        if (value === undefined && lang !== this.defaultLang) {
            value = this._getNestedValue(this.translations[this.defaultLang], key);
        }

        if (value === undefined) {
            return key;
        }

        if (typeof value === 'string' && Object.keys(vars).length > 0) {
            for (const [varName, varValue] of Object.entries(vars)) {
                value = value.split(`{${varName}}`).join(String(varValue));
            }
        }

        return value;
    }

    _getNestedValue(obj, key) {
        if (!obj || !key) return undefined;

        const parts = key.split('.');
        let current = obj;

        for (const part of parts) {
            if (isUnsafeObjectKey(part)) return undefined;
            if (current === null || current === undefined) return undefined;
            current = current[part];
        }

        return current;
    }

    getAvailable() {
        return this.availableLanguages;
    }

    getAvailableList() {
        return Object.values(this.availableLanguages)
            .sort((a, b) => (a.native || a.name || a.code).localeCompare(b.native || b.name || b.code, undefined, { sensitivity: 'base' }));
    }

    getTranslations(code) {
        return this.translations[code] || null;
    }

    getMergedTranslations(code) {
        const requested = this.translations[code];
        const fallback = this.translations[this.defaultLang] || {};
        if (!requested) return fallback;
        if (code === this.defaultLang) return requested;
        return deepMerge(fallback, requested);
    }

    hasLanguage(code) {
        return code in this.translations;
    }

    getLanguageMeta(code) {
        return this.availableLanguages[code] || null;
    }

    validateLanguage(code) {
        if (!this.translations[code]) {
            return { valid: false, error: 'Language not found' };
        }

        if (code === this.defaultLang) {
            return { valid: true, missing: [], extra: [] };
        }

        const defaultKeys = this._getAllKeys(this.translations[this.defaultLang]);
        const langKeys = this._getAllKeys(this.translations[code]);

        const missing = defaultKeys.filter(k => !langKeys.includes(k));
        const extra = langKeys.filter(k => !defaultKeys.includes(k) && !k.startsWith('_'));

        return {
            valid: missing.length === 0,
            missing,
            extra,
            coverage: ((defaultKeys.length - missing.length) / defaultKeys.length * 100).toFixed(1)
        };
    }

    _getAllKeys(obj, prefix = '') {
        const keys = [];

        for (const [key, value] of Object.entries(obj || {})) {
            const fullKey = prefix ? `${prefix}.${key}` : key;

            if (typeof value === 'object' && value !== null && !Array.isArray(value)) {
                keys.push(...this._getAllKeys(value, fullKey));
            } else {
                keys.push(fullKey);
            }
        }

        return keys;
    }

    /**
     * Add or update a community language overlay under customLangDir.
     */
    saveLanguage(code, translations) {
        if (!isValidLangCode(code)) {
            return { success: false, error: 'Invalid language code format' };
        }

        if (CORE_LANGS.has(code)) {
            return { success: false, error: 'Cannot overwrite core language' };
        }

        const sanitized = sanitizeTranslationTree(translations);
        if (!sanitized || typeof sanitized !== 'object' || Array.isArray(sanitized)) {
            return { success: false, error: 'Invalid translation payload' };
        }

        let filePath;
        try {
            const dir = ensureCustomLangDir();
            filePath = resolveLangFilePath(dir, code);
        } catch (err) {
            return { success: false, error: err.message };
        }

        try {
            fs.writeFileSync(filePath, JSON.stringify(sanitized, null, 2), 'utf8');
            this.loadLanguage(code, { fromDir: getCustomLangDir(), isCustom: true, preferCustom: true });
            return { success: true, code, is_custom: true };
        } catch (err) {
            return { success: false, error: err.message };
        }
    }

    /**
     * Delete a community language overlay. Shipped files are never deleted.
     * If a shipped locale remains, it is reloaded after removing the overlay.
     */
    deleteLanguage(code) {
        if (!isValidLangCode(code)) {
            return { success: false, error: 'Invalid language code format' };
        }

        if (CORE_LANGS.has(code)) {
            return { success: false, error: 'Cannot delete core language' };
        }

        if (!customLangFileExists(code)) {
            return { success: false, error: 'No custom language overlay to delete' };
        }

        let filePath;
        try {
            filePath = resolveLangFilePath(getCustomLangDir(), code);
        } catch (err) {
            return { success: false, error: err.message };
        }

        try {
            if (fs.existsSync(filePath)) {
                fs.unlinkSync(filePath);
            }

            this.customLanguageCodes.delete(code);
            delete this.translations[code];
            delete this.availableLanguages[code];

            if (shippedLangFileExists(code)) {
                this.loadLanguage(code, { fromDir: config.langDir, isCustom: false, preferCustom: false });
            }

            return { success: true };
        } catch (err) {
            return { success: false, error: err.message };
        }
    }
}

const manager = new TranslationManager();

module.exports = {
    manager,
    LANGUAGE_META,
    CORE_LANGS,
    isValidLangCode,
    isUnsafeObjectKey,
    sanitizeTranslationTree,
    listCustomLanguageCodes,
    customLangFileExists,
    getCustomLangDir,
    ensureCustomLangDir
};
