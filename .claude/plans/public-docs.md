# Public Docs Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Turn the single README into a front door plus user docs, contributor docs, a security policy and issue/PR templates, so a Docker self-hoster can set up and fix things alone and a contributor can change code without breaking the safety rules.

**Architecture:** README stays short and links out. `docs/` holds the user pages, the root holds the contributor files, `.github/` holds the forms. Each fact has exactly one home; other pages link to it. Content comes from today's README, the code at HEAD, and the design records in `.claude/plans/`.

**Tech Stack:** Markdown, GitHub issue forms (YAML). No code changes.

**Spec:** `.claude/plans/public-docs-design.md`

## Global Constraints

- Docs only. No change under `cmd/`, `internal/`, `Dockerfile`, `compose.yaml`, CI. A code gap you notice goes in your report, not in a fix.
- Readers run Docker and a terminal already. Never explain installing Docker or picking a host.
- Text: plain and short, bullets over prose, at most one line of "why" per rule. Say "mark watched" / "un-mark", never "tick" (quoting a log key like `ticked=` in code formatting is fine). No em-dashes. No filler or AI-sounding words (seamless, robust, leverage, effortless, delve).
- Every behaviour claim matches the code at HEAD. Your report lists each claim's source (`file:function`); the docs don't cite code.
- External facts the owner's own setup confirmed stay, marked "as of December 2026": the Trakt app redirect URI `http://localhost`, newer Trakt apps get no client secret, the Stremio key path `JSON.parse(localStorage.profile).auth.key`, Stremio's Settings > Integrations > Trakt. Any other claim about Trakt, Stremio or the Kitsu addon links its public source, or is hedged ("may"), or is left out.
- Examples use placeholder ids only: `tt1234567`, `tt1234567:1:5`, `kitsu:1234`. No real titles.
- No personal or infra details: no owner names, hosts, infra repo, or the owner's own players or streaming services. The CI deploy job is described only as "skips when its secrets aren't set".
- "Not planned" items: wording is "not planned"; anything new, these included, starts with an issue to agree the approach before code.
- One home per fact:

| Fact | Home |
|---|---|
| env vars, commands, flags | `docs/configuration.md` |
| sync rules, Kitsu rules, alert kinds and timing, ignore keys, caveats, not planned | `docs/how-it-works.md` |
| per-service setup, Telegram and healthcheck setup, existing history, first sync, updating, moving, more than one account | `docs/setup.md` |
| symptom, cause, fix | `docs/troubleshooting.md` |
| code map, tables, external API quirks, test layout | `ARCHITECTURE.md` |
| dev setup, checks, style, safety rules for PRs, issue-first policy | `CONTRIBUTING.md` |
| sensitive data, private reporting | `SECURITY.md` |

- **Doc check.** Task 1 saves this script once as `.superpowers/sdd/public-docs/doccheck.py` (git-ignored). The controller puts a git-ignored `private-terms.txt` next to it; never commit or quote that file. Every task runs `python3 -I .superpowers/sdd/public-docs/doccheck.py` from the repo root. Expected: no output, exit 0.

```python
import pathlib, re, sys
root = pathlib.Path(".")
files = [root / f for f in ("README.md", "CONTRIBUTING.md", "ARCHITECTURE.md", "SECURITY.md", ".env.example", ".github/PULL_REQUEST_TEMPLATE.md")]
files += sorted(root.glob("docs/*.md")) + sorted(root.glob(".github/ISSUE_TEMPLATE/*.yml"))
terms_file = pathlib.Path(__file__).with_name("private-terms.txt")
terms = [t.strip().lower() for t in terms_file.read_text().splitlines() if t.strip()] if terms_file.exists() else []
bad = 0

def report(msg):
    global bad
    print(msg)
    bad = 1

def anchors(p):
    out, seen, fence = set(), {}, False
    for line in p.read_text().splitlines():
        if line.startswith("```"):
            fence = not fence
            continue
        m = None if fence else re.match(r"#{1,6} (.*)", line)
        if m:
            s = re.sub(r"[^\w\- ]", "", m.group(1).strip().lower()).replace(" ", "-")
            n = seen.get(s, 0)
            seen[s] = n + 1
            out.add(s if n == 0 else f"{s}-{n}")
    return out

