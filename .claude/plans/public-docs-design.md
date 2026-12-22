# Public docs: design

## Intent

The repo is public and open to issues and PRs. Today the README is the only doc: it covers setup and rules, but a stranger has no troubleshooting, no guide to getting existing history in, no list of what the tool won't do and why, and a contributor gets ten lines plus code with almost no comments. Goal: a self-hoster goes from zero to a healthy sync and fixes common problems without asking the owner; a contributor finds their way and keeps the safety rules intact.

## Goals

- **Readers:** people who already run Docker and a terminal, and use Stremio and Trakt. (owner)
- **README.md, the front door:** what it does, who it's for, status (early, run on one library so far, so start with a dry run), quick start (today's "Run it"), and a link to every other doc.
- **docs/setup.md, step by step per service:**
  - Trakt: account, free accounts' 2 connected apps, API app (redirect URI, client id, secret only on older apps).
  - Stremio: auth key from web.stremio.com, what it grants, when it stops working and how to get a new one; disconnect Stremio's own Trakt integration, and why.
  - Other players that scrobble to Trakt (Jellyfin, Plex, Kodi, Emby plugins as examples): keep them, they feed Trakt; one scrobbler per player, or plays double.
  - Kitsu addon: only matters for anime added through it; what syncs.
  - Telegram and healthcheck ping (moved from the README).
  - Getting existing history in: Trakt is the hub, so anything in Trakt history reaches Stremio; Stremio episode marks reach Trakt; what Stremio counts as watched (marks, not playback progress; the series-level watched button doesn't count).
  - First sync walkthrough: dry run, reading `would apply` lines and the unmatched list, what union-first means, the delete and Kitsu add guards, ignoring what you don't care about, then `up -d`.
  - Updating, moving to another machine, and what losing the database means (sync state only: re-run `auth`, ignore list gone, next cycle unions).
- **docs/configuration.md:** the env var table and the command list, moved from the README. (my call: setup.md stays readable start to finish)
- **docs/how-it-works.md, the design record for users:** a cycle in plain words, then each rule with a one-line why: union first, un-marks mirror, watched wins, outdated copies, delete guard, hidden entries for Trakt-only titles, episode matching order, Kitsu rules (marks only, first sight unions, only new marks travel, date check, add guard), alert delay and repeats.
  - Caveats: un-marking in Stremio removes every Trakt play of it, rewatches included; one Stremio and one Trakt account per install; up to one sync interval of delay; Stremio's live "watching now" on Trakt is lost; tested on one library.
  - Not features, on purpose, each with its why: ratings, watchlist, collection, playback progress; Kitsu un-marks; non-IMDb ids other than Kitsu/MAL; several users per install; a hosted service; a web UI.
- **docs/troubleshooting.md, symptom → cause → fix:** startup config errors, Stremio key rejected, Trakt token revoked or app deleted, lock held, healthcheck failing, guard alerts, unmatched episodes, Kitsu addon or Cinemeta down, an episode that keeps coming back or keeps disappearing, duplicate Trakt plays, one side lost its data (`reset-state`), reading the logs, reporting a bug with secrets redacted.
- **CONTRIBUTING.md:** dev setup and tests (test DB, `-p 1`), what CI runs, style (stdlib plus pgx only, almost no comments and when one is allowed, tests first, one-line commit messages), new migrations as new numbered files, published-text style, and the safety rules every PR keeps:
  - nothing is removed on a first run or after `reset-state`
  - removals over the limit are held, not applied
  - secrets never reach logs, errors or alerts (Go's `*url.Error` prints full URLs)
  - an issue alerts once after its delay, never every cycle
  - the Kitsu pass never removes anything and never fails the IMDb sync
  - a guessed episode is never marked
- **ARCHITECTURE.md:** process model (one worker, advisory lock, cycle per interval), the cycle's steps, a package map, every table and what it holds, the external APIs and their quirks (Stremio datastore and watched bitfield, Cinemeta, Trakt, Kitsu addon), how tests are built (fakes in syncer, real Postgres in store). Links `.claude/plans/` as the dated design history.
- **SECURITY.md:** what's sensitive (Stremio key is full account access, Trakt tokens in the database, Telegram token), how to report privately (GitHub private vulnerability reporting), what's in scope.
- **.github:** issue forms for bugs (commit or image, what happened, expected, log lines with secrets redacted), feature requests (asks the reader to check the not-features list first) and questions; blank issues off, with a link to troubleshooting; a short PR template with the safety-rule checklist.

## Non-goals

- Code changes. Gaps found while writing go to a list in chat for the owner.
- Teaching Docker installs, picking a host, screenshots.
- Docs site, wiki, translations, changelog or release process.
- Rewriting `.claude/plans/`.

## Anti-goals

- Personal or infra details: titles from the owner's library, hosts, the infra repo, the owner's own players or streaming services.
- Claims about Trakt, Stremio or Kitsu behaviour that aren't checked against the code, its tests, or a cited source.
- One fact in several places. Each fact has one home; other pages link to it.
- Em-dashes, AI-sounding prose, "tick" for marking watched.

## Constraints

- Published text: plain, short, bullets over prose, "mark watched" / "un-mark".
- Every behaviour claim matches the code at the commit the docs land on.
- External-service facts (Trakt app limits, Stremio key lifetime, Trakt imports) are checked against the service's own docs or behaviour; if they can't be, say so or leave them out.
- The CI deploy job stays undocumented beyond "skips when its secrets aren't set"; it's the owner's.

## Approaches

- A. One long README (~700+ lines). Easy to find things, but users and contributors scroll through each other's material, and it's long on a phone.
- B. README front door plus `docs/` and root contributor files. Each reader lands on their own page, and docs change in the same PR as the code. **Picked by the owner.**
- C. GitHub wiki or a docs site. Searchable, but a wiki sits outside PRs and drifts; a site adds build tooling. Not worth it at this size.

## Decided

- Audience: Docker self-hosters. (owner)
- Issues and PRs welcome. (owner)
- Not-features are "not planned", not closed. Anything new, these included, starts with an issue to agree the approach before code. (owner)
- "How do I" questions use a question issue form; no Discussions. (owner)
- Layout B. (owner)
- Docs only; code gaps listed for later. (my call)
- `docs/configuration.md` as a fourth page. (my call)
- README carries an "early, tested on one library" status line. (my call)
- Scrobblers named only as generic examples. (my call)
- SECURITY.md uses GitHub private vulnerability reporting. It's off today; turning it on is a repo setting the owner approves before the docs merge. (my call)
- Not-features: a why only where the code or design records one (Kitsu un-marks: a stale mark would undo a deliberate un-mark; other non-IMDb ids: no mapping source wired in; hosted service: it would hold people's Stremio keys, which are full account access). The rest say "out of scope: built for watched history". (my call)
- External facts the owner's own setup confirmed (Trakt app redirect URI, no secret on newer apps, the localStorage key path, Stremio's Integrations menu) stay, marked "as of December 2026". Trakt's connected-app limit and the Stremio key's lifetime are checked against a public source; otherwise hedged or dropped. (my call)
- First cycle: no timing numbers. Say it fetches every show's episode list, so it takes longer on a big library, and `docker compose ps` can read unhealthy until it finishes (heartbeat appears after the first completed cycle, `start_period` 5m). (my call)
- Examples use placeholder ids (`tt1234567`, `kitsu:1234`) and no real titles. Linking `.claude/plans/` is fine. (my call)

## Left to the builder

- Wording, section order within a page, and which troubleshooting entries make the cut beyond the list above.
- The home for the issue-kind list and the ignore commands, fixing `.env.example`'s README pointers, how to tell which version is running (`git rev-parse` in the clone), and update advice (no releases or tags yet).

## Done when

- [ ] A fresh reader (a subagent with no context) follows README and setup.md literally and finds no step that needs outside knowledge; the owner skims setup.md before merge.
- [x] Every env var, command and alert kind has one reference home; other pages link to it.
- [x] Every behaviour claim traces to code or tests; external claims are checked.
- [x] No personal or infra details, no em-dashes, no "tick".
- [x] All relative links resolve.
