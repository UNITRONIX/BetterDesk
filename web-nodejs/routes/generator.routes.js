/**
 * BetterDesk Console — Agents info + legacy Support Generator APIs
 *
 * Provides:
 *   - Agents info page (/agents); /generator redirects here
 *   - Legacy module/bundle APIs (/api/generator/*) for embedded maintainer mode
 *   - Public download portal per legacy bundle (/d/:slug)
 */

'use strict';

const express = require('express');
const router = express.Router();
const multer = require('multer');
const fs = require('fs');
const path = require('path');
const { requireAuth, requireAdmin, requirePermission } = require('../middleware/auth');
const keyService = require('../services/keyService');
const conn = require('../services/agentBundleConnection');
const bundleService = require('../services/agentBundleService');
const clientTemplateWorker = require('../services/clientTemplateWorker');
const supportModule = require('../services/supportGeneratorModule');
const genericAgentReleases = require('../services/genericAgentReleaseService');
const clientBuilder = require('../services/clientBuilderService');
const db = require('../services/database');
const config = require('../config/config');
const brandingService = require('../services/brandingService');
const clientConfigHost = require('../services/clientConfigHost');
const { PRODUCT_TYPES, normalizeProductType, isBetterDeskSupportBundle } = require('../lib/generatorBuildTypes');
const { resolveConfinedMulterPath } = require('../lib/multerCleanup');
// Default is download-only (signed BetterDesk-Client GitHub releases).
// Set BETTERDESK_CLIENT_GENERATOR_MODE=embedded only for maintainer local builds.
const EMBEDDED_MODE = String(
    process.env.BETTERDESK_CLIENT_GENERATOR_MODE || 'download'
).trim().toLowerCase() === 'embedded';
const moduleUpload = multer({
    storage: multer.diskStorage({
        destination: (_req, _file, cb) => {
            const dir = path.join(config.dataDir, '.generator-uploads');
            fs.mkdir(dir, { recursive: true }, (err) => cb(err, dir));
        },
        filename: (_req, file, cb) => {
            cb(null, `${Date.now()}-${String(file.originalname || 'generator.tar.gz').replace(/[^a-zA-Z0-9._-]/g, '_')}`);
        },
    }),
    limits: { fileSize: 2 * 1024 * 1024 * 1024 },
});

// Branding payloads may carry a base64-encoded logo up to 10 MB; expand the
// default 2 MB JSON body limit on the bundle CRUD + preview endpoints only.
const largeJson = express.json({ limit: '16mb' });
router.use(['/api/generator/bundles', '/api/generator/preview'], largeJson);

// =========================================================================
//  Helpers
// =========================================================================

const GENERATOR_SETTINGS_KEY = 'generator_agents_settings';

function defaultGeneratorSettings(req) {
    const endpoints = clientConfigHost.resolveRustDeskEndpoints(req);
    return {
        agent_name_suffix: '',
        app_name: 'BetterDesk Support Agent',
        server_url: endpoints.host,
        relay_url: endpoints.relay,
        api_url: endpoints.api,
        rendezvous_server: endpoints.host,
        client_release: '',
        incoming_only: true,
        use_https: /^https:/i.test(endpoints.api || ''),
    };
}

async function loadSavedGeneratorSettings() {
    try {
        const raw = await db.getSetting(GENERATOR_SETTINGS_KEY);
        if (!raw) return {};
        const parsed = JSON.parse(raw);
        return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? parsed : {};
    } catch (_) {
        return {};
    }
}

async function readGeneratorSettings(req) {
    const defaults = defaultGeneratorSettings(req);
    const saved = await loadSavedGeneratorSettings();
    const merged = Object.assign({}, defaults, saved);
    if (typeof saved.app_name !== 'string' || !saved.app_name.trim()) {
        merged.app_name = generatorAppName(merged.agent_name_suffix);
    }
    merged.use_https = /^https:/i.test(String(merged.api_url || ''));
    return merged;
}

function generatorAppName(suffix) {
    const clean = String(suffix || '').trim();
    return clean ? `BetterDesk - ${clean}` : 'BetterDesk Support Agent';
}

