package syncer

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/alert"
	"github.com/blazemv/trakt-stremio-sync/internal/bitfield"
	"github.com/blazemv/trakt-stremio-sync/internal/cinemeta"
	"github.com/blazemv/trakt-stremio-sync/internal/mapping"
	"github.com/blazemv/trakt-stremio-sync/internal/store"
	"github.com/blazemv/trakt-stremio-sync/internal/stremio"
	"github.com/blazemv/trakt-stremio-sync/internal/trakt"
)

type fakeStremio struct {
	items  map[string]stremio.Item
	gets   [][]string
	puts   [][]stremio.Item
	putErr error
	onGet  func(call int)
	getErr func(ids []string) error
	hide   map[string]bool
	user   string
}

func (f *fakeStremio) UserID(context.Context) (string, error) {
	return cmp.Or(f.user, "stremio-user-1"), nil
}

func (f *fakeStremio) Meta(context.Context) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	for id, it := range f.items {
		out[id] = it.MTime
	}
	return out, nil
}

func (f *fakeStremio) Get(_ context.Context, ids []string) ([]stremio.Item, error) {
	f.gets = append(f.gets, ids)
	if f.onGet != nil {
		f.onGet(len(f.gets))
	}
	if f.getErr != nil {
		if err := f.getErr(ids); err != nil {
			return nil, err
		}
	}
	var out []stremio.Item
	for _, id := range ids {
		if it, ok := f.items[id]; ok && !f.hide[id] {
			out = append(out, it)
		}
	}
	return out, nil
}

func (f *fakeStremio) Put(_ context.Context, items []stremio.Item) error {
	f.puts = append(f.puts, items)
	if f.putErr != nil {
		return f.putErr
	}
	for _, it := range items {
		f.items[it.ID] = it
	}
	return nil
}

type fakeTrakt struct {
	shows    map[string]trakt.IDs
	titles   map[string]string
	episodes map[int64][]trakt.Episode
	plays    map[int64]int
	movies   map[string]int
	adds     []trakt.History
	removes  []trakt.History
	addErr   error
	unknown  map[string]bool
	epCalls  int
	user     string
}

func (f *fakeTrakt) UserID(context.Context) (string, error) {
	return cmp.Or(f.user, "trakt-user-1"), nil
}

func (f *fakeTrakt) WatchedShows(context.Context) ([]trakt.WatchedShow, error) {
	var out []trakt.WatchedShow
	for _, imdb := range slices.Sorted(maps.Keys(f.shows)) {
		ids := f.shows[imdb]
		bySeason := map[int][]trakt.WatchedEpisode{}
		for _, e := range f.episodes[ids.Trakt] {
			if p := f.plays[e.IDs.Trakt]; p > 0 {
				bySeason[e.Season] = append(bySeason[e.Season], trakt.WatchedEpisode{Number: e.Number, Plays: p})
			}
		}
		if len(bySeason) == 0 {
			continue
		}
		ws := trakt.WatchedShow{Show: ids, Title: f.titles[imdb]}
		for _, s := range slices.Sorted(maps.Keys(bySeason)) {
			ws.Seasons = append(ws.Seasons, trakt.WatchedSeason{Number: s, Episodes: bySeason[s]})
		}
		out = append(out, ws)
	}
	return out, nil
}

func (f *fakeTrakt) WatchedMovies(context.Context) ([]trakt.WatchedMovie, error) {
	var out []trakt.WatchedMovie
	for _, imdb := range slices.Sorted(maps.Keys(f.movies)) {
		if p := f.movies[imdb]; p > 0 {
			out = append(out, trakt.WatchedMovie{Movie: trakt.IDs{IMDB: imdb}, Title: f.titles[imdb], Plays: p})
		}
	}
	return out, nil
}

func (f *fakeTrakt) ShowByIMDB(_ context.Context, imdb string) (trakt.IDs, bool, error) {
	ids, ok := f.shows[imdb]
	return ids, ok, nil
}

func (f *fakeTrakt) Episodes(_ context.Context, id int64) ([]trakt.Episode, error) {
	f.epCalls++
	return f.episodes[id], nil
}

func (f *fakeTrakt) AddHistory(_ context.Context, h trakt.History) (trakt.History, error) {
	if f.addErr != nil {
		return trakt.History{}, f.addErr
	}
	f.adds = append(f.adds, h)
	var nf trakt.History
	for _, e := range h.Episodes {
		f.plays[e.IDs.Trakt]++
	}
	for _, m := range h.Movies {
		if f.unknown[m.IDs.IMDB] {
			nf.Movies = append(nf.Movies, trakt.HistoryItem{IDs: trakt.IDs{IMDB: m.IDs.IMDB}})
			continue
		}
		f.movies[m.IDs.IMDB]++
	}
	return nf, nil
}

func (f *fakeTrakt) RemoveHistory(_ context.Context, h trakt.History) error {
	f.removes = append(f.removes, h)
	for _, e := range h.Episodes {
		f.plays[e.IDs.Trakt] = 0
	}
	for _, m := range h.Movies {
		f.movies[m.IDs.IMDB] = 0
	}
	return nil
}

type fakeCinemeta map[string]cinemeta.Meta

func (f fakeCinemeta) Meta(_ context.Context, typ, id string) (cinemeta.Meta, error) {
	if m, ok := f[id]; ok && m.Type == typ {
		return m, nil
	}
	return cinemeta.Meta{}, nil
}

type memStore struct {
	showMaps map[string]store.ShowMap
	matches  map[string][]mapping.Match
	pairs    map[string]store.Pair
	snaps    map[string]store.Snapshot
	missing  map[string]time.Time
	issues   map[string]alert.State
	kitsu    map[string]store.KitsuState
	kitsuErr error
	writes   int
	accounts store.Accounts
}

func (m *memStore) Accounts(context.Context) (store.Accounts, error) { return m.accounts, nil }

func (m *memStore) PinAccounts(_ context.Context, a store.Accounts) error {
	m.accounts.Stremio = cmp.Or(m.accounts.Stremio, a.Stremio)
	m.accounts.Trakt = cmp.Or(m.accounts.Trakt, a.Trakt)
	return nil
}

func (m *memStore) Issues(context.Context) (map[string]alert.State, error) {
	return maps.Clone(m.issues), nil
}

func (m *memStore) Ignored(context.Context) (map[string]time.Time, error) { return nil, nil }

func (m *memStore) ReplaceIssues(_ context.Context, sts []alert.State) error {
	m.issues = map[string]alert.State{}
	for _, st := range sts {
		m.issues[st.Key] = st
	}
	return nil
}

