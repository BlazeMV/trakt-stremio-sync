package syncer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/alert"
	"github.com/blazemv/trakt-stremio-sync/internal/bitfield"
	"github.com/blazemv/trakt-stremio-sync/internal/cinemeta"
	"github.com/blazemv/trakt-stremio-sync/internal/kitsu"
	"github.com/blazemv/trakt-stremio-sync/internal/stremio"
	"github.com/blazemv/trakt-stremio-sync/internal/trakt"
)

type fakeKitsu struct {
	metas  map[string]kitsu.Meta
	errs   map[string]error
	calls  map[string]int
	onMeta func(id string, call int)
}

func (f *fakeKitsu) Meta(_ context.Context, _, id string) (kitsu.Meta, bool, error) {
	f.calls[id]++
	if f.onMeta != nil {
		f.onMeta(id, f.calls[id])
	}
	if err := f.errs[id]; err != nil {
		return kitsu.Meta{}, false, err
	}
	m, ok := f.metas[id]
	return m, ok, nil
}

type cinemetaLog struct {
	errs  map[string]error
	calls map[string]int
}

type loggedCinemeta struct {
	fakeCinemeta
	log *cinemetaLog
}

func (c loggedCinemeta) Meta(ctx context.Context, typ, id string) (cinemeta.Meta, error) {
	c.log.calls[id]++
	if err := c.log.errs[id]; err != nil {
		return cinemeta.Meta{}, err
	}
	return c.fakeCinemeta.Meta(ctx, typ, id)
}

func (w *world) logCinemeta() {
	w.cmLog = &cinemetaLog{errs: map[string]error{}, calls: map[string]int{}}
}

func (w *world) enableKitsu(limit int) {
	w.ka = &fakeKitsu{metas: map[string]kitsu.Meta{}, errs: map[string]error{}, calls: map[string]int{}}
	w.ks = &Kitsu{Addon: w.ka, AddLimit: limit}
}

func kitsuVideo(metaID string, e int, imdb string, s, ie int) kitsu.Video {
	return kitsu.Video{ID: fmt.Sprintf("%s:%d", metaID, e), Season: 1, Episode: e, IMDB: imdb, IMDBSeason: s, IMDBEpisode: ie, Mapped: true}
}

func (w *world) kitsuShow(id, metaID, name, imdb string, s, n int) {
	m := kitsu.Meta{ID: metaID, Type: "series", Name: name, IMDB: imdb}
	for e := 1; e <= n; e++ {
		m.Videos = append(m.Videos, kitsuVideo(metaID, e, imdb, s, e))
	}
	w.ka.metas[id] = m
}

func (w *world) addKitsuVideo(id string, v kitsu.Video) {
	m := w.ka.metas[id]
	m.Videos = append(slices.Clone(m.Videos), v)
	w.ka.metas[id] = m
}

func (w *world) kitsuMovie(id, name, imdb string) {
	w.ka.metas[id] = kitsu.Meta{ID: id, Type: "movie", Name: name, IMDB: imdb, Videos: []kitsu.Video{{ID: id}}}
}

func (w *world) kitsuEntry(id string, mtime time.Time, eps ...int) stremio.Item {
	m := w.ka.metas[id]
	b := bitfield.New(m.Cinemeta().VideoIDs())
	for _, v := range m.Videos {
		if slices.Contains(eps, v.Episode) {
			b.Set(v.ID, true)
		}
	}
	return stremio.Item{ID: id, Name: m.Name, Type: "series", CTime: mtime, MTime: mtime,
		State: stremio.State{Watched: b.Field().String()}}
}

const animeTwo = "tt9000005"

func (w *world) exampleAnimeTwo() {
	w.addShow(animeTwo, "Example Anime Two", 2, 6, 0)
	w.kitsuShow("kitsu:9004", "kitsu:9004", "Example Anime Two Season 2", animeTwo, 2, 6)
}

func (w *world) wantLogs(lines ...string) {
	w.t.Helper()
	for _, l := range lines {
		if !strings.Contains(w.logs.String(), l) {
			w.t.Errorf("logs lack %q:\n%s", l, w.logs)
		}
	}
}

func TestKitsuIssues(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.exampleAnimeTwo()
	w.addKitsuVideo("kitsu:9004", kitsu.Video{ID: "kitsu:9004:7", Season: 1, Episode: 7, IMDB: animeTwo})
	w.addKitsuVideo("kitsu:9004", kitsuVideo("kitsu:9004", 8, animeTwo, 0, 1))
	m := w.cm[animeTwo]
	m.Videos = append(m.Videos, cinemeta.Video{ID: vid(animeTwo, 0, 1), Season: 0, Episode: 1})
	w.cm[animeTwo] = m
	at := w.now.Add(-time.Hour)
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", at, 1, 7, 8)
	w.st.items["kitsu:1"] = kitsuItem("kitsu:1", "Example Anime Eight", at, 1)
	w.st.items["kitsu:2"] = stremio.Item{ID: "kitsu:2", Name: "Example Anime Nine", Type: "series", MTime: at, State: stremio.State{TimesWatched: 3}}
	w.st.items["tmdb:5"] = stremio.Item{ID: "tmdb:5", Name: "Some Film", Type: "movie", MTime: at, State: stremio.State{TimesWatched: 1}}

	rep := w.mustCycle(Opts{})

	want := []alert.Issue{
		{Key: "kitsu:1", Group: "kitsu:1", Title: "Example Anime Eight", Line: "Example Anime Eight (kitsu:1): watched in Stremio, only IMDb ids can sync"},
		{Key: "kitsu:9004:7", Group: "kitsu:9004", Title: "Example Anime Two Season 2", Line: "Example Anime Two Season 2 E7: watched in Stremio, no matching IMDb episode"},
		{Key: "kitsu:9004:8", Group: "kitsu:9004", Title: "Example Anime Two Season 2", Line: "Example Anime Two Season 2 E8: watched in Stremio, no matching Trakt episode"},
		{Key: "tmdb:5", Group: "tmdb:5", Title: "Some Film", Line: "Some Film (tmdb:5): watched in Stremio, only IMDb ids can sync"},
	}
	if !slices.Equal(rep.Issues, want) {
		t.Errorf("issues = %+v", rep.Issues)
	}
	if rep.Kitsu.Unmatched != 2 {
		t.Errorf("kitsu report = %+v", rep.Kitsu)
	}
}

