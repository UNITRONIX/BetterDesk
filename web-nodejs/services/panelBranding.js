'use strict';

/**
 * Panel branding bridge (strangler stage P4).
 *
 * Go owns the client-facing branding fields it exposes at /api/branding.
 * Node still stores the richer console-only appearance until Go has equivalent
 * profile, font, and generated-CSS support; that local copy is used as the
 * renderer/cache, not as a second writer for unsupported fields.
 */

const config = require('../config/config');
const betterdeskApi = require('./betterdeskApi');
const brandingService = require('./brandingService');
const panelTrust = require('./panelTrust');

const OWNER_GO = 'go';
const OWNER_NODE = 'node';

function panelBrandingOwner() {
    const raw = String(process.env.BACKEND_PANEL_BRANDING || config.backendPanelBranding || OWNER_GO)
        .trim()
        .toLowerCase();
    return raw === OWNER_NODE ? OWNER_NODE : OWNER_GO;
}

function writesGoToGo() {
    return panelBrandingOwner() === OWNER_GO;
}

function isUnavailable(result) {
    const status = result && result.status;
    if (status === 404 || status === 501 || status === 503) return true;
    return /ECONNREFUSED|ENOTFOUND|timeout|socket hang up/i.test(String(result && result.error || ''));
}

function panelConfig(method, req) {
    if (!req || !panelTrust.panelTrustEnabled()) return undefined;
    const identity = panelTrust.identityFromRequest(req);
    if (!identity) return undefined;
    const headers = panelTrust.panelTrustHeaders(identity, method, '/api/branding');
    return Object.keys(headers).length ? { headers } : undefined;
}

function flatten(updates) {
    return brandingService.flattenAppearanceInput(updates || {});
}

function isHttpUrl(value) {
    try {
        const url = new URL(String(value || ''));
        return (url.protocol === 'http:' || url.protocol === 'https:') && !!url.hostname;
    } catch (_) {
        return false;
    }
}

/** Project the shared/client-facing subset onto Go's branding contract. */
function toGoBranding(updates) {
    const flat = flatten(updates);
    const payload = {};
    const source = updates && typeof updates === 'object' ? updates : {};

    for (const key of ['company_name', 'phone', 'email', 'website', 'accent_color', 'support_contact', 'logo', 'clear_logo']) {
        if (Object.prototype.hasOwnProperty.call(source, key) && source[key] !== undefined) {
            payload[key] = source[key];
        }
    }
    if (flat.appName !== undefined) payload.company_name = String(flat.appName);
    for (const [sourceKey, targetKey] of [
        ['phone', 'phone'],
        ['email', 'email'],
        ['website', 'website'],
        ['supportContact', 'support_contact'],
        ['support_contact', 'support_contact'],
    ]) {
        if (Object.prototype.hasOwnProperty.call(source, sourceKey)) {
            payload[targetKey] = String(source[sourceKey] ?? '');
        }
    }

    const colors = flat.colors && typeof flat.colors === 'object' ? flat.colors : null;
    if (colors) {
        payload.colors = Object.fromEntries(
            Object.entries(colors).map(([key, value]) => [String(key), String(value ?? '')])
        );
        if (/^#[0-9a-f]{6}$/i.test(String(colors.accentBlue || ''))) {
            payload.accent_color = String(colors.accentBlue);
        }
    }

    if (source.accentColor !== undefined) payload.accent_color = String(source.accentColor);
    if (flat.logoUrl !== undefined) {
        const logoUrl = String(flat.logoUrl || '').trim();
        if (!logoUrl) {
            payload.clear_logo = true;
        } else if (isHttpUrl(logoUrl)) {
            payload.logo = { url: logoUrl };
        }
        // Go intentionally accepts only absolute HTTP(S) logo URLs. Relative
        // uploads remain Node-rendered and are not sent as invalid URLs.
    }
    return payload;
}

function fromGoBranding(value, current = {}) {
    if (!value || typeof value !== 'object') return null;
    const updates = {};
    if (value.company_name !== undefined) updates.appName = String(value.company_name);
    if (value.phone !== undefined) updates.phone = String(value.phone);
    if (value.email !== undefined) updates.email = String(value.email);
    if (value.website !== undefined) updates.website = String(value.website);
    if (value.support_contact !== undefined) updates.supportContact = String(value.support_contact);
    const remoteColors = value.colors && typeof value.colors === 'object' ? value.colors : {};
    const colors = { ...(current.colors || {}) };
    for (const [key, color] of Object.entries(remoteColors)) colors[key] = String(color ?? '');
    if (value.accent_color) colors.accentBlue = String(value.accent_color);
    if (Object.keys(remoteColors).length || value.accent_color) updates.colors = colors;
    if (value.logo && typeof value.logo === 'object' && isHttpUrl(value.logo.url)) {
        updates.logoType = 'image';
        updates.logoUrl = value.logo.url;
    }
    return updates;
}

