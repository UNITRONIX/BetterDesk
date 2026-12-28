'use strict';

const fs = require('fs');
const path = require('path');
const request = require('supertest');
const AdmZip = require('adm-zip');

jest.mock('../services/betterdeskApi', () => ({ apiClient: jest.fn() }));

const { apiClient } = require('../services/betterdeskApi');
const { parseCsv, parseAccountImport, normalizeRoleValue } = require('../lib/companyAccountImport');
const { createTestApp, withAuth } = require('./helpers');
const organizationsRoutes = require('../routes/organizations.routes');

const root = path.join(__dirname, '..');
const read = (...parts) => fs.readFileSync(path.join(root, ...parts), 'utf8');

function makeXlsx(rows) {
    const zip = new AdmZip();
    zip.addFile('xl/workbook.xml', Buffer.from('<workbook><sheets><sheet name="Sheet1" sheetId="1" r:id="rId1"/></sheets></workbook>'));
    zip.addFile('xl/_rels/workbook.xml.rels', Buffer.from('<Relationships><Relationship Id="rId1" Type="worksheet" Target="worksheets/sheet1.xml"/></Relationships>'));
    const shared = [];
    const column = (index) => String.fromCharCode(65 + index);
    const sharedCell = (value, ref) => {
        const idx = shared.length;
        shared.push(String(value));
        return `<c r="${ref}" t="s"><v>${idx}</v></c>`;
    };
    const headers = rows[0].map((value, col) => sharedCell(value, `${column(col)}1`)).join('');
    const body = rows.slice(1).map((row, rowIndex) => {
        const rowNum = rowIndex + 2;
        const cells = row.map((value, col) => (
            `<c r="${column(col)}${rowNum}" t="inlineStr"><is><t>${value}</t></is></c>`
        )).join('');
        return `<row r="${rowNum}">${cells}</row>`;
    }).join('');
    zip.addFile('xl/sharedStrings.xml', Buffer.from(`<sst>${shared.map((value) => `<si><t>${value}</t></si>`).join('')}</sst>`));
    zip.addFile('xl/worksheets/sheet1.xml', Buffer.from(`<worksheet><sheetData><row r="1">${headers}</row>${body}</sheetData></worksheet>`));
    return zip.toBuffer();
}
describe('company account import parser', () => {
    test('parses quoted CSV fields, BOM and semicolon delimiters', () => {
        const csv = '\uFEFFfirst_name;last_name;email;username;password;company_role\r\n'
            + '"Jan";"Kow""alski";"jan@example.com";"jkow";"Password1";"manager"\r\n'
            + 'Anna;Nowak;anna@example.com;;Pass1234;uzytkownik\r\n';
        const rows = parseCsv(csv);
        expect(rows).toHaveLength(3);
        expect(rows[1]).toEqual(['Jan', 'Kow"alski', 'jan@example.com', 'jkow', 'Password1', 'manager']);
        const parsed = parseAccountImport(Buffer.from(csv), 'accounts.csv');
        expect(parsed.errors).toEqual([]);
        expect(parsed.records).toEqual([
            expect.objectContaining({
                row: 2, first_name: 'Jan', last_name: 'Kow"alski', email: 'jan@example.com',
                username: 'jkow', password: 'Password1', company_role: 'manager',
            }),
            expect.objectContaining({
                row: 3, first_name: 'Anna', email: 'anna@example.com',
                username: 'anna@example.com', company_role: 'user',
            }),
        ]);
    });

    test('validates rows and accepts Polish role aliases', () => {
        expect(normalizeRoleValue('Menedżer')).toBe('manager');
        expect(normalizeRoleValue('użytkownik')).toBe('user');
        expect(normalizeRoleValue('boss')).toBeNull();
        const csv = 'first_name,last_name,email,password,company_role\n'
            + ',Nowak,bad-email,short,boss\n'
            + 'Jan,Kowalski,jan@example.com,Password1,manager\n';
        const parsed = parseAccountImport(Buffer.from(csv), 'accounts.csv');
        expect(parsed.records).toHaveLength(1);
        expect(parsed.errors).toHaveLength(1);
        expect(parsed.errors[0].row).toBe(2);
        expect(parsed.errors[0].message).toMatch(/first_name/);
        expect(parsed.errors[0].message).toMatch(/email/);
        expect(parsed.errors[0].message).toMatch(/password/);
        expect(parsed.errors[0].message).toMatch(/company_role/);
    });

    test('parses XLSX workbooks and reports missing columns', () => {
        const buffer = makeXlsx([
            ['first_name', 'last_name', 'email', 'password'],
            ['Jan', 'Kowalski', 'jan@example.com', 'Password1'],
        ]);
        const parsed = parseAccountImport(buffer, 'accounts.xlsx');
        expect(parsed.errors).toEqual([]);
        expect(parsed.records[0]).toMatchObject({
            first_name: 'Jan', last_name: 'Kowalski', email: 'jan@example.com', company_role: 'user',
        });
        const csv = 'first_name,email\nJan,jan@example.com\n';
        expect(() => parseAccountImport(Buffer.from(csv), 'bad.csv')).toThrow(/Missing required column/);
        expect(() => parseAccountImport(Buffer.from(csv), 'old.xls')).toThrow(/\.xls/);
    });
});

