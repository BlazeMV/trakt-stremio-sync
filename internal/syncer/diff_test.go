package syncer

import (
	"fmt"
	"slices"
	"testing"

	"github.com/blazemv/trakt-stremio-sync/internal/store"
	"github.com/blazemv/trakt-stremio-sync/internal/stremio"
)

func set(keys ...string) map[string]bool {
	m := map[string]bool{}
	for _, k := range keys {
		m[k] = true
	}
	return m
}

func agreed(watched bool, plays int, keys ...string) map[string]store.Pair {
	m := map[string]store.Pair{}
	for _, k := range keys {
		m[k] = store.Pair{Key: k, Kind: "episode", Watched: watched, TraktPlays: plays}
	}
	return m
}

func sorted(s []string) []string { s = slices.Clone(s); slices.Sort(s); return s }

func agreedFor(a Actions, key string) (store.Pair, bool) {
	i := slices.IndexFunc(a.Agreed, func(p store.Pair) bool { return p.Key == key })
	if i < 0 {
		return store.Pair{}, false
	}
	return a.Agreed[i], true
}

func TestFirstRunUnionsNoDeletes(t *testing.T) {
	a := Diff(Input{Stremio: set("s:1:1", "both:1:1"), Trakt: map[string]int{"t:1:1": 2, "both:1:1": 1}})
	if !slices.Equal(a.Tick, []string{"t:1:1"}) || !slices.Equal(a.AddTrakt, []string{"s:1:1"}) {
		t.Errorf("actions = %+v", a)
	}
	if len(a.Untick)+len(a.RemoveTrakt) != 0 {
		t.Errorf("removals on first run: %+v", a)
	}
	for k, plays := range map[string]int{"s:1:1": 1, "t:1:1": 2, "both:1:1": 1} {
		if p, ok := agreedFor(a, k); !ok || !p.Watched || p.TraktPlays != plays || p.Kind != "episode" {
			t.Errorf("agreed %s = %+v", k, p)
		}
	}
}

func TestMovieKind(t *testing.T) {
	a := Diff(Input{Stremio: set("tt9000002")})
	if p, _ := agreedFor(a, "tt9000002"); p.Kind != "movie" {
		t.Errorf("kind = %q", p.Kind)
	}
}

func TestStremioUntickRemovesFromTrakt(t *testing.T) {
	a := Diff(Input{Stremio: set(), Trakt: map[string]int{"x:1:1": 1}, Agreed: agreed(true, 1, "x:1:1")})
	if !slices.Equal(a.RemoveTrakt, []string{"x:1:1"}) || len(a.Tick)+len(a.Untick)+len(a.AddTrakt) != 0 {
		t.Errorf("actions = %+v", a)
	}
	if p, ok := agreedFor(a, "x:1:1"); !ok || p.Watched || p.TraktPlays != 0 {
		t.Errorf("agreed = %+v", p)
	}
}

func TestTraktRemovalUnticksStremio(t *testing.T) {
	a := Diff(Input{Stremio: set("x:1:1"), Trakt: map[string]int{}, Agreed: agreed(true, 1, "x:1:1")})
	if !slices.Equal(a.Untick, []string{"x:1:1"}) || len(a.Tick)+len(a.RemoveTrakt)+len(a.AddTrakt) != 0 {
		t.Errorf("actions = %+v", a)
	}
}

func TestTraktRewatchBeatsStremioUntick(t *testing.T) {
	a := Diff(Input{Stremio: set(), Trakt: map[string]int{"x:1:1": 2}, Agreed: agreed(true, 1, "x:1:1")})
	if !slices.Equal(a.Tick, []string{"x:1:1"}) || len(a.RemoveTrakt) != 0 {
		t.Errorf("actions = %+v", a)
	}
	if p, _ := agreedFor(a, "x:1:1"); !p.Watched || p.TraktPlays != 2 {
		t.Errorf("agreed = %+v", p)
	}
}

func TestMarkAfterAgreedUnwatched(t *testing.T) {
	a := Diff(Input{Stremio: set("s:1:1"), Trakt: map[string]int{"t:1:1": 1}, Agreed: agreed(false, 0, "s:1:1", "t:1:1")})
	if !slices.Equal(a.AddTrakt, []string{"s:1:1"}) || !slices.Equal(a.Tick, []string{"t:1:1"}) {
		t.Errorf("actions = %+v", a)
	}
}

func TestStaleUploadReapplies(t *testing.T) {
	a := Diff(Input{Stremio: set("x:1:3"), Trakt: map[string]int{"x:1:1": 1, "x:1:2": 1, "x:1:3": 1},
		Agreed: agreed(true, 1, "x:1:1", "x:1:2", "x:1:3"), Stale: set("x:1:1", "x:1:2")})
	if !slices.Equal(sorted(a.Tick), []string{"x:1:1", "x:1:2"}) || len(a.RemoveTrakt)+len(a.Untick) != 0 {
		t.Errorf("actions = %+v", a)
	}
}