function normalizeGeneratorSettings(input, fallback) {
    const source = input && typeof input === 'object' && !Array.isArray(input) ? input : {};
    const base = fallback || {};
    const pick = (key, max) => {
        const value = source[key] !== undefined ? source[key] : base[key];
        return String(value == null ? '' : value).trim().slice(0, max);
    };
    const errors = [];
    const suffix = pick('agent_name_suffix', 30);
    if (/[^A-Za-z0-9_ -]/.test(suffix)) errors.push('agent_name_suffix_invalid');
    const serverUrl = pick('server_url', 253);
    if (!serverUrl) errors.push('server_url_required');
    if (/\s/.test(serverUrl) || /[\x00-\x1f\x7f]/.test(serverUrl)) errors.push('server_url_invalid');
    const apiUrl = pick('api_url', 500);
    if (!apiUrl) errors.push('api_url_required');
    if (!/^https?:\/\/[^\s]+$/i.test(apiUrl) || /[\x00-\x1f\x7f]/.test(apiUrl)) errors.push('api_url_invalid');
    const relayUrl = pick('relay_url', 300);
    const rendezvousServer = source.rendezvous_server === undefined && source.server_url !== undefined
        ? serverUrl
        : pick('rendezvous_server', 253);
    if (/[\x00-\x1f\x7f]/.test(relayUrl) || /[\x00-\x1f\x7f]/.test(rendezvousServer)) errors.push('connection_field_invalid');
    const clientRelease = pick('client_release', 80);
    if (/\s/.test(clientRelease)) errors.push('client_release_invalid');
    if (errors.length) {
        const primary = errors[0];
        const errorKey = {
            agent_name_suffix_invalid: 'agents.installer_invalid_name',
            server_url_required: 'generator.errors.server_host_required',
            server_url_invalid: 'generator.errors.server_host_invalid',
            api_url_required: 'generator.errors.validation_failed',
            api_url_invalid: 'generator.errors.validation_failed',
            connection_field_invalid: 'generator.errors.validation_failed',
            client_release_invalid: 'generator.errors.validation_failed'
        }[primary] || 'generator.errors.validation_failed';
        return { valid: false, errorKey, errors };
    }
    const appName = generatorAppName(suffix);
    return {
        valid: true,
        settings: {
            agent_name_suffix: suffix,
            app_name: appName,
            server_url: serverUrl,
            relay_url: relayUrl,
            api_url: apiUrl,
            rendezvous_server: rendezvousServer || serverUrl,
            client_release: clientRelease,
            incoming_only: source.incoming_only === undefined ? (base.incoming_only !== false) : source.incoming_only !== false,
            use_https: /^https:/i.test(apiUrl),
            updated_at: new Date().toISOString(),
        }
    };
}

function parseBranding(raw) {
    if (!raw) return bundleService.defaultBranding();
    if (typeof raw === 'object') return raw;
    try { return JSON.parse(raw); } catch (_) { return bundleService.defaultBranding(); }
}

function serializeBundle(row) {
    if (!row) return null;
    const publicId = bundleService.publicBundleId(row);
    return {
        bundle_id:       row.bundle_id,
        slug:            row.slug || '',
        public_id:       publicId,
        name:            row.name,
        branding:        publicBrandingView(parseBranding(row.branding)),
        branding_hash:   row.branding_hash,
        revoked:         !!row.revoked,
        legacy:          !isBetterDeskSupportBundle(row),
        download_count:  Number(row.download_count || 0),
        created_at:      row.created_at,
        updated_at:      row.updated_at,
        download_url:    `/d/${publicId}`,
        product_type:    normalizeProductType(row.product_type),
        client_commit:   row.client_commit || null,
        active_generation_hash: row.active_generation_hash || row.branding_hash || null,
    };
}

function activeBuildHash(row) {
    return row?.active_generation_hash || row?.branding_hash || '';
}

function generatorReady() {
    return EMBEDDED_MODE ? clientBuilder.isReady() : supportModule.isReady();
}

function generatorNotReadyError() {
    return EMBEDDED_MODE
        ? 'betterdesk_client_builder_not_ready'
        : 'module_not_ready';
}

function generatorBuildErrorKey(code) {
    const keys = {
        platforms_required: 'platforms_required',
        unsupported_platform: 'unsupported_platform',
        local_builder_no_supported_targets: 'no_supported_targets',
        local_builder_toolchain_missing: 'toolchain_missing',
        betterdesk_client_builder_not_ready: 'validation_failed',
        support_generator_module_not_ready: 'validation_failed',
    };
    return keys[code] ? `generator.errors.${keys[code]}` : 'errors.bad_request';
}

function sendGeneratorBuildError(req, res, error, status = 400) {
    const code = String(error?.code || error?.message || 'build_request_invalid').split(':', 1)[0];
    const details = ['platforms_required', 'unsupported_platform'].includes(code)
        && Array.isArray(error?.details) && error.details.length
        ? error.details
        : [];
    return res.status(status).json({
        success: false,
        error: req.t(generatorBuildErrorKey(code)),
        code,
        details,
    });
}

function sendGeneratorNotReady(req, res) {
    const code = generatorNotReadyError();
    return res.status(400).json({
        success: false,
        error: req.t(generatorBuildErrorKey(code)),
        code,
        details: [],
    });
}

function validateGeneratorPlatforms(req, res, platforms = req.body?.platforms) {
    const requested = Array.isArray(platforms) ? platforms : null;
    const result = clientTemplateWorker.validatePlatformSelection(requested);
    if (!result.valid) {
        const error = new Error(result.error);
        error.code = result.error;
        error.details = result.details;
        sendGeneratorBuildError(req, res, error);
        return null;
    }
    return result;
}

