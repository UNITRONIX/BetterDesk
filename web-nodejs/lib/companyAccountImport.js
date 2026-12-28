'use strict';

/**
 * CSV/XLSX parser and validator for organization company-account imports.
 * Returns normalized account records plus per-row validation errors so the
 * route can create valid accounts and report skipped/failed rows explicitly.
 */

const path = require('path');
const AdmZip = require('adm-zip');

const MAX_IMPORT_ROWS = 500;

const HEADER_ALIASES = {
    first_name: ['first_name', 'firstname', 'first', 'imie', 'imie_pierwsze'],
    last_name: ['last_name', 'lastname', 'last', 'nazwisko'],
    email: ['email', 'e_mail', 'mail', 'adres_email'],
    username: ['username', 'user_name', 'user', 'login', 'nazwa_uzytkownika'],
    password: ['password', 'initial_password', 'pass', 'haslo'],
    company_role: ['company_role', 'role', 'rola', 'typ_konta'],
};

function normalizeHeader(raw) {
    return String(raw == null ? '' : raw)
        .replace(/^\uFEFF/, '')
        .trim()
        .toLowerCase()
        .normalize('NFD')
        .replace(/[\u0300-\u036f]/g, '')
        .replace(/[^a-z0-9]+/g, '_')
        .replace(/^_+|_+$/g, '');
}

const NORMALIZED_ALIASES = (() => {
    const map = new Map();
    for (const [field, aliases] of Object.entries(HEADER_ALIASES)) {
        for (const alias of aliases) map.set(normalizeHeader(alias), field);
    }
    return map;
})();

function normalizeRoleValue(value) {
    const raw = String(value == null ? '' : value).trim();
    if (!raw) return 'user';
    const key = raw
        .toLowerCase()
        .normalize('NFD')
        .replace(/[\u0300-\u036f]/g, '')
        .replace(/[^a-z0-9]+/g, '_')
        .replace(/^_+|_+$/g, '');
    if (['manager', 'company_manager', 'admin', 'owner', 'kierownik', 'menedzer'].includes(key)) return 'manager';
    if (['user', 'member', 'employee', 'uzytkownik', 'pracownik', 'helpdesk', 'agent'].includes(key)) return 'user';
    return null;
}

function detectDelimiter(text) {
    const sample = String(text || '').replace(/^\uFEFF/, '');
    let line = '';
    let inQuotes = false;
    for (let i = 0; i < sample.length; i++) {
        const ch = sample[i];
        if (ch === '"') {
            if (inQuotes && sample[i + 1] === '"') { i++; continue; }
            inQuotes = !inQuotes;
            continue;
        }
        if (!inQuotes && (ch === '\n' || ch === '\r')) {
            if (line.trim()) break;
            line = '';
            continue;
        }
        line += ch;
    }
    if (!line.trim()) line = sample.split(/\r?\n/)[0] || '';
    const counts = { ',': 0, ';': 0, '\t': 0 };
    let quoted = false;
    for (let i = 0; i < line.length; i++) {
        const ch = line[i];
        if (ch === '"') {
            if (quoted && line[i + 1] === '"') { i++; continue; }
            quoted = !quoted;
            continue;
        }
        if (!quoted && Object.prototype.hasOwnProperty.call(counts, ch)) counts[ch]++;
    }
    let best = ',';
    for (const delimiter of [';', '\t', ',']) {
        if (counts[delimiter] > counts[best]) best = delimiter;
    }
    return best;
}

function parseCsv(text) {
    const cleaned = String(text || '').replace(/^\uFEFF/, '');
    const delimiter = detectDelimiter(cleaned);
    const rows = [];
    let row = [];
    let field = '';
    let inQuotes = false;
    for (let i = 0; i < cleaned.length; i++) {
        const ch = cleaned[i];
        if (inQuotes) {
            if (ch === '"') {
                if (cleaned[i + 1] === '"') { field += '"'; i++; }
                else inQuotes = false;
            } else {
                field += ch;
            }
            continue;
        }
        if (ch === '"' && field.trim() === '') {
            inQuotes = true;
            field = '';
            continue;
        }
        if (ch === delimiter) {
            row.push(field);
            field = '';
            continue;
        }
        if (ch === '\r' || ch === '\n') {
            if (ch === '\r' && cleaned[i + 1] === '\n') i++;
            row.push(field);
            field = '';
            rows.push(row);
            row = [];
            continue;
        }
        field += ch;
    }
    if (field !== '' || row.length) {
        row.push(field);
        rows.push(row);
    }
    return rows;
}

