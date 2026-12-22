package syncer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/alert"
	"github.com/blazemv/trakt-stremio-sync/internal/bitfield"
	"github.com/blazemv/trakt-stremio-sync/internal/cinemeta"
	"github.com/blazemv/trakt-stremio-sync/internal/mapping"
	"github.com/blazemv/trakt-stremio-sync/internal/store"
	"github.com/blazemv/trakt-stremio-sync/internal/stremio"
	"github.com/blazemv/trakt-stremio-sync/internal/trakt"
)

type StremioAPI interface {
	UserID(ctx context.Context) (string, error)
	Meta(ctx context.Context) (map[string]time.Time, error)
	Get(ctx context.Context, ids []string) ([]stremio.Item, error)
	Put(ctx context.Context, items []stremio.Item) error
}

type TraktAPI interface {
	UserID(ctx context.Context) (string, error)
	WatchedShows(ctx context.Context) ([]trakt.WatchedShow, error)
	WatchedMovies(ctx context.Context) ([]trakt.WatchedMovie, error)
	ShowByIMDB(ctx context.Context, imdb string) (trakt.IDs, bool, error)
	Episodes(ctx context.Context, showID int64) ([]trakt.Episode, error)
	AddHistory(ctx context.Context, h trakt.History) (notFound trakt.History, err error)
	RemoveHistory(ctx context.Context, h trakt.History) error
}

type CinemetaAPI interface {
	Meta(ctx context.Context, typ, id string) (cinemeta.Meta, error)
}

type Store interface {
	Accounts(ctx context.Context) (store.Accounts, error)
	PinAccounts(ctx context.Context, a store.Accounts) error
	ShowMap(ctx context.Context, imdb string) (store.ShowMap, bool, error)
	SaveShowMap(ctx context.Context, sm store.ShowMap, ms []mapping.Match) error
	Matches(ctx context.Context, imdbs []string) ([]mapping.Match, error)
	Pairs(ctx context.Context) (map[string]store.Pair, error)
	SavePairs(ctx context.Context, ps []store.Pair) error
	Snapshots(ctx context.Context) (map[string]store.Snapshot, error)
	SaveSnapshots(ctx context.Context, sns []store.Snapshot) error
	TraktMissing(ctx context.Context) (map[string]time.Time, error)
	MarkTraktMissing(ctx context.Context, keys []string, at time.Time) error
	Issues(ctx context.Context) (map[string]alert.State, error)
	KitsuStates(ctx context.Context) (map[string]store.KitsuState, error)
	SaveKitsuStates(ctx context.Context, sts []store.KitsuState) error
}

type Runner struct {
	Stremio     StremioAPI
	Trakt       TraktAPI
	Cinemeta    CinemetaAPI
	Store       Store
	Kitsu       *Kitsu
	DeleteLimit int
	Now         func() time.Time
	Log         *slog.Logger
}

type Opts struct {
	AllowDeletes bool
	AllowAdds    bool
	DryRun       bool
}

type Report struct {
	Ticked, Unticked, Added, Removed int
	Created, KeptAlive               int
	Unmatched, Skipped               int
	Guarded                          bool
	UnmatchedTitles                  []string
	Issues                           []alert.Issue
	Kitsu                            KitsuReport
}

const (
	mappingTTL   = 24 * time.Hour
	keepAliveAge = 330 * 24 * time.Hour
	missingTTL   = 7 * 24 * time.Hour
	missRefresh  = 30 * time.Minute
	defaultLimit = 25
)

type libItem struct {
	ticks       []string
	removed     bool
	mtime       time.Time
	lastWatched *time.Time
	fetched     *stremio.Item
}

type numKey struct {
	imdb            string
	season, episode int
}

type edit struct {
	tick, untick []string
	create       bool
	keepAlive    bool
}

type cycle struct {
	*Runner
	o         Opts
	now       time.Time
	log       *slog.Logger
	rep       Report
	mtimes    map[string]time.Time
	snaps     map[string]store.Snapshot
	items     map[string]*libItem
	unknown   map[string]bool
	metas     map[string]cinemeta.Meta
	byVideo   map[string]mapping.Match
	byNum     map[numKey]string
	fetched   map[string]time.Time
	showIDs   map[string]int64
	titles    map[string]string
	missed    map[string]bool
	issues    map[string]alert.Issue
	unmatched map[string]alert.Issue
	shows     []trakt.WatchedShow
	movies    []trakt.WatchedMovie
	foreign   []stremio.Item
	rejected  []string
}

