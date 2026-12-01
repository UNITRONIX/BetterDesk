'use strict';

const assert = require('assert');
const fs = require('fs');
const path = require('path');

const panelRoot = path.join(__dirname, '..');
const repoRoot = path.join(panelRoot, '..');

function readPanel(...parts) {
    return fs.readFileSync(path.join(panelRoot, ...parts), 'utf8');
}

function between(src, startMarker, endMarker) {
    const start = src.indexOf(startMarker);
    assert.ok(start >= 0, 'missing ' + startMarker);
    const end = src.indexOf(endMarker, start + startMarker.length);
    assert.ok(end > start, 'missing ' + endMarker);
    return src.slice(start, end);
}

describe('issue #530 mesh terminal follow-up', () => {
    const core = fs.readFileSync(
        path.join(repoRoot, 'betterdesk-server/meshcentral/assets/bettercore.js'),
        'utf8'
    );

    it('routes text ctrlChannel frames before they reach the shell', () => {
        const ctrlAt = core.indexOf('onTunnelControlData(ctrl, this)');
        assert.ok(ctrlAt >= 0, 'control frames are not handed to onTunnelControlData');
        const prelude = core.slice(Math.max(0, ctrlAt - 500), ctrlAt);
        assert.match(prelude, /typeof data === 'string'/);
        assert.match(prelude, /ctrl\.ctrlChannel === CTRL/);
        const writeAt = core.indexOf('this.httprequest._term.write(data)', ctrlAt);
        const stdinAt = core.indexOf('this.httprequest.process.stdin.write(data)', ctrlAt);
        assert.ok(writeAt > ctrlAt && stdinAt > ctrlAt, 'shell write runs before the control-frame check');
        assert.match(core.slice(ctrlAt, stdinAt), /return;/);
    });

    it('resizes the Windows console via resizeTerminal when tcsetsize is absent', () => {
        const termsize = between(core, "case 'termsize':", "case 'webrtc0':");
        const linuxAt = termsize.indexOf('tcsetsize(obj.rows, obj.cols)');
        const winAt = termsize.indexOf('resizeTerminal(obj.cols, obj.rows)');
        assert.ok(linuxAt >= 0, 'Linux tcsetsize(rows, cols) missing');
        assert.ok(winAt > linuxAt, 'resizeTerminal(cols, rows) missing after tcsetsize');
    });

    it('reports a failed win-terminal start instead of throwing', () => {
        const spawn = between(core, 'function spawnWinTerminal', 'function terminalReady');
        const tryAt = spawn.indexOf('try {');
        const startAt = spawn.indexOf('wt.Start(cols, rows)');
        const catchAt = spawn.indexOf('catch (ex)');
        assert.ok(tryAt >= 0 && startAt > tryAt && catchAt > startAt);
        assert.match(spawn, /ctrlMsg\('console', \{ msg: ex\.toString\(\), msgid: 2 \}\)/);
        assert.match(spawn, /ws\.end\(\)/);
        assert.match(spawn, /return false/);
    });

    it('loads addon-fit 0.10.0, not the xterm core version', () => {
        ['public/js/rdclient/mesh-terminal.js', 'public/js/cdap-terminal.js'].forEach((rel) => {
            const src = readPanel(rel);
            assert.match(src, /XTERM_FIT_VERSION = '0\.10\.0'/);
            assert.match(src, /addon-fit@(?:' \+ XTERM_FIT_VERSION|\$\{XTERM_FIT_VERSION\})/);
            assert.doesNotMatch(src, /addon-fit@['"]\s*\+\s*XTERM_VERSION\b/);
            assert.doesNotMatch(src, /addon-fit@\$\{XTERM_VERSION\}/);
        });
    });

    it('sends the CSRF header on mesh tunnel POSTs', () => {
        [
            'public/js/rdclient/mesh-terminal.js',
            'public/js/rdclient/mesh-files.js',
            'public/js/rdclient/mesh-port-forward.js',
        ].forEach((rel) => {
            const src = readPanel(rel);
            assert.match(src, /BetterDesk\.csrfToken/);
            assert.match(src, /\['X-CSRF-Token'\] = csrf/);
            assert.match(src, /method: 'POST'/);
        });
    });
});
