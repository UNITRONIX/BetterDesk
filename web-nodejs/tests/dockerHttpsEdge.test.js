'use strict';

/**
 * Guards the optional HTTPS edge (Traefik + Let's Encrypt) in the shipped
 * Docker layouts. Operators rely on `--profile https` working, and a compose
 * edit that drops the labels or the service silently breaks certificates, so
 * the shape is asserted here instead of only in a manual smoke test.
 */

const fs = require('fs');
const path = require('path');

const REPO_ROOT = path.resolve(__dirname, '..', '..');

const COMPOSE_FILES = [
    'docker/compose/docker-compose.quick.single.yml',
    'docker/compose/docker-compose.quick.yml',
    'docker-compose.single.yml',
    'docker-compose.yml',
];

function readCompose(name) {
    return fs.readFileSync(path.join(REPO_ROOT, name), 'utf8');
}

/**
 * The console port became configurable, so the label may carry either a literal
 * port or the `${CONSOLE_UI_PORT:-5000}` default. Both keep Traefik pointed at
 * the console; only the spelling differs.
 */
function hasConsoleTraefikPort(content, port) {
    return content.includes(`traefik.http.services.bd-console.loadbalancer.server.port=${port}`)
        || content.includes(`traefik.http.services.bd-console.loadbalancer.server.port=\${CONSOLE_UI_PORT:-${port}}`);
}

describe('Docker HTTPS edge (Traefik + Let\'s Encrypt)', () => {
    test.each(COMPOSE_FILES)('%s ships a traefik service under the https profile', (name) => {
        const content = readCompose(name);
        expect(content).toMatch(/^\s{2}traefik:$/m);
        expect(content).toMatch(/--profile https/);
        expect(content).toMatch(/profiles:\s*\n\s*-\s*https/);
    });

    test.each(COMPOSE_FILES)('%s points Traefik at the console with a cert resolver', (name) => {
        const content = readCompose(name);
        expect(content).toContain('traefik.enable=true');
        expect(content).toContain('traefik.http.routers.bd-console-secure.tls.certresolver=letsencrypt');
        expect(hasConsoleTraefikPort(content, 5000)).toBe(true);
        expect(content).toContain('certificatesresolvers.letsencrypt.acme.httpchallenge=true');
        expect(content).toContain('traefik-acme:/acme');
    });

    test.each(COMPOSE_FILES)('%s keeps the ACME account configurable via env', (name) => {
        const content = readCompose(name);
        expect(content).toContain('BETTERDESK_ACME_EMAIL');
        expect(content).toContain('BETTERDESK_DOMAIN');
        // No hard-coded hostname may leak into a shipped compose file.
        expect(content).not.toMatch(/Host\(`(?!\$\{BETTERDESK_DOMAIN)/);
    });
});
