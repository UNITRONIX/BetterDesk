'use strict';

/**
 * Source-level contract for the Windows credential prompt in bdclient.
 *
 * The prompt is browser-only, so the cheapest reliable guard against the two
 * regressions from the integration review is to pin the flow: the remember
 * checkbox is visible for BetterRDP, the saved pair is fetched from the
 * per-account vault, and only a successful login writes or clears the vault.
 */

const assert = require('assert');
const fs = require('fs');
const path = require('path');

const root = path.join(__dirname, '..');
const read = (...parts) => fs.readFileSync(path.join(root, ...parts), 'utf8');
const remoteJs = read('public', 'js', 'remote.js');
const remoteView = read('views', 'remote.ejs');

describe('BetterRDP Windows credential prompt', () => {
    it('renders localized BetterRDP placeholders and vault consent text', () => {
        assert.match(remoteView, /remote\.betterrdp\.username_placeholder/);
        assert.match(remoteView, /remote\.betterrdp\.password_placeholder/);
        assert.match(remoteView, /remote\.betterrdp\.remember_label/);
        assert.match(remoteView, /remote\.betterrdp\.remember_hint/);
        assert.match(remoteView, /class="session-remember-windows"/);
        assert.match(remoteView, /class="session-remember-hint"/);
    });

    it('shows the remember checkbox in Windows mode instead of hiding it', () => {
        assert.doesNotMatch(remoteJs, /rememberLabel\.style\.display = windowsMode \? 'none' : ''/);
        assert.match(remoteJs, /session\.rememberGeneric\.style\.display = windowsMode \? 'none' : ''/);
        assert.match(remoteJs, /session\.rememberWindows\.style\.display = windowsMode \? '' : 'none'/);
        assert.match(remoteJs, /loadSavedWindowsCredential\(session\)/);
    });

    it('fetches saved credentials from the dedicated per-account vault route', () => {
        assert.match(remoteJs, /\/api\/account\/betterrdp-credentials\//);
        assert.match(remoteJs, /window\.Utils\.api\(betterRdpCredentialUrl\(deviceId\)\)/);
        assert.match(remoteJs, /if \(!session\.winUsernameDirty && session\.usernameInput/);
        assert.match(remoteJs, /if \(!session\.winPasswordDirty && session\.passwordInput/);
        assert.match(remoteJs, /if \(!session\.winRememberDirty && session\.rememberPeerCheckbox\)/);
    });

    it('captures the submitted Windows pair before login_success and only writes on success', () => {
        assert.match(remoteJs, /session\.pendingWindowsCredential = \{[\s\S]{0,220}username: username,[\s\S]{0,120}password: pw,[\s\S]{0,160}remember:/);
        assert.match(remoteJs, /c\.on\('login_success',[\s\S]{0,1200}if \(pending\.remember\)/);
        assert.match(remoteJs, /method: 'PUT',[\s\S]{0,120}body: \{ username: pending\.username, password: pending\.password \}/);
        assert.match(remoteJs, /else if \(wasSaved\)[\s\S]{0,260}method: 'DELETE'/);
        assert.match(remoteJs, /session\.pendingWindowsCredential = null;[\s\S]{0,300}session\.passwordInput\.value = '';/);
        assert.match(remoteJs, /session\.pendingWindowsCredential = null;[\s\S]{0,120}session\.passwordInput\.value = '';[\s\S]{0,120}session\.passwordInput\.focus\(\)/);
    });

    it('keeps save and clear failures non-blocking and never stores Windows secrets in browser storage', () => {
        assert.match(remoteJs, /remote\.betterrdp\.save_error/);
        assert.match(remoteJs, /remote\.betterrdp\.clear_error/);
        const windowsBlock = remoteJs.slice(
            remoteJs.indexOf('function loadSavedWindowsCredential'),
            remoteJs.indexOf('function isGuestAccessMode')
        );
        assert.ok(windowsBlock.length > 0);
        assert.doesNotMatch(windowsBlock, /localStorage|sessionStorage|indexedDB/);
        const successBlock = remoteJs.slice(
            remoteJs.indexOf("c.on('login_success'"),
            remoteJs.indexOf("c.on('session_start'")
        );
        assert.doesNotMatch(successBlock, /localStorage|sessionStorage|indexedDB/);
    });
});
