/**
 * BetterDesk Console - i18n Routes Tests
 */

const request = require('supertest');
const { createTestApp } = require('./helpers');

// Check if i18n routes exist
let i18nRoutes;
try {
    i18nRoutes = require('../routes/i18n.routes');
} catch (e) {
    // Skip if module load fails in test environment
}

const fs = require('fs');
const path = require('path');

describe('i18n System', () => {
    describe('Translation manager security', () => {
        let i18nService;
        let previousTranslations;
        let previousDefaultLang;

        beforeEach(() => {
            i18nService = require('../services/i18nService');
            previousTranslations = i18nService.manager.translations;
            previousDefaultLang = i18nService.manager.defaultLang;
            i18nService.manager.translations = {};
            i18nService.manager.defaultLang = 'en';
        });

        afterEach(() => {
            i18nService.manager.translations = previousTranslations;
            i18nService.manager.defaultLang = previousDefaultLang;
        });

        it('interpolates variable names without building dynamic regexes', () => {
            i18nService.manager.translations.en = {
                test: {
                    value: 'Hello {[} {name.name}'
                }
            };

            const translated = i18nService.manager.translate('en', 'test.value', {
                '[': 'safe',
                'name.name': 'Alice'
            });

            expect(translated).toBe('Hello safe Alice');
        });

        it('ignores prototype-polluting keys while merging fallback translations', () => {
            i18nService.manager.translations.en = { safe: { fallback: true } };
            i18nService.manager.translations.pl = JSON.parse('{"__proto__":{"polluted":true},"safe":{"value":"ok"}}');

            const merged = i18nService.manager.getMergedTranslations('pl');

            expect(merged.safe).toEqual({ fallback: true, value: 'ok' });
            expect({}.polluted).toBeUndefined();
        });
    });

    describe('Language files', () => {
        const langDir = path.join(__dirname, '..', 'lang');

        it('should have English translation file', () => {
            expect(fs.existsSync(path.join(langDir, 'en.json'))).toBe(true);
        });

        it('should have Polish translation file', () => {
            expect(fs.existsSync(path.join(langDir, 'pl.json'))).toBe(true);
        });

        it('should have Russian translation file', () => {
            expect(fs.existsSync(path.join(langDir, 'ru.json'))).toBe(true);
        });

        it('should have Ukrainian translation file', () => {
            expect(fs.existsSync(path.join(langDir, 'uk.json'))).toBe(true);
        });

        it('should have valid JSON in all language files', () => {
            const files = fs.readdirSync(langDir).filter(f => f.endsWith('.json'));

            files.forEach(file => {
                const content = fs.readFileSync(path.join(langDir, file), 'utf8');
                expect(() => JSON.parse(content)).not.toThrow();
            });
        });

        it('should have meta section in each language file', () => {
            const files = fs.readdirSync(langDir).filter(f => f.endsWith('.json'));

            files.forEach(file => {
                const content = JSON.parse(fs.readFileSync(path.join(langDir, file), 'utf8'));
                expect(content.meta).toBeDefined();
                expect(content.meta.lang).toBeDefined();
                expect(content.meta.name).toBeDefined();
            });
        });

        it('should expose the new Auth and scheduled-backup keys in every locale', () => {
            const files = fs.readdirSync(langDir).filter(f => f.endsWith('.json'));
            const get = (value, key) => key.split('.').reduce((current, part) => current?.[part], value);
            const required = [
                'settings.ui.auth_sub_totp',
                'backup.schedule_title',
                'backup.smb_test_success',
                'languages.upload',
                'languages.badge_custom',
                'languages.custom_survives_update',
                'database_migration.sqlite_limit_title',
                'database_migration.sqlite_limit_message',
                'database_migration.migrate_title',
                'database_migration.migrate_session_note',
                'database_migration.migrate_start',
                'database_migration.migrate_failed',
                'database_migration.migrate_unavailable'
            ];
            files.forEach(file => {
                const content = JSON.parse(fs.readFileSync(path.join(langDir, file), 'utf8'));
                required.forEach(key => expect(get(content, key)).toBeDefined());
            });
        });

        it('uses the native language names for the language picker metadata', () => {
            const expected = {
                fr: 'Français',
                'zh-TW': '繁體中文',
                ar: 'العربية',
                da: 'Dansk',
                fi: 'Suomi',
                hi: 'हिन्दी',
                id: 'Bahasa Indonesia',
                nb: 'Norsk',
                ro: 'Română',
                sv: 'Svenska',
                th: 'ไทย',
                tr: 'Türkçe',
                ru: 'Русский',
                uk: 'Українська',
                vi: 'Tiếng Việt'
            };
            for (const [code, nativeName] of Object.entries(expected)) {
                const content = JSON.parse(fs.readFileSync(path.join(langDir, `${code}.json`), 'utf8'));
                expect(content.meta.native_name).toBe(nativeName);
            }
        });

        it('Polish should have all keys from English', () => {
            const en = JSON.parse(fs.readFileSync(path.join(langDir, 'en.json'), 'utf8'));
            const pl = JSON.parse(fs.readFileSync(path.join(langDir, 'pl.json'), 'utf8'));

            function getKeys(obj, prefix = '') {
                let keys = [];
                for (const key of Object.keys(obj)) {
                    const fullKey = prefix ? `${prefix}.${key}` : key;
                    if (typeof obj[key] === 'object' && obj[key] !== null) {
                        keys = keys.concat(getKeys(obj[key], fullKey));
                    } else {
                        keys.push(fullKey);
                    }
                }
                return keys;
            }

            const enKeys = getKeys(en);
            const plKeys = new Set(getKeys(pl));
            const missing = enKeys.filter(k => !plKeys.has(k));

            // Allow some missing keys but report them
            if (missing.length > 0) {
                console.warn(`Polish missing ${missing.length} keys:`, missing.slice(0, 10));
            }
            // At least 90% coverage expected
            expect(plKeys.size / enKeys.length).toBeGreaterThan(0.9);
        });
    });

    describe('Custom language overlays', () => {
        const os = require('os');
        const config = require('../config/config');
        let i18nService;
        let tmpDir;
        let previousCustomDir;

        beforeEach(() => {
            i18nService = require('../services/i18nService');
            tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-custom-lang-'));
            previousCustomDir = config.customLangDir;
            config.customLangDir = tmpDir;
        });

        afterEach(() => {
            config.customLangDir = previousCustomDir;
            try {
                fs.rmSync(tmpDir, { recursive: true, force: true });
            } catch (_err) {
                // ignore cleanup races on Windows
            }
            i18nService.manager.loadAll();
        });

        it('loads a community language from customLangDir without LANGUAGE_META entry', () => {
            const payload = {
                meta: { lang: 'eo', name: 'Esperanto', native_name: 'Esperanto' },
                common: { loading: 'Ŝargado...' }
            };
            const result = i18nService.manager.saveLanguage('eo', payload);
            expect(result.success).toBe(true);
            expect(fs.existsSync(path.join(tmpDir, 'eo.json'))).toBe(true);
            expect(i18nService.manager.hasLanguage('eo')).toBe(true);
            expect(i18nService.manager.isCustomLanguage('eo')).toBe(true);
            expect(i18nService.manager.translate('eo', 'common.loading')).toBe('Ŝargado...');
            expect(fs.existsSync(path.join(config.langDir, 'eo.json'))).toBe(false);
        });

        it('rejects path-traversal language codes', () => {
            const result = i18nService.manager.saveLanguage('../evil', { meta: { lang: 'x' } });
            expect(result.success).toBe(false);
        });

        it('rejects traversal, absolute and NUL codes for save and delete', () => {
            const payload = { meta: { lang: 'x' }, common: { loading: 'x' } };
            const codes = ['../evil', '..\\evil', '/etc/passwd', 'C:\\evil', 'eo\0x', 'eo/../en'];
            for (const code of codes) {
                expect(i18nService.manager.saveLanguage(code, payload).success).toBe(false);
                expect(i18nService.manager.deleteLanguage(code).success).toBe(false);
            }
        });

        it('leaves no file behind for rejected codes', () => {
            i18nService.manager.saveLanguage('../escaped', { meta: { lang: 'x' } });
            i18nService.manager.deleteLanguage('../escaped');
            expect(fs.readdirSync(tmpDir)).toEqual([]);
            expect(fs.existsSync(path.join(tmpDir, '..', 'escaped.json'))).toBe(false);
        });

        it('refuses to overwrite core languages', () => {
            const result = i18nService.manager.saveLanguage('en', {
                meta: { lang: 'en', name: 'Hacked' },
                common: { loading: 'nope' }
            });
            expect(result.success).toBe(false);
        });

        it('deletes only the custom overlay and restores a shipped locale when present', () => {
            const overlay = {
                meta: { lang: 'de', name: 'Deutsch Custom', native_name: 'Deutsch Custom' },
                common: { loading: 'CUSTOM-DE' }
            };
            expect(i18nService.manager.saveLanguage('de', overlay).success).toBe(true);
            expect(i18nService.manager.translate('de', 'common.loading')).toBe('CUSTOM-DE');
            expect(i18nService.manager.isCustomLanguage('de')).toBe(true);

            expect(i18nService.manager.deleteLanguage('de').success).toBe(true);
            expect(i18nService.manager.isCustomLanguage('de')).toBe(false);
            expect(i18nService.manager.hasLanguage('de')).toBe(true);
            expect(i18nService.manager.translate('de', 'common.loading')).not.toBe('CUSTOM-DE');
            expect(fs.existsSync(path.join(config.langDir, 'de.json'))).toBe(true);
        });

        it('allows operator-uploaded overlay for a non-shipped code like eo', () => {
            const payload = {
                meta: { lang: 'eo', name: 'Esperanto', native_name: 'Esperanto' },
                common: { loading: 'Ŝargado...' }
            };
            expect(i18nService.manager.saveLanguage('eo', payload).success).toBe(true);
            expect(i18nService.manager.hasLanguage('eo')).toBe(true);
            expect(fs.existsSync(path.join(config.langDir, 'eo.json'))).toBe(false);
            expect(fs.existsSync(path.join(tmpDir, 'eo.json'))).toBe(true);
        });
    });
});
