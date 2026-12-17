#!/usr/bin/env node
// Build GitHub Release notes from CHANGELOG.md sections.
'use strict';

const fs = require('node:fs');

const SECTION_RE = /^##\s+\[([^\]]+)\]/;
const GROUP_RE = /^###\s+(.+?)\s*$/;
const BULLET_RE = /^[-*]\s+/;
const H2_RE = /^##\s/;
const RULE_RE = /^---+\s*$/;
const LINK_DEF_RE = /^\[[^\]]+\]:\s/;

const GROUP_ORDER = ['Security', 'Added', 'Changed', 'Fixed', 'Removed', 'Deprecated'];

function parseVersion(text) {
  const m = String(text).trim().match(/^(\d+)\.(\d+)\.(\d+)$/);
  if (!m) return null;
  return [Number(m[1]), Number(m[2]), Number(m[3])];
}

function compareVersions(a, b) {
  for (let i = 0; i < 3; i += 1) {
    if (a[i] !== b[i]) return a[i] - b[i];
  }
  return 0;
}

function isPlaceholder(text) {
  const normalized = text.replace(/[_.()]/g, ' ').replace(/\s+/g, ' ').trim().toLowerCase();
  return normalized === '' || normalized === 'none' || normalized === 'none yet' || normalized === 'tbd';
}

// Split the changelog into version sections, each holding groups of bullets.
// Wrapped prose and nested bullets stay attached to their own bullet.
function parseSections(markdown) {
  const sections = [];
  let section = null;
  let group = null;

  for (const raw of String(markdown).split(/\r?\n/)) {
    const line = raw.replace(/\s+$/, '');
    const sectionMatch = line.match(SECTION_RE);
    if (sectionMatch) {
      section = { version: sectionMatch[1].trim(), groups: [] };
      sections.push(section);
      group = null;
      continue;
    }
    if (H2_RE.test(line)) {
      section = null;
      group = null;
      continue;
    }
    if (!section) continue;
    if (RULE_RE.test(line) || LINK_DEF_RE.test(line)) continue;
    const groupMatch = line.match(GROUP_RE);
    if (groupMatch) {
      group = findGroup(section, groupMatch[1]);
      continue;
    }
    if (!group || !line.trim()) continue;

    const indented = /^\s+\S/.test(line);
    const trimmed = line.trim();
    if (!indented && BULLET_RE.test(line)) {
      group.lines.push(trimmed);
    } else if (indented && BULLET_RE.test(trimmed)) {
      if (!group.lines.length) group.lines.push(trimmed);
      else group.lines[group.lines.length - 1] += `\n  ${trimmed}`;
    } else if (group.lines.length) {
      group.lines[group.lines.length - 1] += ` ${trimmed}`;
    } else {
      group.lines.push(trimmed);
    }
  }

  return sections;
}

function findGroup(section, name) {
  let found = section.groups.find((entry) => entry.name === name);
  if (!found) {
    found = { name, lines: [] };
    section.groups.push(found);
  }
  return found;
}

// Sections in (since, version], newest first. An unusable bound (missing,
// unparsable, at/above the release) degrades to the exact version section.
function selectSections(sections, version, since) {
  const target = parseVersion(version);
  if (!target) return [];
  const lower = since ? parseVersion(since) : null;
  const ranged = Boolean(lower) && compareVersions(lower, target) < 0;
  return sections.filter((entry) => {
    const value = parseVersion(entry.version);
    if (!value) return false;
    if (ranged) return compareVersions(value, target) <= 0 && compareVersions(value, lower) > 0;
    return compareVersions(value, target) === 0;
  });
}

function collectBullets(sections) {
  const bullets = new Set();
  for (const section of sections) {
    for (const group of section.groups) {
      for (const line of group.lines) bullets.add(line);
    }
  }
  return bullets;
}

