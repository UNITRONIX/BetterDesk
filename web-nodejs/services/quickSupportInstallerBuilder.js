'use strict';

/**
 * Assemble per-instance Quick Support installers.
 *
 * The released generic Support installers are never served bare: each target is
 * repacked with the agent's signed `custom.txt` and attested `instance-key.json`
 * placed where the client reads them at startup (next to the executable, or
 * `Contents/Resources` inside a macOS app bundle). Repacking the released
 * package keeps its service/autostart setup intact.
 */

const fs = require('fs');
const fsp = fs.promises;
const os = require('os');
const path = require('path');
const crypto = require('crypto');
const zlib = require('zlib');
const { spawnSync } = require('child_process');

const PROFILE_FILE = 'custom.txt';
const BOOTSTRAP_FILE = 'instance-key.json';
const RDPKG_MAGIC = Buffer.from('RDPKGOV1', 'ascii');

const SUPPORTED_FORMATS = Object.freeze({
    windows: ['exe'],
    linux: ['deb', 'rpm', 'pkg.tar.zst'],
    macos: ['dmg'],
});

function supportsTarget(target) {
    const formats = SUPPORTED_FORMATS[String(target && target.platform || '').toLowerCase()];
    return Boolean(formats && formats.includes(String(target && target.format || '').toLowerCase()));
}

function toolMissing(tool) {
    const err = new Error(`toolchain_missing:${tool}`);
    err.code = 'toolchain_missing';
    return err;
}

function runTool(tool, args, options = {}) {
    const result = spawnSync(tool, args, {
        encoding: options.encoding === 'buffer' ? undefined : 'utf8',
        maxBuffer: 1024 * 1024 * 1024,
        ...options,
    });
    if (result.error) {
        if (result.error.code === 'ENOENT') throw toolMissing(tool);
        throw new Error(`${tool}_failed:${result.error.message}`);
    }
    if (result.status !== 0) {
        const stderr = result.stderr ? String(result.stderr).trim().slice(0, 2000) : '';
        if (result.status === 127) {
            const missing = /([a-z0-9._-]+): not found/i.exec(stderr);
            throw toolMissing(missing ? missing[1] : tool);
        }
        throw new Error(`${tool}_failed:${stderr || `exit ${result.status}`}`);
    }
    return result.stdout;
}

async function writeSidecars(dir, customTxt, instanceKeyJson) {
    await fsp.mkdir(dir, { recursive: true });
    await fsp.writeFile(path.join(dir, PROFILE_FILE), String(customTxt || ''), { mode: 0o644 });
    await fsp.writeFile(
        path.join(dir, BOOTSTRAP_FILE),
        JSON.stringify(instanceKeyJson || {}, null, 2) + '\n',
        { mode: 0o644 }
    );
}

async function walk(root) {
    const out = [];
    const stack = [root];
    while (stack.length) {
        const dir = stack.pop();
        let entries;
        try {
            entries = await fsp.readdir(dir, { withFileTypes: true });
        } catch (_) {
            continue;
        }
        for (const entry of entries) {
            const full = path.join(dir, entry.name);
            const rel = path.relative(root, full).split(path.sep).join('/');
            if (entry.isDirectory()) {
                stack.push(full);
            } else {
                out.push({ full, rel, name: entry.name, symlink: entry.isSymbolicLink() });
            }
        }
    }
    return out;
}

async function findExecutable(root, platform) {
    const names = platform === 'windows'
        ? ['betterdesk.exe', 'rustdesk.exe']
        : ['betterdesk', 'rustdesk'];
    const files = await walk(root);
    for (const name of names) {
        const match = files.find((file) => (
            !file.symlink && file.name.toLowerCase() === name
        ));
        if (match) return match.full;
    }
    throw new Error('app_executable_missing');
}

/**
 * Encode a package blob in the portable packer's format:
 * "rustdesk" + entries[pathLen/path/dataLen/brotli(data)/md5hex] + "rustdesk" + exe.
 */
