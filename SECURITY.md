# Security

## Reporting

- Report security problems privately through [this form](https://github.com/BlazeMV/trakt-stremio-sync/security/advisories/new).
- Don't open a public issue for them.

## What's sensitive

- `STREMIO_AUTH_KEY`: [full account access](docs/setup.md#stremio).
- The Trakt access and refresh tokens in the database, and in any dump of it.
- `TRAKT_CLIENT_SECRET`
- `TELEGRAM_BOT_TOKEN`
- `HEALTHCHECK_URL`
- `POSTGRES_PASSWORD`, and `DATABASE_URL`, which holds it.
- `TELEGRAM_CHAT_ID`: not a secret, but it points at your chat.

The code must never write any of these to logs, errors or alerts. A change or bug that does is a security issue: report it privately.

Known exception: the database driver's parse error may echo part of a malformed `DATABASE_URL`, password included. Use a hex password, see [Environment variables](docs/configuration.md#environment-variables).

## Scope

- In scope: the code in this repo.
- Out of scope: Stremio, Trakt and the Kitsu addon.