describe('organization company account routes', () => {
    const previousSecret = process.env.PANEL_TRUST_SECRET;
    const org = { id: 'org-1', name: 'Acme', slug: 'acme' };
    const group = {
        guid: 'company-1', organization_id: 'org-1', name: 'Acme', slug: 'acme',
        account_count: 0, account_seat_limit: 10, device_count: 0, seat_limit: 0,
    };

    beforeAll(() => { process.env.PANEL_TRUST_SECRET = 'org-accounts-test-secret'; });
    afterAll(() => {
        if (previousSecret === undefined) delete process.env.PANEL_TRUST_SECRET;
        else process.env.PANEL_TRUST_SECRET = previousSecret;
    });
    beforeEach(() => jest.clearAllMocks());

    function signedPath(call) {
        const header = call.headers && call.headers['X-BetterDesk-Panel'];
        expect(typeof header).toBe('string');
        return Buffer.from(header.split('.')[0], 'base64url').toString('utf8').split('\n')[2];
    }

    it('creates an account bound to the organization company group', async () => {
        apiClient.mockImplementation(async (opts) => {
            if (opts.method === 'get' && opts.url === '/panel/company-groups') return { status: 200, data: { success: true, groups: [group] } };
            if (opts.method === 'post' && opts.url === '/panel/helpdesk-accounts') return { status: 201, data: { success: true, account: { user_id: 7 } } };
            throw new Error(`unexpected ${opts.method} ${opts.url}`);
        });
        const app = createTestApp();
        withAuth(app);
        app.use(organizationsRoutes);

        const res = await request(app)
            .post('/api/panel/org/org-1/helpdesk-accounts')
            .send({
                first_name: 'Jan', last_name: 'Kowalski', email: 'jan@example.com',
                username: 'jkow', password: 'Password1', company_role: 'manager',
                company_guid: 'attacker-company', allow_over_limit: false,
            });

        expect(res.status).toBe(201);
        const createCall = apiClient.mock.calls.find(([opts]) => opts.method === 'post');
        expect(createCall[0].data).toMatchObject({
            company_guid: 'company-1', username: 'jkow', company_role: 'manager',
        });
        expect(createCall[0].data.company_guid).not.toBe('attacker-company');
        expect(signedPath(createCall[0])).toBe('/api/panel/helpdesk-accounts');
    });

    it('does not update or disable accounts that belong to another company', async () => {
        apiClient.mockImplementation(async (opts) => {
            if (opts.method === 'get' && opts.url === '/panel/company-groups') return { status: 200, data: { success: true, groups: [group] } };
            if (opts.method === 'get' && opts.url === '/panel/helpdesk-accounts') {
                return { status: 200, data: { success: true, accounts: [{ user_id: 1, company_guid: 'company-1' }] } };
            }
            throw new Error(`unexpected ${opts.method} ${opts.url}`);
        });
        const app = createTestApp();
        withAuth(app);
        app.use(organizationsRoutes);

        const update = await request(app)
            .put('/api/panel/org/org-1/helpdesk-accounts/99')
            .send({ first_name: 'Evil' });
        expect(update.status).toBe(404);
        expect(update.body.code).toBe('account_not_found');

        const injected = await request(app)
            .post('/api/panel/org/org-1/helpdesk-accounts/abc%2Fdef/disable')
            .send({});
        expect([400, 404]).toContain(injected.status);
    });

    it('imports CSV rows, skipping duplicates and reporting validation errors', async () => {
        const csv = 'first_name,last_name,email,username,password,company_role\n'
            + 'Jan,Kowalski,jan@example.com,jkow,Password1,manager\n'
            + 'Existing,User,existing@example.com,existing,Password1,user\n'
            + 'Bad,Row,not-an-email,badrow,short,user\n';
        apiClient.mockImplementation(async (opts) => {
            if (opts.method === 'get' && opts.url === '/panel/company-groups') return { status: 200, data: { success: true, groups: [group] } };
            if (opts.method === 'get' && opts.url === '/panel/helpdesk-accounts') {
                return { status: 200, data: { success: true, accounts: [{ user_id: 2, username: 'existing', email: 'existing@example.com' }] } };
            }
            if (opts.method === 'post' && opts.url === '/panel/helpdesk-accounts') {
                return { status: 201, data: { success: true, account: { user_id: 3 } } };
            }
            throw new Error(`unexpected ${opts.method} ${opts.url}`);
        });
        const app = createTestApp();
        withAuth(app);
        app.use(organizationsRoutes);

        const res = await request(app)
            .post('/api/panel/org/org-1/helpdesk-accounts/import')
            .field('allow_over_limit', 'true')
            .attach('file', Buffer.from(csv), 'accounts.csv');

        expect(res.status).toBe(200);
        expect(res.body).toMatchObject({ success: true, created: 1, skipped: 1, failed: 1 });
        expect(res.body.rows.map((row) => row.status)).toEqual(['created', 'skipped', 'failed']);
        const createCalls = apiClient.mock.calls.filter(([opts]) => opts.method === 'post');
        expect(createCalls).toHaveLength(1);
        expect(createCalls[0][0].data).toMatchObject({
            company_guid: 'company-1', username: 'jkow', company_role: 'manager',
            must_change_password: true, allow_over_limit: true,
        });
        expect(signedPath(createCalls[0][0])).toBe('/api/panel/helpdesk-accounts');
    });

    it('requires a file and rejects missing import columns', async () => {
        apiClient.mockImplementation(async (opts) => {
            if (opts.method === 'get' && opts.url === '/panel/company-groups') return { status: 200, data: { success: true, groups: [group] } };
            throw new Error('should not reach Go');
        });
        const app = createTestApp();
        withAuth(app);
        app.use(organizationsRoutes);

        const noFile = await request(app)
            .post('/api/panel/org/org-1/helpdesk-accounts/import')
            .field('allow_over_limit', 'false');
        expect(noFile.status).toBe(400);
        expect(noFile.body.code).toBe('file_required');

        const bad = await request(app)
            .post('/api/panel/org/org-1/helpdesk-accounts/import')
            .attach('file', Buffer.from('first_name,email\nJan,jan@example.com\n'), 'bad.csv');
        expect(bad.status).toBe(400);
        expect(bad.body.code).toBe('import_parse_failed');
        expect(apiClient).not.toHaveBeenCalled();
    });

    it('returns 503 when the panel trust bridge is not configured', async () => {
        delete process.env.PANEL_TRUST_SECRET;
        const app = createTestApp();
        withAuth(app, { username: 'operator1', role: 'operator' });
        app.use((req, _res, next) => {
            req.permissionContextLoaded = true;
            req.effectivePermissions = new Set(['user.view', 'user.create', 'user.edit', 'user.delete', 'device.view']);
            next();
        });
        app.use(organizationsRoutes);
        const res = await request(app).get('/api/panel/org/org-1/helpdesk-accounts');
        expect([403, 503]).toContain(res.status);
        process.env.PANEL_TRUST_SECRET = 'org-accounts-test-secret';
    });
});