function decodeXml(value) {
    return String(value == null ? '' : value)
        .replace(/<!\[CDATA\[([\s\S]*?)\]\]>/g, '$1')
        .replace(/&#x([0-9a-f]+);/gi, (_, hex) => String.fromCodePoint(parseInt(hex, 16)))
        .replace(/&#(\d+);/g, (_, dec) => String.fromCodePoint(parseInt(dec, 10)))
        .replace(/&lt;/g, '<')
        .replace(/&gt;/g, '>')
        .replace(/&quot;/g, '"')
        .replace(/&apos;/g, "'")
        .replace(/&amp;/g, '&');
}

function extractTextRuns(xml) {
    let out = '';
    const re = /<t(?:\s[^>]*)?>([\s\S]*?)<\/t>/g;
    let match;
    while ((match = re.exec(String(xml || '')))) out += decodeXml(match[1]);
    return out;
}

function xmlAttr(attrs, name) {
    const escaped = String(name).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    const re = new RegExp(`(?:^|\\s)${escaped}\\s*=\\s*(?:"([^"]*)"|'([^']*)')`, 'i');
    const match = re.exec(String(attrs || ''));
    return match ? decodeXml(match[1] !== undefined ? match[1] : match[2]) : '';
}

function columnIndexFromRef(ref) {
    const letters = String(ref || '').replace(/[^A-Za-z]/g, '').toUpperCase();
    if (!letters) return -1;
    let index = 0;
    for (const ch of letters) index = index * 26 + (ch.charCodeAt(0) - 64);
    return index - 1;
}

function parseXlsx(buffer) {
    let zip;
    try {
        zip = new AdmZip(buffer);
    } catch (_) {
        throw new Error('Invalid XLSX file');
    }
    const entries = new Map();
    for (const entry of zip.getEntries()) {
        entries.set(entry.entryName.replace(/\\/g, '/').replace(/^\/+/, '').toLowerCase(), entry);
    }
    const readEntry = (name) => {
        const entry = entries.get(String(name || '').replace(/\\/g, '/').replace(/^\/+/, '').toLowerCase());
        return entry ? entry.getData().toString('utf8') : '';
    };
    const hasEntry = (name) => entries.has(String(name || '').replace(/\\/g, '/').replace(/^\/+/, '').toLowerCase());

    const workbookXml = readEntry('xl/workbook.xml');
    let sheetPath = '';
    if (workbookXml) {
        const workbookRels = readEntry('xl/_rels/workbook.xml.rels');
        const sheetTag = /<sheet\b([^>]*)\/?>/i.exec(workbookXml);
        if (sheetTag && workbookRels) {
            const rid = xmlAttr(sheetTag[1], 'r:id') || xmlAttr(sheetTag[1], 'id');
            if (rid) {
                const relRe = /<Relationship\b([^>]*)\/?>/gi;
                let rel;
                while ((rel = relRe.exec(workbookRels))) {
                    if (xmlAttr(rel[1], 'Id') !== rid) continue;
                    let target = xmlAttr(rel[1], 'Target').replace(/^\/+/, '');
                    if (!target) break;
                    if (/^xl\//i.test(target)) sheetPath = target;
                    else sheetPath = 'xl/' + target.replace(/^\.\//, '');
                    break;
                }
            }
        }
    }
    if (!sheetPath || !hasEntry(sheetPath)) {
        const candidates = Array.from(entries.keys())
            .filter((name) => /^xl\/worksheets\/sheet\d+\.xml$/.test(name))
            .sort((a, b) => {
                const na = parseInt((a.match(/sheet(\d+)/) || [])[1] || '0', 10);
                const nb = parseInt((b.match(/sheet(\d+)/) || [])[1] || '0', 10);
                return na - nb;
            });
        sheetPath = candidates[0] || 'xl/worksheets/sheet1.xml';
    }
    const sheetXml = readEntry(sheetPath);
    if (!sheetXml) throw new Error('Worksheet not found in XLSX file');

    const sharedStrings = [];
    const sharedXml = readEntry('xl/sharedStrings.xml');
    if (sharedXml) {
        const siRe = /<si\b[^>]*>([\s\S]*?)<\/si>/gi;
        let si;
        while ((si = siRe.exec(sharedXml))) sharedStrings.push(extractTextRuns(si[1]));
    }

    const rowMap = new Map();
    let nextRow = 0;
    const rowRe = /<row\b([^>]*?)(?:\/>|>([\s\S]*?)<\/row>)/gi;
    let rowMatch;
    while ((rowMatch = rowRe.exec(sheetXml))) {
        const attrs = rowMatch[1] || '';
        const inner = rowMatch[2] || '';
        const rAttr = parseInt(xmlAttr(attrs, 'r'), 10);
        const rowIndex = Number.isFinite(rAttr) && rAttr > 0 ? rAttr - 1 : nextRow;
        nextRow = Math.max(nextRow, rowIndex + 1);
        const cells = [];
        let nextCol = 0;
        const cellRe = /<c\b([^>]*?)(?:\/>|>([\s\S]*?)<\/c>)/gi;
        let cellMatch;
        while ((cellMatch = cellRe.exec(inner))) {
            const cellAttrs = cellMatch[1] || '';
            const cellInner = cellMatch[2] || '';
            const col = columnIndexFromRef(xmlAttr(cellAttrs, 'r'));
            const colIndex = col >= 0 ? col : nextCol;
            nextCol = Math.max(nextCol, colIndex + 1);
            const type = xmlAttr(cellAttrs, 't');
            let value = '';
            if (type === 'inlineStr') {
                value = extractTextRuns(cellInner);
            } else {
                const vMatch = /<v(?:\s[^>]*)?>([\s\S]*?)<\/v>/i.exec(cellInner);
                const raw = vMatch ? vMatch[1] : '';
                if (type === 's') {
                    const idx = parseInt(raw, 10);
                    value = Number.isFinite(idx) ? (sharedStrings[idx] || '') : '';
                } else if (type === 'b') {
                    value = raw === '1' ? 'true' : raw === '0' ? 'false' : decodeXml(raw);
                } else {
                    value = decodeXml(raw);
                }
            }
            cells[colIndex] = value;
        }
        rowMap.set(rowIndex, cells);
    }
    const rows = [];
    const maxRow = rowMap.size ? Math.max(...rowMap.keys()) : -1;
    for (let i = 0; i <= maxRow; i++) rows.push(rowMap.get(i) || []);
    return rows;
}

function isValidEmail(email) {
    if (!email || email.length > 254) return false;
    if (/[\r\n\t]/.test(email)) return false;
    return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email);
}

function validateRecord(record) {
    const problems = [];
    if (!record.first_name) problems.push('first_name is required');
    else if (record.first_name.length > 100) problems.push('first_name is too long (max 100)');
    if (!record.last_name) problems.push('last_name is required');
    else if (record.last_name.length > 100) problems.push('last_name is too long (max 100)');
    if (!isValidEmail(record.email)) problems.push('email is invalid');
    if (!record.username) problems.push('username is required');
    else if (record.username.length < 3 || record.username.length > 128) problems.push('username must be 3-128 characters');
    else if (/\s/.test(record.username)) problems.push('username cannot contain whitespace');
    if (!record.password) problems.push('password is required');
    else if (record.password.length < 8) problems.push('password must be at least 8 characters');
    else if (record.password.length > 200) problems.push('password is too long (max 200)');
    if (!record.company_role) problems.push('company_role must be "user" or "manager"');
    return problems;
}

function parseAccountImport(buffer, filename) {
    const ext = path.extname(String(filename || '')).toLowerCase();
    let rows;
    if (ext === '.csv' || ext === '.tsv' || ext === '.txt') {
        rows = parseCsv(Buffer.isBuffer(buffer) ? buffer.toString('utf8') : String(buffer || ''));
    } else if (ext === '.xlsx' || ext === '.xlsm') {
        rows = parseXlsx(buffer);
    } else if (ext === '.xls') {
        throw new Error('Legacy .xls files are not supported. Save the file as .xlsx or CSV.');
    } else {
        throw new Error('Unsupported file type. Use CSV or .xlsx.');
    }

    let headerIndex = -1;
    for (let i = 0; i < rows.length; i++) {
        const row = rows[i] || [];
        if (row.some((cell) => String(cell == null ? '' : cell).trim() !== '')) {
            headerIndex = i;
            break;
        }
    }
    if (headerIndex < 0) throw new Error('The file is empty');
    const headerRow = rows[headerIndex] || [];
    const columns = {};
    headerRow.forEach((cell, index) => {
        const field = NORMALIZED_ALIASES.get(normalizeHeader(cell));
        if (field && columns[field] === undefined) columns[field] = index;
    });
    const missing = ['first_name', 'last_name', 'email', 'password'].filter((field) => columns[field] === undefined);
    if (missing.length) throw new Error(`Missing required column(s): ${missing.join(', ')}`);

    const records = [];
    const errors = [];
    for (let i = headerIndex + 1; i < rows.length; i++) {
        const row = rows[i] || [];
        if (!row.some((cell) => String(cell == null ? '' : cell).trim() !== '')) continue;
        const rowNumber = i + 1;
        const get = (field) => {
            if (columns[field] === undefined) return '';
            const raw = row[columns[field]];
            return String(raw == null ? '' : raw).trim();
        };
        const passwordRaw = columns.password === undefined ? '' : (row[columns.password] == null ? '' : String(row[columns.password]));
        const email = get('email');
        const username = get('username') || email;
        const record = {
            row: rowNumber,
            first_name: get('first_name'),
            last_name: get('last_name'),
            email,
            username,
            password: passwordRaw,
            company_role: normalizeRoleValue(get('company_role')),
        };
        const problems = validateRecord(record);
        if (problems.length) {
            errors.push({ row: rowNumber, username: username || email, message: problems.join('; ') });
        } else {
            records.push(record);
        }
    }
    return { records, errors };
}

module.exports = {
    MAX_IMPORT_ROWS,
    parseCsv,
    parseXlsx,
    parseAccountImport,
    normalizeRoleValue,
    normalizeHeader,
};