func (r *Runner) Cycle(ctx context.Context, o Opts) (Report, error) {
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	c := &cycle{
		Runner: r, o: o, now: now().UTC().Truncate(time.Millisecond), log: cmp.Or(r.Log, slog.Default()),
		items: map[string]*libItem{}, unknown: map[string]bool{}, metas: map[string]cinemeta.Meta{},
		byVideo: map[string]mapping.Match{}, byNum: map[numKey]string{}, fetched: map[string]time.Time{}, showIDs: map[string]int64{},
		titles: map[string]string{}, missed: map[string]bool{}, issues: map[string]alert.Issue{}, unmatched: map[string]alert.Issue{},
	}
	a, edits, err := c.compute(ctx)
	if err == nil && !o.DryRun {
		err = c.apply(ctx, a, edits)
	}
	if err == nil && r.Kitsu != nil {
		c.kitsuPass(ctx, a)
	}
	c.rep.UnmatchedTitles = slices.Sorted(maps.Keys(c.missed))
	maps.Copy(c.issues, c.unmatched)
	c.rep.Issues = slices.SortedFunc(maps.Values(c.issues), func(a, b alert.Issue) int { return cmp.Compare(a.Key, b.Key) })
	return c.rep, err
}

func (c *cycle) compute(ctx context.Context) (Actions, map[string]*edit, error) {
	if err := c.checkAccounts(ctx); err != nil {
		return Actions{}, nil, err
	}
	if err := c.readStremio(ctx); err != nil {
		return Actions{}, nil, err
	}
	shows, err := c.Trakt.WatchedShows(ctx)
	if err != nil {
		return Actions{}, nil, err
	}
	movies, err := c.Trakt.WatchedMovies(ctx)
	if err != nil {
		return Actions{}, nil, err
	}
	c.shows, c.movies = shows, movies
	if err := c.loadMappings(ctx, shows); err != nil {
		return Actions{}, nil, err
	}
	in, err := c.input(ctx, shows, movies)
	if err != nil {
		return Actions{}, nil, err
	}
	refreshed, err := c.refreshMisses(ctx, shows, in)
	if err != nil {
		return Actions{}, nil, err
	}
	if refreshed {
		c.rep.Unmatched = 0
		clear(c.missed)
		clear(c.unmatched)
		if in, err = c.input(ctx, shows, movies); err != nil {
			return Actions{}, nil, err
		}
	}

	a := Diff(in)
	for i, p := range a.Agreed {
		if m, ok := c.byVideo[p.Key]; ok {
			a.Agreed[i].TraktID = m.TraktEpisodeID
		}
	}
	if a, err = c.hold(ctx, a, c.traktMisses(shows)); err != nil {
		return Actions{}, nil, err
	}
	if !c.o.AllowDeletes {
		blocked := slices.Concat(a.Untick, a.RemoveTrakt)
		var guarded bool
		a, guarded = Guard(a, cmp.Or(c.DeleteLimit, defaultLimit))
		if guarded {
			c.rep.Guarded = true
			c.issues[alert.GuardKey] = alert.Issue{Key: alert.GuardKey, Group: alert.GuardKey, Title: "Delete guard",
				Line: fmt.Sprintf("Delete guard held %d removals. Review with: worker once --dry-run --allow-deletes, then apply with: worker once --allow-deletes", len(blocked))}
			c.log.Warn("delete guard: removals held, review with `once --dry-run --allow-deletes`, then apply with `once --allow-deletes`", "count", len(blocked), "keys", blocked)
		}
	}

	edits := c.plan(a)
	c.rep.Ticked, c.rep.Unticked = len(a.Tick), len(a.Untick)
	c.rep.Added, c.rep.Removed = len(a.AddTrakt), len(a.RemoveTrakt)
	for _, e := range edits {
		if e.create {
			c.rep.Created++
		}
		if e.keepAlive {
			c.rep.KeptAlive++
		}
	}
	c.logPlan(a, edits)
	return a, edits, nil
}

func (c *cycle) checkAccounts(ctx context.Context) error {
	var cur store.Accounts
	var err error
	if cur.Stremio, err = c.Stremio.UserID(ctx); err != nil {
		return err
	}
	if cur.Trakt, err = c.Trakt.UserID(ctx); err != nil {
		return err
	}
	pin, err := c.Store.Accounts(ctx)
	if err != nil {
		return err
	}
	var changed []error
	if pin.Stremio != "" && pin.Stremio != cur.Stremio {
		changed = append(changed, errors.New("stremio account changed: STREMIO_AUTH_KEY is for another account than this database synced"))
	}
	if pin.Trakt != "" && pin.Trakt != cur.Trakt {
		changed = append(changed, errors.New("trakt account changed: Trakt is linked to another account than this database synced"))
	}
	if len(changed) > 0 {
		return errors.Join(changed...)
	}
	if pin != cur && !c.o.DryRun {
		return c.Store.PinAccounts(ctx, cur)
	}
	return nil
}