func TestNoChangeNoActions(t *testing.T) {
	a := Diff(Input{Stremio: set("x:1:1"), Trakt: map[string]int{"x:1:1": 1, "y:1:1": 0}, Agreed: agreed(true, 1, "x:1:1")})
	if len(a.Tick)+len(a.Untick)+len(a.AddTrakt)+len(a.RemoveTrakt)+len(a.Agreed) != 0 {
		t.Errorf("actions = %+v", a)
	}
}

func TestDetectStale(t *testing.T) {
	prev := store.Snapshot{ID: "x", Ticks: []string{"x:1:1", "x:1:2", "x:1:3"}, TimeOffset: 10, VideoID: "x:1:3"}
	cur := stremio.Item{ID: "x", State: stremio.State{TimeOffset: 10, VideoID: "x:1:3"}}

	if got := DetectStale(prev, cur, []string{"x:1:3", "x:1:4"}); !slices.Equal(sorted(got), []string{"x:1:1", "x:1:2"}) {
		t.Errorf("drop + add: %v", got)
	}
	if got := DetectStale(prev, cur, []string{"x:1:1", "x:1:3"}); len(got) != 0 {
		t.Errorf("one-episode untick flagged stale: %v", got)
	}
	if got := DetectStale(prev, cur, []string{"x:1:3"}); len(got) != 0 {
		t.Errorf("consecutive-episode untick flagged stale: %v", got)
	}
	run := store.Snapshot{ID: "x", Ticks: []string{"x:2:1", "x:2:2", "x:2:3", "x:2:4", "x:2:5"}, TimeOffset: 10, VideoID: "x:1:3"}
	if got := DetectStale(run, cur, []string{"x:2:1", "x:2:2"}); len(got) != 0 {
		t.Errorf("last three episodes unticked flagged stale: %v", got)
	}
	if got := DetectStale(run, cur, []string{"x:2:2", "x:2:4", "x:2:5"}); !slices.Equal(sorted(got), []string{"x:2:1", "x:2:3"}) {
		t.Errorf("gapped pure drop not stale: %v", got)
	}
	seasons := store.Snapshot{ID: "x", Ticks: []string{"x:1:1", "x:1:2", "x:2:1", "x:2:2", "x:3:1"}, TimeOffset: 10, VideoID: "x:1:3"}
	if got := DetectStale(seasons, cur, []string{"x:1:1", "x:1:2", "x:3:1"}); len(got) != 0 {
		t.Errorf("whole-season untick flagged stale: %v", got)
	}
	if got := DetectStale(seasons, cur, []string{"x:1:1", "x:2:1", "x:3:1"}); !slices.Equal(sorted(got), []string{"x:1:2", "x:2:2"}) {
		t.Errorf("cross-season pure drop not stale: %v", got)
	}
	if got := DetectStale(seasons, cur, []string{"x:3:1"}); !slices.Equal(sorted(got), []string{"x:1:1", "x:1:2", "x:2:1", "x:2:2"}) {
		t.Errorf("two-season pure drop not stale: %v", got)
	}
	movie := store.Snapshot{ID: "tt9", Ticks: []string{"tt9"}}
	if got := DetectStale(movie, stremio.Item{ID: "tt9"}, nil); len(got) != 0 {
		t.Errorf("movie untick flagged stale: %v", got)
	}
	moved := cur
	moved.State.TimeOffset, moved.State.VideoID = 0, "x:1:1"
	if got := DetectStale(prev, moved, []string{"x:1:3"}); len(got) != 0 {
		t.Errorf("unticked run then pressed play flagged stale: %v", got)
	}
	if got := DetectStale(run, moved, []string{"x:2:2", "x:2:4", "x:2:5"}); !slices.Equal(sorted(got), []string{"x:2:1", "x:2:3"}) {
		t.Errorf("gapped drop + progress not stale: %v", got)
	}
	if got := DetectStale(store.Snapshot{}, cur, []string{"x:1:3"}); len(got) != 0 {
		t.Errorf("no snapshot: %v", got)
	}
}

func TestGuardBlocksMassDeletes(t *testing.T) {
	var keys []string
	for i := range 26 {
		keys = append(keys, fmt.Sprintf("x:1:%d", i))
	}
	in := Input{Stremio: set(), Trakt: map[string]int{}, Agreed: agreed(true, 1, keys...)}
	for _, k := range keys[:13] {
		in.Trakt[k] = 1
	}
	in.Stremio = set(keys[13:]...)
	in.Stremio["new:1:1"] = true
	a, guarded := Guard(Diff(in), 25)
	if !guarded || len(a.Untick)+len(a.RemoveTrakt) != 0 {
		t.Errorf("guarded=%v actions=%+v", guarded, a)
	}
	if !slices.Equal(a.AddTrakt, []string{"new:1:1"}) || len(a.Agreed) != 1 {
		t.Errorf("non-removal work dropped: %+v", a)
	}
}

func TestGuardUnderLimit(t *testing.T) {
	in := Input{Stremio: set(), Trakt: map[string]int{"x:1:1": 1}, Agreed: agreed(true, 1, "x:1:1")}
	a, guarded := Guard(Diff(in), 25)
	if guarded || len(a.RemoveTrakt) != 1 {
		t.Errorf("guarded=%v actions=%+v", guarded, a)
	}
}