function buildRdpkgBlob(files, executable) {
    const chunks = [Buffer.from('rustdesk', 'utf8')];
    for (const { path: entryPath, data } of files) {
        const pathBytes = Buffer.from(entryPath, 'utf8');
        const compressed = zlib.brotliCompressSync(Buffer.from(data), {
            params: { [zlib.constants.BROTLI_PARAM_QUALITY]: 5 },
        });
        const md5Hex = Buffer.from(crypto.createHash('md5').update(data).digest('hex'), 'ascii');
        const pathLen = Buffer.alloc(4);
        pathLen.writeUInt32BE(pathBytes.length, 0);
        const dataLen = Buffer.alloc(4);
        dataLen.writeUInt32BE(compressed.length, 0);
        chunks.push(pathLen, pathBytes, dataLen, compressed, md5Hex);
    }
    chunks.push(Buffer.from('rustdesk', 'utf8'), Buffer.from(executable, 'utf8'));
    return Buffer.concat(chunks);
}

/**
 * The portable self-extracting EXE reads an optional RDPKG RCDATA resource.
 * Appending the same blob as an overlay avoids rebuilding the signed base and
 * works on every host: [blob][u64le length]["RDPKGOV1"].
 */
async function buildWindowsExe({ sourcePath, destPath, customTxt, instanceKeyJson }) {
    const source = await fsp.readFile(sourcePath);
    const blob = buildRdpkgBlob([
        { path: './custom.txt', data: Buffer.from(String(customTxt || ''), 'utf8') },
        {
            path: './instance-key.json',
            data: Buffer.from(JSON.stringify(instanceKeyJson || {}, null, 2) + '\n', 'utf8'),
        },
    ], './betterdesk.exe');
    const length = Buffer.alloc(8);
    length.writeBigUInt64LE(BigInt(blob.length), 0);
    const tmp = `${destPath}.tmp-${process.pid}-${Date.now()}`;
    await fsp.writeFile(tmp, Buffer.concat([source, blob, length, RDPKG_MAGIC]));
    await fsp.rename(tmp, destPath);
}

async function buildLinuxDeb({ sourcePath, destPath, customTxt, instanceKeyJson }) {
    const work = await fsp.mkdtemp(path.join(os.tmpdir(), 'bd-qs-deb-'));
    try {
        const root = path.join(work, 'root');
        await fsp.mkdir(root, { recursive: true });
        runTool('dpkg-deb', ['-R', sourcePath, root]);
        const binary = await findExecutable(root, 'linux');
        await writeSidecars(path.dirname(binary), customTxt, instanceKeyJson);
        const tmp = `${destPath}.tmp-${process.pid}-${Date.now()}`;
        runTool('dpkg-deb', ['--build', root, tmp]);
        await fsp.rename(tmp, destPath);
    } finally {
        await fsp.rm(work, { recursive: true, force: true }).catch(() => {});
    }
}

function rpmVersion(value) {
    return String(value || '0')
        .split('')
        .map((ch) => (/[A-Za-z0-9._+~]/.test(ch) ? ch : '_'))
        .join('') || '0';
}

const RPM_SCRIPTS = {
    pre: `case "$1" in
  1) ;;
  2) systemctl stop rustdesk || true ;;
esac`,
    post: `cp /usr/share/rustdesk/files/rustdesk.service /etc/systemd/system/rustdesk.service 2>/dev/null || true
cp /usr/share/rustdesk/files/betterdesk.desktop /usr/share/applications/ 2>/dev/null || true
cp /usr/share/rustdesk/files/betterdesk-link.desktop /usr/share/applications/ 2>/dev/null || true
cp /usr/share/rustdesk/files/rustdesk-link.desktop /usr/share/applications/ 2>/dev/null || true
ln -sf /usr/share/rustdesk/betterdesk /usr/bin/betterdesk 2>/dev/null || true
ln -sf /usr/share/rustdesk/betterdesk /usr/bin/rustdesk 2>/dev/null || true
systemctl daemon-reload 2>/dev/null || true
systemctl enable rustdesk 2>/dev/null || true
systemctl start rustdesk 2>/dev/null || true
update-desktop-database >/dev/null 2>&1 || true`,
    preun: `case "$1" in
  0)
    systemctl stop rustdesk || true
    systemctl disable rustdesk || true
    rm /etc/systemd/system/rustdesk.service || true
  ;;
  1) ;;
esac`,
    postun: `case "$1" in
  0)
    rm /usr/bin/betterdesk /usr/bin/rustdesk || true
    rmdir /usr/lib/rustdesk || true
    rmdir /usr/local/rustdesk || true
    rmdir /usr/share/rustdesk || true
    rm /usr/share/applications/betterdesk.desktop || true
    rm /usr/share/applications/betterdesk-link.desktop || true
    rm /usr/share/applications/rustdesk.desktop || true
    rm /usr/share/applications/rustdesk-link.desktop || true
    update-desktop-database >/dev/null 2>&1 || true
  ;;
  1) ;;
esac`,
};