func (c *cycle) readStremio(ctx context.Context) error {
	var err error
	if c.mtimes, err = c.Stremio.Meta(ctx); err != nil {
		return err
	}
	if c.snaps, err = c.Store.Snapshots(ctx); err != nil {
		return err
	}
	var changed, foreign []string
	for id, mt := range c.mtimes {
		if !strings.HasPrefix(id, "tt") {
			c.rep.Skipped++
			foreign = append(foreign, id)
			continue
		}
		if s, ok := c.snaps[id]; ok && s.MTime.Equal(mt) {
			c.items[id] = &libItem{ticks: s.Ticks, removed: s.Removed, mtime: mt}
			continue
		}
		changed = append(changed, id)
	}
	slices.Sort(changed)
	fetched, err := c.Stremio.Get(ctx, changed)
	if err != nil {
		return err
	}
	got := map[string]bool{}
	for _, it := range fetched {
		got[it.ID] = true
		if it.Name != "" {
			c.titles[it.ID] = it.Name
		}
		li := &libItem{removed: it.Removed, mtime: it.MTime, lastWatched: it.State.LastWatched, fetched: &it}
		switch it.Type {
		case "movie":
			if it.MovieWatched() {
				li.ticks = []string{it.ID}
			}
		case "series":
			ticks, ok, err := c.seriesTicks(ctx, it)
			if err != nil {
				return err
			}
			if !ok {
				c.markUnknown(it.ID, "watched state unreadable against cinemeta videos")
				c.unreadable(it)
				continue
			}
			li.ticks = ticks
		default:
			c.rep.Skipped++
		}
		c.items[it.ID] = li
	}
	for _, id := range changed {
		if !got[id] {
			c.markUnknown(id, "missing from datastoreGet")
		}
	}
	for id := range c.snaps {
		if _, ok := c.mtimes[id]; !ok {
			c.markUnknown(id, "missing from datastoreMeta")
		}
	}
	c.readForeign(ctx, foreign)
	return nil
}

func (c *cycle) readForeign(ctx context.Context, ids []string) {
	if len(ids) == 0 {
		return
	}
	slices.Sort(ids)
	items, err := c.Stremio.Get(ctx, ids)
	if err != nil {
		c.log.Warn("cannot read non-IMDb items, keeping their last issues", "err", err)
		if c.Kitsu != nil {
			ids = append(ids, alert.KitsuGuardKey, kitsuPassKey, kitsuAddonKey)
			slices.Sort(ids)
		}
		c.keepIssues(ctx, ids)
		return
	}
	c.foreign = items
	for _, it := range items {
		if it.Name != "" {
			c.titles[it.ID] = it.Name
		}
		if c.Kitsu != nil && isKitsuID(it.ID) {
			continue
		}
		if (it.Type == "movie" || it.Type == "series") && watched(it) {
			c.flag(c.issue(it.ID, it.ID, fmt.Sprintf("%s (%s): watched in Stremio, only IMDb ids can sync", c.title(it.ID), it.ID)))
		}
	}
}

func (c *cycle) keepIssues(ctx context.Context, sortedGroups []string) {
	prev, err := c.Store.Issues(ctx)
	if err != nil {
		c.log.Warn("cannot load stored issues", "err", err)
		return
	}
	for _, s := range prev {
		if _, ok := slices.BinarySearch(sortedGroups, s.Group); ok {
			c.flag(c.issue(s.Key, s.Group, s.Line))
		}
	}
}

func (c *cycle) seriesTicks(ctx context.Context, it stremio.Item) ([]string, bool, error) {
	if it.State.Watched == "" {
		return nil, true, nil
	}
	m, err := c.meta(ctx, "series", it.ID)
	if err != nil {
		return nil, false, err
	}
	w, ok := decode(it, m)
	if !ok {
		return nil, false, nil
	}
	return w.Ticked(), true, nil
}

// decode refuses a field whose anchor video is gone: FromField would read it as blank and the diff would un-mark everything.
func decode(it stremio.Item, m cinemeta.Meta) (bitfield.Watched, bool) {
	ids := m.VideoIDs()
	if it.State.Watched == "" {
		return bitfield.New(ids), true
	}
	if m.ID == "" {
		return bitfield.Watched{}, false
	}
	f, err := bitfield.Parse(it.State.Watched)
	if err != nil {
		return bitfield.Watched{}, false
	}
	if !slices.Contains(ids, f.AnchorVideo) && slices.ContainsFunc(f.Values, func(b byte) bool { return b != 0 }) {
		return bitfield.Watched{}, false
	}
	return bitfield.FromField(f, ids), true
}

func (c *cycle) markUnknown(id, why string) {
	c.unknown[id] = true
	c.rep.Skipped++
	c.log.Warn("skipping library item", "id", id, "title", c.title(id), "reason", why)
}

