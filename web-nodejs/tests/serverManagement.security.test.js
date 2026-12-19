'use strict';

const fs = require('fs');
const os = require('os');
const path = require('path');
const {
    ALLOWED_BETTERDESK_SERVICES,
    isAllowedBetterDeskService,
    getAllowedFileRoots,
    getMutableFileRoots,
    listDirectory,
    readFilePreview,
    writeFile,
    deletePath,
    makeDirectory,
    renamePath,
} = require('../services/serverManagement');

describe('server management safety boundaries', () => {
    test('allows only BetterDesk service names', () => {
        expect(isAllowedBetterDeskService('betterdesk-server')).toBe(true);
        expect(isAllowedBetterDeskService('betterdesk-console.service')).toBe(true);
        expect(isAllowedBetterDeskService('sshd')).toBe(false);
        expect(ALLOWED_BETTERDESK_SERVICES.has('docker')).toBe(false);
    });

    test('mutation roots are limited to BetterDesk paths', () => {
        const roots = getMutableFileRoots();
        expect(roots.some((root) => root.includes('rustdesk') || root.includes('BetterDesk'))).toBe(true);
        expect(roots).not.toContain('/var/log');
        expect(roots).not.toContain('/tmp');
    });
});

describe('server management secret protection', () => {
    let tmpRoot;
    let savedEnv;

    beforeEach(() => {
        tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-sm-secret-'));
        savedEnv = {
            BETTERDESK_PATH: process.env.BETTERDESK_PATH,
            BETTERDESK_CONSOLE_PATH: process.env.BETTERDESK_CONSOLE_PATH,
            KEYS_PATH: process.env.KEYS_PATH,
            RUSTDESK_DIR: process.env.RUSTDESK_DIR,
            RUSTDESK_PATH: process.env.RUSTDESK_PATH,
            BETTERDESK_FILE_ALLOWED_ROOTS: process.env.BETTERDESK_FILE_ALLOWED_ROOTS,
            BETTERDESK_MUTABLE_ROOTS: process.env.BETTERDESK_MUTABLE_ROOTS,
            KEY_FILE: process.env.KEY_FILE,
            PUB_KEY_PATH: process.env.PUB_KEY_PATH,
            API_KEY_PATH: process.env.API_KEY_PATH,
        };
        process.env.BETTERDESK_PATH = tmpRoot;
        process.env.BETTERDESK_CONSOLE_PATH = tmpRoot;
        delete process.env.KEYS_PATH;
        delete process.env.RUSTDESK_DIR;
        delete process.env.RUSTDESK_PATH;
        delete process.env.BETTERDESK_FILE_ALLOWED_ROOTS;
        delete process.env.BETTERDESK_MUTABLE_ROOTS;
        delete process.env.KEY_FILE;
        delete process.env.PUB_KEY_PATH;
        delete process.env.API_KEY_PATH;
    });

    afterEach(() => {
        for (const [key, value] of Object.entries(savedEnv)) {
            if (value === undefined) delete process.env[key];
            else process.env[key] = value;
        }
        fs.rmSync(tmpRoot, { recursive: true, force: true });
    });

    test('refuses to read the private key and .env', async () => {
        fs.writeFileSync(path.join(tmpRoot, 'id_ed25519'), 'private');
        fs.writeFileSync(path.join(tmpRoot, '.env'), 'SECRET=1');
        await expect(readFilePreview(path.join(tmpRoot, 'id_ed25519'))).rejects.toThrow(/protected/i);
        await expect(readFilePreview(path.join(tmpRoot, '.env'))).rejects.toThrow(/protected/i);
    });

    test('hides protected files from directory listings', async () => {
        fs.writeFileSync(path.join(tmpRoot, 'id_ed25519'), 'private');
        fs.writeFileSync(path.join(tmpRoot, 'id_ed25519.pub'), 'public');
        fs.writeFileSync(path.join(tmpRoot, '.env'), 'SECRET=1');
        fs.writeFileSync(path.join(tmpRoot, '.env.local'), 'SECRET=2');
        fs.writeFileSync(path.join(tmpRoot, 'notes.txt'), 'ok');
        const listing = await listDirectory(tmpRoot);
        const names = listing.items.map((item) => item.name);
        expect(names).toEqual(['notes.txt']);
    });

    test('refuses to write, delete, mkdir or rename protected files', async () => {
        const keyPath = path.join(tmpRoot, 'id_ed25519');
        const envPath = path.join(tmpRoot, '.env');
        const plainPath = path.join(tmpRoot, 'notes.txt');
        fs.writeFileSync(keyPath, 'private');
        fs.writeFileSync(envPath, 'SECRET=1');
        fs.writeFileSync(plainPath, 'ok');

        await expect(writeFile(keyPath, 'overwritten')).rejects.toThrow(/protected/i);
        await expect(writeFile(envPath, 'overwritten')).rejects.toThrow(/protected/i);
        await expect(deletePath(keyPath)).rejects.toThrow(/protected/i);
        await expect(deletePath(envPath)).rejects.toThrow(/protected/i);
        await expect(makeDirectory(path.join(tmpRoot, '.env'))).rejects.toThrow(/protected/i);
        await expect(renamePath(keyPath, path.join(tmpRoot, 'moved'))).rejects.toThrow(/protected/i);
        await expect(renamePath(plainPath, keyPath)).rejects.toThrow(/protected/i);

        expect(fs.readFileSync(keyPath, 'utf8')).toBe('private');
        expect(fs.readFileSync(envPath, 'utf8')).toBe('SECRET=1');
        expect(fs.existsSync(path.join(tmpRoot, 'moved'))).toBe(false);
    });

    test('drops key directories from the allowed roots', () => {
        process.env.KEYS_PATH = tmpRoot;
        expect(getAllowedFileRoots()).not.toContain(path.resolve(tmpRoot));
        expect(getMutableFileRoots()).not.toContain(path.resolve(tmpRoot));
    });
});