async function buildLinuxRpm({ sourcePath, destPath, customTxt, instanceKeyJson, clientVersion, arch }) {
    const work = await fsp.mkdtemp(path.join(os.tmpdir(), 'bd-qs-rpm-'));
    try {
        const extract = path.join(work, 'root');
        await fsp.mkdir(extract, { recursive: true });
        runTool('sh', ['-c', 'rpm2cpio "$1" | cpio -idmu --quiet', 'sh', sourcePath], { cwd: extract });
        const binary = await findExecutable(extract, 'linux');
        await writeSidecars(path.dirname(binary), customTxt, instanceKeyJson);

        const files = (await walk(extract)).map((file) => `/${file.rel}`);
        if (!files.length) throw new Error('rpm_payload_empty');
        const top = path.join(work, 'rpmbuild');
        for (const dir of ['BUILD', 'RPMS', 'SPECS', 'SOURCES', 'BUILDROOT']) {
            await fsp.mkdir(path.join(top, dir), { recursive: true });
        }
        const rpmArch = arch === 'arm64' ? 'aarch64' : 'x86_64';
        const version = rpmVersion(clientVersion);
        const now = new Date();
        const weekdays = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
        const months = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
        const date = `${weekdays[now.getUTCDay()]} ${months[now.getUTCMonth()]} `
            + `${String(now.getUTCDate()).padStart(2, '0')} ${now.getUTCFullYear()}`;
        const spec = [
            '%global debug_package %{nil}',
            '%define __os_install_post %{nil}',
            'Name: betterdesk-support',
            `Version: ${version}`,
            'Release: 1',
            'Summary: BetterDesk Support Agent',
            'License: AGPL-3.0',
            `BuildArch: ${rpmArch}`,
            'AutoReqProv: no',
            '%description',
            'BetterDesk incoming-only Support Agent with a per-instance connection profile.',
            '%prep',
            '%build',
            '%install',
            'mkdir -p %{buildroot}',
            `cp -a "${extract.replace(/"/g, '\\"')}/." %{buildroot}/`,
            '%files',
            ...files.map((file) => (
                /\s/.test(file) ? `"${file.replace(/"/g, '\\"')}"` : file
            )),
            '%pre',
            RPM_SCRIPTS.pre,
            '%post',
            RPM_SCRIPTS.post,
            '%preun',
            RPM_SCRIPTS.preun,
            '%postun',
            RPM_SCRIPTS.postun,
            '%changelog',
            `* ${date} BetterDesk <support@betterdesk.local> - ${version}-1`,
            '- Per-instance Quick Support package.',
            '',
        ].join('\n');
        const specPath = path.join(top, 'SPECS', 'betterdesk-support.spec');
        await fsp.writeFile(specPath, spec, 'utf8');
        runTool('rpmbuild', ['--define', `_topdir ${top}`, '-bb', specPath]);
        const rpmsDir = path.join(top, 'RPMS');
        let built = null;
        for (const entry of await fsp.readdir(rpmsDir, { withFileTypes: true })) {
            if (!entry.isDirectory()) continue;
            const dir = path.join(rpmsDir, entry.name);
            const match = (await fsp.readdir(dir)).find((name) => name.endsWith('.rpm'));
            if (match) {
                built = path.join(dir, match);
                break;
            }
        }
        if (!built) throw new Error('rpmbuild_produced_no_rpm');
        const tmp = `${destPath}.tmp-${process.pid}-${Date.now()}`;
        await fsp.copyFile(built, tmp);
        await fsp.rename(tmp, destPath);
    } finally {
        await fsp.rm(work, { recursive: true, force: true }).catch(() => {});
    }
}