func (c *cycle) meta(ctx context.Context, typ, id string) (cinemeta.Meta, error) {
	key := typ + "/" + id
	if m, ok := c.metas[key]; ok {
		return m, nil
	}
	m, err := c.Cinemeta.Meta(ctx, typ, id)
	if err != nil {
		return m, err
	}
	c.metas[key] = m
	if c.titles[id] == "" && m.Name != "" {
		c.titles[id] = m.Name
	}
	return m, nil
}

func (c *cycle) loadMappings(ctx context.Context, shows []trakt.WatchedShow) error {
	traktIDs := c.showIDs
	need := map[string]bool{}
	for _, ws := range shows {
		if ws.Show.IMDB == "" {
			continue
		}
		traktIDs[ws.Show.IMDB] = ws.Show.Trakt
		need[ws.Show.IMDB] = true
		if c.titles[ws.Show.IMDB] == "" {
			c.titles[ws.Show.IMDB] = ws.Title
		}
	}
	for id, li := range c.items {
		if len(li.ticks) > 0 && strings.Contains(li.ticks[0], ":") {
			need[id] = true
		}
	}
	return c.loadShows(ctx, slices.Sorted(maps.Keys(need)))
}

func (c *cycle) loadShows(ctx context.Context, imdbs []string) error {
	var cached []string
	for _, imdb := range imdbs {
		sm, ok, err := c.Store.ShowMap(ctx, imdb)
		if err != nil {
			return err
		}
		if ok && c.now.Sub(sm.FetchedAt) < mappingTTL && (sm.TraktID != 0 || c.showIDs[imdb] == 0) {
			cached = append(cached, imdb)
			c.fetched[imdb] = sm.FetchedAt
			continue
		}
		ms, err := c.refreshShow(ctx, imdb, c.showIDs[imdb])
		if err != nil {
			return err
		}
		c.index(ms)
		c.fetched[imdb] = c.now
	}
	if len(cached) == 0 {
		return nil
	}
	ms, err := c.Store.Matches(ctx, cached)
	if err != nil {
		return err
	}
	c.index(ms)
	return nil
}

func (c *cycle) refreshShow(ctx context.Context, imdb string, traktID int64) ([]mapping.Match, error) {
	if traktID == 0 {
		ids, ok, err := c.Trakt.ShowByIMDB(ctx, imdb)
		if err != nil {
			return nil, err
		}
		if ok {
			traktID = ids.Trakt
		}
	}
	var ms []mapping.Match
	if traktID != 0 {
		m, err := c.meta(ctx, "series", imdb)
		if err != nil {
			return nil, err
		}
		if m.ID != "" {
			eps, err := c.Trakt.Episodes(ctx, traktID)
			if err != nil {
				return nil, err
			}
			var uv []string
			var ut []int64
			ms, uv, ut = mapping.Episodes(m.Videos, eps)
			c.log.Debug("mapped show", "imdb", imdb, "title", c.title(imdb), "matched", len(ms), "unmatched_videos", len(uv), "unmatched_trakt", len(ut))
		}
	}
	if !c.o.DryRun {
		if err := c.Store.SaveShowMap(ctx, store.ShowMap{IMDB: imdb, TraktID: traktID, FetchedAt: c.now}, ms); err != nil {
			return nil, err
		}
	}
	return ms, nil
}

func (c *cycle) traktMisses(shows []trakt.WatchedShow) map[string]bool {
	miss := map[string]bool{}
	for _, ws := range shows {
		imdb := ws.Show.IMDB
		if imdb == "" || c.unknown[imdb] {
			continue
		}
		for _, s := range ws.Seasons {
			for _, e := range s.Episodes {
				if _, ok := c.byNum[numKey{imdb, s.Number, e.Number}]; !ok {
					miss[imdb] = true
				}
			}
		}
	}
	return miss
}

func (c *cycle) refreshMisses(ctx context.Context, shows []trakt.WatchedShow, in Input) (bool, error) {
	miss := c.traktMisses(shows)
	for id, li := range c.items {
		for _, k := range li.ticks {
			if _, ok := c.byVideo[k]; !ok && strings.Contains(k, ":") && !c.unknown[id] {
				miss[id] = true
			}
		}
	}
	suspect := map[string]bool{}
	for k := range in.Trakt {
		if !in.Stremio[k] && strings.Contains(k, ":") {
			suspect[itemOf(k)] = true
		}
	}
	for k, p := range in.Agreed {
		if p.Watched && !in.Stremio[k] && strings.Contains(k, ":") {
			suspect[itemOf(k)] = true
		}
	}
	for _, imdb := range slices.Sorted(maps.Keys(suspect)) {
		m, err := c.meta(ctx, "series", imdb)
		if err != nil {
			return false, err
		}
		ids := m.VideoIDs()
		for v := range c.byVideo {
			if itemOf(v) == imdb && !slices.Contains(ids, v) {
				miss[imdb] = true
				break
			}
		}
	}
	refreshed := false
	for _, imdb := range slices.Sorted(maps.Keys(miss)) {
		ok, err := c.refreshMiss(ctx, imdb)
		if err != nil {
			return false, err
		}
		refreshed = refreshed || ok
	}
	return refreshed, nil
}