for p in files:
    if not p.exists():
        continue
    text = p.read_text()
    for i, line in enumerate(text.splitlines(), 1):
        if "\u2014" in line:
            report(f"{p}:{i}: em-dash")
        if re.search(r"\btick(s|ed|ing)?\b", re.sub(r"`[^`]*`", "", line), re.I):
            report(f"{p}:{i}: 'tick'")
        for tt in re.findall(r"\btt\d{7,8}\b", line):
            if tt != "tt1234567":
                report(f"{p}:{i}: real IMDb id {tt}")
        for t in terms:
            if t in line.lower():
                report(f"{p}:{i}: private term")
    if p.suffix != ".md":
        continue
    for target in re.findall(r"\]\(([^)\s]+)\)", text):
        if re.match(r"[a-z]+:", target):
            continue
        path, _, frag = target.partition("#")
        dest = (p.parent / path) if path else p
        if not dest.exists():
            report(f"{p}: broken link {target}")
        elif frag and dest.suffix == ".md" and frag not in anchors(dest):
            report(f"{p}: missing anchor {target}")
sys.exit(bad)
```

## Review Focus

- A reader who skips disconnecting Stremio's own Trakt integration gets duplicate plays and odd episode numbers: setup makes it a step before the first run, and troubleshooting has the symptom. Pinned in Task 3 Step 2 and Task 4 Step 2.
- A first dry run with a long `would apply` list, a delete-guard or Kitsu-guard trip, or many unmatched titles: setup's first-sync section says what's normal and when to stop. Pinned in Task 3 Step 2.
- A Stremio key that stops working (for example after logging out of that web session): troubleshooting entry with the fix. Pinned in Task 4 Step 2.
- A reader with rewatch history on Trakt who un-marks an episode in Stremio loses every play of it: a caveat in how-it-works, linked from setup's first-sync section. Pinned in Task 2 Step 2 and Task 3 Step 2.
- A household with two Stremio or Trakt accounts: one account pair per install, and how to run a second install. Pinned in Task 2 Step 2 and Task 3 Step 2.

---

### Task 1: Configuration reference

**Files:**
- Create: `docs/configuration.md`, `.superpowers/sdd/public-docs/doccheck.py` (git-ignored, from Global Constraints)
- Modify: `README.md` (remove "Configuration" and "Commands" sections)

**Interfaces:**
- Produces: `docs/configuration.md#environment-variables`, `docs/configuration.md#commands`

- [x] **Step 1: Save the doc check** script from Global Constraints. Run it. Expected: no output, exit 0.
- [x] **Step 2: Read sources:** README "Configuration" and "Commands", `internal/config/config.go`, `cmd/worker/main.go` (usage text and command switch), `cmd/worker/ignore.go`, `compose.yaml`, `.env.example`.
- [x] **Step 3: Write `docs/configuration.md`.** `## Environment variables`: today's table, every variable `Load` reads plus `DATABASE_URL`, with default, limits and meaning; mark which are required. `## Commands`: the usage block as printed by the binary, then one bullet per command and flag (`--dry-run`, `--allow-deletes`, `--allow-adds`), the one-sync-at-a-time lock, and the `healthcheck` note (only works via `docker compose exec`).
- [x] **Step 4: Edit README.** Delete both sections; leave one line linking to the new page.
- [x] **Step 5: Check.** Run the doc check. Expected: no output. Then `grep -c '^| `' docs/configuration.md`. Expected: `17` (one row per variable).
- [x] **Step 6: Commit** `git add docs/configuration.md README.md && git commit -m "docs: configuration reference"`

