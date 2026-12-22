# Kitsu sync Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Kitsu and MAL anime entries in Stremio sync watched marks with Trakt both ways (marks only, never un-marks), under the IMDb titles the Kitsu addon maps them to.

**Architecture:** A separate Kitsu pass runs at the end of `syncer.Runner.Cycle`, inside the sync lock, only when the IMDb part succeeded. It reuses the cycle's read of non-IMDb library entries, its Trakt watched read (adjusted by the IMDb part's own writes), its Cinemeta memo and its episode maps. Each entry resolves through the addon's meta (cached 12h in memory), every episode mapping is checked against Cinemeta, and a per-entry state table makes only new marks travel. Pure diff functions are kept apart from the wiring; IMDb code paths only gain a hook, four stashed values, a skip in `readForeign`, the new `watched` rule and a few helpers shared with the pass (see Decisions).

**Tech Stack:** Go 1.26, stdlib + `pgx/v5`, Postgres 18.

**Spec:** `.claude/plans/kitsu-sync-design.md`

## Global Constraints

- Go 1.26, stdlib + `github.com/jackc/pgx/v5` only. No new modules.
- Addon: `GET {KITSU_ADDON_URL}/meta/{type}/{id}.json`, default `https://anime-kitsu.strem.fun`. Every request sends `User-Agent: trakt-stremio-sync/0.1`: Go's default agent gets 403.
- Mapping fields: meta `imdb_id`; per video `imdb_id`, `imdbSeason`, `imdbEpisode`. Season 0 is valid; absent or null means not mapped. `mal:` ids are requested as they are; the addon answers with the matching `kitsu:` meta.
- Mapping check: an episode mapping is used only if Cinemeta lists `{imdb}:{imdbSeason}:{imdbEpisode}` and, when both have a date, the dates are at most 31 days apart.
- Config: `KITSU_SYNC` (default on), `KITSU_ADDON_URL` (default above), `KITSU_ADD_LIMIT` (default 50).
- The pass never removes or un-marks anything on Trakt or in Stremio and never creates Stremio entries. It never fails the cycle: errors inside it are logged as warnings and skip the pass (an addon error skips only the failing entry, see Decisions), and `Cycle` returns the IMDb result.
- IMDb sync behaviour unchanged apart from the design's `watched` rule. With `Runner.Kitsu == nil` every existing test passes with its assertions untouched.
- Secrets (Stremio auth key, Trakt tokens, Telegram token, healthcheck URL) never appear in logs or errors. Kitsu client errors name the id, never the URL.
- User-facing wording says "mark watched in Stremio / on Trakt". Issue lines and log messages exactly as written in this plan.
- Code comments: almost none (only code that looks removable but must stay, or that changed from X to Y), 2 lines max.
- Commits: one per task, single-line brief message, no AI attribution, no Co-Authored-By.
- TDD per task. Syncer tests use fakes, no DB. DB tests need a throwaway Postgres; `$DB` below means this env:
  ```sh
  docker run --rm -d --name tss-test -e POSTGRES_PASSWORD=postgres -p 55432:5432 postgres:18
  TEST_DATABASE_URL=postgres://postgres:postgres@localhost:55432/postgres?sslmode=disable go test -p 1 ./...
  ```

## Decisions

Builder's calls the design left open, and rulings where it was ambiguous.

- **State table** `kitsu_state(id, marks, pending, trakt)`, one row per library entry:
  - `marks`: Kitsu video ids marked in Stremio when last processed (a movie entry: its own id).
  - `pending`: marks not delivered to Trakt yet (no checked mapping, no Trakt episode, rejected by Trakt in the last 7 days, or held by the add cap). They stay eligible until delivered, so a mark that becomes mappable later, or that the cap held, still travels.
  - `trakt`: IMDb keys this entry maps that were watched on Trakt. Mapped keys only, so an episode the addon lists after Trakt already had it is still new for that entry.
  - No row means first sight: that entry unions both ways.