func (c *cycle) refreshMiss(ctx context.Context, imdb string) (bool, error) {
	if c.now.Sub(c.fetched[imdb]) < missRefresh {
		return false, nil
	}
	ms, err := c.refreshShow(ctx, imdb, c.showIDs[imdb])
	if err != nil {
		return false, err
	}
	for v, m := range c.byVideo {
		if itemOf(v) == imdb {
			delete(c.byVideo, v)
			delete(c.byNum, numKey{imdb, m.TraktSeason, m.TraktNumber})
		}
	}
	c.index(ms)
	c.fetched[imdb] = c.now
	return true, nil
}

func (c *cycle) hold(ctx context.Context, a Actions, untickHold map[string]bool) (Actions, error) {
	blocked := map[string]bool{}
	for _, k := range a.Untick {
		if untickHold[itemOf(k)] {
			blocked[k] = true
		}
	}
	for _, k := range a.RemoveTrakt {
		if !strings.Contains(k, ":") {
			continue
		}
		m, err := c.meta(ctx, "series", itemOf(k))
		if err != nil {
			return a, err
		}
		if !slices.Contains(m.VideoIDs(), k) {
			blocked[k] = true
		}
	}
	if len(blocked) == 0 {
		return a, nil
	}
	for k := range blocked {
		c.flag(c.issue(k, itemOf(k), c.label(k)+": removal held: the show's episode lists don't line up"))
	}
	c.log.Warn("holding removals while episode lists don't line up", "keys", slices.Sorted(maps.Keys(blocked)))
	return without(a, blocked), nil
}

func (c *cycle) index(ms []mapping.Match) {
	for _, m := range ms {
		c.byVideo[m.VideoID] = m
		c.byNum[numKey{itemOf(m.VideoID), m.TraktSeason, m.TraktNumber}] = m.VideoID
	}
}

func (c *cycle) input(ctx context.Context, shows []trakt.WatchedShow, movies []trakt.WatchedMovie) (Input, error) {
	in := Input{Stremio: map[string]bool{}, Trakt: map[string]int{}, Stale: map[string]bool{}}
	known := func(k string) bool {
		_, ok := c.byVideo[k]
		return ok || !strings.Contains(k, ":")
	}
	for id, li := range c.items {
		for _, k := range li.ticks {
			if known(k) {
				in.Stremio[k] = true
			} else {
				c.miss(c.issue(k, id, c.label(k)+": watched in Stremio, no matching Trakt episode"))
			}
		}
		prev, ok := c.snaps[id]
		if li.fetched == nil || !ok {
			continue
		}
		for _, k := range DetectStale(prev, *li.fetched, li.ticks) {
			if known(k) {
				in.Stale[k] = true
			}
		}
	}
	for _, ws := range shows {
		for _, s := range ws.Seasons {
			for _, e := range s.Episodes {
				if v, ok := c.byNum[numKey{ws.Show.IMDB, s.Number, e.Number}]; ok && ws.Show.IMDB != "" {
					in.Trakt[v] = e.Plays
				} else {
					c.miss(traktEpisode(ws, s.Number, e.Number))
				}
			}
		}
	}
	for _, wm := range movies {
		if wm.Movie.IMDB == "" {
			key := fmt.Sprintf("trakt:movie:%d", wm.Movie.Trakt)
			c.miss(alert.Issue{Key: key, Group: key, Title: wm.Title, Line: wm.Title + ": watched on Trakt, has no IMDb id"})
			continue
		}
		in.Trakt[wm.Movie.IMDB] = wm.Plays
		if c.titles[wm.Movie.IMDB] == "" {
			c.titles[wm.Movie.IMDB] = wm.Title
		}
	}
	agreed, err := c.Store.Pairs(ctx)
	if err != nil {
		return Input{}, err
	}
	in.Agreed = agreed
	missing, err := c.Store.TraktMissing(ctx)
	if err != nil {
		return Input{}, err
	}
	rejected := map[string]bool{}
	for k, at := range missing {
		if c.now.Sub(at) < missingTTL && in.Trakt[k] == 0 {
			rejected[k] = true
			if in.Stremio[k] {
				c.miss(c.unrecognised(k))
			}
		}
	}

	drop := func(k string) bool { return c.unknown[itemOf(k)] || rejected[k] }
	maps.DeleteFunc(in.Stremio, func(k string, _ bool) bool { return drop(k) })
	maps.DeleteFunc(in.Stale, func(k string, _ bool) bool { return drop(k) })
	maps.DeleteFunc(in.Trakt, func(k string, _ int) bool { return drop(k) })
	maps.DeleteFunc(in.Agreed, func(k string, _ store.Pair) bool { return drop(k) })
	return in, nil
}

