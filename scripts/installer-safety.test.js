'use strict';

const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const root = path.resolve(__dirname, '..');
const shellPath = (value) => value.replace(/\\/g, '/');
const script = (name) => shellPath(path.join(root, name));
const quote = (value) => `'${String(value).replace(/'/g, `'"'"'`)}'`;
const yaml = require(require.resolve('js-yaml', { paths: [root, path.join(root, 'web-nodejs')] }));

function bash(code, options = {}) {
    return spawnSync('bash', ['-c', code], {
        cwd: root,
        encoding: 'utf8',
        timeout: 30000,
        ...options,
        env: { ...process.env, BETTERDESK_BRANCH: 'main', BETTERDESK_NO_LOG: '1', ...(options.env || {}) },
    });
}

function loaded(name, code) {
    return `set --; source ${quote(script(name))};\n${code}`;
}

function successful(result) {
    assert.equal(result.status, 0, `${result.stdout}\n${result.stderr}\n${result.error || ''}`);
    return result.stdout;
}

function fixture(t) {
    const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'betterdesk-installer-safety-'));
    t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
    return directory;
}

test('all installer Bash files parse', () => {
    for (const name of ['install.sh', 'betterdesk.sh', 'betterdesk-docker.sh', 'scripts/installer-lib.sh']) {
        successful(bash(`bash -n ${quote(script(name))}`));
    }
});

test('piped help works without opening an installer or reading the bash binary', () => {
    const result = spawnSync('bash', ['-s', '--', '--help'], {
        input: fs.readFileSync(path.join(root, 'install.sh')),
        encoding: 'utf8',
        timeout: 5000,
    });
    assert.match(successful(result), /Default: interactive installation/);
});

test('missing option values are rejected before host changes', () => {
    for (const flag of ['--branch', '--install-dir', '--version', '--relay-mode', '--domain', '--set-config']) {
        const result = bash(`bash ${quote(script('install.sh'))} ${flag}`);
        assert.notEqual(result.status, 0);
        assert.match(result.stderr, /requires/);
    }
});

test('bootstrap defaults to stable regardless of the serving branch', () => {
    const result = bash(loaded('install.sh', 'printf "%s" "$BETTERDESK_BRANCH"'), { env: { BETTERDESK_BRANCH: '' } });
    assert.equal(successful(result), 'main');
});

for (const mode of ['local', 'public']) {
    test(`relay ${mode} output contains only the usable address`, () => {
        const result = bash(loaded('install.sh', `
get_local_ip() { printf '192.0.2.10\\n'; }
get_public_ip() { printf '198.51.100.10\\n'; }
RELAY_SERVERS=''
RELAY_MODE=${mode}
resolve_relay_address
`));
        assert.equal(successful(result).trim(), mode === 'local' ? '192.0.2.10:21117' : '198.51.100.10:21117');
        assert.match(result.stderr, /Relay mode/);
    });
}

for (const name of ['betterdesk.sh', 'betterdesk-docker.sh']) {
    test(`${name} submenu cancellation returns to the caller`, () => {
        const result = bash(loaded(name, `
set -e
_menu_items=('Back')
_menu_returns=(0)
tui_available() { return 0; }
tui_select() { return 2; }
menu_choose test test
printf 'choice=%s\\n' "$MENU_CHOICE"
`));
        assert.match(successful(result), /choice=0/);
    });
}

for (const action of ['native', 'docker']) {
    test(`bootstrap ${action} management forwards validated arguments without unbound variables`, (t) => {
        const directory = fixture(t);
        const target = path.join(directory, action === 'native' ? 'source' : 'docker');
        fs.mkdirSync(target);
        const manager = path.join(target, action === 'native' ? 'betterdesk.sh' : 'betterdesk-docker.sh');
        fs.writeFileSync(manager, '#!/bin/bash\nprintf "arg=%s\\n" "$@"\n');
        successful(bash(`chmod 0755 ${quote(shellPath(manager))}`));
        const result = bash(loaded('install.sh', `
CHECK_CAPABILITIES=true
MANAGED_CONFIG_CHANGES=('LOG_LEVEL=info')
run_${action}_management_action
`), { env: { INSTALL_DIR: shellPath(directory) } });
        assert.match(successful(result), /arg=--check-permissions/);
        assert.match(result.stdout, /arg=LOG_LEVEL=info/);
    });
}

