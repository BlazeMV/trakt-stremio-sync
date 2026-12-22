# Contributing

## Before you start

- Open an issue first for anything new, to agree the approach before code.
- That includes the items under [Not planned](docs/how-it-works.md#not-planned). Not planned means the maintainer doesn't plan to build it, not that it can't be discussed.
- Small fixes can go straight to a PR.

## Dev setup

- Go 1.26.5 or newer, as `go.mod` sets.
- Database tests need a throwaway Postgres and skip without `TEST_DATABASE_URL`:

```sh
docker run --rm -d --name tss-test -e POSTGRES_PASSWORD=postgres -p 55432:5432 postgres:18
until docker exec tss-test pg_isready -h localhost -U postgres; do sleep 1; done
TEST_DATABASE_URL=postgres://postgres:postgres@localhost:55432/postgres?sslmode=disable go test -p 1 ./...
docker stop tss-test
```

- The store tests drop the database's `public` schema. So never point `TEST_DATABASE_URL` at a database you care about, and keep `-p 1`: packages can't share it in parallel.

## Checks

CI runs on every PR and every push to master:

- `test -z "$(gofmt -l .)"`: every file is gofmt-formatted.
- `go vet ./...`
- `go test -p 1 ./...` against a Postgres 18 service, so the database tests run too.
- A Docker image build. The image is pushed only from master.
- An optional deploy job, which skips when its secrets aren't set.

Neither the pushed image nor the deploy is a release: users build the image themselves, see [First sync](docs/setup.md#first-sync).

Run the first three locally before you open a PR.

## Style

- Standard library plus pgx only. No other dependencies.
- Comments only for code that looks wrong or removable but must stay (say why it stays), or code that changed (say why it changed).
- Tests first: a failing test, then the change.
- Commit messages: one short line.
- A schema change is a new migration, the next numbered file in `internal/store/migrations/`. Never edit one that's been applied: `migrate` runs each file once, by name.
- Published text (docs and templates):
  - Plain and short. Bullets over prose, at most one line of why per rule.
  - Say "mark watched" and "un-mark", never `tick`.
  - No em-dashes and no filler.
  - Example ids are placeholders: `tt1234567`, `tt1234567:1:5`, `kitsu:1234`. No real titles, names or hosts.
  - Every behaviour claim matches the code. A claim about Trakt, Stremio or the Kitsu addon links its public source or says "may".
  - Each fact lives on one page. Link it instead of repeating it.

## Safety rules

Every PR keeps these.

- Nothing is removed on a first run or after `reset-state` ([Sync rules](docs/how-it-works.md#sync-rules)).
- Removals over `DELETE_LIMIT` are held, not applied ([Delete guard](docs/how-it-works.md#delete-guard)).
- Kitsu-driven Trakt adds over `KITSU_ADD_LIMIT` are held, not applied ([Kitsu and MAL entries](docs/how-it-works.md#kitsu-and-mal-entries)).
- Secrets never reach logs, errors or alerts. Go's `*url.Error` prints the full URL, so unwrap it when the URL holds a secret ([SECURITY.md](SECURITY.md)).
- An issue alerts only when it's due (delay, then repeat interval; guards at once), never every cycle ([Alerts](docs/how-it-works.md#alerts)).
- The Kitsu pass never removes anything and never fails the main sync ([Kitsu and MAL entries](docs/how-it-works.md#kitsu-and-mal-entries)).
- A guessed episode is never marked ([Episode matching](docs/how-it-works.md#episode-matching)).

## Pull requests

- Fill in the [PR template](.github/PULL_REQUEST_TEMPLATE.md).
- Docs change in the same PR as the behaviour they describe.