func TestCycleSeriesPlayCountIsNotWatched(t *testing.T) {
	w := newWorld(t)
	w.st.items["kitsu:2"] = stremio.Item{ID: "kitsu:2", Name: "Example Anime Nine", Type: "series", MTime: w.now.Add(-time.Hour),
		State: stremio.State{TimesWatched: 3}}

	if rep := w.mustCycle(Opts{}); len(rep.Issues) != 0 {
		t.Errorf("issues = %+v", rep.Issues)
	}
}

func TestKitsuPlanDryRun(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.exampleAnimeTwo()
	w.tr.plays[w.traktEp(animeTwo, 2)] = 1
	w.tr.plays[w.traktEp(animeTwo, 4)] = 1
	at := w.now.Add(-time.Hour)
	e := w.kitsuEntry("kitsu:9004", at, 1, 2, 3)
	e.Removed = true
	w.st.items[e.ID] = e
	w.addShow("tt9000010", "Example Anime Four", 1, 2, 0)
	w.kitsuShow("kitsu:9005", "kitsu:9005", "Example Anime Four Alt", "tt9000010", 1, 2)
	w.st.items["kitsu:9005"] = w.kitsuEntry("kitsu:9005", at, 1)
	w.logs = &bytes.Buffer{}

	rep := w.mustCycle(Opts{DryRun: true})

	w.wantLogs(
		`msg="kitsu would apply" title="Example Anime Two Season 2" id=kitsu:9004 add_trakt=tt9000005:2:1,tt9000005:2:3 mark=4`+"\n",
		`msg="kitsu would apply" title="Example Anime Four Alt" id=kitsu:9005 add_trakt=tt9000010:1:1`+"\n",
	)
	if len(w.st.puts)+len(w.tr.adds) != 0 || w.db.writes != 0 {
		t.Errorf("dry run wrote: puts=%d adds=%d store=%d", len(w.st.puts), len(w.tr.adds), w.db.writes)
	}
	if w.tr.epCalls != 2 {
		t.Errorf("epCalls = %d", w.tr.epCalls)
	}
	if rep.Kitsu != (KitsuReport{Entries: 2, Added: 3, Marked: 1}) {
		t.Errorf("kitsu report = %+v", rep.Kitsu)
	}
}

func TestKitsuCache(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.addShow("tt1000003", "Airing Anime", 1, 6, 0)
	w.kitsuShow("kitsu:5", "kitsu:5", "Airing Anime", "tt1000003", 1, 6)
	w.st.items["kitsu:5"] = w.kitsuEntry("kitsu:5", w.now.Add(-time.Hour), 1)
	t0 := w.now

	for _, step := range []struct {
		at    time.Duration
		calls int
	}{{0, 1}, {10 * time.Minute, 1}, {13 * time.Hour, 2}} {
		w.now = t0.Add(step.at)
		w.mustCycle(Opts{DryRun: true})
		if got := w.ka.calls["kitsu:5"]; got != step.calls {
			t.Errorf("t0+%v: addon calls = %d, want %d", step.at, got, step.calls)
		}
	}

	w.addEpisode("tt1000003", 7)
	w.addKitsuVideo("kitsu:5", kitsuVideo("kitsu:5", 7, "tt1000003", 1, 7))
	w.now = t0.Add(13*time.Hour + 10*time.Minute)
	w.st.items["kitsu:5"] = w.kitsuEntry("kitsu:5", w.now.Add(-time.Minute), 1, 7)

	rep := w.mustCycle(Opts{DryRun: true})

	if got := w.ka.calls["kitsu:5"]; got != 3 {
		t.Errorf("addon calls = %d, want a re-fetch for the new anchor", got)
	}
	if len(rep.Issues) != 0 || rep.Kitsu.Added != 2 {
		t.Errorf("issues = %+v, kitsu report = %+v", rep.Issues, rep.Kitsu)
	}
}

func TestKitsuAddonErrorSkipsEntry(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.exampleShowOne()
	w.tr.plays[w.traktEp(showOne, 1)] = 1
	at := w.now.Add(-time.Hour)
	w.st.items[showOne] = w.seriesItem(showOne, at)
	w.exampleAnimeTwo()
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", at, 1)
	w.st.items["mal:99"] = kitsuItem("mal:99", "Lost Anime", at, 1)
	w.ka.errs["mal:99"] = fmt.Errorf("kitsu mal:99: %w", &kitsu.StatusError{Code: 500})
	line := "Lost Anime E3: watched in Stremio, no matching IMDb episode"
	w.db.issues["mal:99:3"] = alert.State{Key: "mal:99:3", Group: "mal:99", Line: line, FirstSeen: w.now.Add(-20 * time.Hour)}
	w.logs = &bytes.Buffer{}

	rep := w.mustCycle(Opts{})

	if _, ok := w.put(showOne); !ok {
		t.Fatal("no put for showOne")
	}
	if !slices.Contains(rep.Issues, alert.Issue{Key: "mal:99:3", Group: "mal:99", Title: "Lost Anime", Line: line}) {
		t.Errorf("stored issue not kept: %+v", rep.Issues)
	}
	if slices.ContainsFunc(rep.Issues, func(is alert.Issue) bool { return is.Key == "mal:99" }) {
		t.Errorf("skipped entry flagged: %+v", rep.Issues)
	}
	w.wantLogs(
		`level=WARN msg="kitsu addon unavailable for some entries, skipping them this cycle" ids=mal:99`,
		`msg="kitsu applying" title="Example Anime Two Season 2"`,
	)
	if rep.Kitsu.Failed || rep.Kitsu.Entries != 1 {
		t.Errorf("kitsu report = %+v", rep.Kitsu)
	}

	w.now = w.now.Add(13 * time.Hour)
	w.ka.errs["kitsu:9004"] = errors.New("boom")
	w.logs.Reset()

	rep = w.mustCycle(Opts{})

	w.wantLogs(
		`level=WARN msg="kitsu addon unavailable for some entries, skipping them this cycle" ids=mal:99 err=`,
		`level=WARN msg="kitsu entries not refreshed this cycle, using cached data" ids=kitsu:9004`,
	)
	if got := w.ka.calls["mal:99"]; got != 1 {
		t.Errorf("addon called after a transport error: mal:99 calls = %d", got)
	}
	if rep.Kitsu.Entries != 1 {
		t.Errorf("stale cache not used: kitsu report = %+v", rep.Kitsu)
	}
}

