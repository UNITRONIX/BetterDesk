'use strict';

const crypto = require('crypto');
const fs = require('fs');
const path = require('path');

const root = path.join(__dirname, '..');
const read = (...parts) => fs.readFileSync(path.join(root, ...parts), 'utf8');
const kitPath = path.join(root, 'public', 'css', 'console-kit.css');
const goKitPath = path.join(root, '..', 'betterdesk-server', 'web', 'assets', 'css', 'console-kit.css');

describe('shared console UI kit', () => {
    const kit = read('public', 'css', 'console-kit.css');

    test('defines the canonical components and interaction states', () => {
        [
            '.btn', '.btn-primary', '.btn-secondary', '.btn-ghost', '.btn-danger',
            '.btn-warning', '.btn-outline',
            '.btn-sm', '.btn-icon', '.btn-link', '.btn-block',
            '.form-group', '.form-label', '.form-input', '.form-select', '.form-textarea',
            '.form-hint', '.form-error', '.form-input[aria-invalid="true"]',
            '.search-field', '.form-check', '.switch', '.choice-card', '.segmented',
            '.ui-tabs', '.ui-tab.is-active', '.page-header', '.toolbar',
            '.kit-card', '.kit-card-header', '.kit-card-title', '.kit-card-body',
            '.data-table', '.pagination', '.badge', '.inline-note', '.empty-state',
            '.modal', '.toast', '.summary-list', '.wizard-steps',
        ].forEach((selector) => {
            expect(kit).toContain(selector);
        });
    });

    test('keeps modal overlays hidden until opened', () => {
        const baseRule = kit.match(/\.modal-overlay,\s*\.ui-modal-overlay\s*\{[^}]*\}/s);
        expect(baseRule).not.toBeNull();
        expect(baseRule[0]).toMatch(/display:\s*none/);
        expect(baseRule[0]).not.toMatch(/display:\s*flex/);
        expect(kit).toMatch(/\.modal-overlay\.open[^{]*\{[^}]*display:\s*flex;/s);
        expect(kit).toMatch(/\.ui-modal-overlay\.open[^{]*\{[^}]*display:\s*flex;/s);
        expect(read('public', 'js', 'wizard.js')).toContain('modal-overlay wizard-overlay open');
        expect(read('public', 'js', 'devices.js')).toContain('modal-overlay delete-confirm-modal open');
    });

    test('stays flat: no gradients, glow or entrance animations', () => {
        expect(kit).not.toMatch(/gradient\s*\(/i);
        expect(kit).not.toMatch(/backdrop-filter/i);
        expect(kit).not.toMatch(/animation\s*:/i);
        expect(kit).not.toMatch(/box-shadow:\s*0\s+0\s+\d+px/i);
    });

    test('is byte-identical to the Go console copy', () => {
        const nodeHash = crypto.createHash('sha256').update(fs.readFileSync(kitPath)).digest('hex');
        const goHash = crypto.createHash('sha256').update(fs.readFileSync(goKitPath)).digest('hex');
        expect(nodeHash).toBe(goHash);
    });

    test('is loaded last in the Node layouts and login pages', () => {
        const main = read('views', 'layouts', 'main.ejs');
        expect(main).toContain('/css/console-kit.css');
        expect(main.indexOf('/css/console-kit.css')).toBeGreaterThan(main.indexOf('/css/<%= style %>.css'));
        for (const rel of ['views/login.ejs', 'views/desktop-login.ejs', 'views/login-reset.ejs']) {
            expect(read(rel)).toContain('/css/console-kit.css');
        }
    });

    test('ships a static component fixture covering core primitives', () => {
        const fixture = read('tests', 'fixtures', 'ui-kit.html');
        [
            'btn btn-primary', 'btn btn-secondary', 'search-field', 'form-group',
            'form-select', 'form-check', 'switch', 'choice-card', 'segmented',
            'ui-tabs', 'data-table', 'pagination', 'wizard-steps', 'summary-list',
            'empty-state', 'inline-note', 'badge',
        ].forEach((marker) => expect(fixture).toContain(marker));
    });

    test('new pages use kit classes and do not define local control styles', () => {
        const cssFiles = fs.readdirSync(path.join(root, 'public', 'css'))
            .filter((name) => ['lab.css', 'setup.css', 'wizard.css', 'agents.css'].includes(name));
        for (const name of cssFiles) {
            const css = read('public', 'css', name);
            expect(css).not.toMatch(/(^|\})\s*\.(btn|btn-primary|btn-secondary|form-input|form-select|search-field)\b/m);
        }
        for (const rel of ['views/lab.ejs', 'views/setup.ejs']) {
            const file = path.join(root, rel);
            if (!fs.existsSync(file)) continue;
            const view = fs.readFileSync(file, 'utf8');
            expect(view).not.toMatch(/class="[^"]*\b(filter-btn|tool-run-btn|toolbar-btn|form-control|settings-shell-tab|secaudit-tab)\b/);
        }
    });
});
