// Static asset load scenario: measures what the panel downloads on first paint.
//
// This is the scenario A2 (compression) is judged on. It reports transferred
// bytes and per-asset duration; comparing two runs gives the delivery saving
// without guessing.
//
//   k6 run -e BASE_URL=http://127.0.0.1:5000 scripts/perf/static-load.js

import http from 'k6/http';
import { check } from 'k6';
import { Counter } from 'k6/metrics';

const BASE_URL = __ENV.BASE_URL || 'http://127.0.0.1:5000';

// The largest files the console loads. protos-static.js alone is ~2 MB
// uncompressed and dominates first paint.
const ASSETS = [
    '/js/rdclient/generated/protos-static.js',
    '/js/app.js',
    '/js/devices.js',
    '/js/utils.js',
    '/css/main.css',
];

const transferred = new Counter('bd_static_bytes');

export const options = {
    vus: 5,
    duration: '20s',
    thresholds: {
        http_req_failed: ['rate<0.01'],
    },
};

export default function () {
    http.get(`${BASE_URL}/`, { tags: { name: 'login_page' } });

    for (const asset of ASSETS) {
        const res = http.get(`${BASE_URL}${asset}`, {
            headers: { 'Accept-Encoding': 'gzip, br' },
            tags: { name: 'asset' },
        });
        check(res, { [`${asset} ok`]: (r) => r.status === 200 || r.status === 304 });
        transferred.add(res.body ? res.body.length : 0);
    }
}
