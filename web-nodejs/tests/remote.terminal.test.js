'use strict';

const assert = require('assert');
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const protobuf = require('protobufjs');

const root = path.join(__dirname, '..');
const read = (...parts) => fs.readFileSync(path.join(root, ...parts), 'utf8');

describe('Remote terminal for BetterDesk/RustDesk peers', () => {
    let Message;

    beforeAll(async () => {
        const protoRoot = await protobuf.load([
            path.join(root, 'protos/message.proto'),
        ]);
        Message = protoRoot.lookupType('hbb.Message');
    });

    test('encodes TerminalAction open/data/resize/close', () => {
        for (const payload of [
            { terminalAction: { open: { terminalId: 0, rows: 24, cols: 80 } } },
            { terminalAction: { data: { terminalId: 0, data: Buffer.from('dir\r\n'), compressed: false } } },
            { terminalAction: { resize: { terminalId: 0, rows: 40, cols: 120 } } },
            { terminalAction: { close: { terminalId: 0 } } },
        ]) {
            const buf = Message.encode(Message.fromObject(payload)).finish();
            expect(buf.length).toBeGreaterThan(0);
            const decoded = Message.decode(buf).toJSON();
            expect(decoded.terminalAction).toBeTruthy();
        }
        const decoded = Message.decode(Message.encode(Message.fromObject({
            terminalAction: { open: { terminalId: 2, rows: 30, cols: 100 } },
        })).finish()).toJSON();
        expect(decoded.terminalAction.open).toMatchObject({ terminalId: 2, rows: 30, cols: 100 });
    });

    test('encodes TerminalResponse opened/data/closed/error', () => {
        const opened = Message.decode(Message.encode(Message.fromObject({
            terminalResponse: { opened: { terminalId: 1, success: true, message: '', pid: 42, serviceId: 'svc' } },
        })).finish()).toJSON();
        expect(opened.terminalResponse.opened.success).toBe(true);
        expect(opened.terminalResponse.opened.terminalId).toBe(1);

        const data = Message.decode(Message.encode(Message.fromObject({
            terminalResponse: { data: { terminalId: 1, data: Buffer.from('hello'), compressed: false } },
        })).finish());
        expect(Buffer.from(data.terminalResponse.data.data).toString()).toBe('hello');

        const closed = Message.decode(Message.encode(Message.fromObject({
            terminalResponse: { closed: { terminalId: 1, exitCode: 0 } },
        })).finish()).toJSON();
        expect(closed.terminalResponse.closed.terminalId).toBe(1);

        const error = Message.decode(Message.encode(Message.fromObject({
            terminalResponse: { error: { terminalId: 1, message: 'denied' } },
        })).finish()).toJSON();
        expect(error.terminalResponse.error.message).toBe('denied');
    });

    test('protocol exposes terminal login and action builders', () => {
        const js = read('public', 'js', 'rdclient', 'protocol.js');
        assert.match(js, /types\.TerminalAction/);
        assert.match(js, /types\.TerminalResponse/);
        assert.match(js, /buildTerminalLoginRequest/);
        assert.match(js, /buildOpenTerminal/);
        assert.match(js, /buildTerminalData/);
        assert.match(js, /buildResizeTerminal/);
        assert.match(js, /buildCloseTerminal/);
    });

    test('terminal client uses ConnType.TERMINAL and the terminal login union', () => {
        const js = read('public', 'js', 'rdclient', 'terminal-client.js');
        assert.match(js, /values\.TERMINAL/);
        assert.match(js, /buildTerminalLoginRequest/);
        assert.match(js, /buildOpenTerminal/);
        assert.match(js, /buildResizeTerminal/);
        assert.match(js, /buildCloseTerminal/);
        assert.match(js, /terminalResponse/);
        assert.match(js, /decompressZstd/);
    });

    test('BetterRDP and remote targets are remote-desktop only', () => {
        const routes = read('routes', 'remote.routes.js');
        assert.match(routes, /const canTerminal = transport === 'rd'/);
        assert.match(routes, /!isBetterRdp/);
        assert.match(routes, /!isRemoteTarget/);
        assert.match(routes, /terminal: canTerminal/);
        assert.match(routes, /if \(wantsTerminal\)/);
        assert.match(routes, /status\(403\)\.render\('errors\/403'/);

        const sandbox = { window: {} };
        sandbox.window = sandbox;
        vm.runInNewContext(read('public', 'js', 'remote-address-book.js'), sandbox);
        const supports = sandbox.RemoteAddressBook.supportsTerminalConnection;
        assert.strictEqual(supports({ id: '1', device_type: 'rustdesk' }), true);
        assert.strictEqual(supports({ id: '2', device_type: 'betterdesk' }), true);
        assert.strictEqual(supports({ id: '3', device_type: 'betterrdp' }), false);
        assert.strictEqual(supports({ id: 'rt_1', device_type: 'rdp', remote_target: true }), false);
        assert.strictEqual(supports({ id: '5', device_type: 'vnc', remote_target: true }), false);
        assert.strictEqual(supports({ id: '6', device_type: 'os_agent' }), false);
    });

    test('dashboard offers connection type choice with terminal only where supported', () => {
        const dashboardJs = read('public', 'js', 'remote-dashboard.js');
        const dashboardView = read('views', 'remote-dashboard.ejs');
        const terminalView = read('views', 'remote-terminal.ejs');
        const terminalJs = read('public', 'js', 'remote-terminal.js');

        assert.match(dashboardView, /id="rd-desk-quick-mode"/);
        assert.match(dashboardView, /value="terminal"/);
        assert.match(dashboardJs, /supportsTerminalConnection/);
        assert.match(dashboardJs, /showConnectionChooser/);
        assert.match(dashboardJs, /mode === 'terminal'/);
        assert.match(dashboardJs, /'\?mode=terminal'/);
        // Existing #514 popup contract stays intact.
        assert.match(dashboardJs, /var viewerUrl = '\/remote\/' \+ encodeURIComponent\(String\(deviceId\)\);/);
        assert.match(terminalView, /rd-terminal-host/);
        assert.match(terminalView, /'rdclient\/terminal-client'/);
        assert.match(terminalJs, /new window\.RDTerminalClient/);
        assert.match(terminalJs, /term\.onData/);
        assert.match(terminalJs, /setDimensions/);
        assert.match(read('public', 'css', 'remote-terminal.css'), /\.rd-terminal-host/);
    });
});