func TestKitsuMissRefresh(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.addShow("tt1000004", "Weekly Anime", 1, 2, 0)
	w.kitsuShow("kitsu:6", "kitsu:6", "Weekly Anime", "tt1000004", 1, 2)
	w.st.items["kitsu:6"] = w.kitsuEntry("kitsu:6", w.now.Add(-time.Hour), 1)
	t0 := w.now
	w.mustCycle(Opts{})

	w.addEpisode("tt1000004", 3)
	w.addKitsuVideo("kitsu:6", kitsuVideo("kitsu:6", 3, "tt1000004", 1, 3))
	w.now = t0.Add(10 * time.Minute)
	w.st.items["kitsu:6"] = w.kitsuEntry("kitsu:6", w.now.Add(-time.Minute), 1, 3)
	calls := w.tr.epCalls

	rep := w.mustCycle(Opts{})

	want := alert.Issue{Key: "kitsu:6:3", Group: "kitsu:6", Title: "Weekly Anime", Line: "Weekly Anime E3: watched in Stremio, no matching Trakt episode"}
	if w.tr.epCalls != calls || !slices.Contains(rep.Issues, want) {
		t.Errorf("within refresh window: epCalls %d→%d, issues = %+v", calls, w.tr.epCalls, rep.Issues)
	}

	w.now = t0.Add(40 * time.Minute)
	rep = w.mustCycle(Opts{})

	if w.tr.epCalls != calls+1 || len(rep.Issues) != 0 {
		t.Errorf("after refresh: epCalls %d→%d, issues = %+v", calls, w.tr.epCalls, rep.Issues)
	}
}

func TestKitsuPassErrorKeepsIssues(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.exampleShowOne()
	w.tr.plays[w.traktEp(showOne, 1)] = 1
	at := w.now.Add(-time.Hour)
	w.st.items[showOne] = w.seriesItem(showOne, at)
	w.exampleAnimeTwo()
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", at, 1)
	w.db.kitsuErr = errors.New("db gone")
	line := "Example Anime Two Season 2 E7: watched in Stremio, no matching IMDb episode"
	w.db.issues["kitsu:9004:7"] = alert.State{Key: "kitsu:9004:7", Group: "kitsu:9004", Line: line}
	guardLine := "Kitsu add guard held 60 Trakt adds. Apply with: worker once --allow-adds"
	w.db.issues["kitsu-guard"] = alert.State{Key: "kitsu-guard", Group: "kitsu-guard", Line: guardLine}
	w.logs = &bytes.Buffer{}

	rep, err := w.cycle(Opts{})

	if err != nil {
		t.Fatalf("cycle: %v", err)
	}
	if _, ok := w.put(showOne); !ok {
		t.Error("no put for showOne")
	}
	if rep.Kitsu != (KitsuReport{Failed: true}) {
		t.Errorf("kitsu report = %+v", rep.Kitsu)
	}
	want := []alert.Issue{
		{Key: "kitsu-guard", Group: "kitsu-guard", Title: "kitsu-guard", Line: guardLine},
		{Key: "kitsu-pass", Group: "kitsu-pass", Title: "Kitsu sync", Line: "Kitsu sync failed this cycle, see the worker log"},
		{Key: "kitsu:9004:7", Group: "kitsu:9004", Title: "Example Anime Two Season 2", Line: line},
	}
	if !slices.Equal(rep.Issues, want) {
		t.Errorf("issues = %+v", rep.Issues)
	}
	w.wantLogs(`level=WARN msg="kitsu pass skipped this cycle" err="db gone"`)
}

func kitsuVids(id string, eps ...int) []string {
	out := make([]string, len(eps))
	for i, e := range eps {
		out[i] = fmt.Sprintf("%s:%d", id, e)
	}
	return out
}

func (w *world) kitsuMarks(it stremio.Item) []int {
	w.t.Helper()
	m := w.ka.metas[it.ID]
	wd, ok := decode(it, m.Cinemeta())
	if !ok {
		w.t.Fatalf("watched field of %s unreadable", it.ID)
	}
	var eps []int
	for _, v := range m.Videos {
		if wd.Get(v.ID) {
			eps = append(eps, v.Episode)
		}
	}
	return eps
}

func addedEpisodes(h trakt.History) []int64 {
	var out []int64
	for _, e := range h.Episodes {
		out = append(out, e.IDs.Trakt)
	}
	return out
}

func (w *world) addCount(ep int64) int {
	n := 0
	for _, h := range w.tr.adds {
		n += len(slices.DeleteFunc(addedEpisodes(h), func(id int64) bool { return id != ep }))
	}
	return n
}

func (w *world) putSince(from int, match func(id string) bool) bool {
	for _, batch := range w.st.puts[from:] {
		for _, it := range batch {
			if match(it.ID) {
				return true
			}
		}
	}
	return false
}

func is(id string) func(string) bool { return func(s string) bool { return s == id } }

func (w *world) wantKitsuState(id string, marks, pending, trakt []string) {
	w.t.Helper()
	st, ok := w.db.kitsu[id]
	if !ok || !slices.Equal(st.Marks, marks) || !slices.Equal(st.Pending, pending) || !slices.Equal(st.Trakt, trakt) {
		w.t.Errorf("kitsu state %s = %+v, stored %v", id, st, ok)
	}
}

func (w *world) twoWay() {
	w.enableKitsu(50)
	w.exampleAnimeTwo()
	w.tr.plays[w.traktEp(animeTwo, 2)] = 1
	w.tr.plays[w.traktEp(animeTwo, 4)] = 1
	e := w.kitsuEntry("kitsu:9004", w.now.Add(-time.Hour), 1, 2, 3)
	e.Removed = true
	w.st.items[e.ID] = e
}

