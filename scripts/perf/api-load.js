// BetterDesk API load scenario.
//
// Run against a local server (docker compose or a dev binary):
//   k6 run -e BASE_URL=http://127.0.0.1:21114 -e API_KEY=<key> scripts/perf/api-load.js
//
// The three stages match the profiles the panel capacity page promises
// (50 / 200 / 1000 concurrent operators). Thresholds encode the p95 budget we
// are willing to ship; a regression shows up as a failed threshold, not as an
// opinion in a review.

import http from 'k6/http';
import { check, sleep } from 'k6';
import { Trend, Rate } from 'k6/metrics';

const BASE_URL = __ENV.BASE_URL || 'http://127.0.0.1:21114';
const API_KEY = __ENV.API_KEY || '';

const listPeersTrend = new Trend('bd_list_peers_duration', true);
const catalogTrend = new Trend('bd_catalog_duration', true);
const errorRate = new Rate('bd_errors');

export const options = {
    scenarios: {
        operators: {
            executor: 'ramping-vus',
            startVUs: 1,
            stages: [
                { duration: '20s', target: 50 },
                { duration: '20s', target: 200 },
                { duration: '20s', target: 1000 },
                { duration: '10s', target: 0 },
            ],
            gracefulRampDown: '5s',
        },
    },
    thresholds: {
        // Device list is the panel's most frequently loaded screen.
        bd_list_peers_duration: ['p(95)<500'],
        bd_catalog_duration: ['p(95)<150'],
        bd_errors: ['rate<0.01'],
        http_req_failed: ['rate<0.01'],
    },
};

const headers = API_KEY ? { 'X-API-Key': API_KEY } : {};

export default function () {
    const peers = http.get(`${BASE_URL}/api/peers`, { headers, tags: { name: 'list_peers' } });
    listPeersTrend.add(peers.timings.duration);
    const peersOk = check(peers, { 'peers 200': (r) => r.status === 200 });
    errorRate.add(!peersOk);

    const catalog = http.get(`${BASE_URL}/api/panel/catalog`, { headers, tags: { name: 'catalog' } });
    catalogTrend.add(catalog.timings.duration);
    const catalogOk = check(catalog, { 'catalog 200': (r) => r.status === 200 });
    errorRate.add(!catalogOk);

    sleep(1);
}