func (m *memStore) ShowMap(_ context.Context, imdb string) (store.ShowMap, bool, error) {
	sm, ok := m.showMaps[imdb]
	return sm, ok, nil
}

func (m *memStore) SaveShowMap(_ context.Context, sm store.ShowMap, ms []mapping.Match) error {
	m.writes++
	m.showMaps[sm.IMDB] = sm
	m.matches[sm.IMDB] = ms
	return nil
}

func (m *memStore) Matches(_ context.Context, imdbs []string) ([]mapping.Match, error) {
	var out []mapping.Match
	for _, imdb := range imdbs {
		out = append(out, m.matches[imdb]...)
	}
	return out, nil
}

func (m *memStore) Pairs(context.Context) (map[string]store.Pair, error) {
	return maps.Clone(m.pairs), nil
}

func (m *memStore) SavePairs(_ context.Context, ps []store.Pair) error {
	m.writes++
	for _, p := range ps {
		m.pairs[p.Key] = p
	}
	return nil
}

func (m *memStore) Snapshots(context.Context) (map[string]store.Snapshot, error) {
	return maps.Clone(m.snaps), nil
}

func (m *memStore) SaveSnapshots(_ context.Context, sns []store.Snapshot) error {
	m.writes++
	for _, s := range sns {
		m.snaps[s.ID] = s
	}
	return nil
}

func (m *memStore) TraktMissing(context.Context) (map[string]time.Time, error) {
	return maps.Clone(m.missing), nil
}

func (m *memStore) MarkTraktMissing(_ context.Context, keys []string, at time.Time) error {
	m.writes++
	for _, k := range keys {
		m.missing[k] = at
	}
	return nil
}

func (m *memStore) KitsuStates(context.Context) (map[string]store.KitsuState, error) {
	if m.kitsuErr != nil {
		return nil, m.kitsuErr
	}
	return maps.Clone(m.kitsu), nil
}

func (m *memStore) SaveKitsuStates(_ context.Context, sts []store.KitsuState) error {
	if m.kitsuErr != nil {
		return m.kitsuErr
	}
	m.writes++
	for _, st := range sts {
		m.kitsu[st.ID] = st
	}
	return nil
}

func (m *memStore) reset() {
	m.pairs = map[string]store.Pair{}
	m.snaps = map[string]store.Snapshot{}
}

type world struct {
	t     *testing.T
	st    *fakeStremio
	tr    *fakeTrakt
	cm    fakeCinemeta
	cmLog *cinemetaLog
	db    *memStore
	ka    *fakeKitsu
	ks    *Kitsu
	now   time.Time
	logs  *bytes.Buffer
}

func newWorld(t *testing.T) *world {
	return &world{
		t:  t,
		st: &fakeStremio{items: map[string]stremio.Item{}},
		tr: &fakeTrakt{shows: map[string]trakt.IDs{}, titles: map[string]string{}, episodes: map[int64][]trakt.Episode{},
			plays: map[int64]int{}, movies: map[string]int{}},
		cm: fakeCinemeta{},
		db: &memStore{showMaps: map[string]store.ShowMap{}, matches: map[string][]mapping.Match{}, pairs: map[string]store.Pair{},
			snaps: map[string]store.Snapshot{}, missing: map[string]time.Time{}, issues: map[string]alert.State{}, kitsu: map[string]store.KitsuState{}},
		now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC),
	}
}

func (w *world) cycle(o Opts) (Report, error) {
	log := slog.New(slog.DiscardHandler)
	if w.logs != nil {
		log = slog.New(slog.NewTextHandler(w.logs, nil))
	}
	var cm CinemetaAPI = w.cm
	if w.cmLog != nil {
		cm = loggedCinemeta{w.cm, w.cmLog}
	}
	r := &Runner{Stremio: w.st, Trakt: w.tr, Cinemeta: cm, Store: w.db, Kitsu: w.ks, DeleteLimit: 25,
		Now: func() time.Time { return w.now }, Log: log}
	return r.Cycle(context.Background(), o)
}

func (w *world) mustCycle(o Opts) Report {
	w.t.Helper()
	rep, err := w.cycle(o)
	if err != nil {
		w.t.Fatalf("cycle: %v", err)
	}
	return rep
}

func vid(imdb string, s, e int) string { return fmt.Sprintf("%s:%d:%d", imdb, s, e) }

func (w *world) showTraktID(imdb string) int64 { return w.tr.shows[imdb].Trakt }

func (w *world) traktEp(imdb string, e int) int64 { return w.showTraktID(imdb)*1000 + int64(e) }

// addShow: Cinemeta season `season` E1..n; Trakt S1E(offset+e), matched by TVDB id.
func (w *world) addShow(imdb, name string, season, n, offset int) {
	showID := int64(100 + len(w.tr.shows))
	w.tr.shows[imdb] = trakt.IDs{Trakt: showID, IMDB: imdb}
	w.tr.titles[imdb] = name
	m := cinemeta.Meta{ID: imdb, Type: "series", Name: name, Poster: "p.jpg"}
	for e := 1; e <= n; e++ {
		tvdb := showID*10000 + int64(e)
		m.Videos = append(m.Videos, cinemeta.Video{ID: vid(imdb, season, e), Season: season, Episode: e, TVDBID: tvdb})
		w.tr.episodes[showID] = append(w.tr.episodes[showID],
			trakt.Episode{Season: 1, Number: offset + e, IDs: trakt.IDs{Trakt: showID*1000 + int64(e), TVDB: tvdb}})
	}
	w.cm[imdb] = m
}

func (w *world) seriesItem(imdb string, mtime time.Time, ticked ...string) stremio.Item {
	b := bitfield.New(w.cm[imdb].VideoIDs())
	for _, k := range ticked {
		b.Set(k, true)
	}
	return stremio.Item{ID: imdb, Name: w.cm[imdb].Name, Type: "series", CTime: mtime, MTime: mtime,
		State: stremio.State{Watched: b.Field().String()}}
}

func (w *world) ticks(it stremio.Item) []string {
	w.t.Helper()
	if it.State.Watched == "" {
		return nil
	}
	f, err := bitfield.Parse(it.State.Watched)
	if err != nil {
		w.t.Fatal(err)
	}
	return bitfield.FromField(f, w.cm[it.ID].VideoIDs()).Ticked()
}

func (w *world) put(id string) (stremio.Item, bool) {
	for i := len(w.st.puts) - 1; i >= 0; i-- {
		for _, it := range w.st.puts[i] {
			if it.ID == id {
				return it, true
			}
		}
	}
	return stremio.Item{}, false
}

func vids(imdb string, s, from, to int) []string {
	var out []string
	for e := from; e <= to; e++ {
		out = append(out, vid(imdb, s, e))
	}
	return out
}