function currentClientRevision() {
    if (!EMBEDDED_MODE) return null;
    const commit = String(clientBuilder.readState().installedCommit || '').trim();
    return /^[a-f0-9]{40}$/i.test(commit) ? commit : null;
}

function generationForConfig(configFingerprint, clientCommit = currentClientRevision()) {
    if (!EMBEDDED_MODE || !clientCommit) return configFingerprint;
    return clientBuilder.generationKey(configFingerprint, clientCommit);
}

async function resolvePublicBundle(publicId) {
    return db.getAgentBundleByPublicId(publicId);
}

async function resolveBundleSlug({ preferred, name, fallbackId, excludeBundleId = null }) {
    const normalizedPreferred = preferred ? bundleService.normalizeSlug(preferred) : '';
    if (normalizedPreferred) {
        const check = bundleService.validateSlug(normalizedPreferred);
        if (!check.valid) {
            return { ok: false, error: check.error };
        }
        if (await db.isAgentBundleSlugTaken(normalizedPreferred, excludeBundleId)) {
            return { ok: false, error: 'slug_taken' };
        }
        return { ok: true, slug: normalizedPreferred };
    }
    const slug = bundleService.allocateUniqueSlug({
        preferred: null,
        name,
        fallbackId,
        isTaken: (s) => db.isAgentBundleSlugTaken(s, excludeBundleId),
    });
    return { ok: true, slug };
}

/**
 * Prepare the signed server profile for BetterDesk Support embedded builds.
 * Branding colors/logos are not embedded in the binary — Client Branding API
 * supplies runtime appearance.
 */
async function finalizeSupportBranding(input) {
    const src = input || {};
    const branding = { ...src };
    const hostNorm = conn.normalizeServerHost(
        branding.server_host || clientConfigHost.resolveClientFacingHost?.() || conn.defaultServerHost()
    );
    const host = hostNorm.valid ? hostNorm.host : String(branding.server_host || '').trim();
    const useHttps = !!(branding.use_https ?? true);
    const apiPort = String(branding.api_port || conn.defaultApiPort());
    const scheme = useHttps ? 'https' : 'http';
    const omitPort = (scheme === 'https' && apiPort === '443') || (scheme === 'http' && apiPort === '80');
    const apiServer = branding.api_server
        || (omitPort ? `${scheme}://${host}` : `${scheme}://${host}:${apiPort}`);
    const pubKey = (await keyService.resolvePublicKey()) || branding.public_key || '';

    branding.server_host = host;
    branding.relay_host = String(branding.relay_host || host).trim();
    branding.api_server = apiServer;
    branding.api_port = apiPort;
    branding.use_https = useHttps;
    branding.public_key = pubKey;
    branding.server_key = pubKey;
    branding.app_name = String(branding.app_name || branding.company_name || 'BetterDesk Support Agent').trim()
        || 'BetterDesk Support Agent';
    branding.company_name = String(branding.company_name || branding.app_name).trim();
    branding.product_name = branding.app_name;
    branding.disable_settings = branding.disable_settings !== false;
    branding.sku = 'betterdesk-support';
    branding.generator_kind = 'betterdesk-support';
    branding.generator_version = 2;
    branding.server = {
        address: omitPort ? `${scheme}://${host}` : `${scheme}://${host}:${apiPort}`,
        api_url: apiServer,
        public_key: pubKey,
    };
    delete branding.enrollment_token;
    delete branding.has_enrollment_token;
    delete branding.enrollment_token_masked;
    return branding;
}

function publicBrandingView(branding) {
    if (!branding || typeof branding !== 'object') return branding;
    const out = { ...branding };
    delete out.enrollment_token;
    delete out.has_enrollment_token;
    delete out.enrollment_token_masked;
    return out;
}

function resolveBuildWorker() {
    return clientTemplateWorker;
}

function availablePlatformKeys() {
    return new Set(clientTemplateWorker.getAvailablePlatforms().map((p) => (
        `${p.platform}/${p.arch}/${p.format}`
    )));
}

function filterAvailableBuilds(builds) {
    const keys = availablePlatformKeys();
    return (builds || []).filter((build) => (
        keys.has(`${build.platform}/${build.arch}/${build.format}`)
    ));
}

// =========================================================================
//  Agents info page (replaces the confusing in-panel client Generator UI)
// =========================================================================

router.get('/agents', requireAuth, (_req, res) => {
    res.redirect(301, '/client-builds');
});

router.get('/generator', requireAuth, (_req, res) => {
    res.redirect(301, '/client-builds');
});

// =========================================================================
//  Module install gate
// =========================================================================

router.get('/api/generator/module/status', requireAuth, requireAdmin, async (req, res) => {
    try {
        const status = EMBEDDED_MODE
            ? await clientBuilder.getStatus()
            : await supportModule.getStatus();
        res.json({ success: true, data: status });
    } catch (err) {
        console.error('[generator] module status error:', err);
        res.status(500).json({ success: false, error: req.t('errors.server_error') });
    }
});

