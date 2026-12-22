package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	neturl "net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/blazemv/trakt-stremio-sync/internal/alert"
	"github.com/blazemv/trakt-stremio-sync/internal/mapping"
	"github.com/blazemv/trakt-stremio-sync/internal/trakt"
)

//go:embed migrations/*.sql
var migrations embed.FS

type Store struct {
	pool *pgxpool.Pool
}

type ShowMap struct {
	IMDB      string
	TraktID   int64
	FetchedAt time.Time
}

type Pair struct {
	Key        string
	Kind       string
	TraktID    int64
	Watched    bool
	TraktPlays int
}

type Snapshot struct {
	ID      string
	MTime   time.Time
	Ticks   []string
	Removed bool
}

type Accounts struct{ Stremio, Trakt string }

type KitsuState struct {
	ID                    string
	Marks, Pending, Trakt []string
}

var errBadURL = errors.New("postgres: DATABASE_URL doesn't parse as a URL (details hidden: they could show the password)")

func Open(ctx context.Context, url string) (*Store, error) {
	// A password with /, ?, # or @ spills into the host or database name, which pgx's errors show.
	u, err := neturl.Parse(url)
	if err != nil || strings.Contains(u.Opaque+u.Host+u.Path+u.RawQuery+u.Fragment, "@") {
		return nil, errBadURL
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errBadURL
	}
	if pw, ok := u.User.Password(); ok && pw != cfg.ConnConfig.Password {
		return nil, errBadURL
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: %w", err)
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close() { s.pool.Close() }

func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	slices.Sort(names)
	for _, name := range names {
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			var done bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE name = $1)`, name).Scan(&done); err != nil || done {
				return err
			}
			sql, err := migrations.ReadFile(name)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO schema_migrations (name) VALUES ($1)`, name)
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
	}
	return nil
}

func (s *Store) LoadToken(ctx context.Context) (trakt.Token, error) {
	var t trakt.Token
	err := s.pool.QueryRow(ctx, `SELECT access_token, refresh_token, expires_at FROM trakt_token WHERE id = 1`).Scan(&t.Access, &t.Refresh, &t.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return trakt.Token{}, trakt.ErrNoToken
	}
	return t, err
}

func (s *Store) SaveToken(ctx context.Context, t trakt.Token) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO trakt_token (id, access_token, refresh_token, expires_at) VALUES (1, $1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET access_token = $1, refresh_token = $2, expires_at = $3`,
		t.Access, t.Refresh, t.ExpiresAt)
	return err
}

func (s *Store) ShowMap(ctx context.Context, imdb string) (ShowMap, bool, error) {
	sm := ShowMap{IMDB: imdb}
	err := s.pool.QueryRow(ctx, `SELECT trakt_id, fetched_at FROM show_map WHERE imdb = $1`, imdb).Scan(&sm.TraktID, &sm.FetchedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ShowMap{}, false, nil
	}
	return sm, err == nil, err
}

func (s *Store) SaveShowMap(ctx context.Context, sm ShowMap, ms []mapping.Match) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO show_map (imdb, trakt_id, fetched_at) VALUES ($1, $2, $3)
			ON CONFLICT (imdb) DO UPDATE SET trakt_id = $2, fetched_at = $3`, sm.IMDB, sm.TraktID, sm.FetchedAt); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM episode_map WHERE imdb = $1`, sm.IMDB); err != nil {
			return err
		}
		for _, m := range ms {
			if _, err := tx.Exec(ctx, `
				INSERT INTO episode_map (video_id, imdb, trakt_episode_id, trakt_season, trakt_number, matched_by) VALUES ($1, $2, $3, $4, $5, $6)
				ON CONFLICT (trakt_episode_id) DO UPDATE SET video_id = $1, imdb = $2, trakt_season = $4, trakt_number = $5, matched_by = $6`,
				m.VideoID, sm.IMDB, m.TraktEpisodeID, m.TraktSeason, m.TraktNumber, m.By); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) Matches(ctx context.Context, imdbs []string) ([]mapping.Match, error) {
	rows, err := s.pool.Query(ctx, `SELECT video_id, trakt_episode_id, trakt_season, trakt_number, matched_by FROM episode_map WHERE imdb = ANY($1)`, imdbs)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (mapping.Match, error) {
		var m mapping.Match
		err := r.Scan(&m.VideoID, &m.TraktEpisodeID, &m.TraktSeason, &m.TraktNumber, &m.By)
		return m, err
	})
}

func (s *Store) Pairs(ctx context.Context) (map[string]Pair, error) {
	rows, err := s.pool.Query(ctx, `SELECT key, kind, trakt_id, watched, trakt_plays FROM pair_state`)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Pair, error) {
		var p Pair
		err := r.Scan(&p.Key, &p.Kind, &p.TraktID, &p.Watched, &p.TraktPlays)
		return p, err
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]Pair, len(list))
	for _, p := range list {
		out[p.Key] = p
	}
	return out, nil
}

func (s *Store) SavePairs(ctx context.Context, ps []Pair) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, p := range ps {
			if _, err := tx.Exec(ctx, `
				INSERT INTO pair_state (key, kind, trakt_id, watched, trakt_plays, updated_at) VALUES ($1, $2, $3, $4, $5, now())
				ON CONFLICT (key) DO UPDATE SET kind = $2, trakt_id = $3, watched = $4, trakt_plays = $5, updated_at = now()`,
				p.Key, p.Kind, p.TraktID, p.Watched, p.TraktPlays); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) Snapshots(ctx context.Context) (map[string]Snapshot, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, mtime, ticks, removed FROM stremio_snapshot`)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Snapshot, error) {
		var sn Snapshot
		err := r.Scan(&sn.ID, &sn.MTime, &sn.Ticks, &sn.Removed)
		return sn, err
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]Snapshot, len(list))
	for _, sn := range list {
		out[sn.ID] = sn
	}
	return out, nil
}