const showOne = "tt9000008"

func (w *world) exampleShowOne() { w.addShow(showOne, "Example Show One", 3, 12, 24) }

func TestCycleTicksShowOne(t *testing.T) {
	w := newWorld(t)
	w.exampleShowOne()
	for n := 29; n <= 34; n++ {
		w.tr.plays[w.traktEp(showOne, n-24)] = 1
	}
	w.st.items[showOne] = w.seriesItem(showOne, w.now.Add(-time.Hour), vid(showOne, 3, 4), vid(showOne, 3, 5))

	rep := w.mustCycle(Opts{})

	it, ok := w.put(showOne)
	if !ok {
		t.Fatal("no put for showOne")
	}
	if got := w.ticks(it); !slices.Equal(got, vids(showOne, 3, 4, 10)) {
		t.Errorf("ticks = %v", got)
	}
	if !it.MTime.Equal(w.now) || it.Removed {
		t.Errorf("item mtime=%v removed=%v", it.MTime, it.Removed)
	}
	if len(w.tr.adds) != 1 || len(w.tr.adds[0].Episodes) != 1 || w.tr.adds[0].Episodes[0].IDs.Trakt != w.traktEp(showOne, 4) {
		t.Errorf("trakt adds = %+v", w.tr.adds)
	}
	if rep.Ticked != 5 || rep.Added != 1 || rep.Unticked+rep.Removed != 0 {
		t.Errorf("report = %+v", rep)
	}
	if p := w.db.pairs[vid(showOne, 3, 10)]; !p.Watched || p.TraktID != w.traktEp(showOne, 10) {
		t.Errorf("agreed 3:10 = %+v", p)
	}
}

func TestCycleCreatesHiddenItem(t *testing.T) {
	w := newWorld(t)
	w.addShow("tt9000006", "Example Show Five", 1, 12, 0)
	w.tr.plays[w.traktEp("tt9000006", 1)] = 1

	rep := w.mustCycle(Opts{})

	it, ok := w.put("tt9000006")
	if !ok {
		t.Fatal("no hidden item created")
	}
	if !it.Removed || !it.Temp || it.Name != "Example Show Five" || it.Type != "series" || !it.MTime.Equal(w.now) {
		t.Errorf("item = %+v", it)
	}
	if got := w.ticks(it); !slices.Equal(got, []string{vid("tt9000006", 1, 1)}) {
		t.Errorf("ticks = %v", got)
	}
	if rep.Created != 1 || rep.Ticked != 1 {
		t.Errorf("report = %+v", rep)
	}
	if s := w.db.snaps["tt9000006"]; !s.Removed || !s.MTime.Equal(w.now) || len(s.Ticks) != 1 {
		t.Errorf("snapshot = %+v", s)
	}
}

func TestCycleMovies(t *testing.T) {
	w := newWorld(t)
	w.cm["tt9000002"] = cinemeta.Meta{ID: "tt9000002", Type: "movie", Name: "Example Movie Two"}
	w.cm["tt9000001"] = cinemeta.Meta{ID: "tt9000001", Type: "movie", Name: "Example Movie Three"}
	watched := w.now.Add(-48 * time.Hour)
	w.st.items["tt9000002"] = stremio.Item{ID: "tt9000002", Type: "movie", MTime: w.now.Add(-time.Hour),
		State: stremio.State{TimesWatched: 1, LastWatched: &watched}}
	w.tr.movies["tt9000001"] = 2

	rep := w.mustCycle(Opts{})

	if len(w.tr.adds) != 1 || len(w.tr.adds[0].Movies) != 1 {
		t.Fatalf("adds = %+v", w.tr.adds)
	}
	if m := w.tr.adds[0].Movies[0]; m.IDs.IMDB != "tt9000002" || m.WatchedAt == nil || !m.WatchedAt.Equal(watched) {
		t.Errorf("movie add = %+v", m)
	}
	it, ok := w.put("tt9000001")
	if !ok || !it.MovieWatched() || !it.Removed || it.Name != "Example Movie Three" {
		t.Errorf("hidden movie = %+v (ok=%v)", it, ok)
	}
	if rep.Added != 1 || rep.Ticked != 1 || rep.Created != 1 {
		t.Errorf("report = %+v", rep)
	}
}

func TestCyclePushesStremioTick(t *testing.T) {
	w := newWorld(t)
	w.exampleShowOne()
	w.tr.plays[w.traktEp(showOne, 5)] = 1
	w.st.items[showOne] = w.seriesItem(showOne, w.now.Add(-time.Hour), vid(showOne, 3, 4), vid(showOne, 3, 5))
	w.mustCycle(Opts{})

	w.now = w.now.Add(10 * time.Minute)
	watched := w.now.Add(-2 * time.Minute)
	it := w.seriesItem(showOne, w.now.Add(-time.Minute), vids(showOne, 3, 4, 6)...)
	it.State.LastWatched = &watched
	it.State.VideoID = vid(showOne, 3, 6)
	w.st.items[showOne] = it
	puts := len(w.st.puts)

	rep := w.mustCycle(Opts{})

	last := w.tr.adds[len(w.tr.adds)-1]
	if len(last.Episodes) != 1 || last.Episodes[0].IDs.Trakt != w.traktEp(showOne, 6) || !last.Episodes[0].WatchedAt.Equal(watched) {
		t.Errorf("add = %+v", last)
	}
	if len(w.st.puts) != puts || rep.Ticked != 0 || rep.Added != 1 {
		t.Errorf("puts %d→%d, report = %+v", puts, len(w.st.puts), rep)
	}
}

func kitsuItem(id, name string, at time.Time, values ...byte) stremio.Item {
	f := bitfield.Field{AnchorVideo: id + ":1:1", AnchorLength: 1, Values: values}
	return stremio.Item{ID: id, Name: name, Type: "series", MTime: at, State: stremio.State{Watched: f.String()}}
}

