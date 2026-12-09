'use strict';

/**
 * The devices status filter must survive leaving the page. These checks read
 * the shipped source: the page script has no module boundary, and a silent
 * reset back to Online hides offline clients (#576).
 */

const fs = require('fs');
const path = require('path');

const CONSOLE_ROOT = path.join(__dirname, '..');
const SOURCE = fs.readFileSync(path.join(CONSOLE_ROOT, 'public', 'js', 'devices.js'), 'utf8');
const TEMPLATE = fs.readFileSync(path.join(CONSOLE_ROOT, 'views', 'devices.ejs'), 'utf8');

function functionBody(name, nextName) {
    const start = SOURCE.indexOf(`function ${name}(`);
    const end = nextName ? SOURCE.indexOf(`function ${nextName}(`, start + 1) : SOURCE.length;
    return SOURCE.slice(start, end > start ? end : undefined);
}

describe('devices status filter persistence', () => {
    test('an empty browser starts on all devices, not online only', () => {
        expect(SOURCE).toMatch(/let currentFilter = 'all'/);
        expect(SOURCE).not.toMatch(/let currentFilter = 'online'/);
    });

    test('the saved choice is read from this browser before the list renders', () => {
        expect(SOURCE).toContain("const STORAGE_STATUS_FILTER = 'bd_devices_status_filter'");
        const reader = functionBody('readStoredStatusFilter', 'writeStoredStatusFilter');
        expect(reader).toContain('localStorage.getItem(STORAGE_STATUS_FILTER)');
        expect(reader).toContain('STATUS_FILTERS.has(saved)');
        const init = functionBody('initFilters', 'initShowDeletedToggle');
        expect(init).toMatch(/currentFilter = readStoredStatusFilter\(\)/);
        expect(init.indexOf('readStoredStatusFilter()')).toBeLessThan(init.indexOf('addEventListener'));
    });

    test('a missing or unknown stored value falls back to all', () => {
        const reader = functionBody('readStoredStatusFilter', 'writeStoredStatusFilter');
        const allowCheck = reader.indexOf('if (STATUS_FILTERS.has(saved)) return saved;');
        const fallback = reader.lastIndexOf("return 'all'");
        expect(allowCheck).toBeGreaterThan(-1);
        expect(fallback).toBeGreaterThan(allowCheck);
    });

    test('changing the select writes the choice and does not write on load', () => {
        const writer = functionBody('writeStoredStatusFilter', 'initFilters');
        expect(writer).toContain('localStorage.setItem(STORAGE_STATUS_FILTER, value)');
        const init = functionBody('initFilters', 'initShowDeletedToggle');
        const changeAt = init.indexOf("addEventListener('change'");
        expect(changeAt).toBeGreaterThan(-1);
        expect(init.indexOf('writeStoredStatusFilter(currentFilter)')).toBeGreaterThan(changeAt);
        expect(init.indexOf('readStoredStatusFilter()')).toBeLessThan(changeAt);
        expect(init.slice(0, changeAt)).not.toContain('writeStoredStatusFilter');
    });

    test('the first paint selects all devices', () => {
        const selectAt = TEMPLATE.indexOf('id="device-status-filter"');
        const select = TEMPLATE.slice(selectAt, TEMPLATE.indexOf('</select>', selectAt));
        expect(select).toMatch(/<option value="all" selected>/);
        expect(select).not.toMatch(/value="online" selected/);
    });
});