func (s *Store) SaveSnapshots(ctx context.Context, sns []Snapshot) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, sn := range sns {
			ticks := sn.Ticks
			if ticks == nil {
				ticks = []string{}
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO stremio_snapshot (id, mtime, ticks, removed) VALUES ($1, $2, $3, $4)
				ON CONFLICT (id) DO UPDATE SET mtime = $2, ticks = $3, removed = $4`,
				sn.ID, sn.MTime, ticks, sn.Removed); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) KitsuStates(ctx context.Context) (map[string]KitsuState, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, marks, pending, trakt FROM kitsu_state`)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (KitsuState, error) {
		var st KitsuState
		err := r.Scan(&st.ID, &st.Marks, &st.Pending, &st.Trakt)
		return st, err
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]KitsuState, len(list))
	for _, st := range list {
		out[st.ID] = st
	}
	return out, nil
}

func (s *Store) SaveKitsuStates(ctx context.Context, sts []KitsuState) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, st := range sts {
			if _, err := tx.Exec(ctx, `
				INSERT INTO kitsu_state (id, marks, pending, trakt, updated_at) VALUES ($1, $2, $3, $4, now())
				ON CONFLICT (id) DO UPDATE SET marks = $2, pending = $3, trakt = $4, updated_at = now()`,
				st.ID, nonNil(st.Marks), nonNil(st.Pending), nonNil(st.Trakt)); err != nil {
				return err
			}
		}
		return nil
	})
}

func nonNil(a []string) []string {
	if a == nil {
		return []string{}
	}
	return a
}

func (s *Store) Accounts(ctx context.Context) (Accounts, error) {
	rows, err := s.pool.Query(ctx, `SELECT key, value FROM meta WHERE key IN ('stremio_user', 'trakt_user')`)
	if err != nil {
		return Accounts{}, err
	}
	var a Accounts
	var key, value string
	_, err = pgx.ForEachRow(rows, []any{&key, &value}, func() error {
		if key == "stremio_user" {
			a.Stremio = value
		} else {
			a.Trakt = value
		}
		return nil
	})
	return a, err
}

func (s *Store) PinAccounts(ctx context.Context, a Accounts) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO meta (key, value) VALUES ('stremio_user', $1), ('trakt_user', $2) ON CONFLICT (key) DO NOTHING`, a.Stremio, a.Trakt)
	return err
}

func (s *Store) Reset(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `TRUNCATE pair_state, stremio_snapshot, trakt_missing, issues, kitsu_state`)
	return err
}

func (s *Store) Ignored(ctx context.Context) (map[string]time.Time, error) {
	rows, err := s.pool.Query(ctx, `SELECT key, added_at FROM ignored`)
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	var key string
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&key, &at}, func() error {
		out[key] = at
		return nil
	})
	return out, err
}

func (s *Store) Ignore(ctx context.Context, keys []string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO ignored (key, added_at) SELECT unnest($1::text[]), $2
		ON CONFLICT (key) DO NOTHING`, keys, at)
	return err
}

func (s *Store) Unignore(ctx context.Context, keys []string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM ignored WHERE key = ANY($1)`, keys)
	return tag.RowsAffected(), err
}

func (s *Store) Issues(ctx context.Context) (map[string]alert.State, error) {
	rows, err := s.pool.Query(ctx, `SELECT key, grp, line, first_seen_at, alerted_at FROM issues`)
	if err != nil {
		return nil, err
	}
	out := map[string]alert.State{}
	var st alert.State
	var alerted *time.Time
	_, err = pgx.ForEachRow(rows, []any{&st.Key, &st.Group, &st.Line, &st.FirstSeen, &alerted}, func() error {
		st.AlertedAt = time.Time{}
		if alerted != nil {
			st.AlertedAt = *alerted
		}
		out[st.Key] = st
		return nil
	})
	return out, err
}

func (s *Store) ReplaceIssues(ctx context.Context, states []alert.State) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM issues`); err != nil {
			return err
		}
		for _, st := range states {
			var alerted *time.Time
			if !st.AlertedAt.IsZero() {
				alerted = &st.AlertedAt
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO issues (key, grp, line, first_seen_at, alerted_at) VALUES ($1, $2, $3, $4, $5)`,
				st.Key, st.Group, st.Line, st.FirstSeen, alerted); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) TraktMissing(ctx context.Context) (map[string]time.Time, error) {
	rows, err := s.pool.Query(ctx, `SELECT key, marked_at FROM trakt_missing`)
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	var key string
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&key, &at}, func() error {
		out[key] = at
		return nil
	})
	return out, err
}

func (s *Store) MarkTraktMissing(ctx context.Context, keys []string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO trakt_missing (key, marked_at) SELECT unnest($1::text[]), $2
		ON CONFLICT (key) DO UPDATE SET marked_at = EXCLUDED.marked_at`, keys, at)
	return err
}

var ErrLocked = errors.New("another sync is running")

func (s *Store) TryLock(ctx context.Context, key int64) (unlock func(), err error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	var ok bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&ok); err != nil {
		conn.Release()
		return nil, err
	}
	if !ok {
		conn.Release()
		return nil, ErrLocked
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if _, err := conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, key); err != nil {
			conn.Conn().Close(ctx)
		}
		conn.Release()
	}, nil
}