func TestCycleIssuesUnmatched(t *testing.T) {
	w := newWorld(t)
	w.exampleShowOne()
	m := w.cm[showOne]
	m.Videos = append(m.Videos, cinemeta.Video{ID: vid(showOne, 0, 1), Season: 0, Episode: 1, Name: "Recap"})
	w.cm[showOne] = m
	showID := w.showTraktID(showOne)
	w.tr.episodes[showID] = append(w.tr.episodes[showID], trakt.Episode{Season: 2, Number: 1, IDs: trakt.IDs{Trakt: showID*1000 + 99}})
	w.tr.plays[showID*1000+99] = 1
	w.st.items[showOne] = w.seriesItem(showOne, w.now.Add(-time.Hour), vid(showOne, 0, 1))

	rep := w.mustCycle(Opts{})

	want := []alert.Issue{
		{Key: "trakt:" + showOne + ":2:1", Group: showOne, Title: "Example Show One",
			Line: "Example Show One S2E1: watched on Trakt, no matching Stremio episode"},
		{Key: vid(showOne, 0, 1), Group: showOne, Title: "Example Show One",
			Line: `Example Show One S0E1 "Recap": watched in Stremio, no matching Trakt episode`},
	}
	if !slices.Equal(rep.Issues, want) {
		t.Errorf("issues = %+v", rep.Issues)
	}
	if rep.Unmatched != 2 || !slices.Equal(rep.UnmatchedTitles, []string{"Example Show One"}) {
		t.Errorf("report = %+v", rep)
	}
}

func TestCycleIssuesForeignItems(t *testing.T) {
	w := newWorld(t)
	w.exampleShowOne()
	w.tr.plays[w.traktEp(showOne, 1)] = 1
	at := w.now.Add(-time.Hour)
	w.st.items[showOne] = w.seriesItem(showOne, at)
	w.st.items["kitsu:9003"] = kitsuItem("kitsu:9003", "Example Anime Six", at, 1)
	w.st.items["kitsu:1"] = kitsuItem("kitsu:1", "Example Anime Eight", at, 0)
	w.st.items["tv:x"] = stremio.Item{ID: "tv:x", Name: "News", Type: "tv", MTime: at, State: stremio.State{TimesWatched: 3}}

	rep := w.mustCycle(Opts{})

	want := []alert.Issue{{Key: "kitsu:9003", Group: "kitsu:9003", Title: "Example Anime Six",
		Line: "Example Anime Six (kitsu:9003): watched in Stremio, only IMDb ids can sync"}}
	if !slices.Equal(rep.Issues, want) || rep.Skipped != 3 {
		t.Errorf("issues = %+v, report = %+v", rep.Issues, rep)
	}
	if _, ok := w.put(showOne); !ok {
		t.Fatal("no put for showOne")
	}
	for _, batch := range w.st.puts {
		for _, it := range batch {
			if !strings.HasPrefix(it.ID, "tt") {
				t.Errorf("put non-tt item %s", it.ID)
			}
		}
	}
}

func TestCycleForeignReadFailureKeepsSyncing(t *testing.T) {
	w := newWorld(t)
	w.exampleShowOne()
	w.tr.plays[w.traktEp(showOne, 1)] = 1
	at := w.now.Add(-time.Hour)
	w.st.items[showOne] = w.seriesItem(showOne, at)
	w.st.items["kitsu:9003"] = kitsuItem("kitsu:9003", "Example Anime Six", at, 1)
	w.st.getErr = func(ids []string) error {
		if slices.ContainsFunc(ids, func(id string) bool { return !strings.HasPrefix(id, "tt") }) {
			return errors.New("stremio datastoreGet: libraryItem.state: bad field")
		}
		return nil
	}
	kitsuLine := "Example Anime Six (kitsu:9003): watched in Stremio, only IMDb ids can sync"
	w.db.issues = map[string]alert.State{
		"kitsu:9003":    {Key: "kitsu:9003", Group: "kitsu:9003", Line: kitsuLine, FirstSeen: w.now.Add(-20 * time.Hour)},
		"kitsu:1":       {Key: "kitsu:1", Group: "kitsu:1", Line: "Example Anime Eight (kitsu:1): watched in Stremio, only IMDb ids can sync"},
		"tt0000001:1:1": {Key: "tt0000001:1:1", Group: "tt0000001", Line: "Old Show S1E1: watched in Stremio, not on Trakt"},
	}
	w.logs = &bytes.Buffer{}

	rep := w.mustCycle(Opts{})

	if it, ok := w.put(showOne); !ok || !slices.Equal(w.ticks(it), []string{vid(showOne, 3, 1)}) {
		t.Errorf("showOne not synced: put=%v", ok)
	}
	want := []alert.Issue{{Key: "kitsu:9003", Group: "kitsu:9003", Title: "kitsu:9003", Line: kitsuLine}}
	if !slices.Equal(rep.Issues, want) {
		t.Errorf("issues = %+v", rep.Issues)
	}
	if !strings.Contains(w.logs.String(), `level=WARN msg="cannot read non-IMDb items, keeping their last issues"`) {
		t.Errorf("no warning in logs:\n%s", w.logs)
	}
}

func TestCycleIssuesGuard(t *testing.T) {
	w := newWorld(t)
	w.addShow("tt1000001", "Big Show", 1, 30, 0)
	for e := 1; e <= 26; e++ {
		w.tr.plays[w.traktEp("tt1000001", e)] = 1
	}
	w.st.items["tt1000001"] = w.seriesItem("tt1000001", w.now.Add(-time.Hour), vids("tt1000001", 1, 1, 26)...)
	if rep := w.mustCycle(Opts{}); len(rep.Issues) != 0 {
		t.Fatalf("clean cycle issues = %+v", rep.Issues)
	}

	w.now = w.now.Add(10 * time.Minute)
	w.st.items["tt1000001"] = w.seriesItem("tt1000001", w.now.Add(-time.Minute))
	rep := w.mustCycle(Opts{})

	want := []alert.Issue{{Key: alert.GuardKey, Group: alert.GuardKey, Title: "Delete guard",
		Line: "Delete guard held 26 removals. Review with: worker once --dry-run --allow-deletes, then apply with: worker once --allow-deletes"}}
	if !slices.Equal(rep.Issues, want) {
		t.Errorf("issues = %+v", rep.Issues)
	}
}

func TestCycleIssuesRejected(t *testing.T) {
	w := newWorld(t)
	w.cm["tt0000111"] = cinemeta.Meta{ID: "tt0000111", Type: "movie", Name: "Obscure Film"}
	w.st.items["tt0000111"] = stremio.Item{ID: "tt0000111", Name: "Obscure Film", Type: "movie", MTime: w.now.Add(-time.Hour), State: stremio.State{TimesWatched: 1}}
	w.tr.unknown = map[string]bool{"tt0000111": true}
	want := []alert.Issue{{Key: "tt0000111", Group: "tt0000111", Title: "Obscure Film",
		Line: "Obscure Film: watched in Stremio, Trakt doesn't recognise it"}}

	for i := range 2 {
		if rep := w.mustCycle(Opts{}); !slices.Equal(rep.Issues, want) {
			t.Errorf("cycle %d: issues = %+v", i+1, rep.Issues)
		}
		w.now = w.now.Add(10 * time.Minute)
	}
}