router.post('/api/generator/module/accept-terms', requireAuth, requireAdmin, async (req, res) => {
    try {
        const state = EMBEDDED_MODE
            ? await clientBuilder.acceptTerms()
            : await supportModule.acceptTerms();
        res.json({ success: true, data: state });
    } catch (err) {
        console.error('[generator] accept-terms error:', err);
        res.status(500).json({ success: false, error: req.t('errors.server_error') });
    }
});

router.post('/api/generator/module/install', requireAuth, requireAdmin, async (req, res) => {
    try {
        if (EMBEDDED_MODE) {
            clientBuilder.ensureSigningKeySync();
            if (!require('../services/supportGeneratorModule').isSigningSeedValid()) {
                return res.status(400).json({
                    success: false,
                    error: 'custom_client_signing_seed_required',
                });
            }
            const state = await clientBuilder.syncSource({
                repo: req.body?.repo,
                ref: req.body?.ref || req.body?.tag,
                force: true,
            });
            return res.json({ success: true, data: state });
        }
        const repo = req.body?.repo ? String(req.body.repo).trim() : undefined;
        const tag = req.body?.tag ? String(req.body.tag).trim() : undefined;
        const state = await supportModule.installFromGitHub({ repo, tag });
        res.json({ success: true, data: state });
    } catch (err) {
        const code = err.code || '';
        if (code === 'terms_not_accepted') {
            return res.status(400).json({
                success: false,
                error: req.t('generator.module_terms_required'),
                code,
            });
        }
        if (code === 'no_release' || code === 'no_template_asset') {
            return res.status(404).json({
                success: false,
                error: err.message || req.t('generator.module_no_release'),
                code,
            });
        }
        console.error('[generator] module install error:', err);
        const status = err.statusCode === 403 ? 502 : 500;
        res.status(status).json({
            success: false,
            error: err.message || req.t('errors.server_error'),
            code: code || 'install_failed',
        });
    }
});

router.post(
    '/api/generator/module/install-local',
    requireAuth,
    requireAdmin,
    moduleUpload.single('archive'),
    async (req, res) => {
        const uploaded = req.file?.path;
        try {
            if (EMBEDDED_MODE) {
                return res.status(400).json({
                    success: false,
                    error: 'embedded_builder_requires_client_source_sync',
                });
            }
            if (!uploaded) {
                return res.status(400).json({ success: false, error: 'generator_archive_required' });
            }
            const version = String(req.body?.version || 'local').trim().slice(0, 100);
            const state = await supportModule.installFromLocalArchive(uploaded, version);
            return res.json({ success: true, data: state });
        } catch (err) {
            console.error('[generator] local module install error:', err);
            const code = err.code || err.message || 'install_failed';
            return res.status(400).json({ success: false, error: code, code });
        } finally {
            const confined = uploaded ? resolveConfinedMulterPath(uploaded) : null;
            if (confined) fs.rm(confined, { force: true }, () => {});
        }
    },
);

// =========================================================================
//  Bundle management API (admin only)
// =========================================================================

router.get('/api/generator/bundles', requireAuth, requireAdmin, async (req, res) => {
    try {
        const includeRevoked = req.query.includeRevoked === '1';
        const includeLegacy = req.query.includeLegacy === '1';
        const rows = await db.listAgentBundles({ includeRevoked });
        const filtered = includeLegacy
            ? rows
            : (rows || []).filter(isBetterDeskSupportBundle);
        res.json({ success: true, data: { bundles: filtered.map(serializeBundle) } });
    } catch (err) {
        console.error('[generator] list bundles error:', err);
        res.status(500).json({ success: false, error: req.t('errors.server_error') });
    }
});

router.get('/api/generator/bundles/:bundleId', requireAuth, requireAdmin, async (req, res) => {
    try {
        const row = await db.getAgentBundle(req.params.bundleId);
        if (!row) return res.status(404).json({ success: false, error: req.t('errors.not_found') });
        const bundle = serializeBundle(row);
        const builds = await db.listAgentBundleBuildsForHash(activeBuildHash(row));
        bundle.builds = filterAvailableBuilds(builds);
        res.json({ success: true, data: { bundle } });
    } catch (err) {
        console.error('[generator] get bundle error:', err);
        res.status(500).json({ success: false, error: req.t('errors.server_error') });
    }
});

router.get('/api/generator/defaults', requireAuth, requireAdmin, async (req, res) => {
    const settings = await readGeneratorSettings(req);
    const host = clientConfigHost.resolveClientFacingHost(req) || conn.defaultServerHost();
    res.json({
        success: true,
        data: {
            server_host: host,
            relay_host: settings.relay_url || host,
            use_https: settings.use_https,
            api_port: conn.defaultApiPort(),
            public_key: (await keyService.resolvePublicKey()) || '',
            app_name: settings.app_name || 'BetterDesk Support Agent',
            settings,
        },
    });
});

