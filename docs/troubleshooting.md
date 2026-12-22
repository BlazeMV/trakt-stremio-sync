# Troubleshooting

Each entry gives what you see, the cause and the fix. Settings named here go in `.env`, see [Configuration](configuration.md#environment-variables).

## Reading the logs

- `docker compose logs -f worker` follows the worker. For the last day's warnings and errors only: `docker compose logs --since 24h worker | grep -E 'level=(WARN|ERROR)'`.
- To find a title's lines, search for its id: `docker compose logs worker | grep tt1234567`.
- Recreating the worker, as an update or a `.env` change does, starts a new log: lines from before are gone. To keep them, save them first, outside the repo folder: `docker compose logs worker > ~/worker.log`.
- When `docker compose up` stops because `migrate` failed, its error is in `docker compose logs migrate`.
- One-off commands like `once` and `auth` log only to your terminal. A failed one logs `<command> failed`, for example `once failed`, with the reason in `err`.
- In the sync loop, a failed cycle logs `cycle failed` with the reason in `err`.
- Each cycle ends with a `cycle done` line of counts, plus `kitsu done` when the Kitsu pass ran. What the counts mean: [Reading the dry run](setup.md#reading-the-dry-run).
- `applying` and `kitsu applying` lines show what a cycle changes, one line per movie or show, with the same keys as the dry run's `would apply`.
- Without Telegram, due issues show up as `needs attention` warnings ([Alerts](how-it-works.md#alerts)).

## Startup and config

The running worker reads `.env` when it's created. After you change `.env` on an install that's already running, run `docker compose up -d --force-recreate worker`. During first setup, don't start the worker: go back to the [First sync](setup.md#first-sync) step you were on.

**`missing env: ...`, or compose stops with `set POSTGRES_PASSWORD in .env`**

- Cause: a required variable is empty. The error names it.
- Fix: fill it in, see [Environment variables](configuration.md#environment-variables).

**An error that starts with a variable name, like `SYNC_INTERVAL: 30s is under 1m` or `DELETE_LIMIT: want a whole number of at least 1, got "abc"`**

- Cause: that value is malformed or out of range. Every command checks all values, `migrate` and `healthcheck` included.
- Fix: correct it, see [Environment variables](configuration.md#environment-variables).

**`TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID: set both or neither`**

- Cause: only one of them is set.
- Fix: set both as [Telegram](setup.md#telegram) says, or clear both to turn alerts off.

**Commands in a second install's folder act on the first install**

For example, `docker compose ps` there lists the first install's containers, or commands fail with `password authentication failed for user "sync"`.

Same `POSTGRES_PASSWORD` in both `.env` files? Then those commands reached the first install's database, and its worker may be running with the second install's values right now. Its cycles fail with `stremio account changed` or `trakt account changed` instead of syncing. If you ran `auth` in the second folder, it replaced the first install's Trakt link: run `auth` in the first folder with the first install's Trakt account.

- Cause: that folder's `.env` has no `COMPOSE_PROJECT_NAME`, so both folders share one compose project: the same containers and database.
- Fix: add it as [More than one account](setup.md#more-than-one-account) says. Then run `docker compose up -d worker` in the first install's folder, so its containers use its own `.env` again.

**`migrate` or the worker fails with `DATABASE_URL doesn't parse as a URL`, or can't connect to Postgres, and `POSTGRES_PASSWORD` isn't hex**

- Cause: compose puts the password into `DATABASE_URL` unescaped, so characters like `@`, `/` or `%` break the URL.
- Fix: set a hex one, as [First sync](setup.md#first-sync) step 1 shows. Postgres still has the old one, so give it the new one with the `\password` commands in the next entry. Putting the old one back would bring this error back.

**`password authentication failed for user "sync"` after `POSTGRES_PASSWORD` changed**

More than one install on this machine? Rule out **Commands in a second install's folder act on the first install** above first. In the wrong folder, this fix changes the other install's password.

- Cause: Postgres sets the password once, when it creates the database on the first start ([source](https://github.com/docker-library/docs/blob/master/postgres/README.md#environment-variables)). Later changes reach the worker's `DATABASE_URL`, not Postgres.
- Fix: put the old value back, unless it's one that breaks the URL (entry above). Or give Postgres the new one: the second command below asks for it twice and doesn't echo it.
  ```sh
  docker compose up -d --wait postgres
  docker compose exec postgres psql -U sync -c '\password sync'
  ```
  Then, on an install that's already running, start the worker with `docker compose up -d worker`. During first setup, go back to the First sync step you were on instead.

**`another sync is running`**

`once` or `reset-state` fails with it, or the worker logs `another sync is running, skipping this cycle`.

- Cause: another cycle was running at that moment ([Commands](configuration.md#commands)).
- Fix: run the command again when that cycle is done. Or stop the worker first with `docker compose stop worker`, and start it again after, if it was running, with `docker compose up -d worker`.

**`telegram send failed, retrying next cycle`**

- Cause: Telegram refused the message or couldn't be reached. `err` has Telegram's status code and reason, or the network error.
- Fix: check `TELEGRAM_BOT_TOKEN`, `TELEGRAM_CHAT_ID`, and that you sent the bot a message, as [Telegram](setup.md#telegram) says. Then recreate the worker, if it's running: `docker compose up -d --force-recreate worker`. During first setup, go back to the [First sync](setup.md#first-sync) step you were on instead. Alerts that were due go out on the next cycle.

**No alerts arrive, and there's no `telegram send failed` warning**

- Cause: nothing is due yet, or it's ignored ([when issues alert](how-it-works.md#alerts)).
- Fix: `docker compose run --rm worker ignore list` shows what's open. To get alerts sooner, lower `ALERT_DELAY`.

## Accounts

**`stremio getUser:` or `stremio datastoreMeta:` followed by an error message and `(code ...)`**

- Cause: Stremio refused the request, most likely because `STREMIO_AUTH_KEY` stopped working.
- Fix: copy a new key as [Stremio](setup.md#stremio) says.

**`stremio account changed` or `trakt account changed`**

Every cycle and dry run fails with it, and nothing syncs.

- Cause: the database remembers the accounts of the first cycle that wasn't a dry run, and this cycle found another one: a key from another Stremio account in `.env`, `auth` run with another Trakt account, or a second install's folder sharing this database (**Commands in a second install's folder act on the first install** in [Startup and config](#startup-and-config)).
- Fix:
  - A mistake: put the right key in `.env` and run `docker compose up -d --force-recreate worker`, or run `auth` again with the right Trakt account. The next cycle syncs as before.
  - You meant to switch accounts: the saved state belongs to the old pair, so start over. `docker compose down -v` deletes the database, Trakt link and ignore list included. Then follow [First sync](setup.md#first-sync) from step 2.
  - The remembered account is the wrong one, because the first cycle already ran with it: follow **Cycles ran with the wrong account** in [Sync results](#sync-results).

**`trakt: not authorized`**

- Cause: Trakt isn't linked in this database. `auth` never ran here, or the database is new.
- Fix: `docker compose run --rm worker auth`, as [First sync](setup.md#first-sync) step 3 says.

**`auth` fails**

- `trakt auth: state does not match this login`: the URL you pasted belongs to an earlier `auth` run. Run `auth` again and use its new link.
- `trakt auth: nothing pasted` or `trakt auth: no code in the pasted URL`: paste the full URL from the address bar of the page that failed to load.
- `trakt token exchange: status ...`: Trakt refused the code, which may happen when `TRAKT_REDIRECT_URI` or `TRAKT_CLIENT_SECRET` doesn't match the app ([Trakt](setup.md#trakt)). Fix `.env`, then run `auth` again.
- Another `trakt auth:` error: run `auth` again, approve, and paste the whole new URL.

**`trakt refresh rejected`**

- Cause: Trakt refused to renew the worker's access. That may happen when you revoke the app's access on Trakt, or delete the app.
- Fix: run `auth` again. If you deleted the app, first create a new one as [Trakt](setup.md#trakt) says and put its values in `.env`. After `auth`, recreate the worker if it was already running.
- A deleted app may instead show up as `status 403` on every Trakt call. Same fix.

**`trakt: rate limited, retry after ...`**

- Cause: Trakt kept answering 429 (too many requests) through all of the worker's retries.
- Fix: none needed. The next cycle carries on without adding plays twice ([A sync cycle](how-it-works.md#a-sync-cycle)). If it fails every cycle, [report a bug](#reporting-a-bug).

## Sync results

**`docker compose ps` shows the worker as unhealthy**

`docker compose exec worker /worker healthcheck` says `no successful cycle yet` or `last successful cycle ... ago`.

- Cause: no cycle has finished lately. Cycles are failing (`cycle failed`) or skipped (`another sync is running`), or the first cycle is still running ([The first cycle](setup.md#the-first-cycle)).
- Fix: find the error in the log and look it up on this page.

**The ping service reports a failure, or gets no pings**

- Cause: a failed cycle or the delete guard ([`HEALTHCHECK_URL`](configuration.md#environment-variables)); the ping body says which. No pings at all: the worker is down, or its cycles are skipped or stuck.
- Fix: look up that error on this page. For missing pings, check `docker compose ps` and the log.

**A `sync-failed` alert**

- Cause: every cycle has failed for at least `ALERT_DELAY`. The alert shows the latest error, the same as the `cycle failed` lines in the log.
- Fix: look up that error on this page. The alert repeats every `ALERT_INTERVAL` until a cycle succeeds.

**`cycle failed` with an error from `cinemeta`, `stremio` or `trakt`, like `cinemeta tt1234567: status 503` or a timeout**

- Cause: that service didn't answer. The main sync needs all three.
- Fix: none needed if it stops on its own. The next cycle retries and keeps what was already applied ([A sync cycle](how-it-works.md#a-sync-cycle)). If it lasts, check the machine's network. A `stremio` error with a `(code ...)`: see [Accounts](#accounts).

**`delete guard: removals held`, `guarded=true` or a `guard` alert**

- Cause: the [delete guard](how-it-works.md#delete-guard) held this cycle's removals.
- Fix: check the `keys` in the warning, then act as the delete guard rule says. Lost data on one side, or the wrong account: see the next two entries.

**Many marks vanished on one side**

A delete guard with a count close to your whole library, or many `unmark_stremio` or `remove_trakt` keys in `applying` lines. If a key from another Stremio account or `auth` with another Trakt account caused it, see the next entry instead.

- Cause: one side's library or history was emptied. The worker sees that as un-marks.
- Fix:
  1. Don't use `--allow-deletes`.
  2. Run `docker compose run --rm worker reset-state`. The next cycle only adds, so the empty side fills up again. With Kitsu or MAL entries, check what else it resets first: [Commands](configuration.md#commands).
  3. If a cycle's removals were under `DELETE_LIMIT`, they were applied. Its `applying` lines list them, if the log still has them ([Reading the logs](#reading-the-logs)): mark those watched again. Each comes back as a new play ([Caveats](how-it-works.md#caveats)).

**Cycles ran with the wrong account**

You put a key from another Stremio account in `.env`, or ran `auth` with another Trakt account, before the first cycle that wasn't a dry run, and cycles ran. Signs: a delete guard, or `applying` lines for titles that aren't yours. Later account changes fail with `account changed` instead ([Accounts](#accounts)).

- Cause: the worker synced this install's state against the other account. The delete guard holds removals over `DELETE_LIMIT`, but adds and marks went through both ways.
- Fix: don't run `reset-state`, it would keep the other account's marks as yours. Instead:
  1. Stop the worker and save its log, since recreating the worker drops it:
     ```sh
     docker compose stop worker
     docker compose logs worker > ~/wrong-cycles.log
     ```
     Wrong cycles you ran with `once` logged only to your terminal, so they aren't in this file.
  2. Put the right key in `.env`, or run `auth` with the right Trakt account. Then make the worker forget the accounts it remembered from the wrong cycles: `docker compose exec postgres psql -U sync -c 'DELETE FROM meta'`. The next cycle that isn't a dry run remembers the right ones.
  3. Run `docker compose run --rm worker once --dry-run --allow-deletes`. With `--allow-deletes`, removals over `DELETE_LIMIT` show as `would apply` lines too, instead of only in a delete guard warning. Check every change in its `would apply` and `kitsu would apply` lines. Each must do one of these:
     - undo a wrong-cycle change on your own side: `remove_trakt` for their `add_trakt`, `unmark_stremio` for their `mark_stremio` (the wrong cycles' `applying` and `kitsu applying` lines)
     - put back what they removed: `add_trakt` for their `remove_trakt`, `mark_stremio` for their `unmark_stremio`
     - carry something you did yourself, like an episode you un-marked
  4. Fix the rest by hand, so Stremio and Trakt match: marked on both if you watched it, on neither if not. The rest is:
     - any change that fits none of those
     - any title the wrong cycles changed on your side that the dry run leaves alone while Stremio and Trakt still differ on it

     A wrong cycle can change saved state without logging an `applying` line, so one of your own titles can show up here too. Then run the dry run again.
  5. Once every change checks out, apply them with `docker compose run --rm worker once --allow-deletes`. Then `docker compose up -d --force-recreate worker`. During first setup, do [First sync](setup.md#first-sync) steps 5 to 7 before this step, and go on with its step 8 instead of the recreate.
  6. The dry run never undoes these, so undo them by hand:
     - changes the wrong cycles made in the other account: their `mark_stremio` and `unmark_stremio` with another Stremio key, their `add_trakt` and `remove_trakt` with another Trakt account
     - Kitsu marks (`mark` in `kitsu applying` lines)
  7. Titles only the other Stremio account had may now log `skipping library item` with `missing from datastoreMeta` every cycle. To clear that, wait until a dry run shows no `would apply` or `kitsu would apply` lines and no delete guard or `holding removals` warning. Then run `reset-state`: the sides already match, so the next cycle has nothing to add. With Kitsu or MAL entries, check what else it resets first: [Commands](configuration.md#commands).

**`kitsu add guard: Trakt adds held`, `held=true` or a `kitsu-guard` alert**

- Cause: the [Kitsu add guard](how-it-works.md#kitsu-and-mal-entries) held this cycle's Kitsu-driven Trakt adds.
- Fix: check the `keys` in the warning, then let them through as the add guard rule says.

**Unmatched episodes**

`unmatched` above 0 in `cycle done`, and issues like `watched in Stremio, no matching Trakt episode` or `watched on Trakt, no matching Stremio episode` (`no matching IMDb episode` for Kitsu entries).

- Cause: Cinemeta and Trakt, or the Kitsu addon, list that show's episodes differently: specials, split episodes, other numbering. Or a new episode isn't on both lists yet.
- Fix: new episodes usually match once both lists have them, and the alert waits `ALERT_DELAY` for that. [Ignore](how-it-works.md#ignoring-issues) the rest, by key or whole show. How episodes match: [Episode matching](how-it-works.md#episode-matching).

**`removal held: the show's episode lists don't line up`**

The log says `holding removals while episode lists don't line up`.

- Cause: the show's episode lists don't line up, so its removals are held ([Episode matching](how-it-works.md#episode-matching)).
- Fix: it clears if the lists line up after they're fetched again. If it stays:
  - You un-marked or removed the episode on purpose: do the same by hand on the other side.
  - You didn't: mark it watched again where it was un-marked, and the held removal goes away.
  - Ignoring its key only stops the alert. The removal stays held, so the two sides keep differing on it.

**`only IMDb ids can sync`**

- Cause: the entry has an id from another addon, not an IMDb (`tt`) id. Kitsu and MAL entries say this too when `KITSU_SYNC=false`, or when the Kitsu addon can't map them.
- Fix: [ignore](how-it-works.md#ignoring-issues) it, or add the title again from Stremio's own search, which may find its IMDb entry, and mark it watched there.

**`episode list doesn't match Cinemeta` or `episode list doesn't match the Kitsu addon`**

The log may also say `skipping library item` with `watched state unreadable against cinemeta videos`, or `watched state unreadable, not writing`.

- Cause: Stremio's watched data for that series can't be read against the current episode list, Cinemeta's or the Kitsu addon's. It's anchored to an episode the list doesn't have, the list is missing, or the data is malformed. The worker can't tell which episodes are marked, so it skips the item.
- Fix: nothing in this tool changes it. The list can change upstream, and the item is checked again every cycle. If it lasts, [ignore](how-it-works.md#ignoring-issues) its id, like `tt1234567` or `kitsu:1234`.

**`Trakt doesn't recognise it`**

The log may say `trakt does not know these, not recording them`.

- Cause: Trakt didn't find that id when the worker added it ([Alerts](how-it-works.md#alerts)).
- Fix: none, or [ignore](how-it-works.md#ignoring-issues) it.

**Warnings that start with `kitsu addon unavailable` or `kitsu entries not refreshed`**

- Cause: the Kitsu addon or Cinemeta didn't answer for those entries. `err`, where there is one, says which.
- Fix: none needed. The main sync isn't affected, and the entries are tried again next cycle ([Kitsu and MAL entries](how-it-works.md#kitsu-and-mal-entries)).
- One `mal:` id that warns every cycle while the rest sync: the addon answers it with an error, and it's skipped every cycle by design (same link). If every entry warns every cycle, see the next entry.

**A `kitsu-addon` alert**

- Cause: every request to the Kitsu addon failed, and no entry had addon data from the last 12 hours, for the whole `ALERT_DELAY`. The `kitsu addon unavailable` and `kitsu entries not refreshed` warnings show the `err`: a `status` of 403 or 429 means the addon refuses or rate-limits the worker, 502 to 504 or a network error means it's down or unreachable.
- Fix: check `KITSU_ADDON_URL`, and that the addon loads in a browser. Entries the worker fetched before keep syncing from that data until the worker restarts. The rest wait for the addon.

**`kitsu pass skipped this cycle`, `failed=true` or a `kitsu-pass` alert**

- Cause: Trakt, Stremio, Cinemeta or the database failed during the Kitsu pass. `err` says which.
- Fix: none needed if it stops on its own. The pass runs again next cycle. If it fails every cycle, [report a bug](#reporting-a-bug) with that line.

**An episode you un-marked in Stremio comes back**

Find the title's `applying` line ([Reading the logs](#reading-the-logs)):

- The episode is under `mark_stremio`: the worker marked it again.
  - It got a new Trakt play since the last cycle, so watched wins ([Sync rules](how-it-works.md#sync-rules)). Often from a scrobbler, like Stremio's own Trakt integration if it's still connected ([Stremio](setup.md#stremio)). Un-mark it again.
  - Or Stremio's change looked like an outdated copy, for example it also marked another episode ([Sync rules](how-it-works.md#sync-rules)). Un-mark it again on its own.
- The episode is under `add_trakt`: a device that hadn't synced uploaded an old copy with it still marked. Un-mark it again once that device has synced.

**An episode you removed on Trakt stays marked in Stremio**

- Cause: it still has another play on Trakt, and only removing every play un-marks it ([Sync rules](how-it-works.md#sync-rules)). Two scrobblers on one player leave a second play.
- Fix: remove every play of it on Trakt.
- If the log says `holding removals while episode lists don't line up`, see that entry above.

**A marked episode or movie gets un-marked on both sides**

Find the title's `applying` line ([Reading the logs](#reading-the-logs)):

- Under `remove_trakt`: Stremio dropped the mark in a shape that looks like a deliberate un-mark, for example an outdated copy from a device that hadn't synced ([Sync rules](how-it-works.md#sync-rules)). Mark it watched again.
- Under `unmark_stremio`: all its plays were removed on Trakt, by you or another app with access to your Trakt account. Mark it watched again.

Marking it again adds a new play, not the old ones ([Caveats](how-it-works.md#caveats)).

**Episodes you didn't watch are marked, or show as `mark_stremio` in a dry run**

- Cause: Trakt has a play of that episode that you didn't make. Stremio's own Trakt integration may add those on shows Trakt numbers differently ([Stremio](setup.md#stremio)). Or the worker matched the wrong episode.
- Fix:
  1. Disconnect Stremio's integration, if it's still connected ([Stremio](setup.md#stremio) step 2).
  2. On Trakt, remove the plays you didn't make. Trakt may list that episode under another season or number: find it by its title or air date. If a cycle already marked the episode in Stremio, removing every play of it un-marks it there on the next cycle ([Sync rules](how-it-works.md#sync-rules)). If the log says `holding removals while episode lists don't line up` for it instead, un-mark it in Stremio by hand.
  3. If every play on Trakt is one you made, the worker matched the wrong episode: [report a bug](#reporting-a-bug).

**Duplicate plays on Trakt**

- Cause: something else also sends your watches to Trakt: Stremio's own Trakt integration still connected, or two scrobblers on one player. The worker only adds a play when Trakt has none.
- Fix: disconnect Stremio's integration ([Stremio](setup.md#stremio)), and keep one scrobbler per player ([Other players](setup.md#other-players)). Then remove the extra plays on Trakt but keep one: removing all of them un-marks it in Stremio.

**Un-marking a Kitsu or MAL entry doesn't reach Trakt**

- Cause: the Kitsu pass only adds marks ([Kitsu and MAL entries](how-it-works.md#kitsu-and-mal-entries)).
- Fix: remove it on Trakt too. Its IMDb entry in Stremio, if marked, follows on the next cycle.

## Reporting a bug

Security problem? Report it privately, not as an issue: see [SECURITY.md](../SECURITY.md#reporting).

Check the [open issues](https://github.com/BlazeMV/trakt-stremio-sync/issues) first, then open a [bug report](https://github.com/BlazeMV/trakt-stremio-sync/issues/new?template=bug.yml). Include:

- the commit you run, see [Updating](setup.md#updating)
- what you did, what you expected and what happened
- the log lines around it: `cycle done`, `kitsu done` and every `WARN` or `ERROR` line
- settings you changed from the defaults, secrets left out
- for a wrong match, the IMDb id and episode keys, like `tt1234567:1:5`

Before you post, remove everything listed under [What's sensitive](../SECURITY.md#whats-sensitive).

- Never paste `.env` whole.
- Never post a database dump, like the `sync.sql` from [Moving to another machine](setup.md#moving-to-another-machine).
- Log lines name the titles you watch: trim the ones you'd rather keep private.
