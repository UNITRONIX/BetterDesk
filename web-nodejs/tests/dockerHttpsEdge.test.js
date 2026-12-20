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

// The published edge is the client API only; the admin panel must stay on its
// loopback host binding and is never reachable through Traefik. Single/AIO
// layouts serve the API on 21121, split layouts on 21114.
const API_EDGE_PORT = {
    'docker/compose/docker-compose.quick.single.yml': 21121,
    'docker/compose/docker-compose.quick.yml': 21114,
    'docker-compose.single.yml': 21121,
    'docker-compose.yml': 21114,
};

function readCompose(name) {
    return fs.readFileSync(path.join(REPO_ROOT, name), 'utf8');
}

describe('Docker HTTPS edge (Traefik + Let\'s Encrypt)', () => {
    test.each(COMPOSE_FILES)('%s ships a traefik service under the https profile', (name) => {
        const content = readCompose(name);
        expect(content).toMatch(/^\s{2}traefik:$/m);
        expect(content).toMatch(/--profile https/);
        expect(content).toMatch(/profiles:\s*\n\s*-\s*https/);
    });

    test.each(COMPOSE_FILES)('%s routes only /api to the client API with a cert resolver', (name) => {
        const content = readCompose(name);
        expect(content).toContain('traefik.enable=true');
        expect(content).toContain('traefik.http.routers.bd-console-secure.tls.certresolver=letsencrypt');
        expect(content).toContain(`traefik.http.services.bd-console.loadbalancer.server.port=${API_EDGE_PORT[name]}`);
        // Every Host() rule must be limited to /api so the panel never surfaces.
        const rules = content.match(/traefik\.http\.routers\.bd-console[^"]*rule=[^\n]+/g) || [];
        expect(rules.length).toBeGreaterThanOrEqual(2);
        for (const rule of rules) {
            expect(rule).toContain('PathPrefix(`/api`)');
        }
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
