# Architecture

Where things live in the code. What the rules are: [How it works](docs/how-it-works.md).

Design notes from when each feature was built: [`.claude/plans/`](.claude/plans/). Where a note and the code differ, the code is right.

## Process

- One binary, `cmd/worker`, one command per run ([Commands](docs/configuration.md#commands)). The image runs `run` by default.
- `run` calls `loop`: a cycle at start, then one per `SYNC_INTERVAL`. `loop` also writes the heartbeat file and pings `HEALTHCHECK_URL`.
- `once` runs one cycle. Its flags become `syncer.Opts`.
- `locked` takes a Postgres advisory lock (`store.TryLock`) around each cycle and around `reset-state`, so two processes never sync at once.
- `syncCycle` runs `syncer.Runner.Cycle`, then passes the cycle's issues to `alert.Notifier.Notify`, unless it was a dry run. A failed cycle goes to `NotifyFailure` instead: a `sync-failed` issue plus the stored ones, unchanged.

## A cycle in code

`Runner.Cycle` in `internal/syncer/run.go`:

1. `compute` reads both sides and plans:
   - `checkAccounts`: the Stremio user id and Trakt user uuid must match the ones pinned in `meta`. The first cycle that isn't a dry run pins them.
   - `readStremio`: `datastoreMeta` gives every library item's `_mtime`. Items whose `_mtime` matches `stremio_snapshot` are read from it; the rest are fetched with `datastoreGet` and decoded. Non-IMDb ids go to `readForeign`.
   - Trakt watched shows and movies.
   - `loadMappings`: each show's episode map from `show_map` and `episode_map`, rebuilt with `mapping.Episodes` once older than `mappingTTL`.
   - `input`: Stremio marks, Trakt plays and `pair_state`, by key (`tt1234567`, `tt1234567:1:5`). `DetectStale` finds marks an outdated copy dropped. Keys with no episode match become issues. Keys Trakt rejected within `missingTTL` (`trakt_missing`) are left out.
   - `refreshMisses`: rebuilds the maps of shows with misses, then `input` runs again.
   - `Diff` (`diff.go`): the decision for each key.
   - `hold`: removals wait while a show's episode lists don't line up.
   - `Guard` (`diff.go`): the delete guard, off with `--allow-deletes`.
   - `plan`: Stremio edits per item, hidden entries to create, removed entries to keep alive.
2. `apply`, skipped on `--dry-run`:
   - `write`: Trakt removals, Trakt adds, then `writeStremio`, which re-reads each item and leaves any whose `_mtime` moved.
   - `save`: `pair_state`, `stremio_snapshot` and `trakt_missing`, for what was applied. It runs even when `write` fails.
3. `kitsuPass` (`kitsu.go`), only when `Runner.Kitsu` is set and the steps above didn't fail. If it fails, that's a `kitsu-pass` issue, never an error from `Cycle`. If every addon request fails and no entry was served from a cache younger than `kitsuTTL`, it raises `kitsu-addon`. Its pure planning functions (`KitsuMapping`, `PlanKitsuPush`, `KitsuPull`) are in `kitsudiff.go`.
4. Issues from every step go out in `Report.Issues`.

## Packages

- `cmd/worker`: the commands (`ignore` in `ignore.go`), the `run` loop, the lock, the heartbeat file and healthcheck ping. `newRunner` wires the clients into a `syncer.Runner`.
- `internal/syncer`: the cycle and the Kitsu pass. Pure decisions in `diff.go` and `kitsudiff.go`.
- `internal/stremio`: Stremio datastore client and the library `Item`.
- `internal/bitfield`: Stremio's watched bitfield for series.
- `internal/cinemeta`: Cinemeta client, episode lists and their order.
- `internal/trakt`: Trakt client: auth, token refresh, watched lists, show lookup, seasons, history.
- `internal/mapping`: `Episodes` matches Cinemeta episodes to Trakt episodes.
- `internal/kitsu`: Kitsu addon client.
- `internal/alert`: issues, when they're due, the message text, the Telegram sender.
- `internal/store`: Postgres through pgx: migrations, every table, the advisory lock, `Reset`.
- `internal/config`: environment variables into `Config`, with defaults and checks.

## Database

Migrations are `internal/store/migrations/*.sql`, embedded in the binary. `Store.Migrate` applies new ones in name order and records them in `schema_migrations`.

- `trakt_token`: Trakt access and refresh tokens and their expiry. One row.
- `show_map`: IMDb show id to Trakt show id, and when its episodes were last mapped.
- `episode_map`: Stremio episode id to Trakt episode id, season and number, and how it matched (`tvdb`, `airdate`, `title`, `number`).
- `pair_state`: per movie or episode key, the last agreed watched state and Trakt play count.
- `stremio_snapshot`: per IMDb library item, the `_mtime`, marks (column `ticks`) and removed flag as last read or written.
- `trakt_missing`: keys Trakt returned as `not_found` when added, and when.
- `ignored`: ignore keys and when they were added.
- `issues`: open issues that aren't ignored, as of the last cycle that wasn't a dry run, with first-seen and last-alerted times. A failed cycle only adds or updates `sync-failed`.
- `kitsu_state`: per Kitsu or MAL entry, its marks, marks not synced yet (`pending`), and the Trakt keys it has seen (`trakt`).
- `meta`: key/value. Holds the pinned accounts, `stremio_user` and `trakt_user`.

`Store.Reset` (`reset-state`) empties `pair_state`, `stremio_snapshot`, `trakt_missing`, `issues` and `kitsu_state`.

## External services

Each client takes a `BaseURL`; tests point it at an `httptest` server.

### Stremio

- `internal/stremio` POSTs `getUser` for the user id (`_id`), and `datastoreMeta`, `datastoreGet` and `datastorePut` on the `libraryItem` collection, with the auth key in the body ([source](https://github.com/Stremio/stremio-core/blob/5cddc90aa0a4ad28184422963a2aad42b63fe72c/src/types/api/request.rs#L462-L509)).
- `Meta` accepts an `_mtime` as epoch milliseconds or as a time string.
- `Item` keeps every JSON field it doesn't know and writes it back.
- A movie is watched when `state.timesWatched` is above 0 ([source](https://github.com/Stremio/stremio-core/blob/5cddc90aa0a4ad28184422963a2aad42b63fe72c/src/types/library/library_item.rs#L71-L74)).
- A series' marks are the `state.watched` bitfield, `<anchor video id>:<anchor length>:<bits>` ([source](https://github.com/Stremio/stremio-core/blob/5cddc90aa0a4ad28184422963a2aad42b63fe72c/stremio-watched-bitfield/src/watched_bitfield.rs#L14)). Bits follow `cinemeta.Meta.VideoIDs` (season, episode, release date), shifted by the anchor when the list changed.
- Stremio reads a field whose anchor video is gone as blank ([source](https://github.com/Stremio/stremio-core/blob/5cddc90aa0a4ad28184422963a2aad42b63fe72c/stremio-watched-bitfield/src/watched_bitfield.rs#L163-L199)). `decode` in `run.go` refuses such a field when it has marks, so it can't read as a mass un-mark.

### Cinemeta

- `internal/cinemeta` GETs `/meta/{type}/{id}.json`. A 404 gives an empty `Meta`, which the sync treats as not in Cinemeta.
- Episode numbers come from `episode` or `number`, air dates from `released` or `firstAired`. `tvdb_id` may be a number or a string; the client takes either.

### Trakt

- `internal/trakt` calls `api.trakt.tv`, and `auth.trakt.tv` for OAuth ([API reference](https://developer.trakt.tv/)).
- `Authorize` runs the OAuth code flow with PKCE and a pasted-back redirect URL. The client secret is sent only when set.
- The token is refreshed when it's under an hour from expiry, and once on a 401. A rejected refresh fails with "run `worker auth` again".
- POSTs go at least 1 second apart. A 429 is retried after its `Retry-After` (at least 1 second), up to 5 times.
- History add and remove send episodes by Trakt episode id from `episode_map`, movies by IMDb id. Items an add returns under `not_found` go to `trakt_missing`.
- Watched lists are paged by `X-Pagination-Page-Count`, up to 200 pages.
- `UserID` reads `user.ids.uuid` from `GET /users/settings` ([source](https://github.com/trakt/trakt-api/blob/master/projects/api/src/contracts/users/schema/response/settingsResponseSchema.ts)).

### Kitsu addon

- `internal/kitsu` GETs `{KITSU_ADDON_URL}/meta/{type}/{id}.json` with its own 20 second timeout.
- Requests send `User-Agent: trakt-stremio-sync/0.1`. The addon may refuse Go's default agent.
- A 404 comes back as not found, any other non-200 status as a `StatusError`.
- In `kitsuRun.fetch`, a status under 502 fails only that entry. A status of 502 or more, or any other error, also stops addon calls for the rest of the cycle. The addon may answer a `mal:` id it can't resolve with a 500, so that must not stop the pass.
- A video maps to IMDb through `imdb_id` (or the meta's), `imdbSeason` and `imdbEpisode`. A video without both numbers is unmapped. `KitsuMapping` then checks it against Cinemeta.
- Resolved entries are cached in memory on `syncer.Kitsu` (`kitsuTTL`), so a restart or `once` fetches them again. A series entry about to be written is fetched again first, bypassing the cache.
- Errors leave out the request URL (`unwrapURL`).

## Tests

- `internal/syncer` needs no network or database. `run_test.go` has in-memory fakes for every interface `Runner` takes (`fakeStremio`, `fakeTrakt`, `fakeCinemeta`, `memStore`), and `kitsu_test.go` adds `fakeKitsu`.
- The HTTP clients (`stremio`, `trakt`, `cinemeta`, `kitsu`, `alert.Telegram`) run against `httptest` servers.
- `internal/cinemeta/testdata/` and `internal/kitsu/testdata/` hold recorded responses the client tests parse.
- `internal/store` and some `cmd/worker` tests run on real Postgres from `TEST_DATABASE_URL` and skip without it. Setup: [Dev setup](CONTRIBUTING.md#dev-setup).