for (const [choice, expected] of [['7', 'crypto'], ['8', 'repair\nupdate']]) {
    test(`Docker repair option ${choice} executes its advertised action`, () => {
        const result = bash(loaded('betterdesk-docker.sh', `
print_success() { :; }
print_warning() { :; }
detect_installation() { :; }
check_management_capabilities() { :; }
menu_choose() { MENU_CHOICE=${choice}; }
repair_config_encryption_docker() { printf 'crypto\\n'; }
repair_docker_full() { printf 'repair\\n'; }
do_update() { printf 'update\\n'; }
confirm() { return 0; }
press_enter() { :; }
do_repair
`));
        assert.equal(successful(result).trim(), expected);
    });
}

test('Docker repair has no global pruning command', () => {
    assert.doesNotMatch(fs.readFileSync(path.join(root, 'betterdesk-docker.sh'), 'utf8'), /docker system prune/);
});

for (const database of ['sqlite', 'postgresql']) {
    for (const tls of [false, true]) {
        test(`single-container Compose is complete for ${database}, TLS=${tls}`, (t) => {
            const directory = fixture(t);
            const compose = path.join(directory, 'compose.yml');
            const result = bash(loaded('betterdesk-docker.sh', `
COMPOSE_FILE=${quote(shellPath(compose))}
DATA_DIR=${quote(shellPath(path.join(directory, 'data')))}
DB_TYPE=${database}
POSTGRESQL_PASS=safe-test-password
DOCKER_ADMIN_PASSWORD=safe-admin-password
ADMIN_PASSWORD=''
TRAEFIK_DOMAIN=${tls ? 'desk.example.com' : "''"}
TRAEFIK_ACME_EMAIL=${tls ? 'admin@example.com' : "''"}
print_step() { :; }
print_success() { :; }
resolve_relay_ip() { printf '192.0.2.10\\n'; }
run_compose() { :; }
create_compose_file_single
`));
            successful(result);
            const document = yaml.load(fs.readFileSync(compose, 'utf8'));
            assert.ok(Object.hasOwn(document.volumes, 'console_data'));
            assert.match(document.services.betterdesk.ports[0], /^127\.0\.0\.1:/);
            assert.deepEqual(document.services.betterdesk.security_opt, ['no-new-privileges:true']);
            assert.equal(!!document.services.postgres, database === 'postgresql');
            if (database === 'postgresql') {
                assert.ok(Object.hasOwn(document.volumes, 'postgres_data'));
                assert.ok(document.services.betterdesk.environment.includes('DB_TYPE=postgresql'));
                assert.ok(document.services.betterdesk.environment.some((value) => value.startsWith('DB_URL=postgres://')));
            }
            assert.equal(!!document.services.traefik, tls);
            if (tls) {
                assert.ok(document.services.betterdesk.labels.some((value) => value.includes('PathPrefix(`/api`)')));
                assert.ok(Object.hasOwn(document.volumes, 'traefik_acme'));
            }
            const docker = spawnSync('docker', ['compose', '-f', compose, 'config', '--quiet'], { encoding: 'utf8', timeout: 30000 });
            if (docker.error?.code !== 'ENOENT') successful(docker);
        });
    }
}

test('existing bootstrap Docker configuration is never replaced', (t) => {
    const directory = fixture(t);
    const composeDirectory = path.join(directory, 'docker');
    fs.mkdirSync(composeDirectory);
    const env = path.join(composeDirectory, '.env');
    const compose = path.join(composeDirectory, 'docker-compose.yml');
    fs.writeFileSync(env, 'SESSION_SECRET=keep-this\n');
    fs.writeFileSync(compose, 'existing compose\n');
    const manager = path.join(composeDirectory, 'betterdesk-docker.sh');
    fs.writeFileSync(manager, '#!/bin/bash\nprintf "safe existing deployment\\n"\n');
    successful(bash(`chmod 0755 ${quote(shellPath(manager))}`));
    successful(bash(loaded('install.sh', `
check_docker() { return 0; }
check_docker_compose() { COMPOSE_CMD=(docker compose); return 0; }
prepare_docker_manager() { :; }
install_docker_mode
`), { env: { INSTALL_DIR: shellPath(directory) } }));
    assert.equal(fs.readFileSync(env, 'utf8'), 'SESSION_SECRET=keep-this\n');
    assert.equal(fs.readFileSync(compose, 'utf8'), 'existing compose\n');
});