### Task 2: How it works

**Files:**
- Create: `docs/how-it-works.md`
- Modify: `README.md` (remove "How it decides", "Kitsu and MAL entries", "Alerts and ignoring" except Telegram setup, "Limitations")

**Interfaces:**
- Consumes: `docs/configuration.md#environment-variables`, `#commands`
- Produces: `docs/how-it-works.md#a-sync-cycle`, `#sync-rules`, `#kitsu-and-mal-entries`, `#alerts`, `#ignoring-issues`, `#caveats`, `#not-planned`

- [x] **Step 1: Read sources:** README sections above, `.claude/plans/trakt-stremio-sync.md`, `.claude/plans/kitsu-sync-design.md`, `internal/syncer/run.go` (`Cycle`, `compute`, `hold`, `watched`), `internal/syncer/diff.go` (`Diff`, `Guard`, `DetectStale`), `internal/syncer/kitsu.go`, `internal/syncer/kitsudiff.go`, `internal/alert/alert.go`.
- [x] **Step 2: Write `docs/how-it-works.md`.**
  - `## A sync cycle`: read both sides, compare each with the last agreed state, apply, save, alert, then the Kitsu pass; interval and lock.
  - `## Sync rules`: one bullet per rule, each with a one-line why: union first (and after `reset-state`), un-marks mirror, watched wins, outdated copies and the un-mark shapes, delete guard, hidden entries for Trakt-only titles, episode matching order.
  - `## Kitsu and MAL entries`: today's bullets, each with its why.
  - `## Alerts`: every issue kind (today's list), delay and repeat timing, guards skip the delay, message limits.
  - `## Ignoring issues`: key forms, whole show ids, guards can't be ignored, `reset-state` keeps the list. Link `configuration.md#commands` for syntax.
  - `## Caveats`: un-marking in Stremio removes every Trakt play of it, rewatches included; one Stremio and one Trakt account per install (link `setup.md#more-than-one-account`); up to one sync interval of delay; Stremio's live "watching now" on Trakt is lost; specials and split episodes with no counterpart; the series-level watched button isn't an episode mark.
  - `## Not planned`: ratings, watchlist, collection, playback progress; Kitsu un-marks (why: a stale mark would undo a deliberate un-mark); non-IMDb ids other than Kitsu/MAL (why: no mapping source wired in); several users per install; a hosted service (why: it would hold people's Stremio keys, which are full account access); a web UI. Items without a recorded why say "out of scope: built for watched history". End with: anything new starts with an issue (link `../CONTRIBUTING.md#before-you-start`).
- [x] **Step 3: Edit README.** Delete the moved sections; keep the Telegram steps for now (Task 3 moves them).
- [x] **Step 4: Check.** Run the doc check. Expected: only `missing anchor`/`broken link` lines for `setup.md` and `CONTRIBUTING.md`, which later tasks create; nothing else.
- [x] **Step 5: Commit** `git add docs/how-it-works.md README.md && git commit -m "docs: how it works"`

### Task 3: Setup guide

**Files:**
- Create: `docs/setup.md`
- Modify: `README.md` (remove "Before you start" detail and the Telegram steps)

**Interfaces:**
- Consumes: Task 1 and Task 2 anchors
- Produces: `docs/setup.md#trakt`, `#stremio`, `#other-players`, `#kitsu-addon`, `#alerts-and-health-checks`, `#getting-existing-history-in`, `#first-sync`, `#updating-and-moving`, `#more-than-one-account`

- [x] **Step 1: Read sources:** README "Before you start", "Run it", Telegram section; `compose.yaml`; `cmd/worker/main.go` (`auth`, `once`, `run`); `internal/trakt/auth.go`; `internal/syncer/run.go` (`watched`, `readStremio`). Look up Trakt's limit on connected apps for free accounts and when a Stremio auth key stops working; cite or hedge per Global Constraints.
- [x] **Step 2: Write `docs/setup.md`.**
  - `## Trakt`: account, connected-app limit, API app with redirect URI, client id, secret only on older apps.
  - `## Stremio`: getting the auth key, that it's full account access, getting a new one when it stops working; disconnect Stremio's own Trakt integration before the first run, with why (duplicate plays, episode numbering) and what's lost.
  - `## Other players`: players that scrobble to Trakt (Jellyfin, Plex, Kodi, Emby plugins as examples) keep working and feed Stremio through Trakt; one scrobbler per player or plays double.
  - `## Kitsu addon`: only matters for anime added through it; what syncs (link `how-it-works.md#kitsu-and-mal-entries`); `KITSU_SYNC=false` to turn it off.
  - `## Alerts and health checks`: the Telegram steps from README, and a healthcheck ping URL.
  - `## Getting existing history in`: Trakt is the hub; anything in Trakt history reaches Stremio; Stremio episode marks and movie watched state reach Trakt; playback progress and the series-level watched button don't count.
  - `## First sync`: `.env`, `migrate`, `auth` (the localhost page that fails to load is expected), `once --dry-run` and how to read `would apply`, `cycle done` and the unmatched list; what's normal on a first run (union only, a long list); when to stop (delete or Kitsu guard, a title mapped to the wrong show); the un-mark caveat (link `how-it-works.md#caveats`); `up -d worker`; the first cycle fetches every show's episode list, so it's slower on a big library and `docker compose ps` can read unhealthy until it finishes.
  - `## Updating and moving`: `git pull && docker compose up -d --build worker`; which version is running (`git rev-parse --short HEAD`); no releases yet, so read `git log` before updating; moving to another machine (copy `.env`, the database volume optional); losing the database only loses sync state (re-run `auth`, the ignore list is gone, the next cycle unions).
  - `## More than one account`: one install per Stremio and Trakt account pair; a second install in its own folder with its own `.env`, run as `docker compose -p <name> ...` so it gets its own database. Check `-p` overrides the compose file's `name:` in Docker's docs and cite it.
- [x] **Step 3: Edit README.** Remove "Before you start" detail and the Telegram steps; README keeps its intro and the "Run it" commands until Task 5.
- [x] **Step 4: Check.** Run the doc check. Expected: only lines for `troubleshooting.md` and `CONTRIBUTING.md`, if linked; nothing else.
- [x] **Step 5: Commit** `git add docs/setup.md README.md && git commit -m "docs: setup guide"`

### Task 4: Troubleshooting

**Files:**
- Create: `docs/troubleshooting.md`

**Interfaces:**
- Consumes: Tasks 1-3 anchors
- Produces: `docs/troubleshooting.md#reporting-a-bug`

- [x] **Step 1: Read sources:** `internal/config/config.go` (error texts), `internal/store/store.go` (`ErrLocked`), `cmd/worker/main.go`, `internal/stremio/client.go`, `internal/trakt/auth.go` and `client.go` (refresh, 401, 429), `internal/syncer/run.go` and `kitsu.go` (warning texts), `internal/alert/notify.go`.
- [x] **Step 2: Write `docs/troubleshooting.md`.** `## Reading the logs` (`docker compose logs -f worker`, the `cycle done` and `kitsu done` lines, `needs attention` warnings). Then H2 groups `## Startup and config`, `## Accounts`, `## Sync results`, each entry as **symptom** / cause / fix, quoting the real log or error text from the code. At least: missing env, Telegram both-or-neither, non-hex Postgres password, Stremio key rejected, Trakt token revoked or app deleted (run `auth` again), "another sync is running", healthcheck unhealthy, delete guard, Kitsu add guard, unmatched episodes, Kitsu addon or Cinemeta down, an episode that keeps coming back or disappearing (outdated device copy, two scrobblers), duplicate Trakt plays (Stremio's integration still connected), one side lost its data (`reset-state`). `## Reporting a bug`: what to include, how to redact (`STREMIO_AUTH_KEY`, tokens, `HEALTHCHECK_URL`, chat id), link the bug form.
- [x] **Step 3: Check.** Run the doc check. Expected: only `CONTRIBUTING.md` lines, if linked.
- [x] **Step 4: Commit** `git add docs/troubleshooting.md && git commit -m "docs: troubleshooting"`

### Task 5: README front door

**Files:**
- Modify: `README.md`, `.env.example`

**Interfaces:**
- Consumes: every `docs/` anchor above; links `CONTRIBUTING.md`, `ARCHITECTURE.md`, `SECURITY.md` (Tasks 6-7 create them)

- [x] **Step 1: Rewrite `README.md`.** Keep the intro (what it does, Kitsu in one line, unofficial). Add a status line: early, run on one library so far, so start with a dry run. "Who it's for": Stremio and Trakt users who self-host with Docker. A quick start: prerequisites in one line each with links into `setup.md`, then the four commands from today's "Run it". A "Docs" list linking every user page with one line each, then "Contributing" linking `CONTRIBUTING.md`, `ARCHITECTURE.md`, `SECURITY.md`. License line.
- [x] **Step 2: Fix `.env.example`.** Comments that say "see README" point to `docs/setup.md` or `docs/configuration.md`.
- [x] **Step 3: Check.** Run the doc check. Expected: only broken links to the three root files Tasks 6-7 create. `wc -l README.md` under 80.
- [x] **Step 4: Commit** `git add README.md .env.example && git commit -m "docs: readme front door"`

### Task 6: Contributor docs

**Files:**
- Create: `CONTRIBUTING.md`, `ARCHITECTURE.md`

**Interfaces:**
- Produces: `CONTRIBUTING.md#before-you-start`, `#safety-rules`; `ARCHITECTURE.md#database`

- [x] **Step 1: Read sources:** all of `internal/` and `cmd/` at the level of package docs, exported names and the functions listed in Task 2 Step 1; `internal/store/migrations/*.sql`; `internal/store/store.go` (`TryLock`, `Reset`); `.github/workflows/build.yml`; today's README "Development".
- [x] **Step 2: Write `CONTRIBUTING.md`.** `## Before you start`: open an issue first for anything new, including items under `docs/how-it-works.md#not-planned`; small fixes can go straight to a PR. `## Dev setup`: Go version from `go.mod`, the throwaway Postgres commands and `-p 1` (from README "Development"). `## Checks`: what CI runs (gofmt, vet, tests); the deploy job skips when its secrets aren't set. `## Style`: stdlib plus pgx only; comments only for code that looks wrong but must stay, or that changed and why; tests first; one-line commit messages; new migration as the next numbered file, never edit an applied one; published text rules from Global Constraints. `## Safety rules`: nothing removed on a first run or after `reset-state`; removals over the limit are held; secrets never reach logs, errors or alerts (Go's `*url.Error` prints full URLs); an issue alerts after its delay, never every cycle; the Kitsu pass never removes anything and never fails the IMDb sync; a guessed episode is never marked. `## Pull requests`: link the template; docs change in the same PR as behaviour.
- [x] **Step 3: Write `ARCHITECTURE.md`.** `## Process`: one worker binary, advisory lock, cycle per `SYNC_INTERVAL`, `once`. `## A cycle in code`: `Runner.Cycle` → `compute` (`readStremio`, `input`, `Diff`, `DetectStale`, `Guard`, `hold`) → `apply` → `save` → issues → `kitsuPass`. `## Packages`: one line per package under `internal/` and `cmd/worker`. `## Database`: one line per table from the migrations and what it holds. `## External services`: Stremio datastore and the watched bitfield, Cinemeta, Trakt (auth refresh, 429 retry, history ids), Kitsu addon (User-Agent, `mal:` 500s); quirks only, link sources where useful. `## Tests`: syncer fakes, store tests on real Postgres, testdata fixtures. Link `.claude/plans/` as the dated design history.
- [x] **Step 4: Check.** Run the doc check. Expected: only `SECURITY.md` lines, if linked.
- [x] **Step 5: Commit** `git add CONTRIBUTING.md ARCHITECTURE.md && git commit -m "docs: contributing and architecture"`

### Task 7: Security policy and GitHub templates

**Files:**
- Create: `SECURITY.md`, `.github/ISSUE_TEMPLATE/bug.yml`, `.github/ISSUE_TEMPLATE/feature.yml`, `.github/ISSUE_TEMPLATE/question.yml`, `.github/ISSUE_TEMPLATE/config.yml`, `.github/PULL_REQUEST_TEMPLATE.md`

- [x] **Step 1: Write `SECURITY.md`.** `## Reporting`: GitHub private vulnerability reporting (Security tab > Report a vulnerability); no public issues for these. `## What's sensitive`: `STREMIO_AUTH_KEY` (full account access), the Trakt tokens in the database, `TELEGRAM_BOT_TOKEN`, `HEALTHCHECK_URL`. `## Scope`: this repo's code; Stremio, Trakt and the Kitsu addon are out of scope.
- [x] **Step 2: Write the issue forms.** `bug.yml`: commit (`git rev-parse --short HEAD`), what happened, what you expected, log lines (render as shell, with a "redact secrets" note linking `docs/troubleshooting.md#reporting-a-bug`), settings changed from defaults (names and values, no secrets). `feature.yml`: the problem, a required checkbox "I checked the not-planned list", the idea. `question.yml`: the question, what you tried, a required checkbox "I read troubleshooting". `config.yml`: `blank_issues_enabled: false`, one contact link to `https://github.com/BlazeMV/trakt-stremio-sync/blob/master/docs/troubleshooting.md`.
- [x] **Step 3: Write `.github/PULL_REQUEST_TEMPLATE.md`:** what and why, linked issue, checklist: CI checks pass, docs updated with behaviour, safety rules kept (link `CONTRIBUTING.md#safety-rules`), no secrets in logs or errors.
- [x] **Step 4: Check.** Run the doc check. Expected: no output. Parse each form with any YAML parser (for example `ruby -ryaml -e 'ARGV.each { |f| YAML.load_file(f) }' .github/ISSUE_TEMPLATE/*.yml`). Expected: no error.
- [x] **Step 5: Commit** `git add SECURITY.md .github && git commit -m "docs: security policy and github templates"`

### Task 8: Fresh-reader pass

**Files:**
- Modify: any page above

- [x] **Step 1: Read as a newcomer.** Read only `README.md` and the pages it links, in link order, without reading code. List every step that needs knowledge the pages don't give, every fact stated twice, and every term used before it's explained.
- [x] **Step 2: Fix each** in its home page (Global Constraints table).
- [x] **Step 3: Check.** Run the doc check. Expected: no output.
- [x] **Step 4: Commit** `git add -A README.md docs CONTRIBUTING.md ARCHITECTURE.md SECURITY.md .github .env.example && git commit -m "docs: fresh-reader fixes"`

### Owner steps (the executor stops before these)

- [ ] Turn on private vulnerability reporting for the repo (or approve the executor doing it with `gh api -X PUT repos/BlazeMV/trakt-stremio-sync/private-vulnerability-reporting`).
- [ ] Skim `docs/setup.md`.
- [ ] Merge and push.

## Done when

- Every row of the one-home table has its page, and no fact appears in two pages.
- The doc check prints nothing on the final tree.
- Each task's report lists the source of every behaviour claim; external claims are owner-confirmed, cited or hedged.
- The fresh-reader pass found no step that needs outside knowledge.