router.get('/api/generator/settings', requireAuth, requirePermission('enrollment.manage'), async (req, res) => {
    try {
        const defaults = defaultGeneratorSettings(req);
        const settings = await readGeneratorSettings(req);
        const saved = await loadSavedGeneratorSettings();
        res.json({
            success: true,
            data: {
                settings,
                defaults,
                configured: Object.keys(saved).length > 0,
            },
        });
    } catch (err) {
        console.error('[generator] read settings error:', err);
        res.status(500).json({ success: false, error: req.t('errors.server_error') });
    }
});

router.put('/api/generator/settings', requireAuth, requirePermission('enrollment.manage'), async (req, res) => {
    try {
        const defaults = defaultGeneratorSettings(req);
        const saved = await loadSavedGeneratorSettings();
        const normalized = normalizeGeneratorSettings(req.body, Object.assign({}, defaults, saved));
        if (!normalized.valid) {
            return res.status(400).json({
                success: false,
                error: req.t(normalized.errorKey || 'generator.errors.validation_failed'),
                errors: normalized.errors || [],
            });
        }
        await db.setSetting(GENERATOR_SETTINGS_KEY, JSON.stringify(normalized.settings));
        try {
            await db.logAction(
                req.session?.userId || null,
                'generator_settings_updated',
                `Updated Generator Agent settings (${normalized.settings.app_name})`,
                req.ip
            );
        } catch (_) { /* audit is best effort */ }
        res.json({ success: true, data: { settings: normalized.settings } });
    } catch (err) {
        console.error('[generator] save settings error:', err);
        res.status(500).json({ success: false, error: req.t('errors.server_error') });
    }
});

router.post('/api/generator/bundles', requireAuth, requireAdmin, async (req, res) => {
    try {
        const namedInstaller = Object.hasOwn(req.body || {}, 'agent_name_suffix');
        let nameInput = req.body?.name;
        let brandingInput = req.body?.branding;
        let requestedPlatforms = req.body?.platforms;
        if (namedInstaller) {
            const suffix = req.body.agent_name_suffix;
            if (typeof suffix !== 'string' || suffix.length > 30 || /[^A-Za-z0-9_ -]/.test(suffix)) {
                return res.status(400).json({ success: false, error: req.t('agents.installer_invalid_name') });
            }
            requestedPlatforms = bundleService.NAMED_PACKAGE_TARGETS;
            if (!EMBEDDED_MODE || process.env.AGENT_BUILD_WORKER === 'off' || !generatorReady()
                || !clientTemplateWorker.validatePlatformSelection(requestedPlatforms).valid) {
                return res.status(503).json({ success: false, error: req.t('agents.installer_unavailable') });
            }
            const { host, relay, api } = clientConfigHost.resolveRustDeskEndpoints(req);
            nameInput = suffix.trim() ? `BetterDesk - ${suffix.trim()}` : 'BetterDesk';
            const apiUrl = URL.canParse(api) ? new URL(api) : null;
            if (!host || !relay || !apiUrl || !['https:', 'http:'].includes(apiUrl.protocol)) {
                return res.status(503).json({ success: false, error: req.t('agents.installer_unavailable') });
            }
            brandingInput = {
                app_name: nameInput,
                server_host: host,
                relay_host: relay,
                api_server: api.replace(/\/api\/?$/, '').replace(/\/$/, ''),
                api_port: apiUrl.port || (apiUrl.protocol === 'https:' ? '443' : '80'),
                use_https: apiUrl.protocol === 'https:',
            };
        }
        if (!generatorReady()) {
            return sendGeneratorNotReady(req, res);
        }
        const platformSelection = validateGeneratorPlatforms(req, res, requestedPlatforms);
        if (!platformSelection) return;
        const name = String(nameInput || '').trim().slice(0, 100);
        if (!name) {
            return res.status(400).json({ success: false, error: req.t('generator.errors.name_required') });
        }
        const productType = PRODUCT_TYPES.BETTERDESK_SUPPORT;
        const { valid, errors, normalized: base } = bundleService.validateBranding(brandingInput || {});
        if (!valid) {
            return res.status(400).json({ success: false, error: req.t('generator.errors.validation_failed'), errors, details: errors });
        }
        const bundleId = bundleService.generateBundleId();
        const slugResult = await resolveBundleSlug({
            preferred: namedInstaller ? bundleId : String(req.body.slug || '').trim(),
            name,
            fallbackId: bundleId,
        });
        if (!slugResult.ok) {
            return res.status(400).json({
                success: false,
                error: req.t('generator.errors.validation_failed'),
                errors: [slugResult.error],
                details: [slugResult.error],
            });
        }
        const normalized = await finalizeSupportBranding(base);
        if (namedInstaller) {
            if (!normalized.public_key) {
                return res.status(503).json({ success: false, error: req.t('agents.installer_unavailable') });
            }
            normalized.named_installer = true;
        }
        normalized.bundle_id = bundleId;
        const configFingerprint = bundleService.hashBranding(normalized);
        const clientCommit = currentClientRevision();
        const brandingHash = generationForConfig(configFingerprint, clientCommit);
        const created = await db.createAgentBundle({
            bundleId,
            slug: slugResult.slug,
            name,
            branding: JSON.stringify(normalized),
            brandingHash,
            configFingerprint,
            clientCommit,
            createdBy: req.session?.userId || null,
            productType,
        });
        try {
            await resolveBuildWorker().enqueueBuildsForHash(brandingHash, {
                platforms: Array.isArray(requestedPlatforms) ? requestedPlatforms : platformSelection.selected,
            });
        } catch (e) {
            console.error('[generator] enqueue builds failed:', e.message);
            return sendGeneratorBuildError(req, res, e, 503);
        }
        res.json({ success: true, data: { bundle: serializeBundle(created) } });
    } catch (err) {
        console.error('[generator] create bundle error:', err);
        res.status(500).json({ success: false, error: req.t('errors.server_error') });
    }
});