func TestKitsuTwoWay(t *testing.T) {
	w := newWorld(t)
	w.twoWay()

	rep := w.mustCycle(Opts{})

	if len(w.tr.adds) != 1 || !slices.Equal(addedEpisodes(w.tr.adds[0]), []int64{w.traktEp(animeTwo, 1), w.traktEp(animeTwo, 3)}) {
		t.Errorf("trakt adds = %+v", w.tr.adds)
	}
	it, ok := w.put("kitsu:9004")
	if !ok || !slices.Equal(w.kitsuMarks(it), []int{1, 2, 3, 4}) || !it.Removed || !it.MTime.Equal(w.now) {
		t.Errorf("put %v: marks = %v, removed = %v, mtime = %v", ok, w.kitsuMarks(it), it.Removed, it.MTime)
	}
	w.wantKitsuState("kitsu:9004", kitsuVids("kitsu:9004", 1, 2, 3, 4), nil, vids(animeTwo, 2, 1, 4))
	if rep.Kitsu != (KitsuReport{Entries: 1, Added: 2, Marked: 1}) {
		t.Errorf("kitsu report = %+v", rep.Kitsu)
	}
	if got := w.ka.calls["kitsu:9004"]; got != 2 {
		t.Errorf("addon calls = %d, want resolve plus the re-fetch before the write", got)
	}

	w.now = w.now.Add(10 * time.Minute)
	adds, puts := len(w.tr.adds), len(w.st.puts)
	w.mustCycle(Opts{})

	if len(w.tr.adds) != adds || w.putSince(puts, is("kitsu:9004")) {
		t.Errorf("nothing new: adds %d→%d, kitsu put %v", adds, len(w.tr.adds), w.putSince(puts, is("kitsu:9004")))
	}

	w.now = w.now.Add(10 * time.Minute)
	w.tr.plays[w.traktEp(animeTwo, 1)] = 0
	adds, puts = len(w.tr.adds), len(w.st.puts)
	w.mustCycle(Opts{})

	if len(w.tr.adds) != adds || w.putSince(puts, is("kitsu:9004")) {
		t.Errorf("trakt un-mark: adds %d→%d, kitsu put %v", adds, len(w.tr.adds), w.putSince(puts, is("kitsu:9004")))
	}
	if got := w.db.kitsu["kitsu:9004"].Trakt; !slices.Equal(got, vids(animeTwo, 2, 2, 4)) {
		t.Errorf("state trakt = %v", got)
	}

	w.now = w.now.Add(10 * time.Minute)
	e := w.kitsuEntry("kitsu:9004", w.now.Add(-time.Minute), 1, 2, 3, 4, 5)
	e.Removed = true
	w.st.items[e.ID] = e
	w.tr.plays[w.traktEp(animeTwo, 6)] = 1
	adds = len(w.tr.adds)
	w.mustCycle(Opts{})

	if len(w.tr.adds) != adds+1 || !slices.Equal(addedEpisodes(w.tr.adds[adds]), []int64{w.traktEp(animeTwo, 5)}) {
		t.Errorf("trakt adds = %+v", w.tr.adds[adds:])
	}
	if it, ok := w.put("kitsu:9004"); !ok || !slices.Equal(w.kitsuMarks(it), []int{1, 2, 3, 4, 5, 6}) {
		t.Errorf("put %v: marks = %v", ok, w.kitsuMarks(it))
	}
}

func TestKitsuAddCap(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(2)
	w.exampleAnimeTwo()
	w.tr.plays[w.traktEp(animeTwo, 6)] = 1
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", w.now.Add(-time.Hour), 1, 2, 3)
	w.logs = &bytes.Buffer{}

	rep := w.mustCycle(Opts{})

	guard := alert.Issue{Key: "kitsu-guard", Group: "kitsu-guard", Title: "Kitsu add guard",
		Line: "Kitsu add guard held 3 Trakt adds. Apply with: worker once --allow-adds"}
	if len(w.tr.adds) != 0 || !slices.Contains(rep.Issues, guard) || !rep.Kitsu.Held {
		t.Errorf("adds = %+v, issues = %+v, kitsu report = %+v", w.tr.adds, rep.Issues, rep.Kitsu)
	}
	if it, ok := w.put("kitsu:9004"); !ok || !slices.Equal(w.kitsuMarks(it), []int{1, 2, 3, 6}) {
		t.Errorf("put %v: marks = %v", ok, w.kitsuMarks(it))
	}
	if got := w.db.kitsu["kitsu:9004"].Pending; !slices.Equal(got, kitsuVids("kitsu:9004", 1, 2, 3)) {
		t.Errorf("pending = %v", got)
	}
	w.wantLogs(
		"level=WARN msg=\"kitsu add guard: Trakt adds held, run `once --allow-adds` to apply them\" count=3",
		`msg="kitsu applying" title="Example Anime Two Season 2" id=kitsu:9004 held_trakt=tt9000005:2:1,tt9000005:2:2,tt9000005:2:3 mark=6`,
	)

	w.now = w.now.Add(10 * time.Minute)
	rep = w.mustCycle(Opts{AllowAdds: true})

	want := []int64{w.traktEp(animeTwo, 1), w.traktEp(animeTwo, 2), w.traktEp(animeTwo, 3)}
	if len(w.tr.adds) != 1 || !slices.Equal(addedEpisodes(w.tr.adds[0]), want) {
		t.Errorf("trakt adds = %+v", w.tr.adds)
	}
	if slices.ContainsFunc(rep.Issues, func(is alert.Issue) bool { return is.Key == alert.KitsuGuardKey }) || rep.Kitsu.Held {
		t.Errorf("guard after --allow-adds: issues = %+v, kitsu report = %+v", rep.Issues, rep.Kitsu)
	}
	if got := w.db.kitsu["kitsu:9004"].Pending; len(got) != 0 {
		t.Errorf("pending = %v", got)
	}
}

func TestKitsuDuplicateEntries(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.addShow("tt1000002", "Twin Show", 1, 3, 0)
	w.kitsuShow("kitsu:9006", "kitsu:9006", "Twin Show", "tt1000002", 1, 3)
	w.kitsuShow("mal:8001", "kitsu:9006", "Twin Show", "tt1000002", 1, 3)
	at := w.now.Add(-time.Hour)
	first, later := w.now.Add(-2*time.Hour), w.now.Add(-30*time.Minute)
	e := w.kitsuEntry("kitsu:9006", at, 1)
	e.State.LastWatched = &first
	w.st.items[e.ID] = e
	e = w.kitsuEntry("mal:8001", at, 1)
	e.State.LastWatched = &later
	w.st.items[e.ID] = e
	w.tr.plays[w.traktEp("tt1000002", 2)] = 1

	w.mustCycle(Opts{})

	if len(w.tr.adds) != 1 || len(w.tr.adds[0].Movies) != 0 || !slices.Equal(addedEpisodes(w.tr.adds[0]), []int64{w.traktEp("tt1000002", 1)}) {
		t.Fatalf("trakt adds = %+v", w.tr.adds)
	}
	if at := w.tr.adds[0].Episodes[0].WatchedAt; at == nil || !at.Equal(first) {
		t.Errorf("watched_at = %v, want the first entry's last watched", at)
	}
	for _, id := range []string{"kitsu:9006", "mal:8001"} {
		if it, ok := w.put(id); !ok || !slices.Equal(w.kitsuMarks(it), []int{1, 2}) {
			t.Errorf("%s put %v: marks = %v", id, ok, w.kitsuMarks(it))
		}
	}
	it, _ := w.put("mal:8001")
	if f, err := bitfield.Parse(it.State.Watched); it.ID != "mal:8001" || err != nil || f.AnchorVideo != "kitsu:9006:2" {
		t.Errorf("mal put: id = %s, field = %+v, err = %v", it.ID, f, err)
	}
}

