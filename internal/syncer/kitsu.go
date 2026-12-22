package syncer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/alert"
	"github.com/blazemv/trakt-stremio-sync/internal/cinemeta"
	"github.com/blazemv/trakt-stremio-sync/internal/kitsu"
	"github.com/blazemv/trakt-stremio-sync/internal/store"
	"github.com/blazemv/trakt-stremio-sync/internal/stremio"
)

type KitsuAPI interface {
	Meta(ctx context.Context, typ, id string) (kitsu.Meta, bool, error)
}

type Kitsu struct {
	Addon    KitsuAPI
	AddLimit int
	cache    map[string]kitsuResolved
}

type kitsuResolved struct {
	meta    kitsu.Meta
	videos  cinemeta.Meta
	checked map[string]string
	at      time.Time
}

type KitsuReport struct {
	Entries, Marked, Added, Unmatched int
	Held, Failed                      bool
}

const (
	kitsuTTL          = 12 * time.Hour
	defaultKitsuLimit = 50
	kitsuPassKey      = "kitsu-pass"
	kitsuAddonKey     = "kitsu-addon"
)

func isKitsuID(id string) bool {
	return strings.HasPrefix(id, "kitsu:") || strings.HasPrefix(id, "mal:")
}

type kitsuRow struct {
	it    stremio.Item
	res   kitsuResolved
	entry KitsuEntry
}

type kitsuRun struct {
	*cycle
	local   map[string]alert.Issue
	stopErr error
	metaErr error
	asked   int
	served  int
	tried   map[string]bool
	stale   map[string]error
	skipped map[string]error
}

func (c *cycle) kitsuPass(ctx context.Context, a Actions) {
	var items []stremio.Item
	for _, it := range c.foreign {
		if isKitsuID(it.ID) && (it.Type == "movie" || it.Type == "series") {
			items = append(items, it)
		}
	}
	if len(items) == 0 {
		return
	}
	slices.SortFunc(items, func(a, b stremio.Item) int { return cmp.Compare(a.ID, b.ID) })
	if c.Kitsu.cache == nil {
		c.Kitsu.cache = map[string]kitsuResolved{}
	}
	k := &kitsuRun{cycle: c, local: map[string]alert.Issue{}, tried: map[string]bool{},
		stale: map[string]error{}, skipped: map[string]error{}}
	rep, err := k.run(ctx, items, a)
	if err != nil {
		c.log.Warn("kitsu pass skipped this cycle", "err", err)
		c.rep.Kitsu = KitsuReport{Failed: true}
		c.flag(alert.Issue{Key: kitsuPassKey, Group: kitsuPassKey, Title: "Kitsu sync", Line: "Kitsu sync failed this cycle, see the worker log"})
		groups := []string{alert.KitsuGuardKey, kitsuAddonKey}
		for _, it := range items {
			groups = append(groups, it.ID)
		}
		slices.Sort(groups)
		c.keepIssues(ctx, groups)
		return
	}
	c.rep.Kitsu = rep
	if k.asked > 0 && k.served == 0 {
		k.raise(alert.Issue{Key: kitsuAddonKey, Group: kitsuAddonKey, Title: "Kitsu addon", Line: "Kitsu addon failed every request this cycle, see the worker log"})
	}
	maps.Copy(c.issues, k.local)
}