- **New marks.** Stremio side: candidates are marks not in `marks` plus marks still in `pending`. A change that both adds and drops marks (against `marks`) is an outdated copy: its added marks still count, and its dropped marks whose IMDb key is watched on Trakt (the cycle's view) are written back to the entry that cycle, even when the key is in `trakt`. A change that only drops marks is a deliberate un-mark and is never restored. Trakt side: new means a mapped key watched on Trakt that isn't in `trakt`.
- **Trakt view: reuse, no re-read.** The watched shows and movies the IMDb part read, through its episode map, plus the IMDb part's applied adds (minus Trakt rejections), minus its applied removals; in dry run, as they would be applied. Kitsu adds applied this cycle join the view before Stremio marks are computed, so a second entry mapping the same episode is marked in the same cycle.
- **Show maps.** Kitsu-only shows get a show map through the existing `show_map` / `episode_map` path and 24h TTL (store lookup, else `refreshShow`), only for shows the IMDb part didn't load this cycle. A show with a checked Kitsu key missing from the episode map is refreshed once its map is 30 minutes old (`missRefresh`), as `refreshMisses` does for IMDb entries. `loadMappings` behaviour is not changed.
- **Shared helpers (ruling).** Where the pass would otherwise copy IMDb code (show-map freshness check, dropping and re-indexing a refreshed show, building a Trakt history with a time per key), extract a small helper both use. IMDb behaviour stays the same; the existing tests guard it.
- **Cache.** Resolved entries (addon meta plus checked mapping) live in memory on `syncer.Kitsu` for 12h (the addon's own `max-age`). `run` reuses them across cycles; `once` starts empty. An entry is re-fetched early, once per cycle, when its watched field's anchor video isn't in the cached video list (an episode aired since). A series entry about to be written in Stremio is re-fetched first, bypassing the cache, so a write never uses a cached list. Only successful resolutions are cached.
- **Addon failures (ruling).** 404 means the addon can't resolve the entry: today's "only IMDb ids can sync" issue when it's watched. Any other addon or Cinemeta failure for one entry falls back to that entry's cached resolution of any age (one warning lists those ids); with none cached, that entry alone is skipped this cycle (no writes, no state change, stored issues kept) and one warning lists the skipped ids. After the first addon error that isn't an HTTP status (transport or timeout), or is a status of 502 or above, the pass makes no more addon calls that cycle; after the first Cinemeta error it makes no more Cinemeta calls; later entries fall back the same way; the addon client has its own 20s timeout. Reason: an unknown `mal:` id makes the addon answer 500, and skipping the whole pass for it would switch Kitsu sync off for good. Accepted: such an id warns every cycle and never raises an issue; README Limitations says so. Errors from Trakt, Stremio, the store or show mapping skip the whole pass.
- **Resolvable (ruling):** the addon answers 200 with an IMDb id on the meta or on any video.
- **Movies (ruling):** map by the meta's `imdb_id`, no Cinemeta or date check (the check targets placeholder episodes). A Trakt `not_found` is handled like the IMDb part: stored in `trakt_missing`, issue raised, retried after 7 days.
- **Add guard.** Counts distinct IMDb keys. Key `kitsu-guard`, title "Kitsu add guard"; alerts in the cycle it trips like `guard` and can't be ignored. Ruling: it doesn't fail the healthcheck ping, since the design asks for an alert only.
- **Batching.** One `AddHistory` call per cycle for all Kitsu adds (the client batches by 100). One `datastoreGet` re-read and one `Put` (the client batches by 50) for all Kitsu entry writes. One transaction for the state save.
- **Issue keys.** A Kitsu episode issue is keyed `{entry id}:{addon episode number}` (`kitsu:9002:40`, `mal:8001:3`), grouped by entry id; a movie entry's key is its id. Never derive a Kitsu group with `itemOf`: Kitsu video ids aren't IMDb keys.
- **Log wording.** Fixed in Task 4 and Task 5 steps.

## Review Focus

- An episode airs after the entry's bitfield was written: the cached video list lacks the anchor. Expect one forced re-fetch and a correct decode, never a write against the stale list. Test: `TestKitsuCache` (Task 4).
- The same anime is in the library twice (`kitsu:` and `mal:`, or Kitsu plus the IMDb entry): one Trakt play, not two. Tests: `TestKitsuDuplicateEntries`, `TestKitsuSameCycleIMDbAdd` (Task 5).
- A `mal:` entry: the addon answers with a `kitsu:` meta. Its bitfield must be read and written with that meta's video ids, under the `mal:` entry id. Test: `TestKitsuDuplicateEntries` asserts the put's id and anchor (Task 5).
- The addon fails for one entry while the rest resolve: that entry is skipped with its issues kept, the rest sync, a stale cache entry is used when present. Test: `TestKitsuAddonErrorSkipsEntry` (Task 4).
- A write is interrupted (entry changed in Stremio mid-cycle, or the Stremio put fails after the Trakt add): nothing recorded for it, no duplicate Trakt play next cycle. Tests: `TestKitsuChangedDuringCycle`, `TestKitsuPutFailure` (Task 5).

## Files

- Create `internal/kitsu/client.go`, `client_test.go`, `testdata/*.json`: addon client and types.
- Create `internal/store/migrations/004_kitsu_state.sql`; modify `internal/store/store.go`, `store_test.go`.
- Create `internal/syncer/kitsudiff.go`, `kitsudiff_test.go`: mapping check and diffs, pure.
- Create `internal/syncer/kitsu.go`, `kitsu_test.go`: the pass. Modify `internal/syncer/run.go` (hook), `run_test.go` (fakes only).
- Modify `internal/alert/alert.go`, `alert_test.go`: Kitsu guard key.
- Modify `internal/config/config.go`, `config_test.go`, `cmd/worker/main.go`, `ignore.go`, `main_test.go`, `.env.example`, `README.md`.

---

### Task 1: Kitsu addon client

**Files:**
- Create: `internal/kitsu/client.go`, `internal/kitsu/client_test.go`
- Create: `internal/kitsu/testdata/kitsu_9004.json`, `mal_8001.json`, `kitsu_9001.json`, `kitsu_9007.json`, `kitsu_9002.json`

**Interfaces:**
- Consumes: `cinemeta.Meta`, `cinemeta.Video`.
- Produces:
  ```go
  package kitsu
  const DefaultBaseURL = "https://anime-kitsu.strem.fun"
  const Timeout = 20 * time.Second
  type StatusError struct{ Code int } // Error(): "status {code}"
  type Video struct {
      ID, Name                 string
      Season, Episode          int
      Released                 time.Time
      IMDB                     string // video imdb_id, else the meta's
      IMDBSeason, IMDBEpisode  int
      Mapped                   bool   // imdbSeason and imdbEpisode both present
  }
  type Meta struct {
      ID, Type, Name, IMDB string // ID as the addon answered: mal:8001 comes back as kitsu:9006
      Videos               []Video
  }
  type Client struct {
      BaseURL string
      HTTP    *http.Client
  }
  func (c *Client) Meta(ctx context.Context, typ, id string) (m Meta, found bool, err error)
  func (m Meta) Cinemeta() cinemeta.Meta // bitfield view: ID, Type, Name; per video ID, Name, Season, Episode, Released
  ```

- [x] **Step 1: Save fixtures.** Shaped like `curl -s -A trakt-stremio-sync/0.1 https://anime-kitsu.strem.fun/meta/{type}/{id}.json` responses, with placeholder titles and ids, for `series/kitsu:9004` (2 videos), `series/mal:8001` (2 videos), `movie/kitsu:9001`, `series/kitsu:9007`, `series/kitsu:9002` (videos `kitsu:9002:1` and `kitsu:9002:40`). Fields the client doesn't read are trimmed.
- [x] **Step 2: Write failing tests** in `client_test.go`, against an `httptest` server that serves `testdata/` by path and records the request's User-Agent:
  - `TestMetaSeries` (kitsu:9004): found; `ID` `kitsu:9004`, `Type` `series`, `Name` `Example Anime Two Season 2`, `IMDB` `tt9000005`; `Videos[0] == Video{ID: "kitsu:9004:1", Name: "Episode 1", Season: 1, Episode: 1, Released: 2020-01-08T15:30:00Z, IMDB: "tt9000005", IMDBSeason: 2, IMDBEpisode: 1, Mapped: true}`; server saw `User-Agent: trakt-stremio-sync/0.1`.
  - `TestMetaMal` (mal:8001): `ID` `kitsu:9006`, `IMDB` `tt9000008`, `Videos[0].ID` `kitsu:9006:1`, `IMDBSeason` 2.
  - `TestMetaMovie` (kitsu:9001): `Type` `movie`, `Name` `Example Movie`, `IMDB` `tt9000011`.
  - `TestMetaSeasonZeroAndUnmapped`: kitsu:9007 video `kitsu:9007` has `IMDBSeason` 0, `IMDBEpisode` 4, `Mapped` true; kitsu:9002 video `kitsu:9002:40` has `Mapped` false and `IMDB` `tt9000003` (meta fallback).
  - `TestMetaNotFound`: 404 `{"err":"not found"}` gives found false, err nil.
  - `TestMetaErrorsHideURL`: 500 `{"err":"handler error"}` for `mal:99999999` gives an error containing `kitsu mal:99999999` and `status 500` and not the server URL, and `errors.As` finds a `*StatusError` with `Code` 500; a closed server gives an error without the URL that isn't a `*StatusError`.
  - `TestMetaDefaults`: a `Client` with empty `BaseURL` and an `HTTP` whose transport records the request (answering 404) requests `https://anime-kitsu.strem.fun/meta/series/kitsu:1.json`; `(&Client{}).client().Timeout == Timeout`.
  - `TestCinemetaView`: `Meta{ID: "kitsu:1", Type: "series", Videos: [kitsu:1:2, kitsu:1:1]}.Cinemeta()` has `ID` `kitsu:1` and `VideoIDs() == [kitsu:1:1 kitsu:1:2]`.
- [x] **Step 3: Run** `go test ./internal/kitsu/`. Expected: FAIL, package doesn't build.
- [x] **Step 4: Implement** `internal/kitsu/client.go`. Raw video fields `id`, `title`, `released`, `season`, `episode`, `imdb_id`, and `imdbSeason` / `imdbEpisode` as `*int`. `Released` parsed as RFC 3339 (zero if absent). Empty `BaseURL` means `DefaultBaseURL` (`cmp.Or`); nil `HTTP` means `&http.Client{Timeout: Timeout}` (method `client()`). Status 200: decode (a decode error is an error); 404: `found=false`; anything else: error `kitsu {id}: status {code}`, wrapping `*StatusError`. Transport errors are unwrapped from `*url.Error`, then wrapped as `kitsu {id}: %w`.
- [x] **Step 5: Run** `go test ./internal/kitsu/`. Expected: PASS.
- [x] **Step 6: Commit** `git add internal/kitsu && git commit -m "kitsu addon client"`

### Task 2: Kitsu state table

**Files:**
- Create: `internal/store/migrations/004_kitsu_state.sql`
- Modify: `internal/store/store.go` (type, two methods, `Reset`)
- Test: `internal/store/store_test.go`

**Interfaces:**
- Produces:
  ```go
  type KitsuState struct {
      ID                    string
      Marks, Pending, Trakt []string
  }
  func (s *Store) KitsuStates(ctx context.Context) (map[string]KitsuState, error)
  func (s *Store) SaveKitsuStates(ctx context.Context, sts []KitsuState) error
  ```

- [x] **Step 1: Write failing** `TestKitsuStatesRoundTrip`: save `{ID: "kitsu:1", Marks: [kitsu:1:1 kitsu:1:2], Pending: [kitsu:1:2], Trakt: [tt1:1:1]}` and `{ID: "mal:2"}` (nil slices); `KitsuStates` returns both with equal slices (`slices.Equal`, nil equals empty). Saving `kitsu:1` again with `Marks: [kitsu:1:3]` replaces the row. After `Reset`, `KitsuStates` is empty.
- [x] **Step 2: Run** `$DB go test -p 1 ./internal/store/ -run 'TestKitsuStates|TestMigrateIdempotent'`. Expected: FAIL, undefined `KitsuState`.
- [x] **Step 3: Write the migration**
  ```sql
  CREATE TABLE kitsu_state (
      id text PRIMARY KEY,
      marks text[] NOT NULL DEFAULT '{}',
      pending text[] NOT NULL DEFAULT '{}',
      trakt text[] NOT NULL DEFAULT '{}',
      updated_at timestamptz NOT NULL DEFAULT now()
  );
  ```
- [x] **Step 4: Implement.** `KitsuStates` reads all rows; `SaveKitsuStates` upserts each row in one transaction, writing nil slices as `{}` and `updated_at = now()`; `Reset` adds `kitsu_state` to its `TRUNCATE`.
- [x] **Step 5: Run** `$DB go test -p 1 ./internal/store/`. Expected: PASS, including `TestResetKeepsIgnored`.
- [x] **Step 6: Commit** `git add internal/store && git commit -m "kitsu state table"`

### Task 3: Kitsu diff (pure)

**Files:**
- Create: `internal/syncer/kitsudiff.go`, `internal/syncer/kitsudiff_test.go`

**Interfaces:**
- Consumes: `kitsu.Meta`, `kitsu.Video` (Task 1), `store.KitsuState` (Task 2), `cinemeta.Meta`.
- Produces:
  ```go
  const kitsuDateSlack = 31 * 24 * time.Hour
  type KitsuEntry struct {
      ID    string            // library entry id
      Marks []string          // Kitsu video ids marked in Stremio now; a movie entry: its own id
      Map   map[string]string // Kitsu video id (movie: entry id) -> IMDb key, checked mappings only
      Prev  *store.KitsuState // nil: first sight
  }
  type KitsuMark struct{ Entry, Video string }
  type KitsuPush struct {
      Add      map[string][]KitsuMark // IMDb key -> candidate marks asking for it, sorted by Entry
      Unmapped []KitsuMark            // candidate marks with no checked mapping, sorted
      Blocked  []KitsuMark            // candidate marks whose key addable() refused, sorted
  }
  func KitsuMapping(entryID, typ string, m kitsu.Meta, shows map[string]cinemeta.Meta) (map[string]string, bool)
  func KitsuCandidates(e KitsuEntry) []string
  func PlanKitsuPush(es []KitsuEntry, trakt map[string]bool, addable func(key string) bool) KitsuPush
  func KitsuPull(e KitsuEntry, trakt map[string]bool) (mark, seen []string)
  ```

- [x] **Step 1: Write failing tests**
  ```go
  func TestKitsuMapping(t *testing.T) {
      aired := time.Date(2020, 1, 9, 0, 0, 0, 0, time.UTC)
      shows := map[string]cinemeta.Meta{"tt9000005": {ID: "tt9000005", Type: "series", Videos: []cinemeta.Video{
          {ID: "tt9000005:2:1", Season: 2, Episode: 1, Released: aired},
          {ID: "tt9000005:2:2", Season: 2, Episode: 2, Released: aired},
          {ID: "tt9000005:2:3", Season: 2, Episode: 3},
      }}}
      v := func(e int, released time.Time, mapped bool) kitsu.Video {
          return kitsu.Video{ID: fmt.Sprintf("kitsu:9004:%d", e), Season: 1, Episode: e, Released: released,
              IMDB: "tt9000005", IMDBSeason: 2, IMDBEpisode: e, Mapped: mapped}
      }
      m := kitsu.Meta{ID: "kitsu:9004", Type: "series", IMDB: "tt9000005", Videos: []kitsu.Video{
          v(1, aired.AddDate(0, 0, 31), true), // 31 days apart: kept
          v(2, aired.AddDate(0, 0, 32), true), // 32 days: dropped
          v(3, aired, true),                   // Cinemeta has no date: kept
          v(4, aired, true),                   // not in Cinemeta (placeholder): dropped
          v(5, aired, false),                  // no imdbSeason/imdbEpisode: dropped
      }}
      got, ok := KitsuMapping("kitsu:9004", "series", m, shows)
      // ok; got == {"kitsu:9004:1": "tt9000005:2:1", "kitsu:9004:3": "tt9000005:2:3"}
      // mal entry, same meta: keys are still the meta's video ids
      // movie: KitsuMapping("kitsu:9001", "movie", kitsu.Meta{ID: "kitsu:9001", Type: "movie", IMDB: "tt9000011"}, nil) == {"kitsu:9001": "tt9000011"}, true
      // movie via mal: KitsuMapping("mal:1", "movie", kitsu.Meta{ID: "kitsu:9", IMDB: "tt1"}, nil) == {"mal:1": "tt1"}, true
      // no imdb anywhere (movie IMDB "", or series with no IMDB on meta or videos): nil, false
  }

  func TestKitsuCandidates(t *testing.T) {
      prev := &store.KitsuState{ID: "kitsu:1", Marks: []string{"k:1", "k:2", "k:3"}, Pending: []string{"k:2"}}
      for name, tc := range map[string]struct {
          prev        *store.KitsuState
          marks, want []string
      }{
          "first sight":        {nil, []string{"k:1", "k:2"}, []string{"k:1", "k:2"}},
          "nothing new":        {prev, []string{"k:1", "k:2", "k:3"}, []string{"k:2"}},
          "new mark":           {prev, []string{"k:1", "k:2", "k:3", "k:4"}, []string{"k:2", "k:4"}},
          "outdated copy":      {prev, []string{"k:1", "k:2", "k:5"}, []string{"k:2", "k:5"}},
          "only adds back":     {&store.KitsuState{ID: "kitsu:1", Marks: []string{"k:1"}}, []string{"k:1", "k:3"}, []string{"k:3"}},
          "pending un-marked":  {prev, []string{"k:1", "k:3"}, nil},
      } { /* slices.Equal(KitsuCandidates(KitsuEntry{ID: "kitsu:1", Marks: tc.marks, Prev: tc.prev}), tc.want) */ }
  }

  func TestPlanKitsuPush(t *testing.T) {
      es := []KitsuEntry{
          {ID: "kitsu:1", Marks: []string{"k:1", "k:2", "k:3", "k:4"}, Map: map[string]string{"k:1": "tt1:1:1", "k:2": "tt1:1:2", "k:3": "tt1:1:3"}},
          {ID: "mal:9", Marks: []string{"k:3"}, Map: map[string]string{"k:3": "tt1:1:3"}},
      }
      p := PlanKitsuPush(es, map[string]bool{"tt1:1:1": true}, func(k string) bool { return k != "tt1:1:2" })
      // p.Add == {"tt1:1:3": [{kitsu:1 k:3} {mal:9 k:3}]}  (one key, two marks: one Trakt play)
      // p.Blocked == [{kitsu:1 k:2}]; p.Unmapped == [{kitsu:1 k:4}]; k:1 is on Trakt: in no list
  }

  func TestKitsuPull(t *testing.T) {
      e := KitsuEntry{ID: "kitsu:1", Marks: []string{"k:1"},
          Map:  map[string]string{"k:1": "tt1:1:1", "k:2": "tt1:1:2", "k:3": "tt1:1:3", "k:4": "tt1:1:4"},
          Prev: &store.KitsuState{ID: "kitsu:1", Trakt: []string{"tt1:1:1", "tt1:1:2"}}}
      trakt := map[string]bool{"tt1:1:1": true, "tt1:1:2": true, "tt1:1:3": true, "tt9:1:1": true}
      // KitsuPull(e, trakt): mark == [k:3] (k:2 was on Trakt before: un-marked in Stremio on purpose), seen == [tt1:1:1 tt1:1:2 tt1:1:3]
      // e.Prev = nil: mark == [k:2 k:3]
  }
  ```
- [x] **Step 2: Run** `go test ./internal/syncer/ -run 'TestKitsu(Mapping|Candidates|Pull)|TestPlanKitsuPush'`. Expected: FAIL, undefined.
- [x] **Step 3: Implement** in `kitsudiff.go`:
  - `KitsuMapping`: movie: `{entryID: m.IMDB}`, false if `m.IMDB == ""`. Series: false if no IMDb id on the meta or any video; otherwise for each `Mapped` video with an `IMDB`, key `fmt.Sprintf("%s:%d:%d", v.IMDB, v.IMDBSeason, v.IMDBEpisode)` is kept when `shows[v.IMDB]` has a video with that id and (either date zero or `|diff| <= kitsuDateSlack`).
  - `KitsuCandidates`: `Prev == nil`: all marks. Else adds = marks not in `Prev.Marks`, drops = `Prev.Marks` not in marks; result = marks in `Prev.Pending`, plus adds unless drops is non-empty. Sorted.
  - `PlanKitsuPush`: per entry, per candidate: not in `Map`: `Unmapped`; key on Trakt: delivered; `!addable(key)`: `Blocked`; else append to `Add[key]`.
  - `KitsuPull`: `mark` = mapped videos not in `Marks` whose key is in `trakt` and not in `Prev.Trakt` (nil `Prev`: no exclusion), sorted; `seen` = distinct mapped keys in `trakt`, sorted.
- [x] **Step 4: Run** the Step 2 command. Expected: PASS.
- [x] **Step 5: Commit** `git add internal/syncer/kitsudiff*.go && git commit -m "kitsu diff"`

### Task 4: Kitsu pass, read and plan

**Files:**
- Create: `internal/syncer/kitsu.go`, `internal/syncer/kitsu_test.go`
- Modify: `internal/syncer/run.go`: `Runner.Kitsu`, `Report.Kitsu`, `Store` interface, `cycle` fields, hook, stashes, `readForeign` skip, `watched`, helpers shared with the pass (Decisions).
- Modify: `internal/syncer/run_test.go`, fakes only: `memStore` gains `kitsu map[string]store.KitsuState`, `kitsuErr error` and the two methods (`SaveKitsuStates` counts in `writes`); `world` gains `ka *fakeKitsu` and `ks *Kitsu`, and `cycle` passes `Kitsu: w.ks`. No existing assertion changes: `TestCycleIssuesForeignItems`, `TestCycleForeignReadFailureKeepsSyncing` and `TestCycleIssuesSurviveMissRefresh` run with the pass off, where `readForeign` keeps today's behaviour, and no existing test has a series flagged by a play count alone.

**Interfaces:**
- Consumes: `kitsu.Meta` (Task 1), `store.KitsuState` (Task 2), `KitsuMapping`, `KitsuCandidates`, `PlanKitsuPush`, `KitsuPull`, `KitsuEntry`, `KitsuPush`, `KitsuMark` (Task 3).
- Produces:
  ```go
  type KitsuAPI interface {
      Meta(ctx context.Context, typ, id string) (kitsu.Meta, bool, error)
  }
  type Kitsu struct {
      Addon    KitsuAPI
      AddLimit int
      cache    map[string]kitsuResolved // type+"/"+id; meta, meta.Cinemeta(), checked map, fetched at
  }
  type KitsuReport struct {
      Entries, Marked, Added, Unmatched int
      Held, Failed                      bool
  }
  // Runner gains `Kitsu *Kitsu` (nil: pass off); Report gains `Kitsu KitsuReport`.
  // Store interface gains:
  //   KitsuStates(ctx context.Context) (map[string]store.KitsuState, error)
  //   SaveKitsuStates(ctx context.Context, sts []store.KitsuState) error
  const kitsuTTL = 12 * time.Hour
  func isKitsuID(id string) bool // "kitsu:" or "mal:" prefix
  func (c *cycle) kitsuPass(ctx context.Context, a Actions)
  ```

- [x] **Step 1: Write test fakes and helpers** in `kitsu_test.go`:
  - `fakeKitsu{metas map[string]kitsu.Meta; errs map[string]error; calls map[string]int}`, keyed by library id: counts calls, returns `errs[id]` first, absent id gives found false.
  - `(w *world) enableKitsu(limit int)`: sets `w.ka` and `w.ks = &Kitsu{Addon: w.ka, AddLimit: limit}`.
  - `(w *world) kitsuShow(id, metaID, name, imdb string, s, n int)`: serves meta `metaID` for library id `id`, videos `{metaID}:{e}` for e in 1..n (Season 1, Episode e), each mapped to `imdb` season `s` episode `e`, `Mapped: true`.
  - `(w *world) kitsuMovie(id, name, imdb string)`: serves `Meta{ID: id, Type: "movie", Name: name, IMDB: imdb, Videos: [{ID: id}]}`.
  - `(w *world) kitsuEntry(id string, mtime time.Time, eps ...int) stremio.Item`: series entry named after the served meta, bitfield over `meta.Cinemeta().VideoIDs()` with those episode numbers marked.
  - `const animeTwo = "tt9000005"`; the usual animeTwo setup is `w.addShow(animeTwo, "Example Anime Two", 2, 6, 0)` plus `w.kitsuShow("kitsu:9004", "kitsu:9004", "Example Anime Two Season 2", animeTwo, 2, 6)`.
- [x] **Step 2: Write failing tests**
  - `TestKitsuIssues` (`enableKitsu(50)`; animeTwo; the served meta also gets video `kitsu:9004:7` (Episode 7, not mapped) and video `kitsu:9004:8` (Episode 8, mapped to `animeTwo` S0E1), and Cinemeta `animeTwo` gets video `tt9000005:0:1` with no Trakt episode; entry `kitsu:9004` marks 1, 7, 8; `kitsu:1` "Example Anime Eight" not served, `kitsuItem(..., 1)`; `kitsu:2` "Example Anime Nine" not served, series with `State.TimesWatched: 3` and no watched field; `tmdb:5` "Some Film" movie with `TimesWatched: 1`). `rep.Issues` is exactly:
    ```go
    {Key: "kitsu:1", Group: "kitsu:1", Title: "Example Anime Eight", Line: "Example Anime Eight (kitsu:1): watched in Stremio, only IMDb ids can sync"},
    {Key: "kitsu:9004:7", Group: "kitsu:9004", Title: "Example Anime Two Season 2", Line: "Example Anime Two Season 2 E7: watched in Stremio, no matching IMDb episode"},
    {Key: "kitsu:9004:8", Group: "kitsu:9004", Title: "Example Anime Two Season 2", Line: "Example Anime Two Season 2 E8: watched in Stremio, no matching Trakt episode"},
    {Key: "tmdb:5", Group: "tmdb:5", Title: "Some Film", Line: "Some Film (tmdb:5): watched in Stremio, only IMDb ids can sync"},
    ```
    and `rep.Kitsu.Unmatched == 2`.
  - `TestCycleSeriesPlayCountIsNotWatched` (pass off): `kitsu:2` series with `TimesWatched: 3`, no watched field: no issues.
  - `TestKitsuPlanDryRun` (animeTwo; Trakt plays on animeTwo episodes 2 and 4; entry `kitsu:9004` marks 1, 2, 3 with `Removed: true`; Kitsu-only show `w.addShow("tt9000010", "Example Anime Four", 1, 2, 0)` + `kitsuShow("kitsu:9005", "kitsu:9005", "Example Anime Four Alt", "tt9000010", 1, 2)`, entry marks 1; `w.logs` set; `Opts{DryRun: true}`). Logs contain `msg="kitsu would apply" title="Example Anime Two Season 2" id=kitsu:9004 add_trakt=tt9000005:2:1,tt9000005:2:3 mark=4` and `msg="kitsu would apply" title="Example Anime Four Alt" id=kitsu:9005 add_trakt=tt9000010:1:1`. No puts, no Trakt adds, `w.db.writes == 0`, `w.tr.epCalls == 2` (animeTwo by the IMDb part, the Kitsu-only show by the pass), `rep.Kitsu == KitsuReport{Entries: 2, Added: 3, Marked: 1}`.
  - `TestKitsuCache` (`w.addShow("tt1000003", "Airing Anime", 1, 6, 0)`, `kitsuShow("kitsu:5", "kitsu:5", "Airing Anime", "tt1000003", 1, 6)`, entry marks 1; every cycle `Opts{DryRun: true}` so the show map isn't stored and re-maps each cycle). Cycle at t0: `w.ka.calls["kitsu:5"] == 1`; t0+10m: still 1; t0+13h: 2. Then `w.addEpisode("tt1000003", 7)`, the served meta gains video 7 mapped to S1E7, entry re-marked 1, 7 (anchor `kitsu:5:7`) with a new mtime; cycle at t0+13h10m: calls 3, `rep.Issues` empty.
  - `TestKitsuAddonErrorSkipsEntry` (`w.exampleShowOne()`, Trakt play on episode 1, showOne entry unmarked; animeTwo entry marks 1; `mal:99` "Lost Anime" via `kitsuItem(..., 1)` with `w.ka.errs["mal:99"] = fmt.Errorf("kitsu mal:99: %w", &kitsu.StatusError{Code: 500})`; stored issue `w.db.issues["mal:99:3"] = {Key: "mal:99:3", Group: "mal:99", Line: "Lost Anime E3: watched in Stremio, no matching IMDb episode", FirstSeen: t0-20h}`; logs set). The showOne put happens; `rep.Issues` contains `{Key: "mal:99:3", Group: "mal:99", Title: "Lost Anime", Line: <same>}` and no `mal:99` "only IMDb ids" issue; logs contain `level=WARN msg="kitsu addon unavailable for some entries, skipping them this cycle" ids=mal:99` and `msg="kitsu applying" title="Example Anime Two Season 2"`; `rep.Kitsu.Failed` false, `Entries` 1. Then t0+13h, `w.ka.errs["kitsu:9004"] = errors.New("boom")` (not a status error), logs reset: the skip warning still says `ids=mal:99` only; logs contain `level=WARN msg="kitsu entries not refreshed this cycle, using cached data" ids=kitsu:9004`; `w.ka.calls["mal:99"] == 1` (no addon call after the transport error); `rep.Kitsu.Entries == 1` (stale cache used).
  - `TestKitsuMissRefresh` (not dry run; `w.addShow("tt1000004", "Weekly Anime", 1, 2, 0)`, `kitsuShow("kitsu:6", "kitsu:6", "Weekly Anime", "tt1000004", 1, 2)`, entry marks 1). Cycle at t0. Then `w.addEpisode("tt1000004", 3)`, the served meta gains video 3 mapped to S1E3, entry re-marked 1, 3 with a new mtime. Cycle at t0+10m: `w.tr.epCalls` unchanged, `rep.Issues` contains `{Key: "kitsu:6:3", Group: "kitsu:6", Title: "Weekly Anime", Line: "Weekly Anime E3: watched in Stremio, no matching Trakt episode"}`. Cycle at t0+40m: `w.tr.epCalls` up by 1, `rep.Issues` empty.
  - `TestKitsuPassErrorKeepsIssues` (showOne with a Trakt play; animeTwo entry; `w.db.kitsuErr = errors.New("db gone")`; stored issue `kitsu:9004:7` group `kitsu:9004`). `Cycle` returns nil; the showOne put happens; `rep.Kitsu.Failed`; `rep.Issues` holds the stored `kitsu:9004:7` issue (Title "Example Anime Two Season 2") and the `kitsu-pass` issue; logs contain `level=WARN msg="kitsu pass skipped this cycle" err="db gone"`.
- [x] **Step 3: Run** `go test ./internal/syncer/ -run 'TestKitsu|TestCycleSeriesPlayCount'`. Expected: FAIL, undefined `Kitsu`.
- [x] **Step 4: Add the hook in `run.go`**
  - `Cycle`:
    ```go
    a, edits, err := c.compute(ctx)
    if err == nil && !o.DryRun {
        err = c.apply(ctx, a, edits)
    }
    if err == nil && r.Kitsu != nil {
        c.kitsuPass(ctx, a)
    }
    ```
  - Stash on `cycle`: `c.shows, c.movies = shows, movies` in `compute` after both Trakt reads; `c.foreign = items` in `readForeign` after a successful `Get`; `c.rejected = out.rejected` in `apply` after `write`.
  - `readForeign`: when `c.Kitsu != nil`, skip `isKitsuID` items before the watched check (the pass raises their issues).
  - `watched`: for a series only bitfield marks count; a movie keeps `TimesWatched > 0 || FlaggedWatched > 0` or marks.
- [x] **Step 5: Implement `kitsuPass`** in `kitsu.go`, in this order:
  1. Entries: `c.foreign` items with `isKitsuID(id)` and type `movie` or `series`, sorted by id. None: return.
  2. The body runs into a local issue map. On any error: warn `kitsu pass skipped this cycle` with `err`, set `c.rep.Kitsu = KitsuReport{Failed: true}`, drop the local issues, `c.keepIssues(ctx, sortedEntryIDs)`, return.
  3. `states, err := c.Store.KitsuStates(ctx)`.
  4. Resolve each entry: cached and younger than `kitsuTTL`: use it. Else `Addon.Meta(ctx, it.Type, it.ID)`; for a series, `c.meta(ctx, "series", id)` for each distinct `IMDB` of its `Mapped` videos; then `KitsuMapping`. Not found, or `KitsuMapping` false: unresolvable, and if `watched(it)` the line `fmt.Sprintf("%s (%s): watched in Stremio, only IMDb ids can sync", c.title(id), id)` keyed and grouped by id. Addon or Cinemeta error: cached result of any age (remember the id for the stale warning), else skip the entry and remember id and first error. Once an addon call fails with an error that isn't a `*kitsu.StatusError` (transport or timeout), make no more addon calls this cycle, step 5 and Task 5 re-fetches included: later entries that need one fall back the same way. Fill `c.titles[id]` from the meta name when empty.
  5. Marks: movie: `[id]` if `it.MovieWatched()`. Series: `decode(it, res.videos)`; on failure re-resolve once bypassing the cache and decode again (if that re-fetch errors, or addon calls have stopped, the entry is skipped as in step 4, never flagged); still failing: if `watched(it)` flag `fmt.Sprintf("%s (%s): watched in Stremio, episode list doesn't match the Kitsu addon", c.title(id), id)`, skip. Build `KitsuEntry{ID, Marks, Map, Prev}` with `Prev` pointing at a copy of `states[id]`, nil when absent.
  6. Skipped entries: one warning `kitsu addon unavailable for some entries, skipping them this cycle` with `ids` (comma-joined) and `err` (first), and `c.keepIssues(ctx, sortedSkippedIDs)` (`keepIssues` binary-searches, so groups must be sorted). Entries served from a stale cache: one warning `kitsu entries not refreshed this cycle, using cached data` with `ids` (comma-joined) and `err` (first).
  7. Show maps: for each distinct `itemOf(key)` of episode keys mapped from any candidate mark (`KitsuCandidates`) and not in `c.fetched`: `Store.ShowMap`; fresh (`< mappingTTL` and `TraktID != 0 || c.showIDs[imdb] == 0`): `Store.Matches` and `c.index`; else `c.refreshShow(ctx, imdb, c.showIDs[imdb])` and `c.index`; set `c.fetched[imdb]` (the stored `FetchedAt` when cached, `c.now` when refreshed). Then for each show with a candidate's checked key not in `c.byVideo` and `c.now.Sub(c.fetched[imdb]) >= missRefresh`: `refreshShow`, drop the show's old `byVideo` / `byNum` entries, `c.index`, `c.fetched[imdb] = c.now`. Share the freshness check and the drop-and-index with `loadMappings` / `refreshMisses` rather than copying them.
  8. Trakt view: every `c.shows` episode found in `c.byNum`, every `c.movies` IMDb id, plus `a.AddTrakt` not in `c.rejected`, minus `a.RemoveTrakt`.
  9. `missing, err := c.Store.TraktMissing(ctx)`; `addable(k)`: false if `missing[k]` is younger than `missingTTL`; else true for a movie key (no `:`) or a key in `c.byVideo`.
  10. `push := PlanKitsuPush(...)`. Issues, keyed `{entry}:{addon episode}` (movie: entry id), grouped by entry id, label `{title} E{episode}` plus ` "{video name}"` when the addon video has one (movie: title): `Unmapped`: `{label}: watched in Stremio, no matching IMDb episode`; `Blocked` with a recent `missing`: `{label}: watched in Stremio, Trakt doesn't recognise it`; other `Blocked`: `{label}: watched in Stremio, no matching Trakt episode`.
  11. Pull: `KitsuPull(entry, view plus every push.Add key)` per entry.
  12. Log one line per entry with anything to do: `kitsu applying` (dry run: `kitsu would apply`) with `title`, `id`, `add_trakt` (comma-joined `push.Add` keys this entry asked for), `mark` (comma-joined addon episode numbers; `movie` for a movie entry); empty attrs left out.
  13. `c.rep.Kitsu`: `Entries` = resolved readable entries, `Added` = `len(push.Add)`, `Marked` = pull marks, `Unmatched` = `len(Unmapped) + len(Blocked)`. Copy the local issues into `c.issues`.
- [x] **Step 6: Run** `go test ./internal/syncer/`. Expected: PASS, new and existing tests.
- [x] **Step 7: Commit** `git add internal/syncer && git commit -m "kitsu pass: read and plan"`

### Task 5: Kitsu pass, writes and add guard

**Files:**
- Modify: `internal/alert/alert.go`, `internal/alert/alert_test.go`
- Modify: `internal/syncer/kitsu.go`, `internal/syncer/run.go` (`Opts.AllowAdds`, `readForeign` keeps `kitsu-guard`), `internal/syncer/kitsu_test.go`

**Interfaces:**
- Consumes: everything from Task 4; `c.rejectedKeys`, `c.Trakt.AddHistory`, `c.Stremio.Get` / `Put`, `decode`, `Store.MarkTraktMissing`.
- Produces:
  ```go
  // alert
  const KitsuGuardKey = "kitsu-guard"
  func IsGuard(key string) bool // GuardKey or KitsuGuardKey
  // syncer: Opts gains `AllowAdds bool`
  const defaultKitsuLimit = 50
  ```

- [x] **Step 1: Write failing** `TestKitsuGuard` in `alert_test.go`: `Due([]State{{Key: KitsuGuardKey, Group: KitsuGuardKey, FirstSeen: now}}, now, 24h, 24h)` returns it; `Message` of `{Key: KitsuGuardKey, Group: KitsuGuardKey, Title: "Kitsu add guard", Line: "x"}` has no `ignore:` line; `IsGuard("guard")`, `IsGuard("kitsu-guard")` true, `IsGuard("kitsu:1")` false.
- [x] **Step 2: Run** `go test ./internal/alert/`. Expected: FAIL. **Implement:** the const, `IsGuard`, and `isDue` / `bullet` use `IsGuard`. **Run** again. Expected: PASS.
- [x] **Step 3: Write failing syncer tests** (`enableKitsu(50)` unless noted):
  - `TestKitsuTwoWay` (animeTwo; entry `kitsu:9004` marks 1, 2, 3, `Removed: true`; Trakt plays 2, 4), in phases:
    - First run: `w.tr.adds` has exactly one call, episodes `traktEp(animeTwo, 1)`, `traktEp(animeTwo, 3)`; the `kitsu:9004` put marks Kitsu episodes 1 to 4, keeps `Removed: true`, has `MTime == w.now`; `w.db.kitsu["kitsu:9004"] == {Marks: [kitsu:9004:1 .. :4], Pending: [], Trakt: [tt9000005:2:1 .. :2:4]}`; `rep.Kitsu == {Entries: 1, Added: 2, Marked: 1}`; `w.ka.calls["kitsu:9004"] == 2` (resolve, then the re-fetch before the write).
    - +10m, nothing new: no new Trakt add, no put contains `kitsu:9004`.
    - +10m, `w.tr.plays[traktEp(animeTwo, 1)] = 0` (un-mark on Trakt): no new Trakt add, no `kitsu:9004` put, state `Trakt == [tt9000005:2:2 .. :2:4]`.
    - +10m, entry re-marked 1 to 5 with a new mtime, Trakt play on 6: exactly one new add, episode `traktEp(animeTwo, 5)` only (episode 1 stays off Trakt); the put marks 1 to 6.
  - `TestKitsuAddCap` (`enableKitsu(2)`; animeTwo; entry marks 1, 2, 3; Trakt play on 6; logs set): no Trakt add; `rep.Issues` contains `{Key: "kitsu-guard", Group: "kitsu-guard", Title: "Kitsu add guard", Line: "Kitsu add guard held 3 Trakt adds. Apply with: worker once --allow-adds"}`; `rep.Kitsu.Held`; the put marks 1, 2, 3, 6; state `Pending == [kitsu:9004:1 :2 :3]`; logs contain `held_trakt=tt9000005:2:1,tt9000005:2:2,tt9000005:2:3`. Then +10m with `Opts{AllowAdds: true}`: one add with episodes 1, 2, 3; no guard issue; `Pending` empty.
  - `TestKitsuDuplicateEntries` (`w.addShow("tt1000002", "Twin Show", 1, 3, 0)`; `kitsuShow("kitsu:9006", "kitsu:9006", "Twin Show", "tt1000002", 1, 3)` and `kitsuShow("mal:8001", "kitsu:9006", "Twin Show", "tt1000002", 1, 3)`; both entries mark 1; Trakt play on 2): one Trakt add holding one episode, `traktEp("tt1000002", 1)`; both entries put with marks 1, 2; the `mal:8001` put has `ID == "mal:8001"` and a watched field whose `AnchorVideo` is `kitsu:9006:2`.
  - `TestKitsuSameCycleIMDbAdd` (animeTwo; IMDb entry `w.seriesItem(animeTwo, t, vid(animeTwo, 2, 1))`; Kitsu entry marks 1; Trakt empty): across all `w.tr.adds`, `traktEp(animeTwo, 1)` appears exactly once.
  - `TestKitsuChangedDuringCycle` (animeTwo; entry marks 1; Trakt play on 2; `w.st.onGet` sets the entry's `MTime` to `w.now.Add(-time.Minute)` on the second `Get` of the cycle that includes `kitsu:9004`; logs set): one Trakt add (episode 1); no put contains `kitsu:9004`; `w.db.kitsu` has no `kitsu:9004`; logs contain `msg="item changed during cycle, retrying next cycle" id=kitsu:9004`. Then `onGet = nil`, +10m: the put marks 1, 2; `traktEp(animeTwo, 1)` still added exactly once overall.
  - `TestKitsuPutFailure` (animeTwo; IMDb entry marks `vid(animeTwo, 2, 2)`; Trakt play on 2; Kitsu entry marks 1; `w.st.putErr = errors.New("datastorePut: boom")`): `Cycle` returns nil; `rep.Kitsu.Failed`; one Trakt add (episode 1); no state for `kitsu:9004`. Then `putErr = nil`, +10m: put for `kitsu:9004` marks 1, 2; `traktEp(animeTwo, 1)` added exactly once across both cycles.
  - `TestKitsuMovies` (movie entries built as `stremio.Item{Type: "movie"}` directly; `kitsuMovie("kitsu:9001", "Example Movie", "tt9000011")`, entry with `TimesWatched: 1`, `w.tr.unknown = {"tt9000011": true}`; `kitsuMovie("kitsu:777", "Other Film", "tt0000222")`, entry unwatched; `w.tr.movies["tt0000222"] = 1`; `w.cm["tt0000222"] = {ID: "tt0000222", Type: "movie", Name: "Other Film"}`): one add with movie `IMDB: "tt9000011"`; `w.db.missing` has `tt9000011`; `rep.Issues` contains `{Key: "kitsu:9001", Group: "kitsu:9001", Title: "Example Movie", Line: "Example Movie: watched in Stremio, Trakt doesn't recognise it"}`; state `kitsu:9001` `Pending == [kitsu:9001]`; the `kitsu:777` put has `MovieWatched()` true. Then +10m: no new add, the issue still raised.
  - `TestKitsuDryRunWritesNothing` (`TestKitsuTwoWay` first-run setup, `Opts{DryRun: true}`): no Trakt adds, no puts, `w.db.writes == 0`, `w.db.kitsu` and `w.db.missing` empty.
  - Extend `TestKitsuPassErrorKeepsIssues`: a stored `kitsu-guard` issue is kept too.
- [x] **Step 4: Run** `go test ./internal/syncer/ -run TestKitsu`. Expected: the new tests FAIL.
- [x] **Step 5: Implement** in `kitsu.go`, between plan steps 10 and 11 of Task 4 and after step 12:
  - Cap: `n := len(push.Add)`; when `n > cmp.Or(c.Kitsu.AddLimit, defaultKitsuLimit) && !c.o.AllowAdds`: hold all adds (their marks go pending), flag `{Key: alert.KitsuGuardKey, Group: alert.KitsuGuardKey, Title: "Kitsu add guard", Line: fmt.Sprintf("Kitsu add guard held %d Trakt adds. Apply with: worker once --allow-adds", n)}`, warn ``kitsu add guard: Trakt adds held, run `once --allow-adds` to apply them`` with `count` and `keys`, set `Held`; plan lines say `held_trakt` instead of `add_trakt`.
  - Trakt (not held, not dry run, `n > 0`): one `AddHistory` with keys sorted, built with the history helper shared with `c.history`: episode `IDs{Trakt: c.byVideo[k].TraktEpisodeID}`, movie `IDs{IMDB: k}`; `WatchedAt` = the first asking entry's (by id) `State.LastWatched` when set and before `c.now`, else `c.now`. Error: pass error. `rejected := c.rejectedKeys(keys, nf)`: their marks go pending, each raises the "Trakt doesn't recognise it" line, `Store.MarkTraktMissing(ctx, rejected, c.now)`.
  - Pull uses the view plus applied adds only (dry run: all not held).
  - Stremio (not dry run): first re-fetch each series entry with pull marks from the addon, bypassing the cache (subject to the stop rule; the result replaces the cache entry). One whose re-fetch fails isn't written this cycle and gets no state (its Trakt adds already went out); warn `kitsu addon unavailable, entries not marked in Stremio this cycle` with `ids`. Then one `Get` of the entries still to write. Missing, or `MTime` not equal to the one read at the cycle start: info `item changed during cycle, retrying next cycle` with `id`, `title`; no state for it. Movie: `SetMovieWatched(true, c.now)` unless watched. Series: `decode` with the re-fetched video list (failure: the unreadable line, skip), `Set` each mark, `State.Watched = w.Field().String()`. Set `MTime = c.now`, then one `Put`. Error: pass error.
  - State (not dry run): one `SaveKitsuStates` for every processed entry not skipped above: `Marks` = marks plus written marks, `Pending` = its `Unmapped`, `Blocked`, held and rejected marks, `Trakt` = `seen` plus the `Prev.Trakt` keys still watched on Trakt, so a mapping that lapses for a cycle never re-marks an episode the owner un-marked in Stremio (test `TestKitsuLapsedMapping`: Cinemeta drops the episode for one cycle, the owner un-marks it, it maps again; no Stremio write); all sorted. Error: pass error.
  - Report: `Added` = applied adds (dry run: planned, unless held), `Marked` = written marks (dry run: planned).
  - The failure path's `keepIssues` groups also include `alert.KitsuGuardKey`, re-sorted (`kitsu-guard` sorts before `kitsu:`). So do `readForeign`'s when `c.Kitsu != nil` and its `Get` fails, so a read failure doesn't reset the guard.
- [x] **Step 6: Run** `go test ./internal/alert/ ./internal/syncer/`. Expected: PASS.
- [x] **Step 7: Commit** `git add internal/alert internal/syncer && git commit -m "kitsu pass: writes and add guard"`

### Task 6: Worker config, wiring, `--allow-adds`

**Files:**
- Modify: `internal/config/config.go`, `internal/config/config_test.go`
- Modify: `cmd/worker/main.go`, `cmd/worker/ignore.go`, `cmd/worker/main_test.go`, `.env.example`

**Interfaces:**
- Consumes: `syncer.Kitsu`, `syncer.KitsuReport`, `syncer.Opts.AllowAdds`, `alert.IsGuard`, `kitsu.Client`.
- Produces: `config.Config` gains `KitsuSync bool`, `KitsuAddonURL string` (empty: client default), `KitsuAddLimit int`; `once [--dry-run] [--allow-deletes] [--allow-adds]`.

- [x] **Step 1: Write failing tests**
  - `TestConfigKitsu`: defaults `KitsuSync` true, `KitsuAddonURL` `""`, `KitsuAddLimit` 50; `KITSU_SYNC=false` gives false; `KITSU_ADDON_URL=" https://addon.example.test/x/\n"` gives `https://addon.example.test/x`; `KITSU_SYNC=maybe`, `KITSU_ADD_LIMIT=0` and `KITSU_ADD_LIMIT=many` are rejected.
  - `TestNewRunnerKitsu`: `newRunner(cfg, nil, log)` has `Kitsu == nil` when `KitsuSync` is false; when true, `Kitsu.AddLimit == 50` and `Kitsu.Addon` is a `*kitsu.Client` with the configured `BaseURL` and `HTTP.Timeout == kitsu.Timeout`.
  - `TestOnceAllowAdds`: `runWith(t, nil, "once", "--allow-adds")` returns 1 with `missing env` (the flag parsed); `once --allow-everything` returns 2 with `usage`; the usage text contains `--allow-adds`.
  - `TestLogReportKitsu`: a report with `Kitsu: {Entries: 3, Marked: 5, Added: 2, Unmatched: 1}` logs `msg="kitsu done" entries=3 marked=5 added=2 unmatched=1 held=false failed=false`; a zero `KitsuReport` logs no `kitsu done` line.
  - `TestIgnoreCommands` (DB): `ignore add kitsu-guard` returns 1 with `can't be ignored`.
- [x] **Step 2: Run** `go test ./internal/config/ ./cmd/worker/`. Expected: FAIL.
- [x] **Step 3: Implement**
  - `config.Load`: `KITSU_SYNC` via `strconv.ParseBool(cmp.Or(v, "true"))`, error `KITSU_SYNC: want true or false, got %q`; `KITSU_ADDON_URL` trimmed of spaces and trailing `/`; `KITSU_ADD_LIMIT` like `DELETE_LIMIT` (whole number, at least 1, default 50), error `KITSU_ADD_LIMIT: want a whole number of at least 1, got %q`.
  - `newRunner`: when `cfg.KitsuSync`, `Kitsu: &syncer.Kitsu{Addon: &kitsu.Client{BaseURL: cfg.KitsuAddonURL, HTTP: &http.Client{Timeout: kitsu.Timeout}}, AddLimit: cfg.KitsuAddLimit}` (its own client: the shared one waits a minute).
  - `once`: flag `allow-adds` ("apply Kitsu Trakt adds over KITSU_ADD_LIMIT") into `Opts.AllowAdds`; usage line `once [--dry-run] [--allow-deletes] [--allow-adds]`, columns realigned.
  - `logReport`: when `rep.Kitsu != (syncer.KitsuReport{})`, `log.Info("kitsu done", "entries", …, "marked", …, "added", …, "unmatched", …, "held", …, "failed", …)`.
  - `ignore add`: refuse any key with `alert.IsGuard`; `kitsu-guard` error: ``kitsu-guard can't be ignored: held Trakt adds need action; raise KITSU_ADD_LIMIT or run `once --allow-adds` ``.
  - `.env.example`: comment `# kitsu/mal anime entries; empty url = https://anime-kitsu.strem.fun`, then `KITSU_SYNC=true`, `KITSU_ADDON_URL=`, `KITSU_ADD_LIMIT=50`.
- [x] **Step 4: Run** the full suite with `$DB` (Global Constraints), then `go vet ./...` and `gofmt -l .`. Expected: all PASS, no vet output, no unformatted files.
- [x] **Step 5: Commit** `git add internal/config cmd/worker .env.example && git commit -m "worker: kitsu config and --allow-adds"`

### Task 7: README

**Files:**
- Modify: `README.md`

**Interfaces:**
- Consumes: config names and defaults (Task 6), issue lines and guard behaviour (Tasks 4, 5).

- [x] **Step 1: Intro.** One sentence: anime added through the Kitsu addon (`kitsu:` and `mal:` library entries) syncs too, under the IMDb title the addon maps it to.
- [x] **Step 2: Configuration table.** Rows `KITSU_SYNC` (`true`; sync Kitsu/MAL entries), `KITSU_ADDON_URL` (`https://anime-kitsu.strem.fun`; where entries are resolved), `KITSU_ADD_LIMIT` (`50`; more Kitsu-driven Trakt adds than this in one cycle and all are held; alerts at once, doesn't fail the healthcheck).
- [x] **Step 3: Commands.** Usage block gets `once [--dry-run] [--allow-deletes] [--allow-adds]`.
- [x] **Step 4: How it decides.** New `### Kitsu and MAL entries` subsection, bullets:
  - The addon maps each episode to an IMDb episode; a mapping is used only if Cinemeta has that episode and their air dates are within 31 days, so placeholder episodes never sync. Movies map by IMDb id.
  - Marks only, both ways. Un-marking a Kitsu entry, or un-marking on Trakt, never travels.
  - First run unions; after that only new marks travel, so un-marking on Trakt or on the IMDb entry isn't undone by a Kitsu copy.
  - Trakt plays are marked on every Kitsu/MAL entry they map to, removed ones included. A Kitsu mark reaches the IMDb entry one cycle later, via Trakt.
  - Outdated copies: a change that both adds and drops marks keeps its new marks, and its dropped marks that are watched on Trakt are marked again; a change that only drops marks is a real un-mark.
  - Add guard: over `KITSU_ADD_LIMIT` new Trakt adds in a cycle holds them all and raises a `kitsu-guard` alert; raise the limit or run `once --allow-adds`.
  - If the addon is down the IMDb sync still runs; the Kitsu pass warns and tries again next cycle.
- [x] **Step 5: Alerts and ignoring.** Replace the non-IMDb bullet with: a watched Kitsu or MAL episode with no IMDb episode or Trakt episode to sync to; a watched entry the Kitsu addon can't resolve, or one with another non-IMDb id. Add: the Kitsu add guard holding Trakt adds. Both guards skip the delay; `guard` and `kitsu-guard` can't be ignored.
- [x] **Step 6: Limitations.** Replace "IMDb ids only…" with: Kitsu and MAL entries sync through the Kitsu addon only, other non-IMDb ids are reported; Kitsu un-marks don't sync; a Trakt play of an episode the addon added since its last fetch can take up to 12 hours to be marked on a Kitsu entry, and a new Kitsu mark up to 12 hours to reach Trakt when the addon lists an episode before Cinemeta has it; a `mal:` id the addon can't look up (it answers with an error) is skipped with a warning every cycle and raises no alert.
- [x] **Step 7: Check** `grep -n -i tick README.md`. Expected: no matches, and no em-dash (U+2014) anywhere in the file.
- [x] **Step 8: Commit** `git add README.md && git commit -m "readme: kitsu sync"`

### Task 8: Real-library check (with the owner)

The executor stops before this task and hands it to the owner: it reads real accounts.

- [x] **Step 1:** `docker compose build && docker compose run --rm migrate`, then `docker compose run --rm worker once --dry-run`. Expected: `kitsu would apply` lines with `add_trakt` only for titles Trakt lacks; `mark` only on `kitsu:` / `mal:` ids; a `kitsu done` line.
- [x] **Step 2:** `docker compose run --rm -e KITSU_ADDON_URL=http://127.0.0.1:9 worker once --dry-run`. Expected: `cycle done`, plus the `kitsu addon unavailable for some entries` warning; no failure.
- [x] **Step 3:** The owner runs the first real cycle (`once --allow-adds` if the guard holds the first-run adds), un-marks one of those episodes on Trakt, runs `once` again. Expected: no Trakt add for it.

## Done when

- A dry run on a real library proposes Trakt adds only for titles Trakt lacks and Stremio marks only on Kitsu/MAL entries (checked with the owner before any real run).
- Un-marking an episode on Trakt is not undone by its Kitsu copy on the next cycle.
- Addon unreachable: IMDb sync completes, Kitsu pass warns and skips.
- Tests cover mapping, the date check, the add cap, both directions, first-run union, only-new-marks, outdated copies, unmapped alert, skip on error.
- README updated (how it works, config, limitations).