func TestCycleIssuesNotInCinemeta(t *testing.T) {
	w := newWorld(t)
	w.tr.movies["tt0000999"] = 1
	w.tr.titles["tt0000999"] = "Lost Film"

	rep := w.mustCycle(Opts{})

	want := []alert.Issue{{Key: "tt0000999", Group: "tt0000999", Title: "Lost Film",
		Line: "Lost Film: watched on Trakt, not in Cinemeta"}}
	if !slices.Equal(rep.Issues, want) {
		t.Errorf("issues = %+v", rep.Issues)
	}
}

func TestCycleIssuesSurviveMissRefresh(t *testing.T) {
	w := newWorld(t)
	w.exampleShowOne()
	m := w.cm[showOne]
	m.Videos = append(m.Videos, cinemeta.Video{ID: vid(showOne, 0, 1), Season: 0, Episode: 1})
	w.cm[showOne] = m
	w.st.items[showOne] = w.seriesItem(showOne, w.now.Add(-time.Hour), vid(showOne, 0, 1))
	w.st.items["kitsu:9003"] = kitsuItem("kitsu:9003", "Example Anime Six", w.now.Add(-time.Hour), 1)
	w.addShow("tt1000001", "Airing Show", 1, 2, 0)
	w.st.items["tt1000001"] = w.seriesItem("tt1000001", w.now.Add(-time.Hour), vid("tt1000001", 1, 1))
	w.mustCycle(Opts{})

	calls := w.tr.epCalls
	w.now = w.now.Add(40 * time.Minute)
	w.addEpisode("tt1000001", 3)
	w.st.items["tt1000001"] = w.seriesItem("tt1000001", w.now.Add(-time.Minute), vid("tt1000001", 1, 1), vid("tt1000001", 1, 3))
	rep := w.mustCycle(Opts{})

	if w.tr.epCalls != calls+2 {
		t.Fatalf("mapping not refreshed: epCalls %d→%d", calls, w.tr.epCalls)
	}
	var keys []string
	for _, is := range rep.Issues {
		keys = append(keys, is.Key)
	}
	if !slices.Equal(keys, []string{"kitsu:9003", vid(showOne, 0, 1)}) || rep.Unmatched != 1 {
		t.Errorf("issue keys = %v, report = %+v", keys, rep)
	}
}

func TestCyclePutFailureNoDuplicatePlays(t *testing.T) {
	w := newWorld(t)
	w.exampleShowOne()
	w.st.items[showOne] = w.seriesItem(showOne, w.now.Add(-time.Hour), vid(showOne, 3, 4))
	w.tr.plays[w.traktEp(showOne, 6)] = 1
	w.st.putErr = errors.New("datastorePut: boom")

	if _, err := w.cycle(Opts{}); err == nil {
		t.Fatal("cycle succeeded despite put failure")
	}
	if _, ok := w.db.pairs[vid(showOne, 3, 6)]; ok {
		t.Error("unapplied tick has agreed state")
	}
	if _, ok := w.db.snaps[showOne]; ok {
		t.Error("snapshot saved for item whose write failed")
	}

	w.st.putErr = nil
	w.now = w.now.Add(5 * time.Minute)
	w.mustCycle(Opts{})

	if w.tr.plays[w.traktEp(showOne, 4)] != 1 || len(w.tr.adds) != 1 {
		t.Errorf("plays for 3:4 = %d, adds = %d", w.tr.plays[w.traktEp(showOne, 4)], len(w.tr.adds))
	}
	if got := w.ticks(w.st.items[showOne]); !slices.Equal(got, []string{vid(showOne, 3, 4), vid(showOne, 3, 6)}) {
		t.Errorf("ticks = %v", got)
	}
}

func TestCycleGuarded(t *testing.T) {
	w := newWorld(t)
	w.addShow("tt1000001", "Big Show", 1, 30, 0)
	all := vids("tt1000001", 1, 1, 26)
	for e := 1; e <= 26; e++ {
		w.tr.plays[w.traktEp("tt1000001", e)] = 1
	}
	w.st.items["tt1000001"] = w.seriesItem("tt1000001", w.now.Add(-time.Hour), all...)
	w.mustCycle(Opts{})

	w.now = w.now.Add(10 * time.Minute)
	w.st.items["tt1000001"] = w.seriesItem("tt1000001", w.now.Add(-time.Minute))

	rep := w.mustCycle(Opts{})
	if !rep.Guarded || len(w.tr.removes) != 0 || rep.Removed != 0 {
		t.Errorf("guarded=%v removes=%d report=%+v", rep.Guarded, len(w.tr.removes), rep)
	}
	if p := w.db.pairs[all[0]]; !p.Watched {
		t.Errorf("guarded pair changed: %+v", p)
	}

	w.now = w.now.Add(5 * time.Minute)
	rep = w.mustCycle(Opts{AllowDeletes: true})
	if rep.Guarded || len(w.tr.removes) != 1 || len(w.tr.removes[0].Episodes) != 26 || rep.Removed != 26 {
		t.Errorf("allow deletes: removes=%+v report=%+v", w.tr.removes, rep)
	}
	if p := w.db.pairs[all[0]]; p.Watched {
		t.Errorf("pair still watched: %+v", p)
	}
}

func TestCycleAfterResetNoDeletes(t *testing.T) {
	w := newWorld(t)
	w.exampleShowOne()
	w.tr.plays[w.traktEp(showOne, 4)] = 1
	w.tr.plays[w.traktEp(showOne, 5)] = 1
	w.st.items[showOne] = w.seriesItem(showOne, w.now.Add(-time.Hour), vid(showOne, 3, 4), vid(showOne, 3, 5))
	w.mustCycle(Opts{})

	w.db.reset()
	w.now = w.now.Add(10 * time.Minute)
	w.st.items[showOne] = w.seriesItem(showOne, w.now.Add(-time.Minute), vid(showOne, 3, 4))

	rep := w.mustCycle(Opts{})

	if len(w.tr.removes) != 0 || rep.Removed+rep.Unticked != 0 {
		t.Errorf("deletes after reset: %+v", rep)
	}
	if got := w.ticks(w.st.items[showOne]); !slices.Equal(got, []string{vid(showOne, 3, 4), vid(showOne, 3, 5)}) {
		t.Errorf("ticks = %v", got)
	}
}

