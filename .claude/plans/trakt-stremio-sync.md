# Trakt ⇄ Stremio watched sync

Goal: watched state is the same in Stremio and Trakt within ~5 min, whatever it was watched on (Stremio, another player that scrobbles to Trakt, anything else that writes Trakt).

## Why

- Stremio → Trakt is live; Trakt → Stremio is a manual dashboard import, once per 24h.
- Season/episode-number matching breaks on anime: Trakt can have a show as S1E1–36 while Cinemeta has it as S1–S3 × 12, so Trakt S1E29 = Stremio S3E5. Stremio's own Trakt link (scrobbles, and since 2026-09-29 watched/unwatched library events in `stremio-core` `addon_events.rs`) uses Cinemeta numbering too.

## Scope

- **Both directions, movies + episodes.** Stremio's built-in Trakt integration is **turned off**: this worker is the only link, so one matching logic and no duplicate plays. Trakt loses live "watching now" from Stremio.
- **Un-marks mirror** both ways.
- **Trakt-only titles get ticks, not a Library entry**: hidden library item (`removed: true, temp: true`, same as "played without adding"). Not in the Library tab, Continue Watching or new-episode notifications.
- Non-goals: ratings, watchlist, resume position, collection, other Stremio profiles, any UI, non-Cinemeta ids (`kitsu:`, `tmdb:`) in v1 (skipped and counted).
- Anti-goals: a mapping bug or lost state must never mass-unwatch either side; no mass duplicate plays on Trakt; nothing appears in the Library tab uninvited.

## Approaches

- **Go worker, new repo: picked.** ~10 MB static image. Port Stremio's watched bitfield (reference: `stremio-core/stremio-watched-bitfield`, Rust; npm `stremio-watched-bitfield`, JS).
- Node/TS worker: official bitfield package, but ~60 MB image.
- Fork godigi/stremio-trakt-sync (Python): add-only, daily, number-matching core; most of it would be rewritten.

## Design

### Shape
- **Self-hosted.** Go, in this repo. No hosted service.
- Runs from this repo's `compose.yaml`: `migrate` one-shot + `worker` + `postgres` (18) with a named volume.
- Secrets in a gitignored `.env`; `.env.example` shows the shape.
- One cycle every 5 min. Optional healthchecks.io ping URL: unset → no ping.
- Docker healthcheck: worker writes last-success time; `worker healthcheck` subcommand fails if older than max(15 min, 3 × interval).
- One sync at a time: Postgres advisory lock. `once`/`reset-state` fail while it's held; the loop skips that cycle.

