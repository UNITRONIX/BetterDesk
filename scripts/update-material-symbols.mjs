#!/usr/bin/env node
/**
 * Maintainer-only: refresh self-hosted Material Symbols subsets for the console.
 *
 * Does NOT run in the panel / updateService. Download happens only on the
 * developer machine (Google Fonts CSS API → gstatic woff2).
 *
 * Usage (from repo root):
 *   node scripts/update-material-symbols.mjs
 *
 * Writes (both trees — the Go console embeds its own copy and serves it first):
 *   web-nodejs/public/fonts/MaterialSymbolsOutlined.woff2
 *   web-nodejs/public/fonts/MaterialSymbolsRounded.woff2
 *   web-nodejs/public/fonts/MATERIAL_SYMBOLS_VERSION.txt
 *   betterdesk-server/web/assets/fonts/ (same three files)
 * and rewrites the `?v=` cache-buster in every stylesheet that declares the
 * @font-face.
 */

import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = path.join(__dirname, '..');
const WEB = path.join(REPO_ROOT, 'web-nodejs');
const GO_WEB = path.join(REPO_ROOT, 'betterdesk-server', 'web');
const FONTS_DIR = path.join(WEB, 'public', 'fonts');
/*
 * The Go console embeds its own copy of the fonts it serves (web/embed.go) and
 * serves that copy ahead of the Node one, so both trees are scanned and both
 * are written. Scanning web-nodejs alone left every ligature that appears only
 * in the Go templates out of the subset — those icons rendered as their raw
 * ligature text inside the console chrome (#583).
 */
const SCAN_ROOTS = [WEB, GO_WEB];
const FONT_OUT_DIRS = [FONTS_DIR, path.join(GO_WEB, 'assets', 'fonts')];
const SCAN_EXTS = new Set(['.ejs', '.js', '.html', '.css', '.json']);
const CODEPOINTS_CACHE = path.join(__dirname, '.cache', 'MaterialSymbolsOutlined.codepoints');
const CODEPOINTS_URL =
    'https://raw.githubusercontent.com/google/material-design-icons/master/variablefont/MaterialSymbolsOutlined%5BFILL%2CGRAD%2Copsz%2Cwght%5D.codepoints';

/** Always include — may be set dynamically or only in docs/hints. */
const EXTRA_ICONS = [
    'monitoring',
    'widgets',
    'help',
    'help_outline',
    'error',
    'error_outline',
    'info',
    'warning',
    'check_circle',
    'radio_button_unchecked',
    'dns',
    'cloud',
    'security',
    'home_repair_service',
    'autorenew',
    /* Used in markup; keep even if a scan pattern misses them */
    'label',
    'assignment',
    'my_location',
];

const USER_AGENT =
    'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36';

/** Only lowercase Material-style ligatures inside icon spans. */
const LIGATURE_IN_ICON_SPAN =
    /material-icons(?:-round|-outlined)?\b[^>]*>\s*([a-z][a-z0-9_]{1,48})\s*</g;