func (k *kitsuRun) run(ctx context.Context, items []stremio.Item, a Actions) (KitsuReport, error) {
	states, err := k.Store.KitsuStates(ctx)
	if err != nil {
		return KitsuReport{}, err
	}
	var rows []kitsuRow
	for _, it := range items {
		if r, ok := k.read(ctx, it, states); ok {
			rows = append(rows, r)
		}
	}
	k.warnFallbacks(ctx)
	entries := make([]KitsuEntry, len(rows))
	for i, r := range rows {
		entries[i] = r.entry
	}
	if err := k.mapShows(ctx, entries); err != nil {
		return KitsuReport{}, err
	}
	view := k.traktView(a)
	missing, err := k.Store.TraktMissing(ctx)
	if err != nil {
		return KitsuReport{}, err
	}
	recent := func(key string) bool {
		at, ok := missing[key]
		return ok && k.now.Sub(at) < missingTTL
	}
	push := PlanKitsuPush(entries, view, func(key string) bool {
		if recent(key) {
			return false
		}
		_, ok := k.byVideo[key]
		return ok || !strings.Contains(key, ":")
	})

	byID := map[string]kitsuRow{}
	for _, r := range rows {
		byID[r.it.ID] = r
	}
	for _, m := range push.Unmapped {
		k.markIssue(byID[m.Entry], m.Video, "no matching IMDb episode")
	}
	for _, m := range push.Blocked {
		r := byID[m.Entry]
		why := "no matching Trakt episode"
		if recent(r.entry.Map[m.Video]) {
			why = "Trakt doesn't recognise it"
		}
		k.markIssue(r, m.Video, why)
	}

	keys := slices.Sorted(maps.Keys(push.Add))
	held := len(keys) > cmp.Or(k.Kitsu.AddLimit, defaultKitsuLimit) && !k.o.AllowAdds
	if held {
		k.raise(alert.Issue{Key: alert.KitsuGuardKey, Group: alert.KitsuGuardKey, Title: "Kitsu add guard",
			Line: fmt.Sprintf("Kitsu add guard held %d Trakt adds. Apply with: worker once --allow-adds", len(keys))})
		k.log.Warn("kitsu add guard: Trakt adds held, run `once --allow-adds` to apply them", "count", len(keys), "keys", keys)
	}
	var rejected []string
	if !held && !k.o.DryRun && len(keys) > 0 {
		at := func(key string) time.Time { return k.playedAt(byID[push.Add[key][0].Entry].it.State.LastWatched) }
		nf, err := k.Trakt.AddHistory(ctx, k.history(keys, at))
		if err != nil {
			return KitsuReport{}, fmt.Errorf("trakt add: %w", err)
		}
		if rejected = k.rejectedKeys(keys, nf); len(rejected) > 0 {
			if err := k.Store.MarkTraktMissing(ctx, rejected, k.now); err != nil {
				return KitsuReport{}, fmt.Errorf("save trakt missing: %w", err)
			}
		}
	}

	pending := map[string][]string{}
	for _, m := range slices.Concat(push.Unmapped, push.Blocked) {
		pending[m.Entry] = append(pending[m.Entry], m.Video)
	}
	refused := stringSet(rejected)
	asked := map[string][]string{}
	withAdds := maps.Clone(view)
	added := 0
	for _, key := range keys {
		for _, m := range push.Add[key] {
			asked[m.Entry] = append(asked[m.Entry], key)
			if held || refused[key] {
				pending[m.Entry] = append(pending[m.Entry], m.Video)
			}
			if refused[key] {
				k.markIssue(byID[m.Entry], m.Video, "Trakt doesn't recognise it")
			}
		}
		if !held && !refused[key] {
			withAdds[key] = true
			added++
		}
	}

	msg, addAttr := "kitsu applying", "add_trakt"
	if k.o.DryRun {
		msg = "kitsu would apply"
	}
	if held {
		addAttr = "held_trakt"
	}
	marks, seen := map[string][]string{}, map[string][]string{}
	planned := 0
	for _, r := range rows {
		mark, s := KitsuPull(r.entry, withAdds)
		marks[r.it.ID], seen[r.it.ID] = mark, s
		planned += len(mark)
		if added, dropped := KitsuChange(r.entry); len(added) > 0 && len(dropped) > 0 {
			gone := stringSet(dropped)
			restored := slices.DeleteFunc(slices.Clone(mark), func(v string) bool { return !gone[v] })
			k.log.Warn("kitsu entry looks like an outdated copy, keeping its new marks and restoring dropped ones",
				"id", r.it.ID, "title", k.title(r.it.ID), "added", r.episodes(added), "restored", r.episodes(restored))
		}
		ask := slices.Compact(asked[r.it.ID])
		if len(ask) == 0 && len(mark) == 0 {
			continue
		}
		attrs := []any{"title", k.title(r.it.ID), "id", r.it.ID}
		if len(ask) > 0 {
			attrs = append(attrs, addAttr, strings.Join(ask, ","))
		}
		if len(mark) > 0 {
			attrs = append(attrs, "mark", r.episodes(mark))
		}
		k.log.Info(msg, attrs...)
	}
	rep := KitsuReport{Entries: len(rows), Added: added, Marked: planned,
		Unmatched: len(push.Unmapped) + len(push.Blocked), Held: held}
	if k.o.DryRun {
		return rep, nil
	}

	written, skip, err := k.markStremio(ctx, rows, marks)
	if err != nil {
		return KitsuReport{}, err
	}
	var sts []store.KitsuState
	for _, r := range rows {
		id := r.it.ID
		if skip[id] {
			continue
		}
		trakt := stringSet(seen[id])
		if r.entry.Prev != nil {
			for _, key := range r.entry.Prev.Trakt {
				if withAdds[key] {
					trakt[key] = true
				}
			}
		}
		done := stringSet(written[id])
		for _, v := range marks[id] {
			if !done[v] {
				delete(trakt, r.entry.Map[v])
			}
		}
		sts = append(sts, store.KitsuState{ID: id,
			Marks:   slices.Sorted(maps.Keys(stringSet(slices.Concat(r.entry.Marks, written[id])))),
			Pending: slices.Sorted(slices.Values(pending[id])),
			Trakt:   slices.Sorted(maps.Keys(trakt))})
	}
	if len(sts) > 0 {
		if err := k.Store.SaveKitsuStates(ctx, sts); err != nil {
			return KitsuReport{}, fmt.Errorf("save kitsu state: %w", err)
		}
	}
	rep.Marked = 0
	for _, done := range written {
		rep.Marked += len(done)
	}
	return rep, nil
}

