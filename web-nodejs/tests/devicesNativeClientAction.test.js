'use strict';

/**
 * "Desktop Client" must only hand a real RustDesk peer ID to rustdesk://.
 *
 * A CDAP, Mesh or browser agent stores its own internal id in `device.id`,
 * which is not a RustDesk peer ID. Opening rustdesk://<internal id> made the
 * native client answer "ID does not exist" (#583). The menu now offers the
 * action only for a RustDesk peer or a record with a linked peer, and it
 * passes that linked ID rather than the internal one.
 *
 * These checks read the shipped source: the page script has no module
 * boundary, so a behavioural test would need a full DOM harness.
 */

const fs = require('fs');
const path = require('path');

const CONSOLE_ROOT = path.join(__dirname, '..');
const SOURCE = fs.readFileSync(path.join(CONSOLE_ROOT, 'public', 'js', 'devices.js'), 'utf8');

function functionBody(name, nextName) {
    const start = SOURCE.indexOf(`function ${name}(`);
    const end = nextName ? SOURCE.indexOf(`function ${nextName}(`, start + 1) : SOURCE.length;
    return SOURCE.slice(start, end > start ? end : undefined);
}

describe('devices native desktop-client action', () => {
    test('the peer id prefers linked_peer_id and only uses device.id for a RustDesk peer', () => {
        expect(SOURCE).toContain('const nativePeerId = device.linked_peer_id');
        expect(SOURCE).toMatch(
            /\|\|\s*\(isRustDeskPeer \? device\.id : ''\)/
        );
        expect(SOURCE).toContain(
            "resolveDeviceTypeDisplay(device.device_type).kind === 'rustdesk'"
        );
    });

    test('the menu entry is omitted when there is no usable peer id', () => {
        // The button must sit inside a conditional on nativePeerId, not be
        // rendered unconditionally as it was when the bug was reported.
        const menuStart = SOURCE.indexOf('data-action="connect-desktop"');
        expect(menuStart).toBeGreaterThan(-1);
        const before = SOURCE.slice(Math.max(0, menuStart - 400), menuStart);
        expect(before).toMatch(/\$\{nativePeerId \? `/);
        const after = SOURCE.slice(menuStart, menuStart + 600);
        expect(after).toContain('data-peer-id="${Utils.escapeHtml(nativePeerId)}"');
    });

    test('the action passes the resolved peer id, not the internal device id', () => {
        const body = functionBody('handleAction', 'mesh-terminal');
        const start = body.indexOf("case 'connect-desktop'");
        expect(start).toBeGreaterThan(-1);
        const branch = body.slice(start, start + 300);
        expect(branch).toContain('data.peerId');
        expect(branch).toContain('data.linked_peer_id');
    });

    test('an empty peer id reports instead of opening rustdesk://', () => {
        const body = functionBody('connectDesktopClient', 'showDeviceGroupModal');
        const guardIndex = body.indexOf('if (!id)');
        const openIndex = body.indexOf("window.open('rustdesk://'");
        expect(guardIndex).toBeGreaterThan(-1);
        expect(openIndex).toBeGreaterThan(guardIndex);
        expect(body).toContain('Notifications.error');
    });
});
