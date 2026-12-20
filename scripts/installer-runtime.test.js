'use strict';

const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const image = process.env.BETTERDESK_INSTALLER_SMOKE_IMAGE;
const root = path.resolve(__dirname, '..').replace(/\\/g, '/');
const quote = (value) => `'${String(value).replace(/'/g, `'"'"'`)}'`;
const posix = (value) => value.replace(/\\/g, '/').replace(/^([A-Za-z]):/, (_, drive) => `/${drive.toLowerCase()}`);
const env = { ...process.env, MSYS_NO_PATHCONV: '1' };

function command(binary, args, options = {}) {
    const result = spawnSync(binary, args, { encoding: 'utf8', timeout: 180000, env, ...options });
    assert.equal(result.status, 0, `${binary}: ${result.stderr}\n${result.stdout}\n${result.error || ''}`);
    return result.stdout.trim();
}

function docker(args, options) { return command('docker', args, options); }

async function healthy(container, port) {
    for (let attempt = 0; attempt < 90; attempt++) {
        try {
            const response = await fetch(`http://127.0.0.1:${port}/health`, { signal: AbortSignal.timeout(2000) });
            const api = spawnSync('docker', ['exec', container, 'curl', '-fsS', 'http://127.0.0.1:21121/api/health'], { encoding: 'utf8', env, timeout: 5000 });
            if (response.ok && api.status === 0) return;
        } catch (_) { }
        await new Promise((resolve) => setTimeout(resolve, 1000));
    }
    assert.fail(`Services failed health verification: ${docker(['logs', '--tail', '30', container])}`);
}

