# Configuration

## Environment variables

Set in `.env`. Durations use Go syntax: `90s`, `5m`, `1h30m`. An empty optional value means the default.

| Variable | Default | Meaning |
|---|---|---|
| `POSTGRES_PASSWORD` | required | Password for the bundled Postgres. Hex only, it goes into a URL. |
| `DATABASE_URL` | set by compose | Postgres URL. Compose builds it from `POSTGRES_PASSWORD`. |
| `STREMIO_AUTH_KEY` | required | Stremio auth key. |
| `TRAKT_CLIENT_ID` | required | Trakt API app client id. |
| `TRAKT_CLIENT_SECRET` | empty | Only for older Trakt apps that were issued one, see [Trakt](setup.md#trakt). |
| `TRAKT_REDIRECT_URI` | `http://localhost` | Must match the app's redirect URI. |
| `SYNC_INTERVAL` | `5m` | Time between cycles. At least `1m`. |
| `DELETE_LIMIT` | `25` | Removal limit per cycle for the [delete guard](how-it-works.md#delete-guard). At least `1`. |
| `KITSU_SYNC` | `true` | Sync Kitsu and MAL entries, `true` or `false`. When `false`, watched ones are reported as non-IMDb ids. |
| `KITSU_ADDON_URL` | `https://anime-kitsu.strem.fun` | Kitsu addon that resolves those entries. |
| `KITSU_ADD_LIMIT` | `50` | Limit per cycle on Kitsu-driven Trakt adds for the [Kitsu add guard](how-it-works.md#kitsu-and-mal-entries). At least `1`. |
| `HEALTHCHECK_URL` | empty | Ping URL, for example from healthchecks.io. `run` pings it after each cycle, or `<url>/fail` when a cycle fails or the delete guard holds removals. The Kitsu add guard doesn't send `/fail`. |
| `HEARTBEAT_FILE` | `/tmp/heartbeat` | `run` writes it after each completed cycle. `healthcheck` fails when it's missing or older than 3 sync intervals (at least 15 minutes). |
| `TELEGRAM_BOT_TOKEN` | empty | Bot token for alerts. Set both Telegram values or neither. |
| `TELEGRAM_CHAT_ID` | empty | Chat that gets the alerts. |
| `ALERT_DELAY` | `24h` | How long an issue stays open before its first alert, see [Alerts](how-it-works.md#alerts). `0` alerts right away. Can't be negative. |
| `ALERT_INTERVAL` | `24h` | Time between repeat alerts for an issue that's still open. At least `1m`. |

## Commands

Run them as `docker compose run --rm worker <command>`. Leaving out the command starts the sync loop, the same as `run`. Any unknown command, for example `help`, prints:

```
usage: worker <command>
  migrate                                             apply database migrations
  auth                                                link Trakt in the browser (paste back the URL it lands on)
  run                                                 sync every SYNC_INTERVAL
  once [--dry-run] [--allow-deletes] [--allow-adds]   one sync cycle
  healthcheck                                         fail if the last good cycle is too old
  reset-state                                         forget agreed state; next cycle unions, no deletes
  ignore add <key>...                                 stop alerting about a key or a whole show/item id
  ignore remove <key>...                              alert about it again
  ignore list                                         ignored keys, then open issues from the last sync
```

- `migrate`: creates or updates the database tables. Compose runs it before the worker starts.
- `auth`: links your Trakt account, see [First sync](setup.md#first-sync) step 3. A running worker uses the new link from its next cycle; recreate it only if you changed `.env`. If `auth` fails, or Trakt access breaks later: [Accounts](troubleshooting.md#accounts).
- `run`: syncs at start, then every `SYNC_INTERVAL`. Writes the heartbeat file, pings `HEALTHCHECK_URL` and sends alerts.
- `once`: runs one cycle, logs the counts and unmatched titles, and sends due alerts. No heartbeat or ping.
  - `--dry-run`: logs what it would change. Changes nothing in Stremio, Trakt history or the sync state, and sends no alerts.
  - `--allow-deletes`: applies removals even when they're over `DELETE_LIMIT`.
  - `--allow-adds`: applies Kitsu-driven Trakt adds even when they're over `KITSU_ADD_LIMIT`.
- `healthcheck`: fails if the last good cycle is too old (see `HEARTBEAT_FILE`).
- `reset-state`: forgets the [agreed state](how-it-works.md#sync-rules), so the next cycle unions both sides like a first run and removes nothing. It also:
  - clears Kitsu state: Kitsu and MAL marks go both ways again, so a mark still on a Kitsu entry is added back to Trakt even if you un-marked it on Trakt
  - retries adds Trakt didn't recognise
  - restarts `ALERT_DELAY` for open issues
  - keeps the Trakt link, the ignore list, the episode matches and the [remembered accounts](how-it-works.md#a-sync-cycle)
- `ignore add <key>...`: stops alerting about a key or a whole show or item id. Which keys work: [Ignoring issues](how-it-works.md#ignoring-issues).
- `ignore remove <key>...`: alerts about it again.
- `ignore list`: prints the ignored keys, then the open issues from the last sync that aren't ignored.

Only one sync runs at a time. `once` and `reset-state` fail if a cycle is running at that moment, and `run` skips a cycle while another one is running.

`healthcheck` reads the heartbeat file inside the running worker container, so `docker compose run --rm worker healthcheck` always fails. Compose runs it every minute and shows the result in `docker compose ps`. To run it yourself: `docker compose exec worker /worker healthcheck`.