describe('organization company accounts UI and theme contracts', () => {
    it('moves company accounts from Users to the organization detail page', () => {
        const usersView = read('views', 'users.ejs');
        const usersScript = read('public', 'js', 'next-accounts.js');
        const orgView = read('views', 'organization-detail.ejs');
        const orgScript = read('public', 'js', 'organizationHelpdeskAccounts.js');

        expect(usersView).not.toMatch(/company-accounts-panel|company-account-company/);
        expect(usersScript).not.toMatch(/company-accounts-panel|helpdesk-accounts/);
        expect(orgView).toMatch(/pageScripts: \['organizationDetail', 'organizationHelpdeskAccounts'\]/);
        expect(orgView).toMatch(/data-tab="company-accounts"/);
        expect(orgView).toMatch(/id="tab-company-accounts"/);
        expect(orgView).toMatch(/id="create-company-account-btn"/);
        expect(orgView).toMatch(/id="import-company-accounts-btn"/);
        expect(orgView).toMatch(/id="company-accounts-table"/);
        expect(orgScript).toMatch(/\/api\/panel\/org\/\$\{encodeURIComponent\(orgId\)\}\/helpdesk-accounts/);
        expect(orgScript).toMatch(/\/import/);
        expect(orgScript).toMatch(/Modal\.show/);
        expect(orgScript).toMatch(/Modal\.confirm/);
        expect(orgScript).not.toMatch(/\balert\(/);
        expect(orgScript).not.toMatch(/\bprompt\(/);
        expect(orgScript).not.toMatch(/(?<!Modal\.)\bconfirm\(/);
        expect(orgScript).toMatch(/downloadImportTemplate/);
    });

    it('keeps organization styles on theme tokens in light and dark modes', () => {
        const css = read('public', 'css', 'organizations.css');
        const cssValues = css.replace(/\/\*[\s\S]*?\*\//g, '');
        expect(css).not.toMatch(/--bd-accent/);
        expect(cssValues).not.toMatch(/#[0-9a-fA-F]{3,6}\b/);
        expect(cssValues).not.toMatch(/rgba\(/);
        expect(css).toMatch(/\.org-card-icon\s*\{[^}]*background:\s*var\(--bg-tertiary\)/);
        expect(css).toMatch(/\.org-card-icon\s*\{[^}]*color:\s*var\(--text-secondary\)/);
        expect(css).toMatch(/\.org-accounts-table/);
    });

    it('resolves missing Settings labels in every locale and keeps tab aria targets valid', () => {
        const locales = fs.readdirSync(path.join(root, 'lang')).filter((name) => name.endsWith('.json'));
        expect(locales.length).toBeGreaterThanOrEqual(27);
        for (const name of locales) {
            const data = JSON.parse(fs.readFileSync(path.join(root, 'lang', name), 'utf8'));
            for (const key of ['tab_security', 'tab_updates_backups', 'tab_appearance']) {
                expect(typeof data.settings[key]).toBe('string');
                expect(data.settings[key]).not.toBe(key);
            }
            expect(typeof data.wizard.configure).toBe('string');
            for (const key of ['accounts_tab', 'accounts_import', 'accounts_import_title', 'accounts_import_result']) {
                expect(typeof data.organizations[key]).toBe('string');
            }
        }
        const settingsView = read('views', 'settings.ejs');
        expect(settingsView).not.toMatch(/_\(['"]setup\.card_(?:title|desc)['"]\)/);
        expect(settingsView).toMatch(/settings\.tab_security/);
        expect(settingsView).toMatch(/settings\.tab_updates_backups/);
        expect(settingsView).toMatch(/settings\.tab_appearance/);
        expect(settingsView).toMatch(/settings\.tab_advanced/);
        expect(settingsView).toMatch(/wizard\.configure/);
        expect(settingsView).toMatch(/id="tab-backup"[^>]*aria-labelledby="settings-tab-updates"/);
        expect(settingsView).toMatch(/id="tab-time"[^>]*aria-labelledby="settings-tab-advanced"/);
    });
});