func (k *kitsuRun) markStremio(ctx context.Context, rows []kitsuRow, marks map[string][]string) (map[string][]string, map[string]bool, error) {
	skip := map[string]bool{}
	fresh := map[string]kitsuResolved{}
	var todo []kitsuRow
	var ids, failed []string
	for _, r := range rows {
		id := r.it.ID
		if len(marks[id]) == 0 {
			continue
		}
		if r.it.Type == "series" {
			res, found, err := k.resolve(ctx, r.it, true)
			if err != nil || !found {
				skip[id] = true
				failed = append(failed, id)
				continue
			}
			fresh[id] = res
		}
		todo = append(todo, r)
		ids = append(ids, id)
	}
	if len(failed) > 0 {
		k.log.Warn("kitsu addon unavailable, entries not marked in Stremio this cycle", "ids", strings.Join(failed, ","))
	}
	if len(todo) == 0 {
		return nil, skip, nil
	}
	got, err := k.Stremio.Get(ctx, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("stremio re-read: %w", err)
	}
	byID := map[string]stremio.Item{}
	for _, it := range got {
		byID[it.ID] = it
	}
	written := map[string][]string{}
	var puts []stremio.Item
	for _, r := range todo {
		id := r.it.ID
		it, ok := byID[id]
		if !ok || !it.MTime.Equal(r.it.MTime) {
			k.log.Info("item changed during cycle, retrying next cycle", "id", id, "title", k.title(id))
			skip[id] = true
			continue
		}
		if r.it.Type == "movie" {
			if !it.MovieWatched() {
				it.SetMovieWatched(true, k.now)
			}
			written[id] = marks[id]
		} else {
			w, ok := decode(it, fresh[id].videos)
			if !ok {
				k.mismatch(it)
				skip[id] = true
				continue
			}
			var unwritten []string
			for _, v := range marks[id] {
				if key, ok := fresh[id].checked[v]; ok && key == r.entry.Map[v] {
					if w.Set(v, true); w.Get(v) {
						written[id] = append(written[id], v)
						continue
					}
				}
				unwritten = append(unwritten, v)
			}
			if len(unwritten) > 0 {
				k.log.Warn("kitsu marks not written in Stremio, retrying next cycle", "id", id, "mark", r.episodes(unwritten))
			}
			if len(written[id]) == 0 {
				continue
			}
			it.State.Watched = w.Field().String()
		}
		it.MTime = k.now
		puts = append(puts, it)
	}
	if len(puts) == 0 {
		return nil, skip, nil
	}
	if err := k.Stremio.Put(ctx, puts); err != nil {
		return nil, nil, fmt.Errorf("stremio put: %w", err)
	}
	return written, skip, nil
}