func (c *cycle) miss(is alert.Issue) {
	c.rep.Unmatched++
	c.missed[is.Title] = true
	c.unmatched[is.Key] = is
}

func traktEpisode(ws trakt.WatchedShow, season, number int) alert.Issue {
	title := cmp.Or(ws.Title, ws.Show.IMDB)
	key, group := fmt.Sprintf("trakt:%s:%d:%d", ws.Show.IMDB, season, number), ws.Show.IMDB
	if ws.Show.IMDB == "" {
		group = fmt.Sprintf("trakt:show:%d", ws.Show.Trakt)
		key = fmt.Sprintf("%s:%d:%d", group, season, number)
	}
	return alert.Issue{Key: key, Group: group, Title: title,
		Line: fmt.Sprintf("%s S%dE%d: watched on Trakt, no matching Stremio episode", title, season, number)}
}

func (c *cycle) unrecognised(k string) alert.Issue {
	return c.issue(k, itemOf(k), c.label(k)+": watched in Stremio, Trakt doesn't recognise it")
}

func (c *cycle) unreadable(it stremio.Item) {
	if watched(it) {
		c.flag(c.issue(it.ID, it.ID, fmt.Sprintf("%s (%s): watched in Stremio, episode list doesn't match Cinemeta", c.title(it.ID), it.ID)))
	}
}

func (c *cycle) plan(a Actions) map[string]*edit {
	edits := map[string]*edit{}
	get := func(id string) *edit {
		if edits[id] == nil {
			edits[id] = &edit{}
		}
		return edits[id]
	}
	for _, k := range a.Tick {
		e := get(itemOf(k))
		e.tick = append(e.tick, k)
	}
	for _, k := range a.Untick {
		e := get(itemOf(k))
		e.untick = append(e.untick, k)
	}
	for id, e := range edits {
		if _, ok := c.mtimes[id]; !ok && len(e.tick) > 0 {
			e.create = true
		}
	}
	for id, li := range c.items {
		if li.removed && len(li.ticks) > 0 && c.now.Sub(li.mtime) > keepAliveAge {
			get(id).keepAlive = true
		}
	}
	return edits
}