### Auth
- Stremio: master `authKey` in `.env`. The user gets it themselves (login request or the web app's localStorage); the code never sees the password. Profile scoping is by authKey (`DatastoreRequest` = authKey + collection only).
- Trakt: the user's own API app (client id in `.env`; new apps get no secret, so it's sent only if set). OAuth calls go to `auth.trakt.tv`. One-time browser login with PKCE via `worker auth`: open the link, approve, paste the landing URL back (Trakt's recommended flow). Rotating access/refresh tokens stored in Postgres.

### Reading changes
- Stremio: `datastoreMeta` (`libraryItem`) → `[id, mtime]`; `datastoreGet` only changed ids.
- Trakt: `/sync/watched/{shows,movies}` (full watched set) every cycle, paginated (shows: `extended=progress`, 100/page, else no seasons; movies 250/page). *(my call: no `last_activities` gate, unclear whether history removals bump it)*
- `once --dry-run` computes and prints actions, writes nothing. First real run goes through it.

### Mapping (Cinemeta ⇄ Trakt)
- Show/movie: Stremio `tt…` id ⇄ Trakt by IMDb id.
- Episode, in order: TVDB episode id (Cinemeta `videos[].tvdb_id` ⇄ Trakt episode `ids.tvdb`) → air date (±1 day, unique both ways) → same season/number, refused if both air dates exist and differ by more than 3 days. Unmatched: logged with title + counted, never guessed.
- Trakt episode ids/air dates from `/shows/:id/seasons?extended=episodes`; Cinemeta from `v3-cinemeta.strem.io/meta/series/:id.json`. Cached per show for 24h; re-fetched early (at most every 30 min) when a watched episode on either side doesn't map or a mapped video leaves Cinemeta. Removals for such shows wait until the mapping settles.

### Diff and state
- Postgres keeps the last agreed state per pair: (Cinemeta video id, Trakt id, watched).
- Per pair: one side changed since agreed → apply to the other. Both changed → watched wins. *(my call)*
- Un-mark mirrors only when state says the pair was agreed-watched. Empty or lost state → union, no deletes.
- **Stale uploads:** Stremio apps `datastorePut` their whole local item (`update_library.rs`: `UpdateLibraryItem` sets `mtime = now`, no merge), so a device that hasn't synced can drop ticks. A Stremio write that drops ticks **and** adds a tick = stale copy → re-apply the dropped ticks. A write that only drops ticks (progress changes allowed) = real un-mark → mirror, but only if it drops one video, one whole season, or a run of consecutive episodes in one season (e.g. un-marking episodes that autoplayed while asleep, then pressing play); any other drop shape = stale. Accepted cost: an outdated device playing the next episode can un-mark the latest run on both sides. Detection needs the previous Stremio item per id, kept in state.
- Delete guard: more than 25 un-marks in one cycle → apply none, ping `/fail`, log the list. *(my call)*
- Trakt un-mark = remove every history play of that episode/movie. Rewatches on Trakt don't change Stremio (already ticked).

### Writing
- Stremio: `datastorePut` with the updated bitfield (`state.watched`), anchored like Stremio's own writer; movies via `state.timesWatched` (watched = `timesWatched > 0`, as stremio-core). New hidden items get `name`/`poster`/`type` from Cinemeta. Bump `mtime`.
- Hidden items with ticks get `mtime` refreshed before 11 months: clients stop syncing `removed` items older than a year (`LibraryItem::should_sync`). *(my call)*
- Trakt: `/sync/history` (add) and `/sync/history/remove`, batched; `watched_at` = Stremio item `lastWatched` when known, else sync time. Adds Trakt reports `not_found` aren't recorded as synced; retried after 7 days.
- First run: union both sides, no deletes, then store state.

## Left to the builder
- Schema, package layout, Postgres driver, logging format.
- Bitfield edge cases (anchor drift when Cinemeta adds episodes): match Stremio's Rust implementation and its tests.
- Rate limits and batch sizes (Trakt: 1000 GET / 5 min, POST throttled).

## Steps

Module `github.com/blazemv/trakt-stremio-sync`, Go 1.26, stdlib + `pgx/v5` only. Tests: `go test ./...`; store tests need `TEST_DATABASE_URL` (compose Postgres) and skip without it. One commit per task.

### Global constraints
- Stremio API `https://api.strem.io/api/{datastoreMeta|datastoreGet|datastorePut}`, body `{authKey, collection:"libraryItem", …}`; errors come as `{error:{message,code}}`.
- Cinemeta `https://v3-cinemeta.strem.io/meta/{type}/{id}.json`.
- Trakt `https://api.trakt.tv`, headers `trakt-api-version: 2`, `trakt-api-key`, `Authorization: Bearer`, `User-Agent: trakt-stremio-sync/0.1`. POSTs ≥1 s apart; 429 → wait `Retry-After`, retry.
- Pair key: Cinemeta video id (`tt…:S:E`) for episodes, IMDb id for movies.
- Stremio items round-trip unknown JSON fields untouched.

### Review focus
- Library item with a non-`tt` id (`kitsu:…`) → skipped and counted, cycle continues (Task 8).
- Cinemeta adds episodes after a bitfield was written → existing ticks keep their episodes (Task 1).
- Host asleep for days, access token expired → refresh and continue; refresh rejected → cycle fails, writes nothing (Task 4).
- A write fails mid-cycle → no agreed state for unapplied pairs; next cycle adds no duplicate Trakt plays (Task 8).
- Trakt episode Cinemeta doesn't have yet (just aired) → unmatched, never ticks a wrong episode (Task 5).

### Task 1: Scaffold + watched bitfield
- Files: `go.mod`, `.gitignore` (`.env`, `/bin`), `internal/bitfield/bitfield.go`, `bitfield_test.go`
- Produces:
  - `type Field struct{ AnchorVideo string; AnchorLength int; Values []byte }`
  - `func Parse(s string) (Field, error)`: `{id}:{len}:{base64(zlib(bytes))}`, pop from the right since `{id}` has `:`
  - `func (f Field) String() string`: zlib level 6, std base64
  - `type Watched`; `func New(videoIDs []string) Watched`; `func FromField(f Field, videoIDs []string) Watched`; `Get(id) bool`; `Set(id string, v bool)`; `Ticked() []string`; `Field() Field`
- Port of `stremio-core/stremio-watched-bitfield` (`watched_bitfield.rs`, `bitfield8.rs`): bit `i` = byte `i/8`, bit `i%8` LSB-first; anchor = last ticked id, length = its index + 1; none ticked → `undefined:1:…`; `FromField` shifts by `anchorLength - anchorIdx - 1`; anchor missing → blank.
- Go's zlib bytes may differ from Rust's: assert decoded values, not encoded strings.
- [x] Tests:
  - `TestParseAndModify`: ids `tt9000009:1:1..8`, `tt9000009:1:5:5:eJyTZwAAAEAAIA==` → 1:5 ticked, 1:6 not; `Set(1:6)` ticks it; `Parse(f.String())` equals `f`
  - `TestAnchorWithColons`: `tt9000012:2:6:14:eJz7bw8AAj8BPw==` → anchor `tt9000012:2:6`, length 14
  - `TestEmptyField`: `New(nil).Field()` → anchor `undefined`, length 1
  - `TestAnchorShift`: ids `tt0:1:1..20`, tick 1:16 → `String()` starts `tt0:1:16:16:`; re-read with `tt0:0:1`, `tt0:0:2` prepended → 1:16 still ticked, nothing else
  - `TestMissingAnchorBlank`
- [x] `go test ./internal/bitfield/` fails → implement → passes
- [x] Commit `bitfield port`

### Task 2: Cinemeta client
- Files: `internal/cinemeta/client.go`, `client_test.go`, `testdata/tt9000008.json` (shaped like a real response, placeholder titles and ids, S0 + S3 only)
- Produces:
  - `type Video struct{ ID string; Season, Episode int; Released time.Time; TVDBID int64; Name string }`
  - `type Meta struct{ ID, Type, Name, Poster string; Videos []Video }`
  - `type Client struct{ BaseURL string; HTTP *http.Client }`; `func (c *Client) Meta(ctx context.Context, typ, id string) (Meta, error)`
  - `func (m Meta) VideoIDs() []string`: Stremio's order: season, episode, released
- [x] Tests:
  - `TestMetaParses`: `tt9000008:3:5` → TVDBID 7000014, Released 2023-05-05T14:00Z
  - `TestVideoIDsOrder`: shuffled input → season 0 first, then 1:1…
- [x] Fail → implement → pass
- [x] Commit `cinemeta client`

### Task 3: Stremio datastore client
- Files: `internal/stremio/types.go`, `client.go`, `client_test.go`
- Produces:
  - `type Item struct{ ID, Name, Type, Poster string; Removed, Temp bool; CTime, MTime time.Time; State State }` + unexported extra fields; JSON keys `_id, name, type, poster, removed, temp, _ctime, _mtime, state`
  - `type State struct{ LastWatched *time.Time; TimeOffset int64; TimesWatched, FlaggedWatched int; VideoID, Watched string }` + extras; keys `lastWatched, timeOffset, timesWatched, flaggedWatched, video_id, watched`
  - `func (i Item) MovieWatched() bool` (`timesWatched>0 || flaggedWatched>0`); `func (i *Item) SetMovieWatched(v bool)` (true → `timesWatched=max(1,n)`, `flaggedWatched=1`, `timeOffset=0`; false → both 0)
  - `func NewHidden(m cinemeta.Meta, now time.Time) Item`: `removed:true, temp:true, posterShape:"poster"`, ctime = mtime = now
  - `type Client struct{ BaseURL, AuthKey string; HTTP *http.Client }`; `Meta(ctx) (map[string]time.Time, error)`; `Get(ctx, ids []string) ([]Item, error)` (`all:false`); `Put(ctx, items []Item) error` (batches of 50)
- [x] Tests:
  - `TestItemRoundTripKeepsUnknownFields`: `behaviorHints.defaultVideoId`, `state.noNotif`, `state.duration` survive
  - `TestMetaParses`: `[[id, mtime]]`
  - `TestGetSendsIDs`
  - `TestPutBatches`: 120 items → 3 requests
  - `TestAPIErrorSurfaces`
- [x] Fail → implement → pass
- [x] Commit `stremio datastore client`

### Task 4: Trakt client
- Files: `internal/trakt/types.go`, `auth.go`, `client.go`, `*_test.go`
- Produces:
  - `type Token struct{ Access, Refresh string; ExpiresAt time.Time }`
  - `type TokenStore interface{ LoadToken(ctx) (Token, error); SaveToken(ctx, Token) error }`
  - `type IDs struct{ Trakt int64; Slug string; TVDB int64; IMDB string; TMDB int64 }`
  - `type Client struct{ BaseURL, ClientID, ClientSecret string; HTTP *http.Client; Tokens TokenStore }`
  - `Authorize(ctx, in io.Reader, out io.Writer) error`: PKCE S256; print the `auth.trakt.tv/oauth/authorize` link, read the pasted code or landing URL (state checked), exchange at `/oauth/token` with `code_verifier`, save token
  - Refresh (`/oauth/token`, `grant_type=refresh_token`, `redirect_uri` same as login) when under 1 h left, and once on a 401
  - `WatchedShows(ctx) ([]WatchedShow, error)`: `WatchedShow{Show IDs; Seasons []{Number int; Episodes []{Number, Plays int; LastWatchedAt time.Time}}}`
  - `WatchedMovies(ctx) ([]WatchedMovie, error)`: `WatchedMovie{Movie IDs; Plays int; LastWatchedAt time.Time}`
  - `ShowByIMDB(ctx, imdb string) (IDs, bool, error)`: `/search/imdb/{id}?type=show`
  - `Episodes(ctx, showID int64) ([]Episode, error)`: `/shows/{id}/seasons?extended=episodes,full`, flattened; `Episode{Season, Number int; IDs IDs; FirstAired *time.Time; Title string}`
  - `AddHistory(ctx, h History) error`, `RemoveHistory(ctx, h History) error`: `History{Movies, Episodes []HistoryItem}`, `HistoryItem{IDs IDs; WatchedAt *time.Time}`, batches of 100
- [x] Tests:
  - `TestDeviceAuthPolls`: 400, 400, 200 → token saved
  - `TestRefreshesBeforeExpiry`
  - `TestRefreshOn401`
  - `TestRefreshRejectedIsError`: no further calls
  - `TestEpisodesFlatten`
  - `TestHistoryRetriesOn429`
- [x] Fail → implement → pass
- [x] Commit `trakt client`

### Task 5: Episode matcher
- Files: `internal/mapping/match.go`, `match_test.go`
- Produces:
  - `type Match struct{ VideoID string; TraktEpisodeID int64; By string }`, `By` ∈ `tvdb|airdate|number`
  - `func Episodes(videos []cinemeta.Video, eps []trakt.Episode) (m []Match, unmatchedVideos []string, unmatchedTrakt []int64)`
- One-to-one, in order:
  1. TVDB id
  2. Air date: UTC dates within 1 day, only if exactly one unmatched candidate
  3. Same season + number
- [x] Tests:
  - `TestMatchByTVDB`: `tt9000008:3:5` ↔ Trakt S1E29 (tvdb 7000014)
  - `TestMatchByAirDate`: no tvdb ids; 2023-05-05T14:00Z ↔ 2023-05-05T15:00Z
  - `TestAirDateAmbiguousFallsThrough`
  - `TestUnairedStaysUnmatched`: Trakt S1E37 with no video → `unmatchedTrakt`
  - `TestOneToOne`
- [x] Fail → implement → pass
- [x] Commit `episode matcher`

### Task 6: Store
- Files: `internal/store/store.go`, `migrations/001_init.sql` (embedded), `store_test.go`
- Tables: `schema_migrations`, `trakt_token` (single row), `show_map(imdb, trakt_id, fetched_at)`, `episode_map(video_id PK, imdb, trakt_episode_id UNIQUE, matched_by)`, `pair_state(key PK, kind, trakt_id, watched, trakt_plays, updated_at)`, `stremio_snapshot(id PK, mtime, ticks text[], time_offset, video_id)`, `meta(key PK, value)`
- Produces:
  - `Open(ctx, url) (*Store, error)`; `Migrate(ctx) error`
  - `LoadToken`/`SaveToken` (implements `trakt.TokenStore`)
  - `ShowMap(ctx, imdb) (ShowMap, bool, error)`; `SaveShowMap(ctx, ShowMap, []mapping.Match) error`, which replaces that show's matches
  - `Matches(ctx, imdbs []string) ([]mapping.Match, error)`
  - `Pairs(ctx) (map[string]Pair, error)`; `SavePairs(ctx, []Pair) error`
  - `Snapshots(ctx) (map[string]Snapshot, error)`; `SaveSnapshots(ctx, []Snapshot) error`
  - `Reset(ctx) error`: clears `pair_state` + `stremio_snapshot`
  - `ShowMap{IMDB string; TraktID int64; FetchedAt time.Time}`
  - `Pair{Key, Kind string; TraktID int64; Watched bool; TraktPlays int}`; `Snapshot{ID string; MTime time.Time; Ticks []string; TimeOffset int64; VideoID string}`
- [x] Tests:
  - `TestMigrateIdempotent`
  - `TestTokenRoundTrip`
  - `TestSaveShowMapReplaces`
  - `TestPairsRoundTrip`
  - `TestSnapshotsRoundTrip`
- [x] Fail → implement → pass (with `TEST_DATABASE_URL`)
- [x] Commit `store`

### Task 7: Diff engine (pure)
- Files: `internal/syncer/diff.go`, `diff_test.go`
- Produces:
  - `type Input struct{ Stremio map[string]bool; Trakt map[string]int /*plays*/; Agreed map[string]store.Pair; Stale map[string]bool }`
  - `type Actions struct{ Tick, Untick, AddTrakt, RemoveTrakt []string; Agreed []store.Pair }`
  - `func Diff(in Input) Actions`
  - `func Guard(a Actions, limit int) (Actions, bool)`: over `limit` removals → drop all removals, leave their agreed state unchanged
  - `func DetectStale(prev store.Snapshot, cur stremio.Item, curTicks []string) []string`: dropped ticks, only when the same write also adds a tick or changes `timeOffset` / `video_id`
- Rules:

  | agreed | effect |
  |---|---|
  | none | union, never remove |
  | watched | missing on one side → remove on the other; Trakt plays above agreed `trakt_plays` beats a Stremio untick |
  | not watched | present on one side → add to the other |

  A stale key counts as ticked and goes to `Tick`.
- [x] Tests:
  - `TestFirstRunUnionsNoDeletes`
  - `TestStremioUntickRemovesFromTrakt`
  - `TestTraktRemovalUnticksStremio`
  - `TestTraktRewatchBeatsStremioUntick`
  - `TestStaleUploadReapplies`
  - `TestDetectStale`: prev {1,2,3}, cur {3,4} → [1,2]; cur {3} with the same progress → none
  - `TestGuardBlocksMassDeletes`: 26 → none, guarded
  - `TestNoChangeNoActions`
- [x] Fail → implement → pass
- [x] Commit `diff engine`

### Task 8: Cycle runner
- Files: `internal/syncer/run.go`, `run_test.go` (in-memory fakes)
- Consumes: Tasks 1–7. Consumer interfaces `StremioAPI`, `TraktAPI`, `CinemetaAPI`, `Store` live in `syncer`.
- Produces:
  - `type Runner struct{ Stremio; Trakt; Cinemeta; Store; DeleteLimit int; Now func() time.Time; Log *slog.Logger }`
  - `func (r *Runner) Cycle(ctx, o Opts) (Report, error)`; `Opts{AllowDeletes, DryRun bool}`; `Report{Ticked, Unticked, Added, Removed, Created, KeptAlive, Unmatched, Skipped int; Guarded bool; UnmatchedTitles []string}`
- Order:
  1. Read both sides. Stremio items with a changed mtime are fetched in full; the rest come from snapshots. Non-`tt` and non-series/movie ids are skipped.
  2. Mapping for every show on either side, refreshed when older than 24 h.
  3. Ticks per side, `DetectStale`, `Diff`, `Guard`.
  4. Trakt writes. `watched_at` = item `lastWatched`, else now.
  5. Stremio writes: fresh `Get` → set bits → `mtime=now` → `Put`. New hidden items for Trakt-only titles. Keep-alive for hidden items with ticks and `mtime` older than 330 days.
  6. Save agreed pairs and snapshots for what was applied.
- Any read error → error, no writes. A write error → stop and save only what was applied.
- [x] Tests:
  - Renumbered show: Trakt S1E29–34 watched, Stremio has 3:4–3:5 → `Put` has 3:4–3:10 marked watched in Stremio
  - `TestCycleCreatesHiddenItem`
  - `TestCyclePushesStremioTick`
  - `TestCycleSkipsNonCinemetaIDs`
  - `TestCyclePutFailureNoDuplicatePlays`
  - `TestCycleGuarded`
  - `TestCycleAfterResetNoDeletes`
  - `TestCycleKeepAlive`
  - `TestDryRunWritesNothing`
- [x] Fail → implement → pass
- [x] Commit `cycle runner`

### Task 9: CLI, image, compose
- Files: `cmd/worker/main.go`, `internal/config/config.go`, `Dockerfile`, `.dockerignore`, `compose.yaml`, `.env.example`
- Subcommands:
  - `migrate`
  - `auth`
  - `run`: loop every `SYNC_INTERVAL`; after each cycle, touch `HEARTBEAT_FILE` on success, log the `Report`, ping `HEALTHCHECK_URL` if set (`/fail` on error or `Guarded`, listing the blocked removals in the log)
  - `once [--dry-run] [--allow-deletes]`
  - `healthcheck`
  - `reset-state`
- Env: `DATABASE_URL`, `STREMIO_AUTH_KEY`, `TRAKT_CLIENT_ID`, `TRAKT_CLIENT_SECRET`, `SYNC_INTERVAL=5m`, `DELETE_LIMIT=25`, `HEALTHCHECK_URL` (optional), `HEARTBEAT_FILE=/tmp/heartbeat`, `POSTGRES_PASSWORD`
- `Dockerfile`: `golang:1.26` build with `CGO_ENABLED=0` → `gcr.io/distroless/static:nonroot`
- `compose.yaml`:
  - `postgres:18`: named volume, `pg_isready` healthcheck
  - `migrate`: `restart: "no"`, depends on postgres healthy
  - `worker`: `run`, depends on `migrate` completing, `restart: unless-stopped`, healthcheck `["CMD","/worker","healthcheck"]`
- [x] Tests:
  - `TestConfigRequiresVars`
  - `TestHealthcheckStale`: heartbeat older than 15 min → non-zero exit
- [x] Fail → implement → pass
- [x] `docker compose build && docker compose up -d postgres && docker compose run --rm migrate` → exits 0
- [x] Commit `worker cli + compose`

### Task 10: First run (with you)
- [x] You: create a Trakt API app (redirect `http://localhost`; Trakt's auth page hangs on the oob URI) and put the client id in `.env`
- [x] You: Stremio `authKey` from web.stremio.com DevTools → `.env`
- [x] You: Stremio → Settings → Integrations → Trakt → Disconnect
- [x] `docker compose run --rm worker auth` → you approve in the browser and paste the code back
- [x] `docker compose run --rm worker once --dry-run` → review counts and the unmatched list together
- [x] `docker compose run --rm worker once`, then `docker compose up -d worker`
- [x] Walk the done-criteria below

## Done when
- [x] A show Trakt numbers differently from Cinemeta gets its Trakt-only episodes marked watched in Stremio within 5 min of first run
- [x] Marking an episode watched in Stremio (no playback) appears on Trakt within 10 min
- [x] Removing a play on Trakt unticks it in Stremio, and vice versa
- [x] A stale Stremio upload that drops synced ticks while adding a new one gets them back; Trakt keeps its plays
- [x] A show watched only on another player that scrobbles to Trakt is marked watched in Stremio but not in the Library tab
- [x] Wiping state then running a cycle deletes nothing on either side
- [x] Stremio's built-in Trakt integration is disconnected