for (const database of ['sqlite', 'postgresql']) {
    test(`isolated Docker install, configuration rollback, backup and restore: ${database}`, { skip: !image, timeout: 300000 }, async () => {
        const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'betterdesk-runtime-'));
        const shellDirectory = directory.replace(/\\/g, '/');
        const generated = path.join(directory, 'generated.yml');
        const runtime = path.join(directory, 'runtime.json');
        const container = `bd-installer-${process.pid}-${database}`;
        const project = `bd-installer-${process.pid}-${database}`;
        fs.mkdirSync(path.join(directory, 'data'));
        const manager = (code) => command('bash', ['-c', `set --; source ${quote(`${root}/betterdesk-docker.sh`)};\nCOMPOSE_FILE=${quote(runtime.replace(/\\/g, '/'))}\nDATA_DIR=${quote(`${shellDirectory}/data`)}\nBACKUP_DIR=${quote(`${shellDirectory}/backups`)}\nAIO_CONTAINER=${quote(container)}\nDOCKER_LAYOUT=single\nNONINTERACTIVE=true\nCOMPOSE_CMD='docker compose'\n${code}`]);
        const compose = (...args) => docker(['compose', '--project-name', project, '-f', runtime, ...args]);
        try {
            command('bash', ['-c', `set --; source ${quote(`${root}/betterdesk-docker.sh`)};
COMPOSE_FILE=${quote(generated.replace(/\\/g, '/'))}
DATA_DIR=${quote(`${shellDirectory}/data`)}
DB_TYPE=${database}
POSTGRESQL_PASS=InstallerSmokeDatabase9
DOCKER_ADMIN_PASSWORD=InstallerSmokeAdmin9
ADMIN_PASSWORD=''
TRAEFIK_DOMAIN=''
COMPOSE_CMD='docker compose'
resolve_relay_ip() { printf '127.0.0.1\\n'; }
create_compose_file_single
`]);
            const document = JSON.parse(docker(['compose', '-f', generated, 'config', '--format', 'json']));
            document.name = project;
            const app = document.services.betterdesk;
            delete app.build;
            app.image = image;
            app.pull_policy = 'never';
            app.container_name = container;
            app.ports = [{ target: 5000, published: '0', host_ip: '127.0.0.1', protocol: 'tcp' }];
            app.environment.AGENT_BUILD_WORKER = 'off';
            app.volumes[0] = { type: 'volume', source: 'server_data', target: '/opt/rustdesk' };
            document.volumes.server_data = {};
            for (const [name, volume] of Object.entries(document.volumes)) volume.name = `${project}-${name}`;
            for (const [name, network] of Object.entries(document.networks)) network.name = `${project}-${name}`;
            fs.writeFileSync(runtime, JSON.stringify(document), { mode: 0o600 });
            compose('up', '-d');
            const port = compose('port', 'betterdesk', '5000').split(':').pop();
            await healthy(container, port);
            const login = docker(['exec', container, 'curl', '-sS', '-o', '/dev/null', '-w', '%{http_code}', '-H', 'Content-Type: application/json', '-d', '{"username":"admin","password":"InstallerSmokeAdmin9"}', 'http://127.0.0.1:21121/api/login']);
            assert.equal(login, '200');

            manager("MANAGED_CONFIG_CHANGES=('LOG_LEVEL=debug'); apply_managed_config");
            const currentPort = compose('port', 'betterdesk', '5000').split(':').pop();
            await healthy(container, currentPort);
            let inspect = JSON.parse(docker(['inspect', container]));
            assert.ok(inspect[0].Config.Env.includes('LOG_LEVEL=debug'));
            const failed = spawnSync('bash', ['-c', `set --; source ${quote(`${root}/betterdesk-docker.sh`)};
COMPOSE_FILE=${quote(runtime.replace(/\\/g, '/'))}
DATA_DIR=${quote(`${shellDirectory}/data`)}
AIO_CONTAINER=${quote(container)}
DOCKER_LAYOUT=single
NONINTERACTIVE=true
COMPOSE_CMD='docker compose'
MANAGED_CONFIG_CHANGES=('LOG_LEVEL=warn')
attempt=0
start_containers() { attempt=$((attempt+1)); [ "$attempt" -gt 1 ]; }
apply_managed_config
`], { encoding: 'utf8', timeout: 180000, env });
            assert.equal(failed.status, 1, failed.stderr);
            inspect = JSON.parse(docker(['inspect', container]));
            assert.ok(inspect[0].Config.Env.includes('LOG_LEVEL=debug'));
            await healthy(container, compose('port', 'betterdesk', '5000').split(':').pop());

            docker(['exec', '--user', 'betterdesk', container, 'sh', '-c', 'printf original > /app/data/.restore-probe']);
            manager('do_backup_silent');
            const backups = path.join(directory, 'backups');
            const archive = fs.readdirSync(backups).find((name) => name.endsWith('.tar.gz'));
            assert.ok(archive, 'Backup archive missing');
            const extracted = path.join(directory, 'extracted');
            fs.mkdirSync(extracted);
            command('bash', ['-c', `tar -xzf ${quote(posix(path.join(backups, archive)))} -C ${quote(posix(extracted))}`]);
            const backupRoot = path.join(extracted, fs.readdirSync(extracted)[0]);
            command('bash', ['-c', `cd ${quote(backupRoot.replace(/\\/g, '/'))} && sha256sum --check --quiet SHA256SUMS`]);
            const volumes = fs.readdirSync(path.join(backupRoot, 'volumes'));
            assert.equal(volumes.length, database === 'postgresql' ? 3 : 2);
            const consoleVolume = inspect[0].Mounts.find((mount) => mount.Destination === '/app/data').Name;
            const consoleArchive = path.join(backupRoot, 'volumes', `${consoleVolume}.tar.gz`);
            assert.match(command('bash', ['-c', `tar -tzf ${quote(posix(consoleArchive))}`]), /\.restore-probe/);
            docker(['exec', '--user', 'betterdesk', container, 'sh', '-c', 'printf changed > /app/data/.restore-probe']);
            compose('stop', '--timeout', '30');
            for (const volume of volumes) {
                docker(['run', '--rm', '--network', 'none', '-i', '--mount', `type=volume,source=${volume.replace(/\.tar\.gz$/, '')},target=/data`, 'alpine:3.22', 'tar', '-C', '/data', '-xzf', '-'], { input: fs.readFileSync(path.join(backupRoot, 'volumes', volume)) });
            }
            compose('up', '-d');
            await healthy(container, compose('port', 'betterdesk', '5000').split(':').pop());
            assert.equal(docker(['exec', '--user', 'betterdesk', container, 'cat', '/app/data/.restore-probe']), 'original');
            assert.equal(docker(['exec', container, 'curl', '-sS', '-o', '/dev/null', '-w', '%{http_code}', '-H', 'Content-Type: application/json', '-d', '{"username":"admin","password":"InstallerSmokeAdmin9"}', 'http://127.0.0.1:21121/api/login']), '200');
        } finally {
            if (process.env.BETTERDESK_INSTALLER_SMOKE_KEEP) {
                console.log(`kept ${directory}`);
            } else {
                if (fs.existsSync(runtime)) {
                    const result = spawnSync('docker', ['compose', '--project-name', project, '-f', runtime, 'down', '--volumes'], { env, encoding: 'utf8', timeout: 60000 });
                    assert.equal(result.status, 0, result.stderr);
                }
                fs.rmSync(directory, { recursive: true, force: true });
            }
        }
    });
}