func (k *kitsuRun) read(ctx context.Context, it stremio.Item, states map[string]store.KitsuState) (kitsuRow, bool) {
	res, found, err := k.resolve(ctx, it, false)
	if err != nil {
		k.skip(it.ID, err)
		return kitsuRow{}, false
	}
	if !found {
		k.unresolvable(it)
		return kitsuRow{}, false
	}
	var marks []string
	if it.Type == "movie" {
		if it.MovieWatched() {
			marks = []string{it.ID}
		}
	} else {
		w, ok := decode(it, res.videos)
		if !ok {
			if staleErr, failed := k.stale[it.ID]; failed {
				k.skip(it.ID, staleErr)
				return kitsuRow{}, false
			}
			if !k.tried[it.ID] {
				if res, found, err = k.resolve(ctx, it, true); err != nil {
					k.skip(it.ID, err)
					return kitsuRow{}, false
				}
				if !found {
					k.unresolvable(it)
					return kitsuRow{}, false
				}
				w, ok = decode(it, res.videos)
			}
		}
		if !ok {
			k.mismatch(it)
			return kitsuRow{}, false
		}
		marks = w.Ticked()
	}
	var prev *store.KitsuState
	if st, ok := states[it.ID]; ok {
		prev = &st
	}
	return kitsuRow{it: it, res: res, entry: KitsuEntry{ID: it.ID, Marks: marks, Map: res.checked, Prev: prev}}, true
}

func (k *kitsuRun) resolve(ctx context.Context, it stremio.Item, bypass bool) (kitsuResolved, bool, error) {
	key := it.Type + "/" + it.ID
	res, have := k.Kitsu.cache[key]
	if !have || bypass || k.now.Sub(res.at) >= kitsuTTL {
		fresh, found, err := k.fetch(ctx, it)
		switch {
		case err != nil && (!have || bypass):
			return kitsuResolved{}, false, err
		case err != nil:
			k.stale[it.ID] = err
		case !found:
			delete(k.Kitsu.cache, key)
			return kitsuResolved{}, false, nil
		default:
			res = fresh
			k.Kitsu.cache[key] = res
		}
	} else {
		k.served++
	}
	if k.titles[it.ID] == "" && res.meta.Name != "" {
		k.titles[it.ID] = res.meta.Name
	}
	return res, true, nil
}

func (k *kitsuRun) fetch(ctx context.Context, it stremio.Item) (kitsuResolved, bool, error) {
	if k.stopErr != nil {
		return kitsuResolved{}, false, k.stopErr
	}
	k.tried[it.ID] = true
	k.asked++
	m, found, err := k.Kitsu.Addon.Meta(ctx, it.Type, it.ID)
	if err != nil {
		if se, status := errors.AsType[*kitsu.StatusError](err); !status || se.Code >= 502 {
			k.stopErr = err
		}
		return kitsuResolved{}, false, err
	}
	k.served++
	if !found {
		return kitsuResolved{}, false, nil
	}
	shows := map[string]cinemeta.Meta{}
	if it.Type == "series" {
		for _, v := range m.Videos {
			if _, ok := shows[v.IMDB]; ok || !v.Mapped || v.IMDB == "" {
				continue
			}
			cm, err := k.showMeta(ctx, v.IMDB)
			if err != nil {
				return kitsuResolved{}, false, err
			}
			shows[v.IMDB] = cm
		}
	}
	checked, ok := KitsuMapping(it.ID, it.Type, m, shows)
	if !ok {
		return kitsuResolved{}, false, nil
	}
	return kitsuResolved{meta: m, videos: m.Cinemeta(), checked: checked, at: k.now}, true, nil
}

func (k *kitsuRun) showMeta(ctx context.Context, imdb string) (cinemeta.Meta, error) {
	if _, ok := k.metas["series/"+imdb]; !ok && k.metaErr != nil {
		return cinemeta.Meta{}, k.metaErr
	}
	m, err := k.meta(ctx, "series", imdb)
	if err != nil {
		k.metaErr = err
	}
	return m, err
}

func (k *kitsuRun) skip(id string, err error) {
	delete(k.stale, id)
	k.skipped[id] = err
}

func (k *kitsuRun) mismatch(it stremio.Item) {
	if watched(it) {
		k.raise(k.issue(it.ID, it.ID, fmt.Sprintf("%s (%s): watched in Stremio, episode list doesn't match the Kitsu addon", k.title(it.ID), it.ID)))
	}
}