// Merge bullets by group, canonical order first, newest section first, no dupes.
function mergeGroups(chosen, known) {
  const merged = new Map();
  for (const section of chosen) {
    for (const group of section.groups) {
      const fresh = [];
      for (const line of group.lines) {
        if (isPlaceholder(line.replace(BULLET_RE, ''))) continue;
        if (known && known.has(line)) continue;
        fresh.push(line);
      }
      if (!fresh.length) continue;
      if (!merged.has(group.name)) merged.set(group.name, []);
      const sink = merged.get(group.name);
      for (const line of fresh) {
        if (!sink.includes(line)) sink.push(line);
      }
    }
  }
  const knownGroups = GROUP_ORDER.filter((name) => merged.has(name));
  const extraGroups = [...merged.keys()].filter((name) => !GROUP_ORDER.includes(name));
  return [...knownGroups, ...extraGroups].map((name) => ({ name, bullets: merged.get(name) }));
}

function buildNotes(markdown, options = {}) {
  const { version, since = '', against = '', repo = '', fallback = '' } = options;
  const sections = parseSections(markdown);
  // The published changelog is the accurate baseline: dev-side bumps renumber
  // sections, so a version range alone cannot tell shipped work from new work.
  const known = against ? collectBullets(parseSections(against)) : null;
  const chosen = known
    ? sections.filter((entry) => Boolean(parseVersion(entry.version)))
    : selectSections(sections, version, since);
  const groups = mergeGroups(chosen, known);
  if (!groups.length) {
    return fallback || `BetterDesk ${version} stable release.`;
  }
  const parts = [`## BetterDesk ${version}`, ''];
  for (const group of groups) {
    parts.push(`### ${group.name}`, '');
    for (const bullet of group.bullets) parts.push(bullet);
    parts.push('');
  }
  if (repo && since) {
    parts.push(`**Full Changelog**: https://github.com/${repo}/compare/v${since}...v${version}`);
    parts.push('');
  }
  return parts.join('\n').replace(/\n+$/, '\n');
}

function parseArgs(argv) {
  const out = {};
  for (let i = 0; i < argv.length; i += 1) {
    const token = argv[i];
    if (!token.startsWith('--')) continue;
    const name = token.slice(2);
    if (name === 'help') {
      out.help = true;
      continue;
    }
    out[name] = argv[i + 1] || '';
    i += 1;
  }
  return out;
}

const USAGE = `Usage: node scripts/release-notes.js --version X.Y.Z [options]

Assembles GitHub Release notes from CHANGELOG.md. Dev-side version bumps move
[Unreleased] into a numbered section, so the section named after the release is
usually empty by the time main is tagged. Pass --against the CHANGELOG of the
previously published tag and the notes become every bullet that is new since
that release; without it the sections in (--since, --version] are merged.

Options:
  --version X.Y.Z    Version being released (required).
  --against PATH     CHANGELOG of the previous release (preferred baseline).
  --since X.Y.Z      Previous released version, used for the range and compare link.
  --changelog PATH   Changelog to read (default: CHANGELOG.md).
  --repo OWNER/REPO  Compare-link repository (default: $GITHUB_REPOSITORY).
  --fallback TEXT    Notes to emit when there is nothing new.
  --help             Show this help.
`;

function main(argv) {
  const args = parseArgs(argv);
  if (args.help || !args.version) {
    process.stdout.write(USAGE);
    return args.help ? 0 : 1;
  }
  const changelog = fs.readFileSync(args.changelog || 'CHANGELOG.md', 'utf8');
  const against = args.against && fs.existsSync(args.against)
    ? fs.readFileSync(args.against, 'utf8')
    : '';
  process.stdout.write(buildNotes(changelog, {
    version: args.version,
    since: args.since || '',
    against,
    repo: args.repo || process.env.GITHUB_REPOSITORY || '',
    fallback: args.fallback || '',
  }));
  return 0;
}

if (require.main === module) process.exit(main(process.argv.slice(2)));

module.exports = { buildNotes, collectBullets, parseSections, parseVersion, selectSections };