function mergeGoBranding(localBranding, goBranding) {
    const local = localBranding && typeof localBranding === 'object' ? localBranding : {};
    const mapped = fromGoBranding(goBranding, local);
    if (!mapped) return local;
    return {
        ...local,
        ...mapped,
        ...(mapped.colors ? { colors: { ...(local.colors || {}), ...mapped.colors } } : {}),
    };
}

function clientBrandingFromNode() {
    const local = brandingService.getBranding();
    return {
        schema_version: 1,
        revision: brandingService.getBrandingRevision(),
        company_name: local.appName || 'BetterDesk',
        accent_color: local.colors?.accentBlue || '#4f6ef7',
        colors: { ...(local.colors || {}) },
        ...(local.logoUrl ? { logo: { url: local.logoUrl } } : {}),
    };
}

async function saveClientBrandingToNode(payload) {
    const updates = {};
    if (payload.company_name !== undefined) updates.appName = String(payload.company_name);
    const colors = { ...(payload.colors && typeof payload.colors === 'object' ? payload.colors : {}) };
    if (payload.accent_color !== undefined) colors.accentBlue = String(payload.accent_color);
    if (Object.keys(colors).length) updates.colors = colors;
    if (payload.clear_logo) {
        updates.logoUrl = '';
    } else if (payload.logo && isHttpUrl(payload.logo.url)) {
        updates.logoType = 'image';
        updates.logoUrl = payload.logo.url;
    }
    if (Object.keys(updates).length) await brandingService.saveBranding(updates);
    return clientBrandingFromNode();
}

function throwGoError(result, fallbackMessage) {
    const error = new Error(result.error || fallbackMessage);
    error.status = result.status || 502;
    error.fromGo = true;
    throw error;
}

async function loadBrandingFromGo(req) {
    if (panelBrandingOwner() !== OWNER_GO) return null;
    const fn = betterdeskApi.getBranding;
    if (typeof fn !== 'function') return null;
    let result;
    try {
        result = await fn(panelConfig('GET', req));
    } catch (err) {
        result = { success: false, error: err.message };
    }
    if (!result) return null;
    if (result.success) return result.data?.branding || result.data || null;
    if (isUnavailable(result)) return null;
    throwGoError(result, 'Could not load branding');
}

async function saveBrandingToGo(updates, req) {
    const payload = toGoBranding(updates);
    if (Object.keys(payload).length === 0) return { skipped: true };
    const fn = betterdeskApi.saveBranding;
    if (typeof fn !== 'function') return null;
    let result;
    try {
        result = await fn(payload, panelConfig('POST', req));
    } catch (err) {
        result = { success: false, error: err.message };
    }
    if (!result) return null;
    if (result.success) return result.data || {};
    if (isUnavailable(result)) return null;
    throwGoError(result, 'Could not save branding');
}

async function saveBranding(updates, req) {
    if (panelBrandingOwner() === OWNER_NODE) {
        await brandingService.saveBranding(updates);
        return brandingService.getBranding();
    }

    const goResult = await saveBrandingToGo(updates, req);
    // The local service remains the console-only appearance renderer/cache.
    // If Go is temporarily too old/unavailable, it also remains the rollback
    // writer for this request.
    await brandingService.saveBranding(updates);
    return { branding: brandingService.getBranding(), goResult, goUnavailable: goResult === null };
}

async function resetBranding(req) {
    if (panelBrandingOwner() === OWNER_GO) {
        await saveBrandingToGo({
            company_name: 'BetterDesk',
            phone: '',
            email: '',
            website: '',
            accent_color: '#4f6ef7',
            support_contact: '',
            colors: {},
            clear_logo: true,
        }, req);
    }
    await brandingService.resetBranding();
    return brandingService.getBranding();
}

async function loadClientBranding(req) {
    if (panelBrandingOwner() === OWNER_GO) {
        const remote = await loadBrandingFromGo(req);
        if (remote) return remote;
    }
    return clientBrandingFromNode();
}

async function saveClientBranding(payload, req) {
    if (panelBrandingOwner() === OWNER_GO) {
        if (Object.keys(toGoBranding(payload)).length > 0) {
            const goResult = await saveBrandingToGo(payload, req);
            if (goResult !== null) {
                return goResult;
            }
        }
    }
    const branding = await saveClientBrandingToNode(payload || {});
    return { success: true, revision: branding.revision, branding };
}

async function importPreset(preset, req) {
    return brandingService.importPreset(preset, (updates) => saveBranding(updates, req));
}

async function applyProfile(id, req) {
    return brandingService.applyProfile(id, (preset) => importPreset(preset, req));
}

module.exports = {
    OWNER_GO,
    OWNER_NODE,
    panelBrandingOwner,
    writesGoToGo,
    isUnavailable,
    toGoBranding,
    fromGoBranding,
    mergeGoBranding,
    loadBrandingFromGo,
    saveBrandingToGo,
    saveBranding,
    resetBranding,
    loadClientBranding,
    saveClientBranding,
    importPreset,
    applyProfile,
};
