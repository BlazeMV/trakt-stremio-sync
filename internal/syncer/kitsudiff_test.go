package syncer

import (
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/cinemeta"
	"github.com/blazemv/trakt-stremio-sync/internal/kitsu"
	"github.com/blazemv/trakt-stremio-sync/internal/store"
)

func TestKitsuMapping(t *testing.T) {
	aired := time.Date(2020, 1, 9, 0, 0, 0, 0, time.UTC)
	shows := map[string]cinemeta.Meta{"tt9000005": {ID: "tt9000005", Type: "series", Videos: []cinemeta.Video{
		{ID: "tt9000005:2:1", Season: 2, Episode: 1, Released: aired},
		{ID: "tt9000005:2:2", Season: 2, Episode: 2, Released: aired},
		{ID: "tt9000005:2:3", Season: 2, Episode: 3},
		{ID: "tt9000005:0:1", Season: 0, Episode: 1, Released: aired},
	}}}
	v := func(e int, released time.Time, mapped bool) kitsu.Video {
		return kitsu.Video{ID: fmt.Sprintf("kitsu:9004:%d", e), Season: 1, Episode: e, Released: released,
			IMDB: "tt9000005", IMDBSeason: 2, IMDBEpisode: e, Mapped: mapped}
	}
	series := kitsu.Meta{ID: "kitsu:9004", Type: "series", IMDB: "tt9000005", Videos: []kitsu.Video{
		v(1, aired.AddDate(0, 0, 31), true),
		v(2, aired.AddDate(0, 0, 32), true),
		v(3, aired, true),
		v(4, aired, true),
		v(5, aired, false),
	}}
	wantSeries := map[string]string{"kitsu:9004:1": "tt9000005:2:1", "kitsu:9004:3": "tt9000005:2:3"}

	videoOnly := kitsu.Meta{ID: "kitsu:9004", Type: "series", Videos: []kitsu.Video{v(1, aired, true)}}
	season0 := kitsu.Meta{ID: "kitsu:9004", Type: "series", IMDB: "tt9000005", Videos: []kitsu.Video{
		{ID: "kitsu:9004:7", Season: 1, Episode: 7, Released: aired, IMDB: "tt9000005", IMDBSeason: 0, IMDBEpisode: 1, Mapped: true},
	}}
	noneMapped := kitsu.Meta{ID: "kitsu:9004", Type: "series", IMDB: "tt9000005", Videos: []kitsu.Video{v(1, aired, false)}}
	noIMDB := kitsu.Meta{ID: "kitsu:9004", Type: "series", Videos: []kitsu.Video{{ID: "kitsu:9004:1", Season: 1, Episode: 1, Mapped: true}}}
	movie := kitsu.Meta{ID: "kitsu:9001", Type: "movie", IMDB: "tt9000011"}

	for name, tc := range map[string]struct {
		entry, typ string
		m          kitsu.Meta
		shows      map[string]cinemeta.Meta
		want       map[string]string
		ok         bool
	}{
		"series":                         {"kitsu:9004", "series", series, shows, wantSeries, true},
		"mal entry":                      {"mal:9004", "series", series, shows, wantSeries, true},
		"imdb only on videos":            {"kitsu:9004", "series", videoOnly, shows, map[string]string{"kitsu:9004:1": "tt9000005:2:1"}, true},
		"season 0":                       {"kitsu:9004", "series", season0, shows, map[string]string{"kitsu:9004:7": "tt9000005:0:1"}, true},
		"nothing mapped":                 {"kitsu:9004", "series", noneMapped, shows, nil, true},
		"no show in cinemeta":            {"kitsu:9004", "series", series, nil, nil, true},
		"series without imdb":            {"kitsu:9004", "series", noIMDB, shows, nil, false},
		"movie":                          {"kitsu:9001", "movie", movie, nil, map[string]string{"kitsu:9001": "tt9000011"}, true},
		"movie via mal":                  {"mal:1", "movie", kitsu.Meta{ID: "kitsu:9", IMDB: "tt1"}, nil, map[string]string{"mal:1": "tt1"}, true},
		"movie without imdb":             {"kitsu:9001", "movie", kitsu.Meta{ID: "kitsu:9001", Type: "movie"}, nil, nil, false},
		"zero meta, movie":               {"kitsu:1", "movie", kitsu.Meta{}, nil, nil, false},
		"zero meta, series":              {"kitsu:1", "series", kitsu.Meta{}, nil, nil, false},
		"zero meta, movie, no entry id":  {"", "movie", kitsu.Meta{}, nil, nil, false},
		"zero meta, series, no entry id": {"", "series", kitsu.Meta{}, shows, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := KitsuMapping(tc.entry, tc.typ, tc.m, tc.shows)
			if ok != tc.ok || !maps.Equal(got, tc.want) {
				t.Errorf("KitsuMapping = %v, %v; want %v, %v", got, ok, tc.want, tc.ok)
			}
			if !ok && got != nil {
				t.Errorf("not ok but map = %v", got)
			}
		})
	}
}

