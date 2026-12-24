# How it works

Settings named here go in `.env`, see [Configuration](configuration.md#environment-variables).

## A sync cycle

1. Read both sides: your Stremio library and your whole Trakt watched list.
2. Match Stremio and Trakt episodes for every watched show (see [episode matching](#episode-matching)).
3. Compare each movie and episode on both sides with the last state they agreed on, and plan the changes.
4. Apply them: Trakt removals, Trakt adds, then Stremio. A Stremio entry that changed during the cycle is left for the next one.
5. Save the new agreed state for what was applied.
6. Run the [Kitsu pass](#kitsu-and-mal-entries), only if the steps above succeeded.
7. Send the [alerts](#alerts) that are due.

- Steps 1 to 5 are the main sync. It syncs the library entries with IMDb ids, like `tt1234567`: IMDb entries for short.
- `run` starts a cycle every `SYNC_INTERVAL`. Only one sync runs at a time, see [Commands](configuration.md#commands).
- A failed read writes nothing. A failed write keeps what was already applied, and the next cycle does the rest without adding plays twice.
- The first cycle that isn't a dry run remembers the Stremio and Trakt accounts it synced. A later cycle, dry runs included, that finds another account on either side fails before step 1 with `stremio account changed` or `trakt account changed` ([Troubleshooting](troubleshooting.md#accounts)).

## Sync rules

The worker keeps, in its database, the last watched state both sides agreed on for every movie and episode: the agreed state. Each cycle compares both sides with it.

Logs, alerts and commands name a movie by its IMDb id, like `tt1234567`, and an episode as `tt1234567:1:5` (season 1, episode 5). These are keys.

- **Union first.** A movie or episode with no agreed state is marked watched on whichever side lacks it. Nothing is removed, so lost or empty state never un-marks anything. On the first run, and on the first cycle after `reset-state`, that's everything.
- **Un-marks mirror.** Once a movie or episode is agreed watched, un-marking it in Stremio removes it from your Trakt history, and removing all its plays on Trakt un-marks it in Stremio, so both sides keep the same watched state.
- **Both changed: watched wins.** If you un-mark an episode in Stremio but it got a new play on Trakt since the last cycle, it stays watched and is marked again in Stremio. Mirroring the un-mark would delete that new play too.
- **Outdated copies.** Stremio apps upload a whole library entry on every change ([source](https://github.com/Stremio/stremio-core/blob/5cddc90aa0a4ad28184422963a2aad42b63fe72c/src/models/ctx/update_library.rs#L223-L250)), so a device that hasn't synced lately can overwrite newer marks with its old copy. When a Stremio change drops marks:
  - If it also adds a mark, it's an outdated copy and the dropped marks are restored.
  - If it only drops marks, it's a real un-mark when they are one episode, a run of consecutive episodes in one season, or every marked episode of one season: the shapes of a deliberate un-mark, like clearing episodes that autoplayed while you slept. Any other shape counts as an outdated copy and is restored.
  - The cost: an old copy whose dropped marks fit one of those shapes is mirrored as an un-mark. Mark the episodes watched again to fix it.
- **Trakt-only titles.** A movie or show watched on Trakt with no entry in your Stremio library gets a hidden entry that holds its marks. It's flagged as removed, so nothing appears in your Library uninvited ([source](https://github.com/Stremio/stremio-core/blob/5cddc90aa0a4ad28184422963a2aad42b63fe72c/src/models/library_with_filters.rs#L44-L49)).
  - Removed IMDb entries that hold marks, these included, are re-saved before their last change turns a year old, because Stremio stops syncing removed entries past that age ([source](https://github.com/Stremio/stremio-core/blob/5cddc90aa0a4ad28184422963a2aad42b63fe72c/src/types/library/library_item.rs#L49-L53)). Removed Kitsu and MAL entries aren't.

### Delete guard

If a cycle would remove more than `DELETE_LIMIT` marks, Stremio and Trakt together, it holds every removal and applies the rest, so a mapping bug or lost data never un-marks either side in bulk. It logs the held keys and raises a `guard` alert.

The held removals come back each cycle until you act:

- They're what you meant: check them with `once --dry-run --allow-deletes`, then apply them with `once --allow-deletes`. That applies every removal pending at that moment, new ones included.
- They aren't because one side lost its data: run `reset-state`. It resends Kitsu and MAL marks too, see [Commands](configuration.md#commands).
- They aren't because a cycle ran against the wrong account: don't reset, follow **Cycles ran with the wrong account** in [Troubleshooting](troubleshooting.md#sync-results).

### Episode matching

Stremio marks episodes against the episode list of Cinemeta, Stremio's own metadata addon ([source](https://github.com/Stremio/stremio-core/blob/5cddc90aa0a4ad28184422963a2aad42b63fe72c/src/constants.rs#L111-L114)). Cinemeta and Trakt don't always number episodes the same way, anime especially. Episodes match one to one, in this order:

1. TVDB episode id.
2. Air date, within a day, only when exactly one episode on each side fits.
3. Air date, within a day, plus the same title, only when exactly one episode on each side fits.
4. Same season and number, unless both air dates exist and are more than 3 days apart.

- Anything left is never guessed, since a wrong match would mark or remove the wrong episode. It's reported as an [issue](#alerts).
- Episode lists are cached for 24 hours, and fetched again early (at most every 30 minutes) when something doesn't match.
- Removals for a show are held, and show up as an issue, as long as its episode lists don't line up: an un-mark going to Stremio waits while any of the show's watched Trakt episodes has no Stremio match, and a removal going to Trakt waits while Cinemeta doesn't list that episode. That can last indefinitely, for example with a watched Trakt special that has no counterpart.

## Kitsu and MAL entries

Anime added through the Kitsu addon lives on library entries with `kitsu:` or `mal:` ids. They sync through the IMDb episodes and movies the addon maps them to, in a separate pass after the [main sync](#a-sync-cycle). `KITSU_SYNC` turns it off.

- **Episode mapping.** The addon maps each episode to an IMDb episode. A mapping is used only if Cinemeta (Stremio's metadata addon, see [episode matching](#episode-matching)) has that episode and the two air dates, when both exist, are within 31 days. That keeps out placeholder episodes the addon may list (guessed numbers sharing one date). Movies map by IMDb id. From there, episode matching finds the Trakt episode.
- **Marks only, both ways.** A mark on a Kitsu entry is added to Trakt, and a Trakt play is marked on the entry. Un-marks never travel in either direction, and the pass never removes anything.
- **All marks first, then only new ones.** The first time the pass sees an entry (or after `reset-state`), every mark goes both ways. After that only marks new since the last cycle travel, so a stale Kitsu mark never undoes a deliberate un-mark on Trakt or on the [IMDb entry](#a-sync-cycle).
- **Several entries.** A Trakt play is marked on every Kitsu or MAL entry it maps to, removed entries included. A mark on a Kitsu entry reaches the IMDb entry one cycle later, through Trakt, because the pass runs after the main sync and leaves it untouched.
- **Outdated copies.** Stremio apps upload the whole entry on every change, as with [IMDb entries](#sync-rules), so a change to a Kitsu entry that both adds and drops marks is an outdated copy from another device. Its new marks still reach Trakt, and its dropped marks that are watched on Trakt are marked again. A change that only drops marks is a real un-mark, whatever its shape, and isn't undone.
- **Add guard.** If a cycle has more than `KITSU_ADD_LIMIT` new Trakt adds, it holds all of them and raises a `kitsu-guard` alert, so a mass add to your Trakt history waits for your review, like the [delete guard](#delete-guard). The rest of the pass still runs, and the held marks travel once you let them: raise the limit, or apply them with `once --allow-adds`.
- **Addon down.** The Kitsu pass never breaks or delays the main sync, which still runs. An entry the addon (or Cinemeta) can't serve uses data the worker fetched earlier, if it has some, or is skipped with a warning and tried again next cycle. A `mal:` id the addon answers with an error is skipped this way every cycle and raises no alert of its own. If every request to the addon in a cycle fails, for example when it's down or refuses the worker, and no entry has addon data from the last 12 hours, that's a `kitsu-addon` [issue](#alerts). A Trakt, Stremio, Cinemeta or database error anywhere else in the pass skips the whole pass for that cycle and raises a `kitsu-pass` [issue](#alerts).
- **Timing.** The worker caches the addon's data for 12 hours, so:
  - A Trakt play of an episode the addon added since its last fetch can take up to 12 hours to be marked on a Kitsu entry.
  - A new Kitsu mark can take up to 30 minutes to reach Trakt while episode matching refreshes, or up to 12 hours if the addon listed the episode before Cinemeta had it.

## Alerts

Problems that need you are collected each cycle as issues:

- an episode watched on one side with no matching episode on the other
- a watched Kitsu or MAL episode with no IMDb episode or Trakt episode to sync to
- a watched Stremio movie or series the Kitsu addon can't resolve, or one with another non-IMDb id
- a watched series whose Stremio marks don't line up with Cinemeta's (or the Kitsu addon's) episode list
- a watched Trakt movie with no IMDb id
- something Trakt doesn't recognise when it's added (tried again after 7 days)
- a title watched on Trakt that Cinemeta doesn't have, or a mark that can't be applied in Stremio
- a removal held because a show's episode lists don't line up
- the delete guard holding removals
- the Kitsu add guard holding Trakt adds
- the Kitsu addon failing every request in a cycle, with no entry fetched in the last 12 hours
- the Kitsu pass failing (details in the worker log)
- sync cycles failing, with the latest error (`sync-failed`). Until a cycle succeeds, the other issues stay as they were.

When they alert:

- An issue alerts once it has been open for `ALERT_DELAY`, so problems that sort themselves out stay quiet, like an episode that reaches Trakt before Cinemeta lists it.
- While it stays open, it repeats every `ALERT_INTERVAL`.
- Both guards skip the delay and alert in the cycle they trip.
- An issue that clears and comes back later counts as new.
- Alerts go out at the end of each cycle in `run` and `once`, failed ones included, but not after a [dry run](configuration.md#commands).

The message:

- All due issues go in one message, each (except the guards) with the command that ignores it.
- Long lists are cut to 3 per show, with a line to ignore the rest of that show, and to 20 in total, then trimmed further if they don't fit one Telegram message. A pointer to `ignore list` covers the rest. Cut issues count as sent, so check `ignore list` for them.
- If a send fails, the worker logs a warning and tries again next cycle.
- Without Telegram, due issues are logged as `needs attention` warnings on the same schedule.

## Ignoring issues

- Ignoring stops an issue's alerts. It doesn't change what syncs: a held removal stays held.
- You can ignore one issue by the key its alert's ignore line shows, like `tt1234567:1:5`.
- Or a whole show or item id, like `tt1234567` or `kitsu:1234`. That covers every issue under it, about the Stremio side or the Trakt side.
- You can add a key before it ever shows up.
- `guard`, `kitsu-guard` and `sync-failed` can't be ignored: held removals or adds, or a failing sync, need action.
- `ignore add`, `ignore remove` and `ignore list`: see [Commands](configuration.md#commands).

## Caveats

- Un-marking in Stremio removes every Trakt play of that episode or movie, rewatches included ([source](https://github.com/trakt/trakt-api/blob/d228bb3489d00b94cbdb6d196142099e94808bf1/projects/api/src/contracts/sync/index.ts#L296-L301)). Marking it watched again adds one new play with a new date: the original dates and rewatches don't come back.
- One Stremio account and one Trakt account per install, and each account in one install only. See [More than one account](setup.md#more-than-one-account).
- A change can take up to one `SYNC_INTERVAL`, plus the cycle's own run time, to reach the other side. A newly aired episode can take longer, until Cinemeta lists it and the early re-fetch picks it up ([episode matching](#episode-matching)).
- The worker syncs watched marks, it doesn't scrobble. With Stremio's own Trakt integration disconnected, "watching now" on Trakt may no longer show what you play in Stremio.
- Specials and split episodes with no counterpart on the other side can't sync. They show up as issues; ignore the ones you don't care about.
- Series sync per episode. Stremio's watched button for a whole series may set a flag on the series rather than mark its episodes, and that flag doesn't sync. Mark the episodes instead.
- A play added to Trakt from Stremio is dated with the entry's last-watched time in Stremio, or the sync time when there's none, so episodes of one show added in the same cycle share one date.

## Not planned

These are not planned. To propose one anyway, see [Before you start](../CONTRIBUTING.md#before-you-start).

- **Ratings, watchlist, collection, playback progress.** Out of scope: built for watched history.
- **Kitsu un-marks.** The Kitsu pass only adds, so it can never remove history.
- **Other non-IMDb ids** (anything but Kitsu and MAL). No mapping source is wired in for them.
- **Several users per install.** Out of scope.
- **A hosted service.** It would hold people's Stremio keys, which are full account access.
- **A web UI.** Out of scope.