func TestKitsuSameCycleIMDbAdd(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.exampleAnimeTwo()
	at := w.now.Add(-time.Hour)
	w.st.items[animeTwo] = w.seriesItem(animeTwo, at, vid(animeTwo, 2, 1))
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", at, 1)

	w.mustCycle(Opts{})

	if n := w.addCount(w.traktEp(animeTwo, 1)); n != 1 {
		t.Errorf("episode 1 added %d times: %+v", n, w.tr.adds)
	}
}

func TestKitsuChangedDuringCycle(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.exampleAnimeTwo()
	w.tr.plays[w.traktEp(animeTwo, 2)] = 1
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", w.now.Add(-time.Hour), 1)
	reads := 0
	w.st.onGet = func(call int) {
		if !slices.Contains(w.st.gets[call-1], "kitsu:9004") {
			return
		}
		if reads++; reads == 2 {
			it := w.st.items["kitsu:9004"]
			it.MTime = w.now.Add(-time.Minute)
			w.st.items["kitsu:9004"] = it
		}
	}
	w.logs = &bytes.Buffer{}

	w.mustCycle(Opts{})

	if len(w.tr.adds) != 1 || !slices.Equal(addedEpisodes(w.tr.adds[0]), []int64{w.traktEp(animeTwo, 1)}) {
		t.Errorf("trakt adds = %+v", w.tr.adds)
	}
	if w.putSince(0, is("kitsu:9004")) {
		t.Error("put over a concurrent change")
	}
	if _, ok := w.db.kitsu["kitsu:9004"]; ok {
		t.Error("state saved for a skipped entry")
	}
	w.wantLogs(`msg="item changed during cycle, retrying next cycle" id=kitsu:9004`)

	w.st.onGet = nil
	w.now = w.now.Add(10 * time.Minute)
	w.mustCycle(Opts{})

	if it, ok := w.put("kitsu:9004"); !ok || !slices.Equal(w.kitsuMarks(it), []int{1, 2}) {
		t.Errorf("put %v: marks = %v", ok, w.kitsuMarks(it))
	}
	if n := w.addCount(w.traktEp(animeTwo, 1)); n != 1 {
		t.Errorf("episode 1 added %d times", n)
	}
}

func TestKitsuPutFailure(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.exampleAnimeTwo()
	at := w.now.Add(-time.Hour)
	w.st.items[animeTwo] = w.seriesItem(animeTwo, at, vid(animeTwo, 2, 2))
	w.tr.plays[w.traktEp(animeTwo, 2)] = 1
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", at, 1)
	w.st.putErr = errors.New("datastorePut: boom")

	rep, err := w.cycle(Opts{})

	if err != nil {
		t.Fatalf("cycle: %v", err)
	}
	if !rep.Kitsu.Failed {
		t.Errorf("kitsu report = %+v", rep.Kitsu)
	}
	if len(w.tr.adds) != 1 || !slices.Equal(addedEpisodes(w.tr.adds[0]), []int64{w.traktEp(animeTwo, 1)}) {
		t.Errorf("trakt adds = %+v", w.tr.adds)
	}
	if _, ok := w.db.kitsu["kitsu:9004"]; ok {
		t.Error("state saved although the put failed")
	}

	w.st.putErr = nil
	w.now = w.now.Add(10 * time.Minute)
	w.mustCycle(Opts{})

	if it, ok := w.put("kitsu:9004"); !ok || !slices.Equal(w.kitsuMarks(it), []int{1, 2}) {
		t.Errorf("put %v: marks = %v", ok, w.kitsuMarks(it))
	}
	if n := w.addCount(w.traktEp(animeTwo, 1)); n != 1 {
		t.Errorf("episode 1 added %d times", n)
	}
}

func TestKitsuMovies(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	at := w.now.Add(-time.Hour)
	w.kitsuMovie("kitsu:9001", "Example Movie", "tt9000011")
	w.st.items["kitsu:9001"] = stremio.Item{ID: "kitsu:9001", Name: "Example Movie", Type: "movie", MTime: at, State: stremio.State{TimesWatched: 1}}
	w.tr.unknown = map[string]bool{"tt9000011": true}
	w.kitsuMovie("kitsu:777", "Other Film", "tt0000222")
	w.st.items["kitsu:777"] = stremio.Item{ID: "kitsu:777", Name: "Other Film", Type: "movie", MTime: at}
	w.tr.movies["tt0000222"] = 1
	w.cm["tt0000222"] = cinemeta.Meta{ID: "tt0000222", Type: "movie", Name: "Other Film"}

	rep := w.mustCycle(Opts{})

	want := alert.Issue{Key: "kitsu:9001", Group: "kitsu:9001", Title: "Example Movie", Line: "Example Movie: watched in Stremio, Trakt doesn't recognise it"}
	if len(w.tr.adds) != 1 || len(w.tr.adds[0].Episodes) != 0 || len(w.tr.adds[0].Movies) != 1 || w.tr.adds[0].Movies[0].IDs.IMDB != "tt9000011" {
		t.Errorf("trakt adds = %+v", w.tr.adds)
	}
	if _, ok := w.db.missing["tt9000011"]; !ok {
		t.Errorf("missing = %v", w.db.missing)
	}
	if !slices.Contains(rep.Issues, want) {
		t.Errorf("issues = %+v", rep.Issues)
	}
	if got := w.db.kitsu["kitsu:9001"].Pending; !slices.Equal(got, []string{"kitsu:9001"}) {
		t.Errorf("pending = %v", got)
	}
	if it, ok := w.put("kitsu:777"); !ok || !it.MovieWatched() {
		t.Errorf("kitsu:777 put %v: %+v", ok, it)
	}

	w.now = w.now.Add(10 * time.Minute)
	rep = w.mustCycle(Opts{})

	if len(w.tr.adds) != 1 || !slices.Contains(rep.Issues, want) {
		t.Errorf("retry: adds = %d, issues = %+v", len(w.tr.adds), rep.Issues)
	}
}

