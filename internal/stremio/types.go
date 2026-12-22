package stremio

import (
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/cinemeta"
)

const timeLayout = "2006-01-02T15:04:05.000Z07:00"

type Item struct {
	ID      string
	Name    string
	Type    string
	Poster  string
	Removed bool
	Temp    bool
	CTime   time.Time
	MTime   time.Time
	State   State
	extra   map[string]json.RawMessage
}

type State struct {
	LastWatched    *time.Time
	TimeOffset     int64
	TimesWatched   int
	FlaggedWatched int
	VideoID        string
	Watched        string
	extra          map[string]json.RawMessage
}

func NewHidden(m cinemeta.Meta, now time.Time) Item {
	now = now.UTC()
	zero := json.RawMessage("0")
	return Item{
		ID: m.ID, Name: m.Name, Type: m.Type, Poster: m.Poster,
		Removed: true, Temp: true, CTime: now, MTime: now,
		State: State{extra: map[string]json.RawMessage{
			"timeWatched": zero, "overallTimeWatched": zero, "duration": zero,
		}},
		extra: map[string]json.RawMessage{"posterShape": json.RawMessage(`"poster"`)},
	}
}

func (i Item) MovieWatched() bool {
	return i.State.TimesWatched > 0
}

func (i *Item) SetMovieWatched(v bool, now time.Time) {
	if v {
		i.State.TimesWatched++
		t := now.UTC()
		i.State.LastWatched = &t
		i.State.TimeOffset = 0
		return
	}
	i.State.TimesWatched = 0
}

func (i *Item) UnmarshalJSON(b []byte) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	var err error
	take := func(key string, dst any) {
		raw, ok := m[key]
		delete(m, key)
		if !ok || err != nil || string(raw) == "null" {
			return
		}
		if e := json.Unmarshal(raw, dst); e != nil {
			err = fmt.Errorf("libraryItem.%s: %w", key, e)
		}
	}
	var ctime, mtime string
	take("_id", &i.ID)
	take("name", &i.Name)
	take("type", &i.Type)
	take("poster", &i.Poster)
	take("removed", &i.Removed)
	take("temp", &i.Temp)
	take("_ctime", &ctime)
	take("_mtime", &mtime)
	take("state", &i.State)
	if err != nil {
		return err
	}
	if i.CTime, err = parseTime(ctime); err != nil {
		return err
	}
	if i.MTime, err = parseTime(mtime); err != nil {
		return err
	}
	i.extra = m
	return nil
}

func (i Item) MarshalJSON() ([]byte, error) {
	m := maps.Clone(i.extra)
	if m == nil {
		m = map[string]json.RawMessage{}
	}
	put(m, "_id", i.ID)
	put(m, "name", i.Name)
	put(m, "type", i.Type)
	put(m, "poster", i.Poster)
	put(m, "removed", i.Removed)
	put(m, "temp", i.Temp)
	put(m, "_ctime", formatTime(i.CTime))
	put(m, "_mtime", formatTime(i.MTime))
	put(m, "state", i.State)
	return json.Marshal(m)
}

func (s *State) UnmarshalJSON(b []byte) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	var err error
	take := func(key string, dst any) {
		raw, ok := m[key]
		delete(m, key)
		if !ok || err != nil || string(raw) == "null" {
			return
		}
		if e := json.Unmarshal(raw, dst); e != nil {
			err = fmt.Errorf("state.%s: %w", key, e)
		}
	}
	var last string
	take("lastWatched", &last)
	take("timeOffset", &s.TimeOffset)
	take("timesWatched", &s.TimesWatched)
	take("flaggedWatched", &s.FlaggedWatched)
	take("video_id", &s.VideoID)
	take("watched", &s.Watched)
	if err != nil {
		return err
	}
	t, err := parseTime(last)
	if err != nil {
		return err
	}
	if !t.IsZero() {
		s.LastWatched = &t
	}
	s.extra = m
	return nil
}

func (s State) MarshalJSON() ([]byte, error) {
	m := maps.Clone(s.extra)
	if m == nil {
		m = map[string]json.RawMessage{}
	}
	var last any
	if s.LastWatched != nil {
		last = formatTime(*s.LastWatched)
	}
	put(m, "lastWatched", last)
	put(m, "timeOffset", s.TimeOffset)
	put(m, "timesWatched", s.TimesWatched)
	put(m, "flaggedWatched", s.FlaggedWatched)
	put(m, "video_id", nullIfEmpty(s.VideoID))
	put(m, "watched", nullIfEmpty(s.Watched))
	return json.Marshal(m)
}

func put(m map[string]json.RawMessage, key string, v any) {
	b, _ := json.Marshal(v)
	m[key] = b
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func formatTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(timeLayout)
}