async function buildLinuxArch({ sourcePath, destPath, customTxt, instanceKeyJson, arch }) {
    const work = await fsp.mkdtemp(path.join(os.tmpdir(), 'bd-qs-arch-'));
    try {
        const extract = path.join(work, 'pkg');
        await fsp.mkdir(extract, { recursive: true });
        runTool('tar', ['--zstd', '-xf', sourcePath, '-C', extract]);
        const binary = await findExecutable(extract, 'linux');
        await writeSidecars(path.dirname(binary), customTxt, instanceKeyJson);
        const entries = (await fsp.readdir(extract)).sort();
        const tmp = `${destPath}.tmp-${process.pid}-${Date.now()}`;
        runTool('tar', ['--zstd', '-cf', tmp, '-C', extract, ...entries]);
        await fsp.rename(tmp, destPath);
    } finally {
        await fsp.rm(work, { recursive: true, force: true }).catch(() => {});
    }
}

async function buildMacDmg({ sourcePath, destPath, customTxt, instanceKeyJson }) {
    if (process.platform !== 'darwin') {
        throw new Error('host_platform_unsupported:macos_dmg_requires_macos');
    }
    const work = await fsp.mkdtemp(path.join(os.tmpdir(), 'bd-qs-dmg-'));
    const mount = path.join(work, 'mnt');
    let attached = false;
    try {
        await fsp.mkdir(mount, { recursive: true });
        const rw = path.join(work, 'rw.dmg');
        runTool('hdiutil', ['convert', sourcePath, '-format', 'UDRW', '-o', rw]);
        runTool('hdiutil', ['attach', '-nobrowse', '-readwrite', '-mountpoint', mount, rw]);
        attached = true;
        const entries = await fsp.readdir(mount);
        const app = entries.find((name) => name.endsWith('.app'));
        if (!app) throw new Error('app_bundle_missing');
        const resources = path.join(mount, app, 'Contents', 'Resources');
        await writeSidecars(resources, customTxt, instanceKeyJson);
        runTool('hdiutil', ['detach', mount]);
        attached = false;
        const outBase = path.join(work, 'out');
        runTool('hdiutil', ['convert', rw, '-format', 'UDZO', '-o', outBase]);
        const produced = `${outBase}.dmg`;
        const tmp = `${destPath}.tmp-${process.pid}-${Date.now()}`;
        await fsp.copyFile(produced, tmp);
        await fsp.rename(tmp, destPath);
    } finally {
        if (attached) {
            runTool('hdiutil', ['detach', mount, '-force']);
        }
        await fsp.rm(work, { recursive: true, force: true }).catch(() => {});
    }
}

async function buildPackage({ target, sourcePath, destPath, customTxt, instanceKeyJson, clientVersion }) {
    const platform = String(target.platform || '').toLowerCase();
    const format = String(target.format || '').toLowerCase();
    if (!supportsTarget({ platform, format })) {
        throw new Error(`format_not_supported:${platform}/${format}`);
    }
    await fsp.mkdir(path.dirname(destPath), { recursive: true });
    switch (format) {
        case 'exe':
            return buildWindowsExe({ sourcePath, destPath, customTxt, instanceKeyJson });
        case 'deb':
            return buildLinuxDeb({ sourcePath, destPath, customTxt, instanceKeyJson });
        case 'rpm':
            return buildLinuxRpm({
                sourcePath, destPath, customTxt, instanceKeyJson,
                clientVersion, arch: target.arch,
            });
        case 'pkg.tar.zst':
            return buildLinuxArch({
                sourcePath, destPath, customTxt, instanceKeyJson, arch: target.arch,
            });
        case 'dmg':
            return buildMacDmg({ sourcePath, destPath, customTxt, instanceKeyJson });
        default:
            throw new Error(`format_not_supported:${platform}/${format}`);
    }
}

module.exports = {
    SUPPORTED_FORMATS,
    PROFILE_FILE,
    BOOTSTRAP_FILE,
    RDPKG_MAGIC,
    supportsTarget,
    buildRdpkgBlob,
    buildPackage,
};
