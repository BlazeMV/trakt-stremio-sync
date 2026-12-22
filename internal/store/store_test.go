package store

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/alert"
	"github.com/blazemv/trakt-stremio-sync/internal/mapping"
	"github.com/blazemv/trakt-stremio-sync/internal/trakt"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	s, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if _, err := s.pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return s
}

var ts = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

func TestMigrateIdempotent(t *testing.T) {
	s := testStore(t)
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
}

func TestTokenRoundTrip(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if _, err := s.LoadToken(ctx); !errors.Is(err, trakt.ErrNoToken) {
		t.Fatalf("empty store: %v", err)
	}
	for _, tok := range []trakt.Token{{Access: "a", Refresh: "r", ExpiresAt: ts}, {Access: "b", Refresh: "r2", ExpiresAt: ts.Add(time.Hour)}} {
		if err := s.SaveToken(ctx, tok); err != nil {
			t.Fatal(err)
		}
		got, err := s.LoadToken(ctx)
		if err != nil || got.Access != tok.Access || got.Refresh != tok.Refresh || !got.ExpiresAt.Equal(tok.ExpiresAt) {
			t.Errorf("got %+v %v, want %+v", got, err, tok)
		}
	}
}

func TestSaveShowMapReplaces(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	sm := ShowMap{IMDB: "tt9000008", TraktID: 200, FetchedAt: ts}
	first := []mapping.Match{{VideoID: "tt9000008:3:5", TraktEpisodeID: 1029, TraktSeason: 1, TraktNumber: 29, By: "tvdb"}, {VideoID: "tt9000008:3:6", TraktEpisodeID: 1030, TraktSeason: 1, TraktNumber: 30, By: "airdate"}}
	if err := s.SaveShowMap(ctx, sm, first); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveShowMap(ctx, ShowMap{IMDB: "tt1", TraktID: 1, FetchedAt: ts}, []mapping.Match{{VideoID: "tt1:1:1", TraktEpisodeID: 1, TraktSeason: 1, TraktNumber: 1, By: "number"}}); err != nil {
		t.Fatal(err)
	}
	sm.FetchedAt = ts.Add(time.Hour)
	if err := s.SaveShowMap(ctx, sm, first[:1]); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.ShowMap(ctx, "tt9000008")
	if err != nil || !ok || got.TraktID != 200 || !got.FetchedAt.Equal(sm.FetchedAt) {
		t.Errorf("show map = %+v %v %v", got, ok, err)
	}
	if _, ok, _ := s.ShowMap(ctx, "tt404"); ok {
		t.Error("unknown show found")
	}
	ms, err := s.Matches(ctx, []string{"tt9000008", "tt1"})
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(ms, func(a, b mapping.Match) int { return int(a.TraktEpisodeID - b.TraktEpisodeID) })
	want := []mapping.Match{{VideoID: "tt1:1:1", TraktEpisodeID: 1, TraktSeason: 1, TraktNumber: 1, By: "number"}, first[0]}
	if !slices.Equal(ms, want) {
		t.Errorf("matches = %+v", ms)
	}
}

func TestPairsRoundTrip(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	in := []Pair{
		{Key: "tt9000008:3:5", Kind: "episode", TraktID: 1029, Watched: true, TraktPlays: 1},
		{Key: "tt9000002", Kind: "movie", Watched: false},
	}
	if err := s.SavePairs(ctx, in); err != nil {
		t.Fatal(err)
	}
	in[0].TraktPlays = 2
	if err := s.SavePairs(ctx, in[:1]); err != nil {
		t.Fatal(err)
	}
	got, err := s.Pairs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["tt9000008:3:5"] != in[0] || got["tt9000002"] != in[1] {
		t.Errorf("pairs = %+v", got)
	}
}

func TestSnapshotsRoundTrip(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	in := []Snapshot{
		{ID: "tt9000008", MTime: ts, Ticks: []string{"tt9000008:3:4", "tt9000008:3:5"}, Removed: true},
		{ID: "tt9000002", MTime: ts},
	}
	if err := s.SaveSnapshots(ctx, in); err != nil {
		t.Fatal(err)
	}
	got, err := s.Snapshots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a := got["tt9000008"]
	if !slices.Equal(a.Ticks, in[0].Ticks) || !a.MTime.Equal(ts) || !a.Removed {
		t.Errorf("snapshot = %+v", a)
	}
	if b := got["tt9000002"]; len(b.Ticks) != 0 || b.Removed {
		t.Errorf("snapshot = %+v", b)
	}
	if err := s.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Snapshots(ctx)
	pairs, _ := s.Pairs(ctx)
	if len(got) != 0 || len(pairs) != 0 {
		t.Errorf("after reset: %d snapshots, %d pairs", len(got), len(pairs))
	}
}