func TestKitsuDryRunWritesNothing(t *testing.T) {
	w := newWorld(t)
	w.twoWay()

	w.mustCycle(Opts{DryRun: true})

	if len(w.tr.adds)+len(w.st.puts) != 0 || w.db.writes != 0 || len(w.db.kitsu)+len(w.db.missing) != 0 {
		t.Errorf("dry run wrote: adds=%d puts=%d store=%d kitsu=%v missing=%v", len(w.tr.adds), len(w.st.puts), w.db.writes, w.db.kitsu, w.db.missing)
	}
}

func TestKitsuLapsedMapping(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.exampleAnimeTwo()
	w.tr.plays[w.traktEp(animeTwo, 1)] = 1
	w.tr.plays[w.traktEp(animeTwo, 2)] = 1
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", w.now.Add(-time.Hour), 1, 2)
	w.mustCycle(Opts{})

	full := w.cm[animeTwo]
	lapsed := full
	lapsed.Videos = slices.DeleteFunc(slices.Clone(full.Videos), func(v cinemeta.Video) bool { return v.ID == vid(animeTwo, 2, 2) })
	w.cm[animeTwo] = lapsed
	w.now = w.now.Add(13 * time.Hour)
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", w.now.Add(-time.Minute), 1)
	w.mustCycle(Opts{})

	w.cm[animeTwo] = full
	w.now = w.now.Add(13 * time.Hour)
	puts := len(w.st.puts)
	w.mustCycle(Opts{})

	if got := w.ka.calls["kitsu:9004"]; got != 3 {
		t.Errorf("addon calls = %d, want a fresh resolve each cycle", got)
	}
	if w.putSince(puts, isKitsuID) {
		t.Errorf("un-marked episode marked again: %+v", w.st.puts[puts:])
	}
}

func TestKitsuForeignReadFailureKeepsGuard(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.exampleAnimeTwo()
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", w.now.Add(-time.Hour), 1)
	w.st.getErr = func(ids []string) error {
		if slices.Contains(ids, "kitsu:9004") {
			return errors.New("stremio datastoreGet: libraryItem.state: bad field")
		}
		return nil
	}
	line := "Kitsu add guard held 60 Trakt adds. Apply with: worker once --allow-adds"
	w.db.issues["kitsu-guard"] = alert.State{Key: "kitsu-guard", Group: "kitsu-guard", Line: line}
	down := "Kitsu addon failed every request this cycle, see the worker log"
	w.db.issues["kitsu-addon"] = alert.State{Key: "kitsu-addon", Group: "kitsu-addon", Line: down}

	rep := w.mustCycle(Opts{})

	want := []alert.Issue{{Key: "kitsu-addon", Group: "kitsu-addon", Title: "kitsu-addon", Line: down}, {Key: "kitsu-guard", Group: "kitsu-guard", Title: "kitsu-guard", Line: line}}
	if !slices.Equal(rep.Issues, want) {
		t.Errorf("issues = %+v", rep.Issues)
	}
}

func (w *world) kitsuOnly(id, imdb, name string) {
	w.addShow(imdb, name, 1, 3, 0)
	w.kitsuShow(id, id, name, imdb, 1, 3)
	w.st.items[id] = w.kitsuEntry(id, w.now.Add(-time.Hour))
}

func (w *world) wantCinemetaCalls(when string, want map[string]int) {
	w.t.Helper()
	for id, n := range want {
		if got := w.cmLog.calls[id]; got != n {
			w.t.Errorf("%s: cinemeta calls for %s = %d, want %d", when, id, got, n)
		}
	}
}

func TestKitsuCinemetaErrorStopsCalls(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.logCinemeta()
	w.kitsuOnly("kitsu:5", "tt1000005", "Show A")
	w.kitsuOnly("kitsu:6", "tt1000006", "Show B")
	timeout := errors.New("cinemeta tt1000005: timeout")
	w.cmLog.errs["tt1000005"] = timeout
	w.logs = &bytes.Buffer{}

	rep := w.mustCycle(Opts{})

	w.wantCinemetaCalls("no cache", map[string]int{"tt1000005": 1, "tt1000006": 0})
	w.wantLogs(`level=WARN msg="kitsu addon unavailable for some entries, skipping them this cycle" ids=kitsu:5,kitsu:6`)
	if rep.Kitsu.Failed || rep.Kitsu.Entries != 0 {
		t.Errorf("no cache: kitsu report = %+v", rep.Kitsu)
	}

	delete(w.cmLog.errs, "tt1000005")
	w.now = w.now.Add(10 * time.Minute)
	w.mustCycle(Opts{})

	w.now = w.now.Add(13 * time.Hour)
	w.cmLog.errs["tt1000005"] = timeout
	clear(w.cmLog.calls)
	w.logs.Reset()

	rep = w.mustCycle(Opts{})

	w.wantCinemetaCalls("stale cache", map[string]int{"tt1000005": 1, "tt1000006": 0})
	w.wantLogs(`level=WARN msg="kitsu entries not refreshed this cycle, using cached data" ids=kitsu:5,kitsu:6`)
	if rep.Kitsu.Failed || rep.Kitsu.Entries != 2 {
		t.Errorf("stale cache: kitsu report = %+v", rep.Kitsu)
	}
}

func TestKitsuCinemetaErrorStopsPreWrite(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.logCinemeta()
	const b = "tt1000006"
	w.addShow(b, "Show B", 1, 3, 0)
	w.kitsuShow("kitsu:6", "kitsu:6", "Show B", b, 1, 3)
	w.kitsuShow("mal:7", "kitsu:6", "Show B", b, 1, 3)
	at := w.now.Add(-time.Hour)
	w.st.items[b] = w.seriesItem(b, at, vid(b, 1, 2))
	w.tr.plays[w.traktEp(b, 2)] = 1
	w.st.items["kitsu:6"] = w.kitsuEntry("kitsu:6", at, 2)
	w.st.items["mal:7"] = w.kitsuEntry("mal:7", at, 2)
	w.mustCycle(Opts{})

	w.now = w.now.Add(10 * time.Minute)
	w.kitsuOnly("kitsu:5", "tt1000005", "Show A")
	w.cmLog.errs["tt1000005"] = errors.New("cinemeta tt1000005: timeout")
	w.st.items["kitsu:6"] = w.kitsuEntry("kitsu:6", w.now.Add(-time.Minute), 1, 2)
	clear(w.cmLog.calls)
	prev, puts := w.db.kitsu["mal:7"], len(w.st.puts)
	w.logs = &bytes.Buffer{}

	w.mustCycle(Opts{})

	w.wantCinemetaCalls("pre-write", map[string]int{"tt1000005": 1, b: 0})
	if n := w.addCount(w.traktEp(b, 1)); n != 1 {
		t.Errorf("episode 1 added %d times: %+v", n, w.tr.adds)
	}
	if w.putSince(puts, is("mal:7")) {
		t.Error("mal:7 written without a fresh mapping")
	}
	w.wantLogs(`level=WARN msg="kitsu addon unavailable, entries not marked in Stremio this cycle" ids=mal:7`)
	w.wantKitsuState("mal:7", prev.Marks, prev.Pending, prev.Trakt)
}