router.put('/api/generator/bundles/:bundleId', requireAuth, requireAdmin, async (req, res) => {
    try {
        if (!generatorReady()) {
            return sendGeneratorNotReady(req, res);
        }
        const platformSelection = validateGeneratorPlatforms(req, res);
        if (!platformSelection) return;
        const existing = await db.getAgentBundle(req.params.bundleId);
        if (!existing) return res.status(404).json({ success: false, error: req.t('errors.not_found') });
        const name = String(req.body.name || existing.name).trim().slice(0, 100);
        if (!name) {
            return res.status(400).json({ success: false, error: req.t('generator.errors.name_required') });
        }
        const existingBranding = parseBranding(existing.branding);
        const { valid, errors, normalized: base } = bundleService.validateBranding(req.body.branding || existingBranding);
        if (!valid) {
            return res.status(400).json({ success: false, error: req.t('generator.errors.validation_failed'), errors, details: errors });
        }
        const normalized = await finalizeSupportBranding(base);
        normalized.bundle_id = req.params.bundleId;
        const configFingerprint = bundleService.hashBranding(normalized);
        const clientCommit = currentClientRevision();
        const existingFingerprint = existing.config_fingerprint || existing.branding_hash;
        const configChanged = existingFingerprint !== configFingerprint;
        const brandingHash = configChanged
            ? generationForConfig(configFingerprint, clientCommit)
            : existing.branding_hash;
        let slug = existing.slug || '';
        if (req.body.slug !== undefined) {
            const slugResult = await resolveBundleSlug({
                preferred: String(req.body.slug || '').trim(),
                name,
                fallbackId: existing.bundle_id,
                excludeBundleId: existing.bundle_id,
            });
            if (!slugResult.ok) {
                return res.status(400).json({
                    success: false,
                    error: req.t('generator.errors.validation_failed'),
                    errors: [slugResult.error],
                    details: [slugResult.error],
                });
            }
            slug = slugResult.slug;
        } else if (!slug) {
            const slugResult = await resolveBundleSlug({
                preferred: null,
                name,
                fallbackId: existing.bundle_id,
                excludeBundleId: existing.bundle_id,
            });
            slug = slugResult.slug;
        }
        const updated = await db.updateAgentBundle(req.params.bundleId, {
            name,
            slug,
            branding: JSON.stringify(normalized),
            brandingHash,
            configFingerprint,
            clientCommit: clientCommit || existing.client_commit || null,
        });
        if (existing.branding_hash !== brandingHash || configChanged) {
            const platformsFilter = Array.isArray(req.body.platforms)
                ? req.body.platforms
                : platformSelection.selected;
            resolveBuildWorker().enqueueBuildsForHash(brandingHash, {
                platforms: platformsFilter,
            }).catch((e) => {
                console.error('[generator] enqueue builds failed:', e.message);
            });
        }
        res.json({ success: true, data: { bundle: serializeBundle(updated) } });
    } catch (err) {
        console.error('[generator] update bundle error:', err);
        res.status(500).json({ success: false, error: req.t('errors.server_error') });
    }
});

router.post('/api/generator/bundles/:bundleId/rebuild', requireAuth, requireAdmin, async (req, res) => {
    try {
        const row = await db.getAgentBundle(req.params.bundleId);
        if (!row) return res.status(404).json({ success: false, error: req.t('errors.not_found') });
        if (row.revoked) {
            return res.status(400).json({ success: false, error: req.t('generator.errors.rebuild_revoked') });
        }
        if (!generatorReady()) {
            return sendGeneratorNotReady(req, res);
        }
        const platformsFilter = Array.isArray(req.body?.platforms) ? req.body.platforms : null;
        const platformSelection = validateGeneratorPlatforms(req, res);
        if (!platformSelection) return;
        const result = await resolveBuildWorker().rebuildBundleById(
            req.params.bundleId,
            platformsFilter ? { platforms: platformsFilter } : undefined
        );
        if (!result.success) {
            return res.status(404).json({ success: false, error: req.t('errors.not_found') });
        }
        const listHash = result.brandingHash || row.branding_hash;
        const builds = await db.listAgentBundleBuildsForHash(listHash);
        res.json({
            success: true,
            data: {
                queued: result.platforms,
                builds: filterAvailableBuilds(builds),
            },
        });
    } catch (err) {
        console.error('[generator] rebuild bundle error:', err);
        res.status(500).json({ success: false, error: req.t('errors.server_error') });
    }
});

