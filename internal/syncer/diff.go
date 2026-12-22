package syncer

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/blazemv/trakt-stremio-sync/internal/store"
	"github.com/blazemv/trakt-stremio-sync/internal/stremio"
)

type Input struct {
	Stremio map[string]bool
	Trakt   map[string]int
	Agreed  map[string]store.Pair
	Stale   map[string]bool
}

type Actions struct {
	Tick        []string
	Untick      []string
	AddTrakt    []string
	RemoveTrakt []string
	Agreed      []store.Pair
}

func kindOf(key string) string {
	if strings.Contains(key, ":") {
		return "episode"
	}
	return "movie"
}

func Diff(in Input) Actions {
	keys := map[string]bool{}
	for _, m := range []map[string]bool{in.Stremio, in.Stale} {
		for k := range m {
			keys[k] = true
		}
	}
	for k := range in.Trakt {
		keys[k] = true
	}
	for k := range in.Agreed {
		keys[k] = true
	}

	var a Actions
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		sRaw := in.Stremio[k]
		s := sRaw || in.Stale[k]
		plays := in.Trakt[k]
		t := plays > 0
		prev, known := in.Agreed[k]

		var w bool
		switch {
		case !known, !prev.Watched:
			w = s || t
		case s && t:
			w = true
		case t:
			w = plays > prev.TraktPlays
		default:
			w = false
		}

		switch {
		case w && !sRaw:
			a.Tick = append(a.Tick, k)
		case !w && sRaw:
			a.Untick = append(a.Untick, k)
		}
		switch {
		case w && !t:
			a.AddTrakt = append(a.AddTrakt, k)
			plays = 1
		case !w && t:
			a.RemoveTrakt = append(a.RemoveTrakt, k)
			plays = 0
		}

		next := store.Pair{Key: k, Kind: kindOf(k), TraktID: prev.TraktID, Watched: w, TraktPlays: plays}
		if (known && next != prev) || (!known && w) {
			a.Agreed = append(a.Agreed, next)
		}
	}
	return a
}

func Guard(a Actions, limit int) (Actions, bool) {
	if len(a.Untick)+len(a.RemoveTrakt) <= limit {
		return a, false
	}
	blocked := map[string]bool{}
	for _, k := range slices.Concat(a.Untick, a.RemoveTrakt) {
		blocked[k] = true
	}
	return without(a, blocked), true
}

func without(a Actions, blocked map[string]bool) Actions {
	keep := func(keys []string) []string {
		var out []string
		for _, k := range keys {
			if !blocked[k] {
				out = append(out, k)
			}
		}
		return out
	}
	out := Actions{Tick: a.Tick, AddTrakt: a.AddTrakt, Untick: keep(a.Untick), RemoveTrakt: keep(a.RemoveTrakt)}
	for _, p := range a.Agreed {
		if !blocked[p.Key] {
			out.Agreed = append(out.Agreed, p)
		}
	}
	return out
}

func DetectStale(prev store.Snapshot, cur stremio.Item, curTicks []string) []string {
	now := map[string]bool{}
	for _, k := range curTicks {
		now[k] = true
	}
	before := map[string]bool{}
	var dropped []string
	for _, k := range prev.Ticks {
		before[k] = true
		if !now[k] {
			dropped = append(dropped, k)
		}
	}
	if len(dropped) == 0 {
		return nil
	}
	added := slices.ContainsFunc(curTicks, func(k string) bool { return !before[k] })
	if !added && (len(dropped) == 1 || wholeSeason(dropped, curTicks) || consecutive(dropped)) {
		return nil
	}
	return dropped
}

func wholeSeason(dropped, curTicks []string) bool {
	season := func(k string) (string, bool) {
		p := strings.Split(k, ":")
		if len(p) != 3 {
			return "", false
		}
		return p[0] + ":" + p[1], true
	}
	s, ok := season(dropped[0])
	if !ok {
		return false
	}
	for _, k := range slices.Concat(dropped, curTicks) {
		ks, ok := season(k)
		if inSeason := ok && ks == s; inSeason != slices.Contains(dropped, k) {
			return false
		}
	}
	return true
}

func consecutive(dropped []string) bool {
	var series, season string
	var eps []int
	for _, k := range dropped {
		p := strings.Split(k, ":")
		if len(p) != 3 {
			return false
		}
		n, err := strconv.Atoi(p[2])
		if err != nil || (season != "" && (p[0] != series || p[1] != season)) {
			return false
		}
		series, season = p[0], p[1]
		eps = append(eps, n)
	}
	slices.Sort(eps)
	return eps[len(eps)-1]-eps[0] == len(eps)-1
}