func TestKitsuOutdatedCopy(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.exampleAnimeTwo()
	w.tr.plays[w.traktEp(animeTwo, 4)] = 1
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", w.now.Add(-time.Hour), 1, 2, 3)
	w.mustCycle(Opts{})
	w.wantKitsuState("kitsu:9004", kitsuVids("kitsu:9004", 1, 2, 3, 4), nil, vids(animeTwo, 2, 1, 4))

	w.now = w.now.Add(10 * time.Minute)
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", w.now.Add(-time.Minute), 1, 2, 3, 5)
	adds := len(w.tr.adds)
	w.logs = &bytes.Buffer{}

	w.mustCycle(Opts{})

	if len(w.tr.adds) != adds+1 || !slices.Equal(addedEpisodes(w.tr.adds[adds]), []int64{w.traktEp(animeTwo, 5)}) {
		t.Errorf("trakt adds = %+v", w.tr.adds[adds:])
	}
	if it, ok := w.put("kitsu:9004"); !ok || !slices.Equal(w.kitsuMarks(it), []int{1, 2, 3, 4, 5}) {
		t.Errorf("put %v: marks = %v", ok, w.kitsuMarks(it))
	}
	w.wantLogs(`level=WARN msg="kitsu entry looks like an outdated copy, keeping its new marks and restoring dropped ones" id=kitsu:9004 title="Example Anime Two Season 2" added=5 restored=4` + "\n")
	w.wantKitsuState("kitsu:9004", kitsuVids("kitsu:9004", 1, 2, 3, 4, 5), nil, vids(animeTwo, 2, 1, 5))

	w.now = w.now.Add(10 * time.Minute)
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", w.now.Add(-time.Minute), 1, 2, 3, 4)
	adds, puts := len(w.tr.adds), len(w.st.puts)

	w.mustCycle(Opts{})

	if len(w.tr.adds) != adds || w.putSince(puts, is("kitsu:9004")) {
		t.Errorf("only drops: adds %d→%d, kitsu put %v", adds, len(w.tr.adds), w.putSince(puts, is("kitsu:9004")))
	}
}

func (w *world) notify(rep Report) {
	w.t.Helper()
	n := &alert.Notifier{Store: w.db, Delay: 24 * time.Hour, Interval: 24 * time.Hour,
		Now: func() time.Time { return w.now }, Log: slog.New(slog.DiscardHandler)}
	if err := n.Notify(context.Background(), rep.Issues); err != nil {
		w.t.Fatalf("notify: %v", err)
	}
}

func TestKitsuPassFailureAlerts(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.exampleAnimeTwo()
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", w.now.Add(-time.Hour), 1)
	w.db.kitsuErr = errors.New("db gone")
	want := alert.Issue{Key: "kitsu-pass", Group: "kitsu-pass", Title: "Kitsu sync", Line: "Kitsu sync failed this cycle, see the worker log"}
	t0 := w.now
	foreignErr := func(ids []string) error {
		if slices.Contains(ids, "kitsu:9004") {
			return errors.New("stremio datastoreGet: libraryItem.state: bad field")
		}
		return nil
	}

	for i, step := range []string{"pass error", "foreign read error", "pass error again"} {
		w.st.getErr = nil
		if i == 1 {
			w.st.getErr = foreignErr
		}
		rep := w.mustCycle(Opts{})
		if i != 1 && !slices.Contains(rep.Issues, want) {
			t.Errorf("%s: issues = %+v", step, rep.Issues)
		}
		w.notify(rep)
		if s, ok := w.db.issues["kitsu-pass"]; !ok || !s.FirstSeen.Equal(t0) {
			t.Errorf("%s: stored %v, first seen %v, want %v", step, ok, s.FirstSeen, t0)
		}
		w.now = w.now.Add(10 * time.Minute)
	}

	w.st.getErr = nil
	w.db.kitsuErr = nil
	rep := w.mustCycle(Opts{})
	w.notify(rep)

	if slices.ContainsFunc(rep.Issues, func(is alert.Issue) bool { return is.Key == "kitsu-pass" }) {
		t.Errorf("after success: issues = %+v", rep.Issues)
	}
	if _, ok := w.db.issues["kitsu-pass"]; ok {
		t.Error("after success: kitsu-pass still stored")
	}
}

func TestKitsuPullRecheckedBeforeWrite(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.exampleAnimeTwo()
	right := w.ka.metas["kitsu:9004"]
	wrong := right
	wrong.Videos = slices.Clone(right.Videos)
	wrong.Videos[1].IMDBEpisode, wrong.Videos[2].IMDBEpisode = 3, 2
	w.ka.metas["kitsu:9004"] = wrong
	w.ka.onMeta = func(id string, call int) {
		if call == 2 {
			w.ka.metas[id] = right
		}
	}
	w.tr.plays[w.traktEp(animeTwo, 3)] = 1
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", w.now.Add(-time.Hour), 1)
	w.logs = &bytes.Buffer{}

	w.mustCycle(Opts{})

	if w.putSince(0, is("kitsu:9004")) {
		t.Error("mark written although its mapping changed before the write")
	}
	w.wantKitsuState("kitsu:9004", kitsuVids("kitsu:9004", 1), nil, []string{vid(animeTwo, 2, 1)})
	w.wantLogs(`level=WARN msg="kitsu marks not written in Stremio, retrying next cycle" id=kitsu:9004 mark=2` + "\n")

	w.now = w.now.Add(10 * time.Minute)
	w.mustCycle(Opts{})

	if it, ok := w.put("kitsu:9004"); !ok || !slices.Equal(w.kitsuMarks(it), []int{1, 3}) {
		t.Errorf("consistent mapping: put %v, marks = %v", ok, w.kitsuMarks(it))
	}
	w.wantKitsuState("kitsu:9004", kitsuVids("kitsu:9004", 1, 3), nil, []string{vid(animeTwo, 2, 1), vid(animeTwo, 2, 3)})
}