func (c *cycle) logPlan(a Actions, edits map[string]*edit) {
	msg := "applying"
	if c.o.DryRun {
		msg = "would apply"
	}
	group := map[string]map[string][]string{}
	for name, keys := range map[string][]string{"mark_stremio": a.Tick, "unmark_stremio": a.Untick, "add_trakt": a.AddTrakt, "remove_trakt": a.RemoveTrakt} {
		for _, k := range keys {
			id, short, _ := strings.Cut(k, ":")
			if group[id] == nil {
				group[id] = map[string][]string{}
			}
			group[id][name] = append(group[id][name], cmp.Or(short, "movie"))
		}
	}
	for id, e := range edits {
		if group[id] == nil {
			group[id] = map[string][]string{}
		}
		if e.create {
			group[id]["create"] = []string{"hidden"}
		}
		if e.keepAlive {
			group[id]["keep_alive"] = []string{"mtime"}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(group)) {
		attrs := []any{"title", c.title(id), "id", id}
		for _, name := range slices.Sorted(maps.Keys(group[id])) {
			attrs = append(attrs, name, strings.Join(group[id][name], ","))
		}
		c.log.Info(msg, attrs...)
	}
}

type outcome struct {
	removed, added bool
	rejected       []string
	unapplied      map[string]bool
	written        map[string]store.Snapshot
}

func (c *cycle) apply(ctx context.Context, a Actions, edits map[string]*edit) error {
	out := outcome{written: map[string]store.Snapshot{}, unapplied: map[string]bool{}}
	err := c.write(ctx, a, edits, &out)
	c.rejected = out.rejected
	for _, k := range out.rejected {
		c.rep.Added--
		c.miss(c.unrecognised(k))
	}
	if len(out.rejected) > 0 {
		c.log.Warn("trakt does not know these, not recording them", "keys", out.rejected)
	}
	return errors.Join(err, c.save(ctx, a, edits, out))
}

func (c *cycle) write(ctx context.Context, a Actions, edits map[string]*edit, out *outcome) error {
	if len(a.RemoveTrakt) > 0 {
		if err := c.Trakt.RemoveHistory(ctx, c.history(a.RemoveTrakt, nil)); err != nil {
			return fmt.Errorf("trakt remove: %w", err)
		}
	}
	out.removed = true
	if len(a.AddTrakt) > 0 {
		nf, err := c.Trakt.AddHistory(ctx, c.history(a.AddTrakt, func(k string) time.Time { return c.watchedAt(itemOf(k)) }))
		if err != nil {
			return fmt.Errorf("trakt add: %w", err)
		}
		out.rejected = c.rejectedKeys(a.AddTrakt, nf)
	}
	out.added = true
	return c.writeStremio(ctx, edits, out)
}

func (c *cycle) history(keys []string, at func(key string) time.Time) trakt.History {
	var h trakt.History
	for _, k := range keys {
		var item trakt.HistoryItem
		if at != nil {
			t := at(k)
			item.WatchedAt = &t
		}
		if m, ok := c.byVideo[k]; ok {
			item.IDs = trakt.IDs{Trakt: m.TraktEpisodeID}
			h.Episodes = append(h.Episodes, item)
		} else {
			item.IDs = trakt.IDs{IMDB: k}
			h.Movies = append(h.Movies, item)
		}
	}
	return h
}

func (c *cycle) rejectedKeys(keys []string, nf trakt.History) []string {
	byID := map[trakt.IDs]string{}
	for _, k := range keys {
		if m, ok := c.byVideo[k]; ok {
			byID[trakt.IDs{Trakt: m.TraktEpisodeID}] = k
		} else {
			byID[trakt.IDs{IMDB: k}] = k
		}
	}
	var out []string
	for _, it := range slices.Concat(nf.Movies, nf.Episodes) {
		if k, ok := byID[trakt.IDs{Trakt: it.IDs.Trakt, IMDB: it.IDs.IMDB}]; ok {
			out = append(out, k)
		}
	}
	return out
}

func (c *cycle) watchedAt(id string) time.Time {
	if li := c.items[id]; li != nil {
		return c.playedAt(li.lastWatched)
	}
	return c.now
}

func (c *cycle) playedAt(t *time.Time) time.Time {
	if t != nil && !t.IsZero() && t.Before(c.now) {
		return t.UTC()
	}
	return c.now
}

func (c *cycle) writeStremio(ctx context.Context, edits map[string]*edit, out *outcome) error {
	if len(edits) == 0 {
		return nil
	}
	ids := slices.Sorted(maps.Keys(edits))
	fresh, err := c.Stremio.Get(ctx, ids)
	if err != nil {
		return fmt.Errorf("stremio re-read: %w", err)
	}
	byID := map[string]stremio.Item{}
	for _, it := range fresh {
		byID[it.ID] = it
	}
	var puts []stremio.Item
	pending := map[string]store.Snapshot{}
	for _, id := range ids {
		r, err := c.edited(ctx, id, edits[id], byID)
		if err != nil {
			return err
		}
		for _, k := range r.failed {
			out.unapplied[k] = true
		}
		switch {
		case !r.done:
		case r.put:
			puts = append(puts, r.item)
			pending[id] = r.snap
		default:
			out.written[id] = r.snap
		}
	}
	if len(puts) == 0 {
		return nil
	}
	if err := c.Stremio.Put(ctx, puts); err != nil {
		return fmt.Errorf("stremio put: %w", err)
	}
	maps.Copy(out.written, pending)
	return nil
}

type editResult struct {
	item   stremio.Item
	snap   store.Snapshot
	done   bool
	put    bool
	failed []string
}

func (c *cycle) edited(ctx context.Context, id string, e *edit, fresh map[string]stremio.Item) (editResult, error) {
	it, exists := fresh[id]
	li := c.items[id]
	if exists == e.create || (!e.create && (li == nil || !it.MTime.Equal(li.mtime))) {
		c.log.Info("item changed during cycle, retrying next cycle", "id", id, "title", c.title(id))
		return editResult{}, nil
	}
	if e.create {
		typ := "series"
		if !strings.Contains(e.tick[0], ":") {
			typ = "movie"
		}
		m, err := c.meta(ctx, typ, id)
		if err != nil {
			return editResult{}, err
		}
		if m.ID == "" {
			c.log.Warn("not in cinemeta, cannot create hidden item", "id", id, "title", c.title(id))
			c.flag(c.issue(id, id, c.title(id)+": watched on Trakt, not in Cinemeta"))
			return editResult{}, nil
		}
		it = stremio.NewHidden(m, c.now)
	}

	var r editResult
	var ticks []string
	changed := e.create || e.keepAlive
	if it.Type == "movie" {
		for _, k := range e.tick {
			if k != id {
				r.failed = append(r.failed, k)
				continue
			}
			if !it.MovieWatched() {
				it.SetMovieWatched(true, c.now)
				changed = true
			}
		}
		for _, k := range e.untick {
			if k == id && it.MovieWatched() {
				it.SetMovieWatched(false, c.now)
				changed = true
			}
		}
		if it.MovieWatched() {
			ticks = []string{id}
		}
	} else {
		m, err := c.meta(ctx, "series", id)
		if err != nil {
			return editResult{}, err
		}
		w, ok := decode(it, m)
		if !ok {
			c.log.Warn("watched state unreadable, not writing", "id", id, "title", c.title(id))
			c.unreadable(it)
			return editResult{}, nil
		}
		marks := false
		for _, k := range e.tick {
			if w.Get(k) {
				continue
			}
			if w.Set(k, true); !w.Get(k) {
				r.failed = append(r.failed, k)
				continue
			}
			marks = true
		}
		for _, k := range e.untick {
			if w.Get(k) {
				w.Set(k, false)
				marks = true
			}
		}
		if marks {
			it.State.Watched = w.Field().String()
		}
		changed = changed || marks
		ticks = w.Ticked()
	}
	for _, k := range r.failed {
		c.flag(c.issue(k, id, c.label(k)+": watched on Trakt, can't be marked in Stremio"))
	}
	if len(r.failed) > 0 {
		c.log.Warn("cannot apply to this stremio item, not recording", "id", id, "title", c.title(id), "type", it.Type, "keys", r.failed)
	}
	r.done = true
	if !changed {
		r.snap = store.Snapshot{ID: id, MTime: it.MTime, Ticks: ticks, Removed: it.Removed}
		return r, nil
	}
	it.MTime = c.now
	r.item, r.put = it, true
	r.snap = store.Snapshot{ID: id, MTime: c.now, Ticks: ticks, Removed: it.Removed}
	return r, nil
}

func (c *cycle) save(ctx context.Context, a Actions, edits map[string]*edit, out outcome) error {
	pending := map[string]bool{}
	if !out.removed {
		for _, k := range a.RemoveTrakt {
			pending[k] = true
		}
	}
	if !out.added {
		for _, k := range a.AddTrakt {
			pending[k] = true
		}
	}
	for _, k := range slices.Concat(a.Tick, a.Untick) {
		if _, ok := out.written[itemOf(k)]; !ok {
			pending[k] = true
		}
	}
	for _, k := range out.rejected {
		pending[k] = true
	}
	for k := range out.unapplied {
		pending[k] = true
	}
	dirty := map[string]bool{}
	for k := range pending {
		dirty[itemOf(k)] = true
	}

	var pairs []store.Pair
	for _, p := range a.Agreed {
		if !pending[p.Key] {
			pairs = append(pairs, p)
		}
	}
	var snaps []store.Snapshot
	for _, id := range slices.Sorted(maps.Keys(out.written)) {
		snaps = append(snaps, out.written[id])
	}
	for _, id := range slices.Sorted(maps.Keys(c.items)) {
		li := c.items[id]
		if li.fetched == nil || dirty[id] || edits[id] != nil {
			continue
		}
		snaps = append(snaps, store.Snapshot{ID: id, MTime: li.mtime, Ticks: li.ticks, Removed: li.removed})
	}
	if len(pairs) > 0 {
		if err := c.Store.SavePairs(ctx, pairs); err != nil {
			return fmt.Errorf("save pairs: %w", err)
		}
	}
	if len(snaps) > 0 {
		if err := c.Store.SaveSnapshots(ctx, snaps); err != nil {
			return fmt.Errorf("save snapshots: %w", err)
		}
	}
	if len(out.rejected) > 0 {
		if err := c.Store.MarkTraktMissing(ctx, out.rejected, c.now); err != nil {
			return fmt.Errorf("save trakt missing: %w", err)
		}
	}
	return nil
}

func (c *cycle) title(id string) string {
	return cmp.Or(c.titles[id], id)
}

func (c *cycle) label(k string) string {
	id, ep, ok := strings.Cut(k, ":")
	if !ok {
		return c.title(id)
	}
	s, e, _ := strings.Cut(ep, ":")
	l := fmt.Sprintf("%s S%sE%s", c.title(id), s, e)
	for _, v := range c.metas["series/"+id].Videos {
		if v.ID == k && v.Name != "" {
			return l + ` "` + v.Name + `"`
		}
	}
	return l
}

func (c *cycle) issue(key, group, line string) alert.Issue {
	return alert.Issue{Key: key, Group: group, Title: c.title(group), Line: line}
}

func (c *cycle) flag(is alert.Issue) { c.issues[is.Key] = is }

func watched(it stremio.Item) bool {
	if it.Type != "series" && (it.State.TimesWatched > 0 || it.State.FlaggedWatched > 0) {
		return true
	}
	f, err := bitfield.Parse(it.State.Watched)
	return err == nil && slices.ContainsFunc(f.Values, func(b byte) bool { return b != 0 })
}

func itemOf(key string) string {
	id, _, _ := strings.Cut(key, ":")
	return id
}