router.post(
    '/api/generator/bundles/:bundleId/rebuild/:platform/:arch/:format',
    requireAuth,
    requireAdmin,
    async (req, res) => {
        try {
            const row = await db.getAgentBundle(req.params.bundleId);
            if (!row) return res.status(404).json({ success: false, error: req.t('errors.not_found') });
            if (row.revoked) {
                return res.status(400).json({ success: false, error: req.t('generator.errors.rebuild_revoked') });
            }
            if (!row.branding_hash) {
                return res.status(400).json({ success: false, error: req.t('generator.errors.missing_hash') });
            }
            if (!generatorReady()) {
                return res.status(400).json({ success: false, error: generatorNotReadyError() });
            }
            const worker = resolveBuildWorker();
            const result = await worker.requeuePlatformBuild(
                activeBuildHash(row),
                req.params.platform,
                req.params.arch,
                req.params.format
            );
            if (!result.success) {
                const errKey = result.error === 'unsupported_platform'
                    ? 'generator.errors.unsupported_platform'
                    : 'errors.bad_request';
                return res.status(400).json({ success: false, error: req.t(errKey) });
            }
            const listHash = result.brandingHash || activeBuildHash(row);
            const builds = await db.listAgentBundleBuildsForHash(listHash);
            res.json({ success: true, data: { builds: builds || [] } });
        } catch (err) {
            console.error('[generator] rebuild platform error:', err);
            res.status(500).json({ success: false, error: req.t('errors.server_error') });
        }
    }
);

router.get('/api/generator/build-status', requireAuth, requireAdmin, (req, res) => {
    try {
        const status = clientTemplateWorker.getBuildWorkerStatus();
        res.json({ success: true, data: status });
    } catch (err) {
        console.error('[generator] build-status error:', err);
        res.status(500).json({ success: false, error: req.t('errors.server_error') });
    }
});

router.post('/api/generator/bundles/:bundleId/revoke', requireAuth, requireAdmin, async (req, res) => {
    try {
        const revoked = req.body.revoked !== false;
        const row = await db.setAgentBundleRevoked(req.params.bundleId, revoked);
        if (!row) return res.status(404).json({ success: false, error: req.t('errors.not_found') });
        res.json({ success: true, data: { bundle: serializeBundle(row) } });
    } catch (err) {
        console.error('[generator] revoke bundle error:', err);
        res.status(500).json({ success: false, error: req.t('errors.server_error') });
    }
});

router.delete('/api/generator/bundles/:bundleId', requireAuth, requireAdmin, async (req, res) => {
    try {
        const ok = await db.deleteAgentBundle(req.params.bundleId);
        if (!ok) return res.status(404).json({ success: false, error: req.t('errors.not_found') });
        res.json({ success: true });
    } catch (err) {
        console.error('[generator] delete bundle error:', err);
        res.status(500).json({ success: false, error: req.t('errors.server_error') });
    }
});

router.post('/api/generator/preview', requireAuth, requireAdmin, async (req, res) => {
    try {
        const rawBranding = await finalizeSupportBranding(req.body.branding || {});
        const { valid, errors, normalized } = bundleService.validateBranding(rawBranding);
        res.json({ success: true, data: { valid, errors, branding: publicBrandingView(normalized) }, errors });
    } catch (err) {
        console.error('[generator] preview error:', err);
        res.status(500).json({ success: false, error: req.t('errors.server_error') });
    }
});

router.get('/api/generator/platforms', requireAuth, requireAdmin, (req, res) => {
    const capabilities = EMBEDDED_MODE ? clientBuilder.getBuildCapabilities() : null;
    res.json({
        success: true,
        data: {
            platforms: clientTemplateWorker.getPlatformStatus(),
            availablePlatforms: clientTemplateWorker.getAvailablePlatforms(),
            capabilities,
        },
    });
});

// =========================================================================
//  Public download portal
// =========================================================================

