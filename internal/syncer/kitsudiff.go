package syncer

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/cinemeta"
	"github.com/blazemv/trakt-stremio-sync/internal/kitsu"
	"github.com/blazemv/trakt-stremio-sync/internal/store"
)

const kitsuDateSlack = 31 * 24 * time.Hour

type KitsuEntry struct {
	ID    string
	Marks []string
	Map   map[string]string
	Prev  *store.KitsuState
}

type KitsuMark struct{ Entry, Video string }

type KitsuPush struct {
	Add      map[string][]KitsuMark
	Unmapped []KitsuMark
	Blocked  []KitsuMark
}

func KitsuMapping(entryID, typ string, m kitsu.Meta, shows map[string]cinemeta.Meta) (map[string]string, bool) {
	if typ == "movie" {
		if m.IMDB == "" {
			return nil, false
		}
		return map[string]string{entryID: m.IMDB}, true
	}
	if m.IMDB == "" && !slices.ContainsFunc(m.Videos, func(v kitsu.Video) bool { return v.IMDB != "" }) {
		return nil, false
	}

	listed := map[string]map[string]time.Time{}
	out := map[string]string{}
	for _, v := range m.Videos {
		if !v.Mapped || v.IMDB == "" {
			continue
		}
		if _, ok := listed[v.IMDB]; !ok {
			listed[v.IMDB] = map[string]time.Time{}
			for _, cv := range shows[v.IMDB].Videos {
				listed[v.IMDB][cv.ID] = cv.Released
			}
		}
		key := fmt.Sprintf("%s:%d:%d", v.IMDB, v.IMDBSeason, v.IMDBEpisode)
		released, ok := listed[v.IMDB][key]
		if !ok {
			continue
		}
		if !v.Released.IsZero() && !released.IsZero() {
			if d := v.Released.Sub(released); d > kitsuDateSlack || -d > kitsuDateSlack {
				continue
			}
		}
		out[v.ID] = key
	}
	return out, true
}

func KitsuCandidates(e KitsuEntry) []string {
	if e.Prev == nil {
		return slices.Sorted(maps.Keys(stringSet(e.Marks)))
	}
	before, pending := stringSet(e.Prev.Marks), stringSet(e.Prev.Pending)
	out := map[string]bool{}
	for _, k := range e.Marks {
		if pending[k] || !before[k] {
			out[k] = true
		}
	}
	return slices.Sorted(maps.Keys(out))
}

func KitsuChange(e KitsuEntry) (added, dropped []string) {
	if e.Prev == nil {
		return nil, nil
	}
	now, before := stringSet(e.Marks), stringSet(e.Prev.Marks)
	for k := range now {
		if !before[k] {
			added = append(added, k)
		}
	}
	for k := range before {
		if !now[k] {
			dropped = append(dropped, k)
		}
	}
	slices.Sort(added)
	slices.Sort(dropped)
	return added, dropped
}

func PlanKitsuPush(es []KitsuEntry, trakt map[string]bool, addable func(key string) bool) KitsuPush {
	var p KitsuPush
	for _, e := range es {
		for _, v := range KitsuCandidates(e) {
			mark := KitsuMark{e.ID, v}
			key, mapped := e.Map[v]
			switch {
			case !mapped:
				p.Unmapped = append(p.Unmapped, mark)
			case trakt[key]:
			case !addable(key):
				p.Blocked = append(p.Blocked, mark)
			default:
				if p.Add == nil {
					p.Add = map[string][]KitsuMark{}
				}
				p.Add[key] = append(p.Add[key], mark)
			}
		}
	}
	slices.SortFunc(p.Unmapped, compareKitsuMarks)
	slices.SortFunc(p.Blocked, compareKitsuMarks)
	for _, marks := range p.Add {
		slices.SortFunc(marks, compareKitsuMarks)
	}
	return p
}

func compareKitsuMarks(a, b KitsuMark) int {
	if c := strings.Compare(a.Entry, b.Entry); c != 0 {
		return c
	}
	return strings.Compare(a.Video, b.Video)
}

func KitsuPull(e KitsuEntry, trakt map[string]bool) (mark, seen []string) {
	var before, restore map[string]bool
	if e.Prev != nil {
		before = stringSet(e.Prev.Trakt)
		if added, dropped := KitsuChange(e); len(added) > 0 {
			restore = stringSet(dropped)
		}
	}
	marked := stringSet(e.Marks)
	keys := map[string]bool{}
	for v, key := range e.Map {
		if !trakt[key] {
			continue
		}
		keys[key] = true
		if !marked[v] && (!before[key] || restore[v]) {
			mark = append(mark, v)
		}
	}
	slices.Sort(mark)
	return mark, slices.Sorted(maps.Keys(keys))
}

func stringSet(keys []string) map[string]bool {
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		m[k] = true
	}
	return m
}