test('SQLite snapshots include committed WAL records while the source is open', { skip: process.platform === 'win32' }, (t) => {
    const directory = fixture(t);
    const code = `import sqlite3,subprocess,sys,os
root,directory=sys.argv[1:]
source=os.path.join(directory,"source.sqlite3")
target=os.path.join(directory,"snapshot.sqlite3")
connection=sqlite3.connect(source)
connection.execute("PRAGMA journal_mode=WAL")
connection.execute("PRAGMA wal_autocheckpoint=0")
connection.execute("CREATE TABLE values_for_test(value INTEGER)")
connection.executemany("INSERT INTO values_for_test VALUES(?)",[(i,) for i in range(20)])
connection.commit()
assert os.path.exists(source+"-wal")
subprocess.run(["bash","-c",'source "$1/scripts/installer-lib.sh"; installer_sqlite_backup "$2" "$3"',"bash",root,source,target],check=True)
assert sqlite3.connect(target).execute("SELECT COUNT(*) FROM values_for_test").fetchone()[0]==20
connection.close()
print("consistent snapshot")`;
    successful(spawnSync('python3', ['-c', code, root, directory], { encoding: 'utf8', timeout: 30000 }));
});

for (const name of ['betterdesk.sh', 'betterdesk-docker.sh']) {
    for (const key of ['q', '\u001b', '\u001b[B\r']) {
        test(`${name} real terminal navigation ${JSON.stringify(key)}`, { skip: process.platform === 'win32' }, () => {
            const command = loaded(name, `export TERM=xterm\n_menu_items=('Continue' 'Back')\n_menu_returns=(1 0)\nmenu_choose test test\nprintf 'FINAL_CHOICE=%s\\n' "$MENU_CHOICE"`);
            const code = `import os,pty,subprocess,select,sys,time
master,slave=pty.openpty()
process=subprocess.Popen(["bash","-c",sys.argv[1]],stdin=slave,stdout=slave,stderr=slave)
os.close(slave)
output=b""
sent=False
deadline=time.monotonic()+8
try:
    while time.monotonic()<deadline:
        if select.select([master],[],[],0.1)[0]:
            try: data=os.read(master,65536)
            except OSError: break
            output+=data
            if not sent and b"q/Esc back" in output:
                os.write(master,sys.argv[2].encode())
                sent=True
    process.wait(timeout=2)
    assert process.returncode==0,output.decode(errors="replace")
    assert b"FINAL_CHOICE=0" in output,output.decode(errors="replace")
    assert b"\\x1b[?25h" in output,"cursor was not restored"
    print("terminal navigation passed")
finally:
    if process.poll() is None: process.kill()
    os.close(master)`;
            successful(spawnSync('python3', ['-c', code, command, key], { encoding: 'utf8', timeout: 15000 }));
        });
    }
}

test('update markers do not advance without a verified SHA', (t) => {
    const directory = fixture(t);
    fs.writeFileSync(path.join(directory, '.update_sha'), 'previous');
    const failed = bash(loaded('scripts/installer-lib.sh', `installer_finalize_update ${quote(shellPath(directory))} invalid`));
    assert.notEqual(failed.status, 0);
    assert.equal(fs.readFileSync(path.join(directory, '.update_sha'), 'utf8'), 'previous');
    successful(bash(loaded('scripts/installer-lib.sh', `installer_finalize_update ${quote(shellPath(directory))} ${'a'.repeat(40)}`)));
    assert.equal(fs.readFileSync(path.join(directory, '.update_sha'), 'utf8').trim(), 'a'.repeat(40));
});

test('runtime self-heal guards exist and Docker cleanup never removes containers', () => {
    const text = fs.readFileSync(path.join(root, 'betterdesk.sh'), 'utf8');
    assert.match(text, /_install_nodejs_distro_packages\(\)/);
    assert.match(text, /ensure_console_runtime\(\)/);
    assert.match(text, /ensure_console_service_unit\(\)/);
    assert.match(text, /repair_console_dropin_execstart\(\)/);
    assert.match(text, /unit_console_exec_path\(\)/);
    assert.match(text, /unit_execstart_is_executable\(\)/);
    assert.match(text, /docker update --restart=no/);
    assert.doesNotMatch(text, /docker\s+rm\b/);
    assert.match(text, /aborting before console files are changed/);
    assert.match(text, /Restored previous console files/);
});
