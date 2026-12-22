# trakt-stremio-sync

Two-way watched sync between Stremio and Trakt, for movies and episodes. Mark an episode watched in Stremio and it's added to your Trakt history. Watch something on another player that scrobbles to Trakt and it's marked watched in Stremio. Un-marking works both ways too.

Anime added through the Kitsu addon (`kitsu:` and `mal:` library entries) syncs too, under the IMDb title the addon maps it to, but un-marking it doesn't sync. See [Kitsu and MAL entries](docs/how-it-works.md#kitsu-and-mal-entries).

It's a small Go worker with a Postgres database that you run yourself with Docker Compose. It checks both sides every few minutes.

Unofficial. Not affiliated with Trakt or Stremio.

**Status:** early, run on one library so far, so start with a dry run.

## Who it's for

Stremio and Trakt users who self-host with Docker.

## Quick start

You need:

- Docker with Compose.
- A Trakt account and a Trakt API app, see [Trakt](docs/setup.md#trakt).
- A Stremio account and its auth key, with Stremio's own Trakt integration disconnected before the first sync, see [Stremio](docs/setup.md#stremio).

```sh
git clone https://github.com/blazemv/trakt-stremio-sync.git
cd trakt-stremio-sync
cp .env.example .env
chmod 600 .env
```

Fill in `.env` and run these as [First sync](docs/setup.md#first-sync) describes. It says what each step does and what to check before the last one.

```sh
docker compose run --rm migrate
docker compose run --rm worker auth
docker compose run --rm worker once --dry-run
docker compose up -d worker
```

## Docs

- [Setup](docs/setup.md): each service step by step, alerts and health checks, getting existing history in, the first sync, updating, moving, removing, more than one account.
- [Configuration](docs/configuration.md): every environment variable and command.
- [How it works](docs/how-it-works.md): sync rules, Kitsu and MAL entries, alerts, ignoring issues, caveats, what's not planned.
- [Troubleshooting](docs/troubleshooting.md): what you see, the cause and the fix, and how to report a bug.

## Contributing

Issues and PRs are welcome.

- [CONTRIBUTING.md](CONTRIBUTING.md): read it before you start.
- [ARCHITECTURE.md](ARCHITECTURE.md): how the code fits together.
- [SECURITY.md](SECURITY.md): how to report a security problem.

## License

MIT, see [LICENSE](LICENSE).