/* Pseudo-element icons (`content: "expand_more"` + Material font family). */
const CSS_CONTENT_ICON = /content\s*:\s*["']([a-z][a-z0-9_]{1,48})["']/g;

const NAME_RE = /^[a-z][a-z0-9_]{1,48}$/;
const ICON_PROPERTY = /\bicon\s*:\s*['"]([a-z][a-z0-9_]{1,48})['"]/g;
const ICON_RETURN = /\breturn\s+['"]([a-z][a-z0-9_]{1,48})['"]/g;
const PLATFORM_ICON_MAP =
    /\b(?:windows|linux|mac|macos|android|ios)\s*:\s*['"]([a-z][a-z0-9_]{1,48})['"]/g;
const ICON_HELPER_LINE =
    /\b(?:createWindowCtrlBtn|createMaterialIconSpan|addItem|toggleButton)\b[^;\n]*/g;
const TEXT_CONTENT_LINE = /\btextContent\s*=[^;\n]*/g;
const QUOTED_ICON_NAME = /['"]([a-z][a-z0-9_]{1,48})['"]/g;
/* Lookup tables (`roleIcons = { pro: 'star' }`) pick a glyph by data value. */
const ICON_MAP_BLOCK = /\b\w*[Ii]cons?\w*\s*=\s*\{[^}]*\}/g;
/* Assignments picked from a ternary (`icon = on ? 'check_box' : '...'`). */
const ICON_ASSIGN_LINE = /\b\w*[Ii]con\w*\s*=[^;\n]*/g;
const ICON_TERNARY_PAIR =
    /\?\s*['"]([a-z][a-z0-9_]{1,48})['"]\s*:\s*['"]([a-z][a-z0-9_]{1,48})['"]/g;

function walkFiles(dir, out = []) {
    for (const ent of fs.readdirSync(dir, { withFileTypes: true })) {
        if (ent.name === 'node_modules' || ent.name === '.git' || ent.name === 'coverage') {
            continue;
        }
        const full = path.join(dir, ent.name);
        if (ent.isDirectory()) {
            walkFiles(full, out);
        } else if (SCAN_EXTS.has(path.extname(ent.name))) {
            out.push(full);
        }
    }
    return out;
}

async function loadValidIconNames() {
    fs.mkdirSync(path.dirname(CODEPOINTS_CACHE), { recursive: true });
    if (!fs.existsSync(CODEPOINTS_CACHE)) {
        console.log('Downloading Material Symbols codepoints…');
        const res = await fetch(CODEPOINTS_URL, { headers: { 'User-Agent': USER_AGENT } });
        if (!res.ok) {
            throw new Error(`Failed to fetch codepoints: HTTP ${res.status}`);
        }
        fs.writeFileSync(CODEPOINTS_CACHE, await res.text(), 'utf8');
    }
    const valid = new Set();
    for (const line of fs.readFileSync(CODEPOINTS_CACHE, 'utf8').split(/\r?\n/)) {
        const name = line.split(/\s+/)[0];
        if (name && NAME_RE.test(name)) {
            valid.add(name);
        }
    }
    if (valid.size < 1000) {
        throw new Error(`Codepoints look incomplete (${valid.size} names).`);
    }
    return valid;
}

function collectCssContentIcons(text, icons) {
    // A `content: "chevron_right"` only renders as a glyph when the same rule
    // asks for a Material icon font; plain generated content stays ignored.
    for (const block of text.split('}')) {
        if (!/Material\s*(?:Symbols|Icons)/.test(block)) continue;
        CSS_CONTENT_ICON.lastIndex = 0;
        let match;
        while ((match = CSS_CONTENT_ICON.exec(block)) !== null) {
            icons.add(match[1]);
        }
    }
}

function collectCandidateIcons() {
    const icons = new Set(EXTRA_ICONS);
    for (const root of SCAN_ROOTS) {
        for (const file of walkFiles(root)) {
            const text = fs.readFileSync(file, 'utf8');
            for (const pattern of [
                LIGATURE_IN_ICON_SPAN,
                ICON_PROPERTY,
                ICON_RETURN,
                PLATFORM_ICON_MAP,
            ]) {
                pattern.lastIndex = 0;
                let match;
                while ((match = pattern.exec(text)) !== null) {
                    icons.add(match[1]);
                }
            }

            // Desktop controls and a few widgets assign icon ligatures through
            // textContent or helper calls instead of literal <span> markup.
            for (const pattern of [ICON_HELPER_LINE, TEXT_CONTENT_LINE, ICON_ASSIGN_LINE]) {
                pattern.lastIndex = 0;
                let line;
                while ((line = pattern.exec(text)) !== null) {
                    QUOTED_ICON_NAME.lastIndex = 0;
                    let match;
                    while ((match = QUOTED_ICON_NAME.exec(line[0])) !== null) {
                        icons.add(match[1]);
                    }
                }
            }

            // Icons chosen from a lookup table keyed by role/state/type: the name
            // never sits next to `icon:`, so scan the whole map literal.
            ICON_MAP_BLOCK.lastIndex = 0;
            let block;
            while ((block = ICON_MAP_BLOCK.exec(text)) !== null) {
                QUOTED_ICON_NAME.lastIndex = 0;
                let match;
                while ((match = QUOTED_ICON_NAME.exec(block[0])) !== null) {
                    icons.add(match[1]);
                }
            }

            // Icons picked inline inside markup:
            // `(on ? 'check_box' : 'check_box_outline_blank')` next to an icon span.
            const lines = text.split(/\r?\n/);
            lines.forEach((line, idx) => {
                if (!/material-(?:icons|symbols)/.test(line)) return;
                const window = lines.slice(Math.max(0, idx - 3), idx + 4).join('\n');
                ICON_TERNARY_PAIR.lastIndex = 0;
                let pair;
                while ((pair = ICON_TERNARY_PAIR.exec(window)) !== null) {
                    icons.add(pair[1]);
                    icons.add(pair[2]);
                }
            });

            if (path.extname(file) === '.css') {
                collectCssContentIcons(text, icons);
            }
        }
    }
    return icons;
}

function collectIcons(valid) {
    const candidates = collectCandidateIcons();
    const icons = [];
    const skipped = [];
    for (const name of candidates) {
        if (valid.has(name)) {
            icons.push(name);
        } else {
            skipped.push(name);
        }
    }
    icons.sort((a, b) => a.localeCompare(b));
    if (skipped.length) {
        console.log(
            `Skipped ${skipped.length} non-Material ligature candidates (e.g. ${skipped.slice(0, 8).join(', ')})`
        );
    }
    return icons;
}

async function fetchText(url) {
    const res = await fetch(url, {
        headers: {
            'User-Agent': USER_AGENT,
            Accept: 'text/css,*/*;q=0.1',
        },
    });
    if (!res.ok) {
        throw new Error(`HTTP ${res.status} for ${url}`);
    }
    return res.text();
}

async function fetchBinary(url) {
    const res = await fetch(url, {
        headers: {
            'User-Agent': USER_AGENT,
            Accept: 'font/woff2,*/*;q=0.1',
        },
    });
    if (!res.ok) {
        throw new Error(`HTTP ${res.status} for ${url}`);
    }
    return Buffer.from(await res.arrayBuffer());
}

function extractWoff2Url(css) {
    // Subset kits often use /l/font?kit=… (no .woff2 suffix); full families use *.woff2.
    const m = css.match(/url\((https:\/\/fonts\.gstatic\.com\/[^)\s]+)\)/);
    if (!m) {
        throw new Error(
            'No fonts.gstatic.com URL in CSS response. ' +
                'Google may have changed the API; inspect the CSS manually.\n' +
                css.slice(0, 500)
        );
    }
    return m[1];
}

function sha256(buf) {
    return crypto.createHash('sha256').update(buf).digest('hex');
}

function buildCssUrl(familyApiName, icons) {
    // Google expects unencoded "+" for spaces in family; avoid URLSearchParams
    // which encodes "+" as "%2B" and breaks the CSS2 API.
    const family = `${familyApiName}:opsz,wght,FILL,GRAD@24,400,0,0`;
    const iconNames = encodeURIComponent(icons.join(','));
    return `https://fonts.googleapis.com/css2?family=${family}&icon_names=${iconNames}&display=block`;
}

async function downloadFamily(familyLabel, familyApiName, outName, icons) {
    const cssUrl = buildCssUrl(familyApiName, icons);
    console.log(`Fetching CSS for ${familyLabel} (${icons.length} icons)…`);
    console.log(`  ${cssUrl.slice(0, 140)}…`);
    const css = await fetchText(cssUrl);
    const fontUrl = extractWoff2Url(css);
    console.log(`  woff2: ${fontUrl}`);
    const buf = await fetchBinary(fontUrl);
    // A genuine N-icon subset is tens of KB; the full variable family is ~300 KB+.
    // Google silently ignores icon_names when the request is too long and hands back
    // the whole family, so check the size before writing — otherwise a full font gets
    // committed as if it were a subset and every install downloads 300 KB for nothing.
    const MAX_SUBSET_BYTES = 150 * 1024;
    if (buf.length > MAX_SUBSET_BYTES) {
        throw new Error(
            `${outName} is ${buf.length} bytes, far too large for a ${icons.length}-icon subset ` +
                '(expected ~30-60 KB). Google appears to have ignored icon_names and returned the ' +
                'full family; aborting instead of committing a full font.'
        );
    }
    const hash = sha256(buf);
    for (const dir of FONT_OUT_DIRS) {
        fs.mkdirSync(dir, { recursive: true });
        fs.writeFileSync(path.join(dir, outName), buf);
    }
    console.log(
        `  wrote ${outName} (${buf.length} bytes, sha256=${hash}) to ${FONT_OUT_DIRS.length} trees`
    );
    return { outName, size: buf.length, sha256: hash, fontUrl, cssUrl };
}

/*
 * Every @font-face that points at the subset lives in a different stylesheet
 * (web-nodejs/public/css/material-icons-local.css, the Go console's own copy of
 * that file, and betterdesk-server/web/assets/css/ux36/base.css which repeats
 * the declaration). Rewriting only one of them leaves the others pinning an old
 * `?v=` forever: the Go console serves a ?v= URL as `immutable`, so a browser
 * that once stored the previous font never asks again and the icons stay broken
 * after an update (#583).
 */
function collectFontCssFiles() {
    const files = [];
    for (const root of SCAN_ROOTS) {
        for (const file of walkFiles(root)) {
            if (path.extname(file) !== '.css') continue;
            if (/MaterialSymbols(?:Outlined|Rounded)\.woff2/.test(fs.readFileSync(file, 'utf8'))) {
                files.push(file);
            }
        }
    }
    return files;
}

function updateFontCacheBusters(outlined, rounded) {
    const replacements = [
        [
            /MaterialSymbolsOutlined\.woff2(?:\?v=[^'")]+)?/g,
            `MaterialSymbolsOutlined.woff2?v=${outlined.sha256.slice(0, 12)}`,
        ],
        [
            /MaterialSymbolsRounded\.woff2(?:\?v=[^'")]+)?/g,
            `MaterialSymbolsRounded.woff2?v=${rounded.sha256.slice(0, 12)}`,
        ],
    ];
    for (const cssPath of collectFontCssFiles()) {
        const before = fs.readFileSync(cssPath, 'utf8');
        let css = before;
        for (const [pattern, replacement] of replacements) {
            css = css.replace(pattern, replacement);
        }
        if (css === before) continue;
        fs.writeFileSync(cssPath, css, 'utf8');
        console.log(`  cache-buster updated: ${path.relative(REPO_ROOT, cssPath)}`);
    }
}

async function main() {
    fs.mkdirSync(FONTS_DIR, { recursive: true });
    const valid = await loadValidIconNames();
    const icons = collectIcons(valid);
    if (icons.length < 20) {
        throw new Error(`Suspiciously few icons scanned (${icons.length}); aborting.`);
    }
    if (!icons.includes('monitoring')) {
        throw new Error('Required ligature "monitoring" missing from icon list.');
    }

    console.log(`Collected ${icons.length} unique Material Symbols ligatures.`);

    const outlined = await downloadFamily(
        'Outlined',
        'Material+Symbols+Outlined',
        'MaterialSymbolsOutlined.woff2',
        icons
    );
    const rounded = await downloadFamily(
        'Rounded',
        'Material+Symbols+Rounded',
        'MaterialSymbolsRounded.woff2',
        icons
    );
    updateFontCacheBusters(outlined, rounded);

    for (const legacy of [
        'MaterialIcons-Regular.woff2',
        'MaterialIconsOutlined-Regular.woff2',
        'MaterialIconsRound-Regular.woff2',
    ]) {
        for (const dir of FONT_OUT_DIRS) {
            const p = path.join(dir, legacy);
            if (fs.existsSync(p)) {
                fs.unlinkSync(p);
                console.log(`Removed legacy ${legacy}`);
            }
        }
    }

    const lines = [
        'BetterDesk self-hosted Material Symbols (Apache-2.0)',
        'Upstream: https://github.com/google/material-design-icons (variablefont / Google Fonts CSS API)',
        'License: Apache License 2.0',
        `Generated: ${new Date().toISOString()}`,
        `Icon count: ${icons.length}`,
        '',
        `File: ${outlined.outName}`,
        `  size: ${outlined.size}`,
        `  sha256: ${outlined.sha256}`,
        `  source: ${outlined.fontUrl}`,
        '',
        `File: ${rounded.outName}`,
        `  size: ${rounded.size}`,
        `  sha256: ${rounded.sha256}`,
        `  source: ${rounded.fontUrl}`,
        '',
        'Axes instance: opsz=24, wght=400, FILL=0, GRAD=0',
        'display=block',
        '',
        'Icons (alphabetical):',
        icons.join(','),
        '',
    ];
    for (const dir of FONT_OUT_DIRS) {
        fs.mkdirSync(dir, { recursive: true });
        const versionPath = path.join(dir, 'MATERIAL_SYMBOLS_VERSION.txt');
        fs.writeFileSync(versionPath, lines.join('\n'), 'utf8');
        console.log(`Wrote ${path.relative(REPO_ROOT, versionPath)}`);
    }
    console.log('Done. Review hashes, then commit fonts + CSS together.');
}

main().catch((err) => {
    console.error(err);
    process.exit(1);
});