func (k *kitsuRun) unresolvable(it stremio.Item) {
	if watched(it) {
		k.raise(k.issue(it.ID, it.ID, fmt.Sprintf("%s (%s): watched in Stremio, only IMDb ids can sync", k.title(it.ID), it.ID)))
	}
}

func (k *kitsuRun) warnFallbacks(ctx context.Context) {
	if len(k.skipped) > 0 {
		ids := slices.Sorted(maps.Keys(k.skipped))
		k.log.Warn("kitsu addon unavailable for some entries, skipping them this cycle", "ids", strings.Join(ids, ","), "err", k.skipped[ids[0]])
		k.keepIssues(ctx, ids)
	}
	if len(k.stale) > 0 {
		ids := slices.Sorted(maps.Keys(k.stale))
		k.log.Warn("kitsu entries not refreshed this cycle, using cached data", "ids", strings.Join(ids, ","), "err", k.stale[ids[0]])
	}
}

func (k *kitsuRun) mapShows(ctx context.Context, entries []KitsuEntry) error {
	var keys []string
	need := map[string]bool{}
	for _, e := range entries {
		for _, v := range KitsuCandidates(e) {
			key, ok := e.Map[v]
			if !ok || !strings.Contains(key, ":") {
				continue
			}
			keys = append(keys, key)
			if _, loaded := k.fetched[itemOf(key)]; !loaded {
				need[itemOf(key)] = true
			}
		}
	}
	if err := k.loadShows(ctx, slices.Sorted(maps.Keys(need))); err != nil {
		return err
	}
	miss := map[string]bool{}
	for _, key := range keys {
		if _, ok := k.byVideo[key]; !ok {
			miss[itemOf(key)] = true
		}
	}
	for _, imdb := range slices.Sorted(maps.Keys(miss)) {
		if _, err := k.refreshMiss(ctx, imdb); err != nil {
			return err
		}
	}
	return nil
}

func (k *kitsuRun) traktView(a Actions) map[string]bool {
	view := map[string]bool{}
	for _, ws := range k.shows {
		for _, s := range ws.Seasons {
			for _, e := range s.Episodes {
				if v, ok := k.byNum[numKey{ws.Show.IMDB, s.Number, e.Number}]; ok && ws.Show.IMDB != "" {
					view[v] = true
				}
			}
		}
	}
	for _, wm := range k.movies {
		if wm.Movie.IMDB != "" {
			view[wm.Movie.IMDB] = true
		}
	}
	rejected := stringSet(k.rejected)
	for _, key := range a.AddTrakt {
		if !rejected[key] {
			view[key] = true
		}
	}
	for _, key := range a.RemoveTrakt {
		delete(view, key)
	}
	return view
}

func (k *kitsuRun) markIssue(r kitsuRow, video, why string) {
	key, label := r.it.ID, k.title(r.it.ID)
	if v, ok := r.video(video); ok && r.it.Type == "series" {
		key = fmt.Sprintf("%s:%d", r.it.ID, v.Episode)
		label = fmt.Sprintf("%s E%d", label, v.Episode)
		if v.Name != "" {
			label += ` "` + v.Name + `"`
		}
	}
	k.raise(k.issue(key, r.it.ID, label+": watched in Stremio, "+why))
}

func (k *kitsuRun) raise(is alert.Issue) { k.local[is.Key] = is }

func (r kitsuRow) video(id string) (kitsu.Video, bool) {
	i := slices.IndexFunc(r.res.meta.Videos, func(v kitsu.Video) bool { return v.ID == id })
	if i < 0 {
		return kitsu.Video{}, false
	}
	return r.res.meta.Videos[i], true
}

func (r kitsuRow) episodes(videos []string) string {
	if r.it.Type == "movie" {
		return "movie"
	}
	var eps []int
	for _, id := range videos {
		if v, ok := r.video(id); ok {
			eps = append(eps, v.Episode)
		}
	}
	slices.Sort(eps)
	out := make([]string, len(eps))
	for i, e := range eps {
		out[i] = strconv.Itoa(e)
	}
	return strings.Join(out, ",")
}