func TestCycleStaleUploadReticks(t *testing.T) {
	w := newWorld(t)
	w.exampleShowOne()
	for e := 1; e <= 5; e++ {
		w.tr.plays[w.traktEp(showOne, e)] = 1
	}
	w.st.items[showOne] = w.seriesItem(showOne, w.now.Add(-time.Hour), vids(showOne, 3, 1, 5)...)
	w.mustCycle(Opts{})

	w.now = w.now.Add(10 * time.Minute)
	stale := w.seriesItem(showOne, w.now.Add(-time.Minute), vid(showOne, 3, 1), vid(showOne, 3, 2), vid(showOne, 3, 4))
	stale.State.TimeOffset = 500_000
	stale.State.VideoID = vid(showOne, 3, 3)
	w.st.items[showOne] = stale

	rep := w.mustCycle(Opts{})

	if len(w.tr.removes) != 0 || rep.Removed != 0 {
		t.Errorf("stale upload removed from trakt: %+v", rep)
	}
	it := w.st.items[showOne]
	if got := w.ticks(it); !slices.Equal(got, vids(showOne, 3, 1, 5)) || it.State.TimeOffset != 500_000 {
		t.Errorf("ticks = %v, offset = %d", got, it.State.TimeOffset)
	}
}

func TestCycleSkipsItemChangedDuringCycle(t *testing.T) {
	w := newWorld(t)
	w.exampleShowOne()
	w.st.items[showOne] = w.seriesItem(showOne, w.now.Add(-time.Hour), vid(showOne, 3, 4))
	w.tr.plays[w.traktEp(showOne, 6)] = 1
	w.st.onGet = func(call int) {
		if call == 2 {
			w.st.items[showOne] = w.seriesItem(showOne, w.now.Add(-time.Second), vid(showOne, 3, 4), vid(showOne, 3, 7))
		}
	}

	w.mustCycle(Opts{})
	if len(w.st.puts) != 0 {
		t.Errorf("put over a concurrent change: %+v", w.st.puts)
	}
	if _, ok := w.db.snaps[showOne]; ok {
		t.Error("snapshot saved for skipped item")
	}

	w.st.onGet = nil
	w.now = w.now.Add(5 * time.Minute)
	w.mustCycle(Opts{})
	if got := w.ticks(w.st.items[showOne]); !slices.Equal(got, []string{vid(showOne, 3, 4), vid(showOne, 3, 6), vid(showOne, 3, 7)}) {
		t.Errorf("ticks = %v", got)
	}
	if w.tr.plays[w.traktEp(showOne, 7)] != 1 || w.tr.plays[w.traktEp(showOne, 4)] != 1 {
		t.Errorf("plays = %v", w.tr.plays)
	}
}