func TestKitsuCandidates(t *testing.T) {
	prev := &store.KitsuState{ID: "kitsu:1", Marks: []string{"k:1", "k:2", "k:3"}, Pending: []string{"k:2"}}
	for name, tc := range map[string]struct {
		prev        *store.KitsuState
		marks, want []string
	}{
		"first sight":       {nil, []string{"k:2", "k:1"}, []string{"k:1", "k:2"}},
		"nothing new":       {prev, []string{"k:1", "k:2", "k:3"}, []string{"k:2"}},
		"new mark":          {prev, []string{"k:4", "k:1", "k:2", "k:3"}, []string{"k:2", "k:4"}},
		"outdated copy":     {prev, []string{"k:1", "k:2", "k:5"}, []string{"k:2", "k:5"}},
		"only adds back":    {&store.KitsuState{ID: "kitsu:1", Marks: []string{"k:1"}}, []string{"k:1", "k:3"}, []string{"k:3"}},
		"pending un-marked": {prev, []string{"k:1", "k:3"}, nil},
		"only drops":        {prev, []string{"k:1", "k:2"}, []string{"k:2"}},
		"no marks":          {prev, nil, nil},
		"first sight empty": {nil, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			got := KitsuCandidates(KitsuEntry{ID: "kitsu:1", Marks: tc.marks, Prev: tc.prev})
			if !slices.Equal(got, tc.want) {
				t.Errorf("KitsuCandidates = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPlanKitsuPush(t *testing.T) {
	es := []KitsuEntry{
		{ID: "mal:9", Marks: []string{"k:3"}, Map: map[string]string{"k:3": "tt1:1:3"}},
		{ID: "kitsu:1", Marks: []string{"k:1", "k:2", "k:3", "k:4"}, Map: map[string]string{"k:1": "tt1:1:1", "k:2": "tt1:1:2", "k:3": "tt1:1:3"}},
	}
	p := PlanKitsuPush(es, map[string]bool{"tt1:1:1": true}, func(k string) bool { return k != "tt1:1:2" })
	wantAdd := map[string][]KitsuMark{"tt1:1:3": {{"kitsu:1", "k:3"}, {"mal:9", "k:3"}}}
	if !maps.EqualFunc(p.Add, wantAdd, slices.Equal[[]KitsuMark]) {
		t.Errorf("Add = %v, want %v", p.Add, wantAdd)
	}
	if want := []KitsuMark{{"kitsu:1", "k:2"}}; !slices.Equal(p.Blocked, want) {
		t.Errorf("Blocked = %v, want %v", p.Blocked, want)
	}
	if want := []KitsuMark{{"kitsu:1", "k:4"}}; !slices.Equal(p.Unmapped, want) {
		t.Errorf("Unmapped = %v, want %v", p.Unmapped, want)
	}
}

func TestPlanKitsuPushOnlyCandidates(t *testing.T) {
	m := map[string]string{"k:1": "tt1:1:1", "k:2": "tt1:1:2", "k:3": "tt1:1:3"}
	es := []KitsuEntry{{ID: "kitsu:1", Marks: []string{"k:1", "k:2", "k:3"}, Map: m,
		Prev: &store.KitsuState{ID: "kitsu:1", Marks: []string{"k:1", "k:2"}}}}
	p := PlanKitsuPush(es, nil, func(string) bool { return true })
	if want := map[string][]KitsuMark{"tt1:1:3": {{"kitsu:1", "k:3"}}}; !maps.EqualFunc(p.Add, want, slices.Equal[[]KitsuMark]) {
		t.Errorf("Add = %v, want %v", p.Add, want)
	}
	if len(p.Unmapped)+len(p.Blocked) != 0 {
		t.Errorf("plan = %+v", p)
	}
}

func TestKitsuPull(t *testing.T) {
	e := KitsuEntry{ID: "kitsu:1", Marks: []string{"k:1"},
		Map:  map[string]string{"k:1": "tt1:1:1", "k:2": "tt1:1:2", "k:3": "tt1:1:3", "k:4": "tt1:1:4"},
		Prev: &store.KitsuState{ID: "kitsu:1", Trakt: []string{"tt1:1:1", "tt1:1:2"}}}
	trakt := map[string]bool{"tt1:1:1": true, "tt1:1:2": true, "tt1:1:3": true, "tt9:1:1": true}

	mark, seen := KitsuPull(e, trakt)
	if want := []string{"k:3"}; !slices.Equal(mark, want) {
		t.Errorf("mark = %v, want %v", mark, want)
	}
	if want := []string{"tt1:1:1", "tt1:1:2", "tt1:1:3"}; !slices.Equal(seen, want) {
		t.Errorf("seen = %v, want %v", seen, want)
	}

	e.Prev = nil
	mark, seen = KitsuPull(e, trakt)
	if want := []string{"k:2", "k:3"}; !slices.Equal(mark, want) {
		t.Errorf("first sight: mark = %v, want %v", mark, want)
	}
	if want := []string{"tt1:1:1", "tt1:1:2", "tt1:1:3"}; !slices.Equal(seen, want) {
		t.Errorf("first sight: seen = %v, want %v", seen, want)
	}
}

func TestKitsuPullOutdatedCopy(t *testing.T) {
	m := map[string]string{"k:1": "tt1:1:1", "k:2": "tt1:1:2", "k:3": "tt1:1:3", "k:4": "tt1:1:4", "k:5": "tt1:1:5"}
	prev := &store.KitsuState{ID: "kitsu:1", Marks: []string{"k:1", "k:2", "k:3", "k:4"}, Trakt: []string{"tt1:1:1", "tt1:1:3", "tt1:1:4"}}
	trakt := map[string]bool{"tt1:1:1": true, "tt1:1:3": true, "tt1:1:4": true}
	for name, tc := range map[string]struct{ marks, want []string }{
		"adds and drops": {[]string{"k:1", "k:5"}, []string{"k:3", "k:4"}},
		"only drops":     {[]string{"k:1"}, nil},
		"only adds":      {[]string{"k:1", "k:2", "k:3", "k:4", "k:5"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			mark, _ := KitsuPull(KitsuEntry{ID: "kitsu:1", Marks: tc.marks, Map: m, Prev: prev}, trakt)
			if !slices.Equal(mark, tc.want) {
				t.Errorf("mark = %v, want %v", mark, tc.want)
			}
		})
	}
}

func TestKitsuPullSharedKey(t *testing.T) {
	e := KitsuEntry{ID: "kitsu:1", Map: map[string]string{"k:1": "tt1:1:1", "k:2": "tt1:1:1"}}
	mark, seen := KitsuPull(e, map[string]bool{"tt1:1:1": true})
	if want := []string{"k:1", "k:2"}; !slices.Equal(mark, want) {
		t.Errorf("mark = %v, want %v", mark, want)
	}
	if want := []string{"tt1:1:1"}; !slices.Equal(seen, want) {
		t.Errorf("seen = %v, want %v", seen, want)
	}
}
