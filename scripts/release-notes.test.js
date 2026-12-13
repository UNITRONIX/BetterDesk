'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const { buildNotes } = require('./release-notes.js');

const FIXTURE = `# Changelog

## [Unreleased]

### Changed
- _(none yet)_

---

## [3.6.56] — 2026-12-13

### Changed
- _(none yet)_

---

## [3.6.55] — 2026-12-13

### Security
- OIDC logins bind to the IdP identity \`(issuer, subject)\` (GHSA-c72v-gcpw-jq86).
- CDAP registration enforces API key → device binding (GHSA-cqpx-jpq3-cg4w).

### Added
- \`POST /api/keys/{id}/bind\` binds or unbinds an existing key.

### Fixed
- Fresh PostgreSQL deployments no longer abort on first start when the admin
  password is generated: the bootstrap file is written beside the key file.

---

## [3.6.20] — 2026-12-05

### Fixed
- Already shipped in the previous release.
`;

test('collects sections newer than the previous tag when the target is a placeholder', () => {
  const notes = buildNotes(FIXTURE, { version: '3.6.56', since: '3.6.20', repo: 'UNITRONIX/BetterDesk' });
  assert.match(notes, /^## BetterDesk 3\.6\.56$/m);
  assert.match(notes, /### Security/);
  assert.match(notes, /GHSA-c72v-gcpw-jq86/);
  assert.match(notes, /GHSA-cqpx-jpq3-cg4w/);
  assert.match(notes, /POST \/api\/keys\/\{id\}\/bind/);
  assert.match(notes, /### Fixed/);
  assert.doesNotMatch(notes, /none yet/);
  assert.doesNotMatch(notes, /Already shipped/);
  assert.doesNotMatch(notes, /\[Unreleased\]/);
  assert.match(notes, /compare\/v3\.6\.20\.\.\.v3\.6\.56$/m);
});

test('wrapped bullets and nested bullets stay with their item', () => {
  const notes = buildNotes(FIXTURE, { version: '3.6.56', since: '3.6.20' });
  const lines = notes.split('\n');
  const fixed = lines.findIndex((line) => line.startsWith('- Fresh PostgreSQL'));
  assert.ok(fixed > -1, 'fixed bullet present');
  assert.match(lines[fixed], /admin password is generated/);
  assert.doesNotMatch(lines[fixed + 1] || '', /^  password is generated/);
});

test('without since only the exact version contributes', () => {
  const notes = buildNotes(FIXTURE, { version: '3.6.55', since: '' });
  assert.match(notes, /GHSA-c72v-gcpw-jq86/);
  assert.doesNotMatch(notes, /Already shipped/);
});

test('groups merge newest-first and drop duplicate bullets', () => {
  const md = `## [3.6.30] — 2026-12-10

### Fixed
- Newer fix.

---

## [3.6.29] — 2026-12-09

### Security
- Older hardening.

### Fixed
- Newer fix.
- Older fix.
`;
  const notes = buildNotes(md, { version: '3.6.30', since: '3.6.28' });
  assert.deepEqual(notes.split('\n').filter((line) => line.startsWith('- ')), [
    '- Older hardening.',
    '- Newer fix.',
    '- Older fix.',
  ]);
  assert.ok(notes.indexOf('### Security') < notes.indexOf('### Fixed'));
});

test('numbering drift is solved by diffing against the published changelog', () => {
  // Next hotfix: the dev bot renamed [Unreleased] to [3.6.56], which main has
  // already published as v3.6.56 with different content. The range would be
  // empty; the published CHANGELOG is the real baseline.
  const current = `## [Unreleased]

### Changed
- _(none yet)_

---

## [3.6.56] — 2026-12-14

### Fixed
- Release notes now come from \`scripts/release-notes.js\`.

---

${FIXTURE.split('## [3.6.56] — 2026-12-13')[1]}`;
  const published = FIXTURE;
  const notes = buildNotes(current, {
    version: '3.6.57', since: '3.6.56', against: published, repo: 'UNITRONIX/BetterDesk',
  });
  assert.deepEqual(notes.split('\n').filter((line) => line.startsWith('- ')), [
    '- Release notes now come from `scripts/release-notes.js`.',
  ]);
  assert.match(notes, /^## BetterDesk 3\.6\.57$/m);
  assert.match(notes, /compare\/v3\.6\.56\.\.\.v3\.6\.57/);
});

test('falls back when nothing substantive exists in range', () => {
  const md = '## [3.6.31] — 2026-12-11\n\n### Changed\n- _(none yet)_\n';
  assert.equal(buildNotes(md, { version: '3.6.31', since: '3.6.30' }), 'BetterDesk 3.6.31 stable release.');
  assert.equal(buildNotes(md, { version: '3.6.31', since: '3.6.30', fallback: 'Custom.' }), 'Custom.');
});

test('unusable bounds degrade to the exact version', () => {
  const equal = buildNotes(FIXTURE, { version: '3.6.55', since: '3.6.55' });
  assert.match(equal, /GHSA-c72v-gcpw-jq86/);
  assert.doesNotMatch(equal, /Already shipped/);

  const newer = buildNotes(FIXTURE, { version: '3.6.55', since: '3.6.60' });
  assert.match(newer, /GHSA-c72v-gcpw-jq86/);

  const junk = buildNotes(FIXTURE, { version: '3.6.55', since: 'cleanup-backup' });
  assert.match(junk, /GHSA-c72v-gcpw-jq86/);
  assert.doesNotMatch(junk, /Already shipped/);
});

test('release link definitions at the file end never join a bullet', () => {
  const md = `## [3.6.33] — 2026-12-12

### Fixed
- Real change.

---

## [3.6.32] — 2026-12-11

### Fixed
- Older change.

[3.6.32]: https://github.com/UNITRONIX/BetterDesk/compare/v3.6.31...v3.6.32
`;
  const notes = buildNotes(md, { version: '3.6.33', since: '3.6.31' });
  assert.equal(notes.split('\n').filter((line) => line.startsWith('- ')).length, 2);
  assert.doesNotMatch(notes, /compare\/v3\.6\.31/);
});