router.get('/d/:publicId', async (req, res) => {
    try {
        const row = await resolvePublicBundle(req.params.publicId);
        if (!row || row.revoked) {
            return res.status(404).render('errors/404', {
                title: req.t('errors.not_found'),
                layout: false,
            });
        }
        const bundle = serializeBundle(row);
        const builds = filterAvailableBuilds(
            await db.listAgentBundleBuildsForHash(activeBuildHash(row))
        );
        const buildMap = {};
        for (const b of (builds || [])) {
            buildMap[`${b.platform}/${b.arch}/${b.format}`] = b.status;
        }
        const platforms = clientTemplateWorker.getAvailablePlatforms().map(p => ({
            ...p,
            status: buildMap[`${p.platform}/${p.arch}/${p.format}`] || 'pending',
        }));
        const gb = brandingService.getBranding();
        const globalBranding = {
            background: brandingService.buildBackgroundValue(gb.agentBgType, gb.agentBgColor, gb.agentBgGradient, gb.agentBgImageUrl),
            showPoweredBy: gb.agentShowPoweredBy !== 'false',
            appName: gb.appName || 'BetterDesk',
            logoUrl: gb.logoType === 'image' ? gb.logoUrl : '',
        };
        res.render('agent-download', {
            bundle,
            platforms,
            globalBranding,
            productType: normalizeProductType(row.product_type),
            t: req.t.bind(req),
        });
    } catch (err) {
        console.error('[generator] portal error:', err);
        res.status(500).render('errors/500', { title: req.t('errors.server_error'), layout: false });
    }
});

router.get('/api/d/:publicId/manifest', async (req, res) => {
    try {
        const row = await resolvePublicBundle(req.params.publicId);
        if (!row || row.revoked) return res.status(404).json({ success: false });
        const builds = filterAvailableBuilds(
            await db.listAgentBundleBuildsForHash(activeBuildHash(row))
        );
        const buildMap = {};
        for (const b of (builds || [])) {
            buildMap[`${b.platform}/${b.arch}/${b.format}`] = {
                status: b.status,
                size: Number(b.artifact_size || 0),
                sha256: b.artifact_sha256 || null,
            };
        }
        const platforms = clientTemplateWorker.getAvailablePlatforms().map(p => ({
            ...p,
            ...(buildMap[`${p.platform}/${p.arch}/${p.format}`] || { status: 'pending' }),
        }));
        res.json({
            success: true,
            data: {
                bundle_id: row.bundle_id,
                public_id: bundleService.publicBundleId(row),
                name: row.name,
                product_type: normalizeProductType(row.product_type),
                platforms,
            },
        });
    } catch (err) {
        console.error('[generator] manifest error:', err);
        res.status(500).json({ success: false });
    }
});

router.get('/api/d/:publicId/download/:platform/:arch/:format', async (req, res) => {
    try {
        const row = await resolvePublicBundle(req.params.publicId);
        if (!row || row.revoked) return res.status(404).json({ success: false });
        const build = await resolveBuildWorker().getReadyArtifact({
            brandingHash: activeBuildHash(row),
            platform: req.params.platform,
            arch: req.params.arch,
            format: req.params.format,
        });
        if (!build || !build.artifact_path) {
            return res.status(503).json({
                success: false,
                error: 'build_pending',
                status: build ? build.status : 'pending',
            });
        }
        await db.incrementAgentBundleDownload(row.bundle_id);
        return res.download(build.artifact_path);
    } catch (err) {
        console.error('[generator] download error:', err);
        res.status(500).json({ success: false });
    }
});

// =========================================================================
//  Legacy TOML config generator (deprecated, kept for compatibility)
// =========================================================================

router.get('/api/generator/config', requireAuth, async (req, res) => {
    try {
        const publicKey = await keyService.resolvePublicKey();
        res.json({
            success: true,
            data: {
                publicKey,
                serverUrl: config.hbbsApiUrl.replace('/api', ''),
                defaults: { rendezvousServer: '', apiServer: '', key: publicKey || '' },
            },
        });
    } catch (err) {
        console.error('Get generator config error:', err);
        res.status(500).json({ success: false, error: req.t('errors.server_error') });
    }
});

router.post('/api/generator/generate-config', requireAuth, async (req, res) => {
    try {
        const { serverHost, serverPort, relayHost, relayPort, clientName } = req.body;
        if (!serverHost) {
            return res.status(400).json({ success: false, error: 'Server host is required' });
        }
        const publicKey = await keyService.resolvePublicKey();
        const lines = [];
        lines.push(`rendezvous_server = ${serverHost}:${serverPort || 21116}`);
        // Relay needs an explicit port; clients given a bare host request relay
        // on the API port and the relay never pairs. Accept an already-qualified
        // host:port without doubling it.
        if (relayHost) {
            const relayEndpoint = conn.relayEndpointForHost(relayHost, relayPort);
            if (relayEndpoint) lines.push(`relay_server = ${relayEndpoint}`);
        }
        if (publicKey) lines.push(`key = ${publicKey}`);
        if (clientName) lines.push(`name = ${clientName}`);
        res.json({
            success: true,
            data: { config: lines.join('\n'), fileName: 'rustdesk.toml' },
        });
    } catch (err) {
        console.error('Generate config error:', err);
        res.status(500).json({ success: false, error: req.t('errors.server_error') });
    }
});

module.exports = router;