func TestTraktMissingRoundTrip(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if err := s.MarkTraktMissing(ctx, []string{"tt0000111", "tt1:1:1"}, ts); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkTraktMissing(ctx, []string{"tt0000111"}, ts.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := s.TraktMissing(ctx)
	if err != nil || len(got) != 2 || !got["tt0000111"].Equal(ts.Add(time.Hour)) || !got["tt1:1:1"].Equal(ts) {
		t.Errorf("missing = %v, err = %v", got, err)
	}
	if err := s.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.TraktMissing(ctx); len(got) != 0 {
		t.Errorf("after reset: %v", got)
	}
}

var _ alert.Store = (*Store)(nil)

func TestIgnore(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if err := s.Ignore(ctx, []string{"a", "b"}, ts); err != nil {
		t.Fatal(err)
	}
	if err := s.Ignore(ctx, []string{"a"}, ts.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := s.Ignored(ctx)
	if err != nil || len(got) != 2 || !got["a"].Equal(ts) || !got["b"].Equal(ts) {
		t.Errorf("ignored = %v, err = %v", got, err)
	}
	n, err := s.Unignore(ctx, []string{"a", "zzz"})
	if err != nil || n != 1 {
		t.Errorf("unignore = %d, err = %v", n, err)
	}
	got, err = s.Ignored(ctx)
	if err != nil || len(got) != 1 || !got["b"].Equal(ts) {
		t.Errorf("after unignore: %v, err = %v", got, err)
	}
}

func TestReplaceIssues(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	x := alert.State{Key: "x", Group: "unmatched", Line: "Show S1E2 is not on Trakt", FirstSeen: ts}
	y := alert.State{Key: "y", Group: "unsynced", Line: "Movie watched in Stremio", FirstSeen: ts, AlertedAt: ts.Add(time.Hour)}
	if err := s.ReplaceIssues(ctx, []alert.State{x, y}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Issues(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("issues = %v, err = %v", got, err)
	}
	gx, gy := got["x"], got["y"]
	if gx.Key != "x" || gx.Group != x.Group || gx.Line != x.Line || !gx.FirstSeen.Equal(ts) || !gx.AlertedAt.IsZero() {
		t.Errorf("x = %+v", gx)
	}
	if gy.Key != "y" || gy.Group != y.Group || gy.Line != y.Line || !gy.FirstSeen.Equal(ts) || !gy.AlertedAt.Equal(y.AlertedAt) {
		t.Errorf("y = %+v", gy)
	}
	var nulls int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM issues WHERE alerted_at IS NULL`).Scan(&nulls); err != nil || nulls != 1 {
		t.Errorf("null alerted_at rows = %d, err = %v", nulls, err)
	}
	if err := s.ReplaceIssues(ctx, []alert.State{y}); err != nil {
		t.Fatal(err)
	}
	got, err = s.Issues(ctx)
	if _, ok := got["x"]; err != nil || len(got) != 1 || ok {
		t.Errorf("after replace: %v, err = %v", got, err)
	}
}

func TestResetKeepsIgnored(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if err := s.Ignore(ctx, []string{"a"}, ts); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceIssues(ctx, []alert.State{{Key: "x", Group: "g", Line: "l", FirstSeen: ts}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	ign, err := s.Ignored(ctx)
	if err != nil || len(ign) != 1 || !ign["a"].Equal(ts) {
		t.Errorf("ignored after reset: %v, err = %v", ign, err)
	}
	iss, err := s.Issues(ctx)
	if err != nil || len(iss) != 0 {
		t.Errorf("issues after reset: %v, err = %v", iss, err)
	}
}

func TestTryLockExclusive(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	const key = 42
	unlock, err := s.TryLock(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.TryLock(ctx, key); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock: %v", err)
	}
	unlock()
	again, err := s.TryLock(ctx, key)
	if err != nil {
		t.Fatalf("after unlock: %v", err)
	}
	again()
}

func TestKitsuStatesRoundTrip(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	a := KitsuState{ID: "kitsu:1", Marks: []string{"kitsu:1:1", "kitsu:1:2"}, Pending: []string{"kitsu:1:2"}, Trakt: []string{"tt1:1:1"}}
	b := KitsuState{ID: "mal:2"}
	if err := s.SaveKitsuStates(ctx, []KitsuState{a, b}); err != nil {
		t.Fatal(err)
	}
	same := func(x, y KitsuState) bool {
		return x.ID == y.ID && slices.Equal(x.Marks, y.Marks) && slices.Equal(x.Pending, y.Pending) && slices.Equal(x.Trakt, y.Trakt)
	}
	got, err := s.KitsuStates(ctx)
	if err != nil || len(got) != 2 || !same(got["kitsu:1"], a) || !same(got["mal:2"], b) {
		t.Fatalf("states = %+v, err = %v", got, err)
	}
	a.Marks = []string{"kitsu:1:3"}
	a.Pending, a.Trakt = nil, nil
	if err := s.SaveKitsuStates(ctx, []KitsuState{a}); err != nil {
		t.Fatal(err)
	}
	got, err = s.KitsuStates(ctx)
	if err != nil || len(got) != 2 || !same(got["kitsu:1"], a) || !same(got["mal:2"], b) {
		t.Fatalf("after replace: %+v, err = %v", got, err)
	}
	if err := s.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := s.KitsuStates(ctx); err != nil || len(got) != 0 {
		t.Errorf("after reset: %v, err = %v", got, err)
	}
}

func TestAccountsPin(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if a, err := s.Accounts(ctx); err != nil || a != (Accounts{}) {
		t.Fatalf("empty: %+v %v", a, err)
	}
	want := Accounts{Stremio: "s1", Trakt: "t1"}
	if err := s.PinAccounts(ctx, want); err != nil {
		t.Fatal(err)
	}
	if err := s.PinAccounts(ctx, Accounts{Stremio: "s2", Trakt: "t2"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	if a, err := s.Accounts(ctx); err != nil || a != want {
		t.Errorf("accounts = %+v %v, want %+v", a, err, want)
	}
}
