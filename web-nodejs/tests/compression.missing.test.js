/**
 * Regression: the console must still boot when the `compression` package is
 * missing.
 *
 * After a failed `npm install` the panel is the only way an operator can
 * recover, so a hard `require('compression')` turned a missing dependency into
 * a console that could not even start (#568). The middleware now degrades to
 * identity responses and warns once.
 */

'use strict';

const http = require('http');

describe('compression middleware without the package', () => {
    let compressionMiddleware;
    let isCompressionAvailable;
    let warnSpy;

    beforeAll(() => {
        jest.resetModules();
        jest.doMock('compression', () => {
            // Simulates `require('compression')` failing the way Node reports a
            // missing module (MODULE_NOT_FOUND at load time).
            const err = new Error("Cannot find module 'compression'");
            err.code = 'MODULE_NOT_FOUND';
            throw err;
        });
        warnSpy = jest.spyOn(console, 'warn').mockImplementation(() => {});
        ({ compressionMiddleware, isCompressionAvailable } = require('../middleware/compression'));
    });

    afterAll(() => {
        warnSpy.mockRestore();
        jest.dontMock('compression');
        jest.resetModules();
    });

    test('reports itself unavailable instead of throwing on load', () => {
        expect(typeof compressionMiddleware).toBe('function');
        expect(isCompressionAvailable()).toBe(false);
    });

    test('serves full identity responses and warns only once', async () => {
        const app = require('express')();
        app.use(compressionMiddleware);
        app.get('/page', (req, res) => {
            res.type('text/html');
            res.send(`<html><body>${'x'.repeat(4000)}</body></html>`);
        });

        const server = http.createServer(app);
        await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
        const { port } = server.address();

        const get = () => new Promise((resolve, reject) => {
            const req = http.request({
                host: '127.0.0.1',
                port,
                path: '/page',
                headers: { 'Accept-Encoding': 'gzip' },
            }, (res) => {
                const chunks = [];
                res.on('data', (c) => chunks.push(c));
                res.on('end', () => resolve({
                    status: res.statusCode,
                    headers: res.headers,
                    body: Buffer.concat(chunks).toString('utf8'),
                }));
            });
            req.on('error', reject);
            req.end();
        });

        try {
            const first = await get();
            const second = await get();

            for (const res of [first, second]) {
                expect(res.status).toBe(200);
                expect(res.headers['content-encoding']).toBeUndefined();
                expect(res.body).toContain('</html>');
                expect(res.body.length).toBeGreaterThan(4000);
            }
            expect(warnSpy).toHaveBeenCalledTimes(1);
            expect(String(warnSpy.mock.calls[0][0])).toMatch(/compression.*unavailable|disabled/i);
        } finally {
            await new Promise((resolve) => server.close(resolve));
        }
    });
});
