# Code gaps from the public-docs review

Goal: fix the code gaps the public-docs review found, docs updated in the same change.

## Steps

- [x] 2. Delete guard texts (warning, alert, ping, ignore refusal): review with `once --dry-run --allow-deletes`, then apply
- [x] 3. `auth` usage: paste back the URL it lands on; test that docs Commands match usage
- [x] 6. `.dockerignore` allowlist; `.gitignore` `.DS_Store`
- [x] 9. `store.Open` hides parse errors that could show the password; drop the SECURITY.md exception
- [x] 4. Held-removal texts: no "settles"; hold unchanged
- [x] 5. Log keys: `tick`/`untick` → `mark_stremio`/`unmark_stremio`, `ticked`/`unticked` → `marked`/`unmarked`
- [x] 7b. compose image tag `${COMPOSE_PROJECT_NAME:-trakt-stremio-sync}:local`
- [x] 10. Migration drops `meta`, `stremio_snapshot.time_offset`, `video_id`; `meta` kept for the 7a pin
- [x] 8. `kitsu-addon` issue when every addon request in a cycle failed; kept when none was made; instead kept only when the pass aborts
- [x] 1. Failed cycle raises a `sync-failed` issue (ALERT_DELAY, can't be ignored); other open issues kept
- [x] 7a. Pin Stremio user id and Trakt user; a cycle that sees others fails before writing

## Done when

- Every item fixed, tests pass (DB tests against a throwaway Postgres only)
- `docs/*.md`, `SECURITY.md`, `ARCHITECTURE.md` match the code
- Single-line commits, nothing pushed without the owner's OK