func TestKitsuAddonStatusStopsCalls(t *testing.T) {
	for code, calls := range map[int]int{403: 1, 500: 1, 502: 0, 503: 0, 504: 0} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			w := newWorld(t)
			w.enableKitsu(50)
			w.kitsuOnly("kitsu:5", "tt1000005", "Show A")
			w.kitsuOnly("kitsu:6", "tt1000006", "Show B")
			w.ka.errs["kitsu:5"] = fmt.Errorf("kitsu kitsu:5: %w", &kitsu.StatusError{Code: code})

			w.mustCycle(Opts{})

			if got := w.ka.calls["kitsu:6"]; got != calls {
				t.Errorf("addon calls for kitsu:6 after a %d = %d, want %d", code, got, calls)
			}
		})
	}
}

func TestKitsuTraktViewDropsIMDbRemoval(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.exampleAnimeTwo()
	w.tr.plays[w.traktEp(animeTwo, 2)] = 1
	w.st.items[animeTwo] = w.seriesItem(animeTwo, w.now.Add(-time.Hour), vid(animeTwo, 2, 2))
	w.mustCycle(Opts{})

	w.now = w.now.Add(10 * time.Minute)
	w.st.items[animeTwo] = w.seriesItem(animeTwo, w.now.Add(-time.Minute))
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", w.now.Add(-time.Minute), 1)
	puts := len(w.st.puts)

	w.mustCycle(Opts{})

	if len(w.tr.removes) != 1 || len(w.tr.removes[0].Episodes) != 1 || w.tr.removes[0].Episodes[0].IDs.Trakt != w.traktEp(animeTwo, 2) {
		t.Fatalf("trakt removes = %+v", w.tr.removes)
	}
	if w.putSince(puts, is("kitsu:9004")) {
		t.Error("episode removed from Trakt this cycle marked on the Kitsu entry")
	}
	w.wantKitsuState("kitsu:9004", kitsuVids("kitsu:9004", 1), nil, []string{vid(animeTwo, 2, 1)})
}

func TestKitsuTraktViewSkipsRejectedIMDbAdd(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	at := w.now.Add(-time.Hour)
	w.cm["tt0000111"] = cinemeta.Meta{ID: "tt0000111", Type: "movie", Name: "Obscure Film"}
	w.st.items["tt0000111"] = stremio.Item{ID: "tt0000111", Type: "movie", MTime: at, State: stremio.State{TimesWatched: 1}}
	w.tr.unknown = map[string]bool{"tt0000111": true}
	w.kitsuMovie("kitsu:778", "Obscure Film", "tt0000111")
	w.st.items["kitsu:778"] = stremio.Item{ID: "kitsu:778", Name: "Obscure Film", Type: "movie", MTime: at}

	w.mustCycle(Opts{})

	if len(w.tr.adds) != 1 || len(w.tr.adds[0].Movies) != 1 {
		t.Fatalf("trakt adds = %+v", w.tr.adds)
	}
	if w.putSince(0, is("kitsu:778")) {
		t.Error("movie Trakt rejected marked on the Kitsu entry")
	}
	w.wantKitsuState("kitsu:778", nil, nil, nil)
}

func TestKitsuPreWriteFetchFailure(t *testing.T) {
	w := newWorld(t)
	w.enableKitsu(50)
	w.exampleAnimeTwo()
	w.tr.plays[w.traktEp(animeTwo, 2)] = 1
	w.st.items["kitsu:9004"] = w.kitsuEntry("kitsu:9004", w.now.Add(-time.Hour), 1)
	w.ka.onMeta = func(id string, call int) {
		if call == 2 {
			w.ka.errs[id] = fmt.Errorf("kitsu %s: %w", id, &kitsu.StatusError{Code: 500})
		}
	}
	w.logs = &bytes.Buffer{}

	w.mustCycle(Opts{})

	if len(w.tr.adds) != 1 || !slices.Equal(addedEpisodes(w.tr.adds[0]), []int64{w.traktEp(animeTwo, 1)}) {
		t.Errorf("trakt adds = %+v", w.tr.adds)
	}
	if w.putSince(0, is("kitsu:9004")) {
		t.Error("entry written without a fresh mapping")
	}
	if _, ok := w.db.kitsu["kitsu:9004"]; ok {
		t.Error("state saved for an entry not marked in Stremio")
	}
	w.wantLogs(`level=WARN msg="kitsu addon unavailable, entries not marked in Stremio this cycle" ids=kitsu:9004` + "\n")
}

func TestKitsuAddonDownAlerts(t *testing.T) {
	want := alert.Issue{Key: "kitsu-addon", Group: "kitsu-addon", Title: "Kitsu addon", Line: "Kitsu addon failed every request this cycle, see the worker log"}
	for _, code := range []int{403, 429, 503} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			w := newWorld(t)
			w.enableKitsu(50)
			w.kitsuOnly("kitsu:5", "tt1000005", "Show A")
			w.kitsuOnly("kitsu:6", "tt1000006", "Show B")
			w.kitsuOnly("kitsu:7", "tt1000007", "Show C")
			fail := func(ids ...string) {
				clear(w.ka.errs)
				for _, id := range ids {
					w.ka.errs[id] = fmt.Errorf("kitsu %s: %w", id, &kitsu.StatusError{Code: code})
				}
			}

			for i, step := range []struct {
				failing []string
				after   time.Duration
				raised  bool
			}{
				{[]string{"kitsu:5", "kitsu:6", "kitsu:7"}, 0, true},
				{[]string{"kitsu:7"}, 10 * time.Minute, false},
				{[]string{"kitsu:7"}, 10 * time.Minute, false},
				{[]string{"kitsu:5", "kitsu:6", "kitsu:7"}, 13 * time.Hour, true},
			} {
				fail(step.failing...)
				w.now = w.now.Add(step.after)
				rep := w.mustCycle(Opts{})
				if got := slices.Contains(rep.Issues, want); got != step.raised {
					t.Errorf("step %d: raised = %v, issues = %+v", i, got, rep.Issues)
				}
			}
		})
	}
}
