# BetterDesk — agent instructions

The full rule set lives in [`.cursor/rules/`](.cursor/rules) and
[`.github/copilot-instructions.md`](.github/copilot-instructions.md). The rules
below are the ones agents most often miss, so they are repeated here.

## Every commit must credit the supporters (mandatory)

Every commit created in this repository — by the operator or by an agent — ends
with a supporters acknowledgment **in the body**, not only in the subject.

Source of truth for names: [`web-nodejs/config/supporters.json`](web-nodejs/config/supporters.json)
(primary, it drives the console Help panel) and [`SPONSORS.md`](SPONSORS.md)
(kept in sync by `.cursor/rules/sponsors-update.mdc`). Never invent names.

Format for each entry: `Name (Honorary)` for honorary supporters, and
`Display Name (@github-handle)` for everyone else; entries separated by `; `.
Include **all** current honorary, corporate-backer and individual names on **every**
commit, and refresh the line as soon as a sponsor is added or removed. A one-time
payment is credited on equal footing with a recurring one — the trailer records
gratitude, not tier entitlement.

```text
Thanks: INSOLVE (Honorary); Marco Jakobs (@jacotec); MyNameisStitch (@MyNameisStitch); Redspin (@playerumpknow); muopc (@muopc); NeoDesk (@neodeskapp)
```

When the commit addresses a GitHub issue, add the reporter above that line,
using the real `author.login` from the issue (never the maintainer):

```text
Refs #NNN
Reported-by: @issue-author-login

Thanks: INSOLVE (Honorary); Marco Jakobs (@jacotec); MyNameisStitch (@MyNameisStitch); Redspin (@playerumpknow); muopc (@muopc); NeoDesk (@neodeskapp)
```

Full rule: [`.cursor/rules/commit-sponsors.mdc`](.cursor/rules/commit-sponsors.mdc).

## Other checks that are easy to break

- **Branching:** day-to-day work goes to `dev`; `dev` → `main` only through a
  PR (main is protected); after a merge, sync `main` → `dev`. Release flow and
  labels: [`.cursor/rules/betterdesk-release-workflow.mdc`](.cursor/rules/betterdesk-release-workflow.mdc).
- **Versions are not bumped locally.** The GitHub bot bumps `VERSION` after each
  push; if a bot commit lands while working, rebase over it
  (`git -c rebase.autoStash=true rebase origin/dev`) instead of force-pushing.
  Check with `node scripts/bump-version.js --verify`.
- **Client-facing API and ports are frozen** for RustDesk compatibility;
  `docs/CONNECTION_PORTS.md` is the CI-gated source of truth.
- **Stable release notes must never be empty.** They are assembled by
  `scripts/release-notes.js` from what is new since the previous published
  release; verify the published body and fill it if it is a placeholder.
- **Documentation and published artifacts are written in English**, including
  commit messages, CHANGELOG entries, release notes and issue replies.
