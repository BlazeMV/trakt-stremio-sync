# Setup

You need Docker with Compose, a Stremio account and a Trakt account. Set up [Trakt](#trakt) and [Stremio](#stremio), then run the [first sync](#first-sync). The other sections are optional or for later.

Settings named here go in `.env`, see [Configuration](configuration.md#environment-variables).

## Trakt

- A free account works. Free accounts can connect two community apps, and official Trakt apps don't count ([source](https://github.com/trakt/trakt-api/discussions/943)). This worker takes one. If `auth` fails while you're at that limit, disconnecting another app on Trakt may fix it.
- Create an API app at https://developer.trakt.tv/apps. It takes a one-time GitHub verification, not VIP ([source](https://roadmap.trakt.tv/changelog/rocket-trakt-product-update-october-2026)).
  - Redirect URI: `http://localhost`, the worker's default (Trakt accepts it, as of December 2026). If you use another one, set `TRAKT_REDIRECT_URI` to match.
  - The form may ask for more, like a name, JavaScript origins, and `/checkin` and `/scrobble` permissions. The worker uses neither endpoint, so those permissions can stay off.
  - Copy its client id into `TRAKT_CLIENT_ID`.
  - Newer apps get no client secret (as of December 2026). If yours has one, copy it into `TRAKT_CLIENT_SECRET`.
- You link your account later, with `auth` in the [first sync](#first-sync).

## Stremio

1. Log in at https://web.stremio.com, open the browser's developer console and run this (as of December 2026):
   ```js
   JSON.parse(localStorage.profile).auth.key
   ```
   Copy the result into `STREMIO_AUTH_KEY`, without the quotes the console may show around it.
   - An error here most likely means you aren't logged in: the profile has no auth until you are ([source](https://github.com/Stremio/stremio-core/blob/5cddc90aa0a4ad28184422963a2aad42b63fe72c/src/types/profile/profile.rs#L23)).
   - If the console won't take a paste, it may ask you to type a confirmation first.
2. Before the first sync, disconnect Stremio's own Trakt integration: Settings > Integrations > Trakt > Disconnect (as of December 2026).

The key:

- It's full access to your Stremio account: Stremio's API needs nothing else to read or change your library, addons and settings ([source](https://github.com/Stremio/stremio-core/blob/5cddc90aa0a4ad28184422963a2aad42b63fe72c/src/types/api/request.rs)). Treat it like a password.
- Logging out of the Stremio session you copied it from ends that session, and the key stops working ([source](https://github.com/Stremio/stremio-core/blob/5cddc90aa0a4ad28184422963a2aad42b63fe72c/src/models/ctx/ctx.rs#L522-L530)).
- When it stops working (Stremio errors in the log, see [Accounts](troubleshooting.md#accounts)), copy a new one the same way and put it in `.env`. On an install that's already running, then run `docker compose up -d --force-recreate worker`. During first setup, go back to the [First sync](#first-sync) step you were on.

Why disconnect Stremio's integration:

- Both would send your Stremio watches to Trakt, so plays may double.
- Stremio's integration may match episodes by season and number, which goes wrong on shows Trakt numbers differently. How this worker matches: [episode matching](how-it-works.md#episode-matching).

What you lose:

- Live "watching now" on Trakt for what you play in Stremio, see [Caveats](how-it-works.md#caveats).
- Stremio's Trakt addon: disconnecting uninstalls it ([source](https://github.com/Stremio/stremio-core/blob/5cddc90aa0a4ad28184422963a2aad42b63fe72c/src/models/ctx/update_profile.rs#L309-L319)). Connecting the integration again may bring it back.

## Other players

- Players that scrobble to Trakt keep working, for example through the Jellyfin, Plex, Kodi or Emby plugins. What they add to Trakt is marked watched in Stremio on the next cycle.
- One scrobbler per player. Two on the same player both add every play, so plays may double.
- A third-party plugin likely counts toward the connected-app limit, see [Trakt](#trakt).

## Kitsu addon

- Only matters for anime you added through the Kitsu addon: library entries with `kitsu:` or `mal:` ids.
- Nothing to set up. What syncs and what doesn't: [Kitsu and MAL entries](how-it-works.md#kitsu-and-mal-entries).
- To turn it off, set `KITSU_SYNC=false`.
- A big anime library can trip the [Kitsu add guard](how-it-works.md#kitsu-and-mal-entries) on the first sync. What to do then: [Reading the dry run](#reading-the-dry-run).

## Alerts and health checks

Both optional. What gets alerted and when: [Alerts](how-it-works.md#alerts).

If every cycle fails, for example after the Stremio key stops working, the `sync-failed` alert comes only after `ALERT_DELAY`. The [ping](#healthcheck-ping) catches it sooner, and also catches a worker that stopped.

During first setup, only put the values in `.env`: the last step of [First sync](#first-sync) starts the worker. On an install that's already running, apply them with `docker compose up -d --force-recreate worker`.

### Telegram

1. Create a bot with [@BotFather](https://t.me/BotFather) and copy its token.
2. Send your bot any message. Bots can't start a chat on their own ([source](https://core.telegram.org/bots#how-are-bots-different-from-users)).
3. Open `https://api.telegram.org/bot<token>/getUpdates` and copy the number at `result[].message.chat.id` ([getUpdates](https://core.telegram.org/bots/api#getupdates)).
   - An empty `result` means Telegram has no recent message for the bot. It keeps them for at most 24 hours ([source](https://core.telegram.org/bots/api#getting-updates)): send the bot another message and reload.
   - The URL holds the bot token, so delete it from your browser history afterwards.
4. Put the two values in `.env` as `TELEGRAM_BOT_TOKEN` and `TELEGRAM_CHAT_ID`.

### Healthcheck ping

Use a ping service that understands a `/fail` suffix, like [healthchecks.io](https://healthchecks.io/docs/signaling_failures/).

1. Create a check. Set its period to your `SYNC_INTERVAL`. The first cycle on a big library can take much longer than later ones, so start with a generous grace and tighten it later ([period and grace](https://healthchecks.io/docs/configuring_checks/)).
2. Put its ping URL in `.env` as `HEALTHCHECK_URL`.

When it pings, and when it sends `/fail`: [Configuration](configuration.md#environment-variables). Compose's own healthcheck shows in `docker compose ps`, see [Commands](configuration.md#commands).

## Getting existing history in

The first cycle marks what's watched on either side as watched on the other, where it can match it ([Sync rules](how-it-works.md#sync-rules)). After that, new marks on either side reach the other, so history can come in before or after the first sync.

From Stremio, these count:

- episodes marked watched
- movies marked watched
- marks on Kitsu addon entries, see [Kitsu addon](#kitsu-addon)

These don't:

- playback progress, like a half-watched episode
- the watched button for a whole series, see [Caveats](how-it-works.md#caveats)

From anywhere else, get it into Trakt first:

- Player plugins that scrobble to Trakt (see [Other players](#other-players)) may also send your past history. Check the plugin's docs.
- Trakt may be able to import history from other trackers or files. Check its settings.
- Or mark it watched on Trakt by hand.

Plays the worker adds to Trakt get approximate dates, see [Caveats](how-it-works.md#caveats).

## First sync

1. Clone the repo and create `.env`, readable only by you:
   ```sh
   git clone https://github.com/blazemv/trakt-stremio-sync.git
   cd trakt-stremio-sync
   cp .env.example .env
   chmod 600 .env
   ```
   Fill in `POSTGRES_PASSWORD` (for example `openssl rand -hex 24`), `STREMIO_AUTH_KEY` (from [Stremio](#stremio)) and `TRAKT_CLIENT_ID` (from [Trakt](#trakt)), plus `TRAKT_CLIENT_SECRET` if your app has one. The rest is optional.
2. `docker compose run --rm migrate` builds the image and creates the database tables. It prints nothing of its own when it works. A failure logs `migrate failed`.
3. `docker compose run --rm worker auth` links Trakt.
   - Open the link it prints, on any device, logged in to the Trakt account you mean to sync, and approve.
   - The browser then lands on a `localhost` page that fails to load. That's expected: paste that page's full URL from the address bar back into the terminal. The `code` value from it alone works too.
   - It prints `Trakt linked.` when it's done.
4. `docker compose run --rm worker once --dry-run` runs one cycle that changes nothing. Read its log ([below](#reading-the-dry-run)) and check it looks right.
5. Read [Caveats](how-it-works.md#caveats), the un-mark one especially: once the worker runs, an un-mark in Stremio changes your Trakt history.
6. Disconnect Stremio's own Trakt integration, if you haven't yet: [Stremio](#stremio) step 2.
7. Optional: export your Trakt history, if your Trakt account offers an export. The first cycle only adds, but a later un-mark removes plays for good ([Caveats](how-it-works.md#caveats)).
8. `docker compose up -d worker` starts the sync loop. Follow it with `docker compose logs -f worker`.

### Reading the dry run

On a big library the log scrolls away. Save it to a file outside the repo folder, then search it:

```sh
docker compose run --rm worker once --dry-run 2>&1 | tee ~/dry-run.log
grep 'would apply' ~/dry-run.log
grep tt1234567 ~/dry-run.log
```

Delete `~/dry-run.log` when you're done.

A line looks like `time=... level=INFO msg="would apply" title="Example Show" id=tt1234567 add_trakt=1:1,1:2`.

- `would apply`: one line per movie or show, with its `title`, `id` and what would change:
  - `mark_stremio` / `unmark_stremio`: mark watched / un-mark in Stremio.
  - `add_trakt` / `remove_trakt`: add to / remove from your Trakt history.
  - Episodes show as `season:episode`, movies as `movie`.
  - `create=hidden`: a new hidden Stremio entry for a title only Trakt has. `keep_alive`: an old removed entry re-saved ([Sync rules](how-it-works.md#sync-rules)).
- `kitsu would apply`: the same for Kitsu and MAL entries:
  - `mark`: episode numbers (or `movie`) to mark watched on that entry in Stremio.
  - `add_trakt`: Trakt adds, as IMDb keys like `tt1234567:1:5`. They show as `held_trakt` when the [Kitsu add guard](how-it-works.md#kitsu-and-mal-entries) holds them.
- `cycle done`: counts.
  - `marked`, `unmarked`: Stremio marks and un-marks.
  - `added`, `removed`: Trakt adds and removals.
  - `created`, `kept_alive`: hidden entries created, old removed entries re-saved.
  - `unmatched`: episodes and movies with no match on the other side.
  - `skipped`: library entries the [main sync](how-it-works.md#a-sync-cycle) leaves out, like non-IMDb ids (Kitsu ones included, they sync in their own pass) and entries it can't read.
  - `guarded`: `true` when the [delete guard](how-it-works.md#delete-guard) held removals.
- `kitsu done`: `entries` read, episodes and movies `marked` in Stremio, `added` to Trakt, `unmatched` marks, and `held` (add guard) or `failed` (pass skipped).
- `unmatched titles`: the titles behind `unmatched`.

Normal on a first run:

- Many `would apply` lines, with no `unmark_stremio` or `remove_trakt`: the first cycle only adds ([Sync rules](how-it-works.md#sync-rules)).
- A long unmatched list: specials, split episodes and other numbering differences. Each becomes an [issue](how-it-works.md#alerts). [Ignore](how-it-works.md#ignoring-issues) the ones you don't care about.

Stop before step 8 and look closer if:

- The log has any `unmark_stremio` or `remove_trakt` key, or a `delete guard` or `holding removals` warning. A first run on a fresh database removes nothing, so this database already holds sync state. Don't start the worker. Check in this order:
  1. Another install on this machine? Run `docker compose ps` here. In any folder but the first install's, also check this `.env` sets its own `COMPOSE_PROJECT_NAME` ([More than one account](#more-than-one-account) step 3). If `ps` lists the other install's worker, or the name is missing, this folder shares its database: see **Commands in a second install's folder act on the first install** in [Troubleshooting](troubleshooting.md#startup-and-config).
  2. The database is left from an earlier setup, and no real cycle (`once` without `--dry-run`, or the worker) ever ran with either of the accounts now in `.env`: `docker compose down -v` deletes that database, Trakt link and ignore list included. Then follow [First sync](#first-sync) from step 2.
  3. Cycles ran before with both accounts now in `.env`, for example setup redone after a break: the removals are un-marks made while it was off. Check them as the [delete guard](how-it-works.md#delete-guard) rule says, and do First sync steps 5 to 7 before you apply any.
  4. Otherwise: see **Cycles ran with the wrong account** in [Troubleshooting](troubleshooting.md#sync-results).
- The log has a `kitsu add guard` warning. A big anime library can trip it the first time. Check the `held_trakt` lists.
  - If they look right, let them through at step 8: first run `docker compose run --rm worker once --allow-adds`, a real cycle that applies them, then start the worker.
  - If any look wrong, start the worker at step 8 without `--allow-adds`. They stay held while there are more than `KITSU_ADD_LIMIT` of them. Open a [bug report](troubleshooting.md#reporting-a-bug) with them.
- A `would apply` line, Kitsu ones included, marks something you never watched:
  - Titles you never watched: check the Stremio key and the Trakt account first. Fix `STREMIO_AUTH_KEY`, or run step 3 again logged in to the right Trakt account, then run the dry run again.
  - Episodes you never watched, on titles you did: see **Episodes you didn't watch are marked, or show as `mark_stremio` in a dry run** in [Troubleshooting](troubleshooting.md#sync-results).
  - A title paired with the wrong show, or a wrong match: there's no way to leave one title out, so don't start the worker. Open a [bug report](troubleshooting.md#reporting-a-bug) with those lines.

Not sure? See [Troubleshooting](troubleshooting.md).

### The first cycle

- The first cycle after `up -d` fetches the episode list of every watched show from Trakt and Cinemeta ([episode matching](how-it-works.md#episode-matching)). The dry run fetched them too but didn't keep them.
- On a big library that takes a while, and `docker compose ps` can show the worker as unhealthy until the cycle finishes.

## Updating and moving

### Updating

- There are no releases yet, so read what changed before you pull: `git fetch && git log --oneline HEAD..origin/master`.
- Update: `git pull && docker compose up -d --build worker`. Migrations run before the worker starts.
- The running version is the commit checked out when you last ran the update command: `git rev-parse --short HEAD`.

### Moving to another machine

1. On the old machine, stop the worker: `docker compose stop worker`. Only one install should sync an account pair.
2. On the new machine, clone the repo and copy `.env` over.
3. Bring the database, or start without it (below).

To bring the database:

1. Old machine: `docker compose exec -T postgres pg_dump -U sync sync > ~/sync.sql && chmod 600 ~/sync.sql`, then `docker compose down`. Moving more than one install? Give each dump its own name, like `~/tss2-sync.sql`, and use that name in the steps below, or one install gets the other's database.
2. Copy `~/sync.sql` to your home folder on the new machine, outside the repo folder, as privately as `.env`: it holds the Trakt tokens ([What's sensitive](../SECURITY.md#whats-sensitive)).
3. New machine, in the repo folder, before anything else: `docker compose up -d --wait postgres`, then `docker compose exec -T postgres psql -q -v ON_ERROR_STOP=1 -U sync sync < ~/sync.sql`.
4. `docker compose up -d worker`.
5. Once it syncs, delete `~/sync.sql` on both machines.

To start without it, follow [First sync](#first-sync) from step 2. Your watched history lives in Stremio and Trakt, so losing the database only loses sync state:

- Run `auth` again.
- The ignore list is gone.
- The next cycle is a first run: it only adds ([Sync rules](how-it-works.md#sync-rules)), and it's as slow as one.

Either way, once the new install syncs, clean up the old machine: it still holds the Stremio key and the Trakt tokens. Do [Removing it](#removing-it) steps 1 and 5 only. Steps 2 and 3 would cut off the new install, and step 4 would bring back Stremio's integration.

### Removing it

1. In the repo folder, `docker compose down -v` removes the containers and the database, Trakt tokens included. `docker image rm trakt-stremio-sync:local` removes the image. In an install with its own `COMPOSE_PROJECT_NAME`, the image is named after it, like `tss2:local`.
2. On Trakt, revoke the app's access, or delete the API app at https://developer.trakt.tv/apps.
3. End the Stremio key: log out of the Stremio session you copied it from ([Stremio](#stremio)).
4. Reconnect Stremio's own Trakt integration, if you want it back.
5. Delete the repo folder, `.env` included.

What stays behind:

- Plays the worker added to Trakt, and marks it set in Stremio.
- Hidden entries it created in your Stremio library for titles only Trakt had ([Sync rules](how-it-works.md#sync-rules)).

## More than one account

One install syncs one Stremio account with one Trakt account.

Each Stremio account and each Trakt account goes in one install only. Two installs on one Trakt account share every mark between both Stremio accounts, and an un-mark in one spreads to the other.

For another pair, set up a second install in its own folder, in this order:

1. Clone the repo into a new folder: `git clone https://github.com/blazemv/trakt-stremio-sync.git tss2`, then `cd tss2`.
2. Create and fill in `.env` as [First sync](#first-sync) step 1 says, with the second pair's values:
   - A new `POSTGRES_PASSWORD`, not the first install's. Then a command that reaches the other install's database fails to connect instead of syncing the wrong account.
   - The second Stremio account's key, copied in a private window. Logging out of the session you copied the first key from would end that key.
   - `TRAKT_CLIENT_ID`, plus `TRAKT_CLIENT_SECRET` if the app has one: the first install's Trakt API app may work for the second Trakt account too. If it doesn't, create an app on the second account as [Trakt](#trakt) says, which may take that account's own GitHub verification.
3. In the same `.env`, add `COMPOSE_PROJECT_NAME=tss2`, with a name of your own. Compose reads it from `.env` and it beats the `name:` in `compose.yaml` ([project name](https://docs.docker.com/compose/how-tos/project-name/), [`.env`](https://docs.docker.com/compose/how-tos/environment-variables/envvars/)), so the install gets its own containers and database.
4. Disconnect Stremio's own Trakt integration on the second Stremio account too, as [Stremio](#stremio) step 2 says.
5. Follow [First sync](#first-sync) from step 2, in that folder.

From then on, run every command from these docs in that install's own folder.

Each install builds its own image, named after its `COMPOSE_PROJECT_NAME`, like `tss2:local`, so you can update one without changing what the other runs.