func TestCycleKeepAlive(t *testing.T) {
	w := newWorld(t)
	for i, imdb := range []string{"tt1000001", "tt1000002", "tt1000003"} {
		w.addShow(imdb, fmt.Sprintf("Show %d", i), 1, 3, 0)
		w.tr.plays[w.traktEp(imdb, 1)] = 1
	}
	old := w.seriesItem("tt1000001", w.now.Add(-331*24*time.Hour), vid("tt1000001", 1, 1))
	old.Removed, old.Temp = true, true
	library := w.seriesItem("tt1000002", w.now.Add(-400*24*time.Hour), vid("tt1000002", 1, 1))
	recent := w.seriesItem("tt1000003", w.now.Add(-100*24*time.Hour), vid("tt1000003", 1, 1))
	recent.Removed, recent.Temp = true, true
	for _, it := range []stremio.Item{old, library, recent} {
		w.st.items[it.ID] = it
	}

	rep := w.mustCycle(Opts{})

	it, ok := w.put("tt1000001")
	if !ok || !it.MTime.Equal(w.now) || !slices.Equal(w.ticks(it), []string{vid("tt1000001", 1, 1)}) {
		t.Errorf("kept-alive item = %+v (ok=%v)", it, ok)
	}
	for _, id := range []string{"tt1000002", "tt1000003"} {
		if _, ok := w.put(id); ok {
			t.Errorf("%s touched", id)
		}
	}
	if rep.KeptAlive != 1 {
		t.Errorf("report = %+v", rep)
	}

	w.now = w.now.Add(5 * time.Minute)
	puts := len(w.st.puts)
	w.mustCycle(Opts{})
	if len(w.st.puts) != puts {
		t.Errorf("second cycle wrote again: %+v", w.st.puts[puts:])
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	w := newWorld(t)
	w.exampleShowOne()
	w.addShow("tt9000006", "Example Show Five", 1, 12, 0)
	w.st.items[showOne] = w.seriesItem(showOne, w.now.Add(-time.Hour), vid(showOne, 3, 4))
	w.tr.plays[w.traktEp(showOne, 6)] = 1
	w.tr.plays[w.traktEp("tt9000006", 1)] = 1
	w.logs = &bytes.Buffer{}

	rep := w.mustCycle(Opts{DryRun: true})

	if len(w.st.puts)+len(w.tr.adds)+len(w.tr.removes)+w.db.writes != 0 {
		t.Errorf("dry run wrote: puts=%d adds=%d removes=%d store=%d", len(w.st.puts), len(w.tr.adds), len(w.tr.removes), w.db.writes)
	}
	if rep.Ticked != 2 || rep.Added != 1 || rep.Created != 1 {
		t.Errorf("report = %+v", rep)
	}
	if logs := w.logs.String(); !strings.Contains(logs, `msg="would apply"`) || !strings.Contains(logs, " mark_stremio=") || !strings.Contains(logs, " add_trakt=") {
		t.Errorf("plan log:\n%s", logs)
	}
}

func TestCycleItemMissingFromGetIsLeftAlone(t *testing.T) {
	w := newWorld(t)
	w.exampleShowOne()
	w.tr.plays[w.traktEp(showOne, 4)] = 1
	w.st.items[showOne] = w.seriesItem(showOne, w.now.Add(-time.Hour), vid(showOne, 3, 4))
	w.mustCycle(Opts{})

	w.now = w.now.Add(10 * time.Minute)
	it := w.st.items[showOne]
	it.MTime = w.now.Add(-time.Minute)
	w.st.items[showOne] = it
	w.st.hide = map[string]bool{showOne: true}

	rep := w.mustCycle(Opts{})

	if len(w.tr.removes) != 0 || rep.Removed != 0 || rep.Skipped != 1 {
		t.Errorf("removes=%d report=%+v", len(w.tr.removes), rep)
	}
	if p := w.db.pairs[vid(showOne, 3, 4)]; !p.Watched {
		t.Errorf("pair = %+v", p)
	}
}

func TestCycleTraktFailureStopsWrites(t *testing.T) {
	w := newWorld(t)
	w.exampleShowOne()
	it := w.seriesItem(showOne, w.now.Add(-time.Hour), vid(showOne, 3, 4))
	watched := w.now.Add(-90 * time.Minute)
	it.State.LastWatched = &watched
	w.st.items[showOne] = it
	w.tr.addErr = errors.New("trakt 502")

	if _, err := w.cycle(Opts{}); err == nil {
		t.Fatal("cycle succeeded despite trakt failure")
	}
	if len(w.st.puts) != 0 {
		t.Errorf("stremio written after trakt failure: %+v", w.st.puts)
	}
	if len(w.db.pairs) != 0 {
		t.Errorf("pairs saved: %+v", w.db.pairs)
	}
	if _, ok := w.db.snaps[showOne]; ok {
		t.Error("snapshot saved for item with unapplied writes")
	}

	w.tr.addErr = nil
	w.now = w.now.Add(5 * time.Minute)
	w.mustCycle(Opts{})
	if len(w.tr.adds) != 1 || !w.tr.adds[0].Episodes[0].WatchedAt.Equal(watched) {
		t.Errorf("retry add = %+v", w.tr.adds)
	}
}

func TestCycleTraktNotFoundKeepsStremioMark(t *testing.T) {
	w := newWorld(t)
	w.cm["tt0000111"] = cinemeta.Meta{ID: "tt0000111", Type: "movie", Name: "Obscure Film"}
	w.st.items["tt0000111"] = stremio.Item{ID: "tt0000111", Type: "movie", MTime: w.now.Add(-time.Hour), State: stremio.State{TimesWatched: 1}}
	w.tr.unknown = map[string]bool{"tt0000111": true}

	rep := w.mustCycle(Opts{})
	if _, ok := w.db.pairs["tt0000111"]; ok {
		t.Errorf("rejected add recorded as agreed: %+v", w.db.pairs)
	}
	if _, ok := w.db.missing["tt0000111"]; !ok || rep.Unmatched == 0 || rep.Added != 0 {
		t.Errorf("missing=%v report=%+v", w.db.missing, rep)
	}

	for range 2 {
		w.now = w.now.Add(10 * time.Minute)
		rep = w.mustCycle(Opts{})
	}
	if !w.st.items["tt0000111"].MovieWatched() || rep.Unticked != 0 || len(w.tr.adds) != 1 {
		t.Errorf("after retries: watched=%v adds=%d report=%+v", w.st.items["tt0000111"].MovieWatched(), len(w.tr.adds), rep)
	}

	w.now = w.now.Add(8 * 24 * time.Hour)
	w.mustCycle(Opts{})
	if len(w.tr.adds) != 2 {
		t.Errorf("no retry after a week: adds=%d", len(w.tr.adds))
	}
}

func (w *world) renameVideo(imdb, from string, season, episode int) {
	m := w.cm[imdb]
	m.Videos = slices.Clone(m.Videos)
	for i, v := range m.Videos {
		if v.ID == from {
			m.Videos[i].ID, m.Videos[i].Season, m.Videos[i].Episode = vid(imdb, season, episode), season, episode
		}
	}
	w.cm[imdb] = m
}

func TestCycleUnappliedTickNotRecorded(t *testing.T) {
	w := newWorld(t)
	w.addShow("tt1000001", "Drifting Show", 1, 3, 0)
	w.tr.plays[w.traktEp("tt1000001", 1)] = 1
	w.st.items["tt1000001"] = w.seriesItem("tt1000001", w.now.Add(-time.Hour), vid("tt1000001", 1, 1))
	w.mustCycle(Opts{})

	w.renameVideo("tt1000001", vid("tt1000001", 1, 3), 2, 1)
	w.tr.plays[w.traktEp("tt1000001", 3)] = 1
	w.now = w.now.Add(5 * time.Minute)
	w.mustCycle(Opts{})
	if p, ok := w.db.pairs[vid("tt1000001", 1, 3)]; ok {
		t.Errorf("unapplied tick recorded: %+v", p)
	}

	w.now = w.now.Add(5 * time.Minute)
	rep := w.mustCycle(Opts{})
	if len(w.tr.removes) != 0 || rep.Removed != 0 || w.tr.plays[w.traktEp("tt1000001", 3)] != 1 {
		t.Errorf("trakt play removed: removes=%+v report=%+v", w.tr.removes, rep)
	}
}

func TestCycleMovieKeyOnSeriesItemNotApplied(t *testing.T) {
	w := newWorld(t)
	w.addShow("tt1000001", "Series In Stremio", 1, 3, 0)
	w.st.items["tt1000001"] = w.seriesItem("tt1000001", w.now.Add(-time.Hour))
	w.tr.movies["tt1000001"] = 1
	w.mustCycle(Opts{})
	if p, ok := w.db.pairs["tt1000001"]; ok {
		t.Errorf("movie tick on a series item recorded: %+v", p)
	}

	w.now = w.now.Add(5 * time.Minute)
	w.mustCycle(Opts{})
	if len(w.tr.removes) != 0 || w.tr.movies["tt1000001"] != 1 {
		t.Errorf("trakt movie play removed: %+v", w.tr.removes)
	}
}

func (w *world) addEpisode(imdb string, e int) {
	showID := w.showTraktID(imdb)
	tvdb := showID*10000 + int64(e)
	m := w.cm[imdb]
	m.Videos = append(slices.Clone(m.Videos), cinemeta.Video{ID: vid(imdb, 1, e), Season: 1, Episode: e, TVDBID: tvdb})
	w.cm[imdb] = m
	w.tr.episodes[showID] = append(w.tr.episodes[showID], trakt.Episode{Season: 1, Number: e, IDs: trakt.IDs{Trakt: showID*1000 + int64(e), TVDB: tvdb}})
}

func TestCycleNewEpisodeRefreshesMapping(t *testing.T) {
	w := newWorld(t)
	w.addShow("tt1000001", "Airing Show", 1, 2, 0)
	w.tr.plays[w.traktEp("tt1000001", 1)] = 1
	w.st.items["tt1000001"] = w.seriesItem("tt1000001", w.now.Add(-time.Hour), vid("tt1000001", 1, 1))
	w.mustCycle(Opts{})

	w.now = w.now.Add(2 * time.Hour)
	w.addEpisode("tt1000001", 3)
	w.tr.plays[w.traktEp("tt1000001", 3)] = 1
	w.mustCycle(Opts{})
	if got := w.ticks(w.st.items["tt1000001"]); !slices.Equal(got, []string{vid("tt1000001", 1, 1), vid("tt1000001", 1, 3)}) {
		t.Errorf("trakt-side new episode not ticked: %v", got)
	}

	w.now = w.now.Add(2 * time.Hour)
	w.addEpisode("tt1000001", 4)
	w.st.items["tt1000001"] = w.seriesItem("tt1000001", w.now.Add(-time.Minute), vid("tt1000001", 1, 1), vid("tt1000001", 1, 3), vid("tt1000001", 1, 4))
	w.mustCycle(Opts{})
	if w.tr.plays[w.traktEp("tt1000001", 4)] != 1 {
		t.Errorf("stremio-side new episode not added to trakt: %v", w.tr.plays)
	}
}

func TestCycleTraktRenumberHoldsUnticks(t *testing.T) {
	w := newWorld(t)
	w.addShow("tt1000001", "Renumbered", 1, 3, 0)
	all := vids("tt1000001", 1, 1, 3)
	for e := 1; e <= 3; e++ {
		w.tr.plays[w.traktEp("tt1000001", e)] = 1
	}
	w.st.items["tt1000001"] = w.seriesItem("tt1000001", w.now.Add(-time.Hour), all...)
	w.mustCycle(Opts{})

	showID := w.showTraktID("tt1000001")
	for i := range w.tr.episodes[showID] {
		w.tr.episodes[showID][i].Season = 2
	}
	calls := w.tr.epCalls
	w.now = w.now.Add(5 * time.Minute)
	rep := w.mustCycle(Opts{})
	if rep.Unticked != 0 || !slices.Equal(w.ticks(w.st.items["tt1000001"]), all) || w.tr.epCalls != calls {
		t.Errorf("within refresh window: report=%+v epCalls %d→%d", rep, calls, w.tr.epCalls)
	}

	w.now = w.now.Add(40 * time.Minute)
	rep = w.mustCycle(Opts{})
	if rep.Unticked+rep.Removed != 0 || !slices.Equal(w.ticks(w.st.items["tt1000001"]), all) || w.tr.epCalls != calls+1 {
		t.Errorf("after refresh: report=%+v epCalls %d→%d", rep, calls, w.tr.epCalls)
	}
	if p := w.db.pairs[all[2]]; !p.Watched {
		t.Errorf("pair = %+v", p)
	}
}

func TestCycleCinemetaRenameHoldsTraktRemoval(t *testing.T) {
	w := newWorld(t)
	w.addShow("tt1000001", "Renamed Video", 1, 4, 0)
	ticked := vids("tt1000001", 1, 1, 3)
	for e := 1; e <= 3; e++ {
		w.tr.plays[w.traktEp("tt1000001", e)] = 1
	}
	w.st.items["tt1000001"] = w.seriesItem("tt1000001", w.now.Add(-time.Hour), ticked...)
	w.mustCycle(Opts{})

	m := w.cm["tt1000001"]
	m.Videos = slices.Clone(m.Videos)
	m.Videos[1].ID = "tt1000001:1:2x"
	w.cm["tt1000001"] = m
	w.now = w.now.Add(5 * time.Minute)
	it := w.st.items["tt1000001"]
	it.MTime = w.now.Add(-time.Minute)
	w.st.items["tt1000001"] = it

	for range 2 {
		rep := w.mustCycle(Opts{})
		if len(w.tr.removes) != 0 || rep.Removed != 0 {
			t.Fatalf("removed a play cinemeta only renamed: %+v", w.tr.removes)
		}
		w.now = w.now.Add(5 * time.Minute)
	}
	w.now = w.now.Add(35 * time.Minute)
	rep := w.mustCycle(Opts{})
	if len(w.tr.removes) != 0 || w.tr.plays[w.traktEp("tt1000001", 2)] != 1 {
		t.Errorf("after refresh: removes=%+v report=%+v", w.tr.removes, rep)
	}
}

func TestCycleItemMissingFromMetaIsLeftAlone(t *testing.T) {
	w := newWorld(t)
	w.addShow("tt1000001", "Vanished", 1, 3, 0)
	all := vids("tt1000001", 1, 1, 3)
	for e := 1; e <= 3; e++ {
		w.tr.plays[w.traktEp("tt1000001", e)] = 1
	}
	w.st.items["tt1000001"] = w.seriesItem("tt1000001", w.now.Add(-time.Hour), all...)
	w.mustCycle(Opts{})

	it := w.st.items["tt1000001"]
	delete(w.st.items, "tt1000001")
	w.now = w.now.Add(5 * time.Minute)
	rep := w.mustCycle(Opts{})
	if len(w.tr.removes) != 0 || rep.Removed != 0 || rep.Created != 0 || len(w.st.puts) != 0 {
		t.Errorf("acted on an item absent from datastoreMeta: removes=%+v puts=%d report=%+v", w.tr.removes, len(w.st.puts), rep)
	}
	if p := w.db.pairs[all[0]]; !p.Watched {
		t.Errorf("pair dropped: %+v", p)
	}
	w.st.items["tt1000001"] = it
	w.now = w.now.Add(5 * time.Minute)
	if rep := w.mustCycle(Opts{}); rep.Removed+rep.Unticked+rep.Ticked+rep.Added != 0 {
		t.Errorf("after it returns: %+v", rep)
	}
}

func TestCycleAccountPin(t *testing.T) {
	w := newWorld(t)
	w.exampleShowOne()
	w.tr.plays[w.traktEp(showOne, 4)] = 1

	w.mustCycle(Opts{DryRun: true})
	if w.db.accounts != (store.Accounts{}) {
		t.Errorf("dry run pinned %+v", w.db.accounts)
	}
	w.mustCycle(Opts{})
	pinned := store.Accounts{Stremio: "stremio-user-1", Trakt: "trakt-user-1"}
	if w.db.accounts != pinned {
		t.Errorf("pinned %+v, want %+v", w.db.accounts, pinned)
	}

	w.tr.plays[w.traktEp(showOne, 5)] = 1
	for _, tc := range []struct{ stremio, trakt, want string }{
		{"stremio-user-2", "", "stremio account changed"},
		{"", "trakt-user-2", "trakt account changed"},
	} {
		w.st.user, w.tr.user = tc.stremio, tc.trakt
		puts, adds := len(w.st.puts), len(w.tr.adds)
		for _, o := range []Opts{{DryRun: true}, {}} {
			if _, err := w.cycle(o); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s, dry run %v: err = %v", tc.want, o.DryRun, err)
			}
		}
		if len(w.st.puts) != puts || len(w.tr.adds) != adds {
			t.Errorf("%s: cycle wrote", tc.want)
		}
		if w.db.accounts != pinned {
			t.Errorf("%s: pin changed to %+v", tc.want, w.db.accounts)
		}
	}

	w.st.user, w.tr.user = "", ""
	puts := len(w.st.puts)
	w.mustCycle(Opts{})
	if len(w.st.puts) == puts {
		t.Error("nothing synced once the accounts matched again")
	}
}
