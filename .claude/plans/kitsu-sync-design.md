# Kitsu sync: design

## Intent

Anime watched in Stremio through the Kitsu addon never reaches Trakt today. It lives on library entries with `kitsu:` or `mal:` ids, and the worker only alerts "only IMDb ids can sync". Those marks should reach Trakt, and Trakt plays (from other players) should show on those entries too.

## Goals

- Stremio → Trakt: an episode or movie marked watched on a Kitsu/MAL entry gets marked watched on Trakt, under the IMDb title the addon maps it to.
- Trakt → Stremio: an episode or movie watched on Trakt gets marked watched on every existing Kitsu/MAL entry it maps to, including entries removed from the library.
- First run unions both ways. After that only new marks travel, in either direction.
- Kitsu episodes that can't be mapped alert like other unmatched items.

## Non-goals

- Un-mark mirroring for Kitsu entries, either way. Un-marking stays manual on both sides.
- Creating Kitsu entries in Stremio.
- Changing the IMDb sync (diff, delete guard, hidden entries, pair state).
- Anime databases other than what the addon resolves.

## Anti-goals

- The Kitsu pass never removes anything from Trakt or Stremio.
- It never breaks, blocks or delays the IMDb sync: an addon error skips only that entry (cached result used when present); any other Kitsu error skips the pass for this cycle; the cycle still succeeds.
- It never marks a guessed episode: only explicit addon mappings are used.
- An un-mark done on purpose (on the IMDb entry or on Trakt) must not be undone by a stale Kitsu mark: that is why only new marks travel.

## Approaches

- A. Fold Kitsu entries into the existing diff as extra Stremio sources per IMDb show. One pipeline, but every rule (un-mark mirroring, delete guard, pair state) assumes one Stremio item per show and would need Kitsu add-only exceptions inside proven code.
- B. **Chosen:** a separate Kitsu pass after each successful cycle, with its own state. Reuses the clients, the IMDb → Trakt episode matching and the alerts; leaves the IMDb sync untouched; easy to switch off. Cost: a second, smaller diff, and a Kitsu mark reaches the IMDb entry one cycle later (via Trakt).

## Decided

- Direction: two-way marks, no un-marks (owner).
- Trakt → Stremio targets: every existing Kitsu/MAL entry, removed ones included (owner).
- Separate pass (owner).
- Mapping source: the Kitsu addon's meta (`https://anime-kitsu.strem.fun/meta/{type}/{id}.json`): `imdb_id` on the meta, and per video `imdbSeason` / `imdbEpisode`. Movies map by `imdb_id`. `mal:` ids resolve to the matching Kitsu entry. Cached like Cinemeta. (my call)
- Mapping check (owner): an addon mapping is used only if the IMDb episode exists in Cinemeta and its air date is within 31 days of the addon's date for that video (when both have one). Otherwise the episode alerts as unmatched and doesn't sync. This blocks the addon's placeholder episodes (extrapolated numbers, one shared date).
- Add cap (owner): at most `KITSU_ADD_LIMIT` (default 50) Kitsu-driven Trakt adds per cycle. Over the cap: all Kitsu Trakt adds that cycle are held, a guard issue alerts (no delay, like the delete guard), and the rest of the pass runs. Raise the limit or run `once --allow-adds` to let a large first run through. (cap value and flag name: my call)
- From IMDb to Trakt: the existing show mapping (TVDB, then air date, then number). Kitsu-only shows (no IMDb entry in the library) get a show map the same way. (my call)
- New = not seen in the Kitsu pass's own state at the previous cycle. Its state per entry records what it last saw on each side. (my call)
- Outdated copies (owner): a Kitsu entry change that both adds and drops marks is an outdated copy from another device. Its added marks count as new and go to Trakt, and its dropped marks whose IMDb episode is watched on Trakt are marked again on the entry. A change that only drops marks is a deliberate un-mark and is never restored. A change that only adds marks counts as new, so a stale copy that only re-adds can still re-mark, as it can for IMDb entries today.
- Runs inside the sync lock, after the IMDb cycle, only when that cycle succeeded; `--dry-run` logs what it would do and writes nothing. (my call)
- Writes: Trakt history adds (batched, same client); Stremio entry updates re-encode the watched field against the addon's video list and keep every other field. An entry changed during the cycle is skipped until next cycle. (my call)
- Alerts:
  - A watched Kitsu episode with no IMDb mapping: unmatched issue, grouped by the entry id.
  - A Kitsu entry the addon can't resolve: keeps today's "only IMDb ids can sync" issue.
  - Resolvable entries no longer raise "only IMDb ids can sync".
  - A Kitsu pass that fails: `kitsu-pass` issue, normal delay, cleared by the next successful pass.
  - The "watched" check counts marked episodes only; a bare play count on a series no longer counts. (my call)
- Config: `KITSU_SYNC` (default on), `KITSU_ADDON_URL` (default above), `KITSU_ADD_LIMIT` (default 50). (my call)
- `reset-state` clears the Kitsu state too. (my call)

## Left to the builder

- State table shape, batching sizes, cache TTL, log wording.
- How the pass gets the cycle's Trakt watched view (reuse the cycle's read or re-read).

## Done when

- A dry run on a real library proposes Trakt adds only for titles Trakt lacks and Stremio marks only on Kitsu/MAL entries (checked with the owner before any real run).
- Un-marking an episode on Trakt is not undone by its Kitsu copy on the next cycle.
- Addon unreachable: IMDb sync completes, Kitsu pass warns and skips.
- Tests cover mapping, the date check, the add cap, both directions, first-run union, only-new-marks, outdated copies, unmapped alert, skip on error.
- README updated (how it works, config, limitations).
