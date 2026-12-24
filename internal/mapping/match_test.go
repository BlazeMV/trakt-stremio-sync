package mapping

import (
	"slices"
	"testing"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/cinemeta"
	"github.com/blazemv/trakt-stremio-sync/internal/trakt"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func ptr(t time.Time) *time.Time { return &t }

func find(ms []Match, video string) (Match, bool) {
	i := slices.IndexFunc(ms, func(m Match) bool { return m.VideoID == video })
	if i < 0 {
		return Match{}, false
	}
	return ms[i], true
}

func TestMatchByTVDB(t *testing.T) {
	videos := []cinemeta.Video{{ID: "tt9000008:3:5", Season: 3, Episode: 5, TVDBID: 7000014, Released: at("2023-05-05T14:00:00Z")}}
	eps := []trakt.Episode{
		{Season: 1, Number: 28, IDs: trakt.IDs{Trakt: 1028, TVDB: 7000013}, FirstAired: ptr(at("2023-04-28T15:00:00Z"))},
		{Season: 1, Number: 29, IDs: trakt.IDs{Trakt: 1029, TVDB: 7000014}, FirstAired: ptr(at("2023-05-05T15:00:00Z"))},
	}
	ms, uv, ut := Episodes(videos, eps)
	m, ok := find(ms, "tt9000008:3:5")
	if !ok || m.TraktEpisodeID != 1029 || m.TraktSeason != 1 || m.TraktNumber != 29 || m.By != "tvdb" {
		t.Errorf("match = %+v", ms)
	}
	if len(uv) != 0 || !slices.Equal(ut, []int64{1028}) {
		t.Errorf("unmatched videos=%v trakt=%v", uv, ut)
	}
}

func TestMatchByAirDate(t *testing.T) {
	videos := []cinemeta.Video{
		{ID: "tt9000008:3:5", Season: 3, Episode: 5, Released: at("2023-05-05T14:00:00Z")},
		{ID: "tt9000008:3:6", Season: 3, Episode: 6, Released: at("2023-05-12T14:00:00Z")},
	}
	eps := []trakt.Episode{
		{Season: 1, Number: 29, IDs: trakt.IDs{Trakt: 1029}, FirstAired: ptr(at("2023-05-05T15:00:00Z"))},
		{Season: 1, Number: 30, IDs: trakt.IDs{Trakt: 1030}, FirstAired: ptr(at("2023-05-13T01:00:00Z"))},
	}
	ms, _, _ := Episodes(videos, eps)
	for video, want := range map[string]int64{"tt9000008:3:5": 1029, "tt9000008:3:6": 1030} {
		m, ok := find(ms, video)
		if !ok || m.TraktEpisodeID != want || m.By != "airdate" {
			t.Errorf("%s: match = %+v", video, m)
		}
	}
}

func TestAirDateAmbiguousFallsThrough(t *testing.T) {
	day := at("2024-01-05T12:00:00Z")
	videos := []cinemeta.Video{
		{ID: "x:1:1", Season: 1, Episode: 1, Released: day},
		{ID: "x:1:2", Season: 1, Episode: 2, Released: day},
	}
	eps := []trakt.Episode{
		{Season: 1, Number: 2, IDs: trakt.IDs{Trakt: 2}, FirstAired: ptr(day)},
		{Season: 1, Number: 1, IDs: trakt.IDs{Trakt: 1}, FirstAired: ptr(day)},
	}
	ms, _, _ := Episodes(videos, eps)
	for video, want := range map[string]int64{"x:1:1": 1, "x:1:2": 2} {
		m, ok := find(ms, video)
		if !ok || m.TraktEpisodeID != want || m.By != "number" {
			t.Errorf("%s: match = %+v", video, m)
		}
	}
}

func TestMatchByTitleWithinSameDay(t *testing.T) {
	day := at("2024-01-05T00:00:00Z")
	videos := []cinemeta.Video{
		{ID: "x:3:1", Season: 3, Episode: 1, Name: "First Light", Released: day},
		{ID: "x:3:2", Season: 3, Episode: 2, Name: "Second Wind", Released: day},
		{ID: "x:1:1", Season: 1, Episode: 1, Name: "Episode 1", Released: at("2023-01-05T00:00:00Z")},
		{ID: "x:1:2", Season: 1, Episode: 2, Name: "Episode 2", Released: at("2023-01-05T00:00:00Z")},
	}
	eps := []trakt.Episode{
		{Season: 0, Number: 1, Title: "Episode 1", IDs: trakt.IDs{Trakt: 1}, FirstAired: ptr(at("2023-01-05T02:00:00Z"))},
		{Season: 0, Number: 2, Title: "Episode 2", IDs: trakt.IDs{Trakt: 2}, FirstAired: ptr(at("2023-01-05T02:00:00Z"))},
		{Season: 1, Number: 1, Title: "Episode 1", IDs: trakt.IDs{Trakt: 101}, FirstAired: ptr(at("2022-05-02T01:00:00Z"))},
		{Season: 2, Number: 9, Title: " first light", IDs: trakt.IDs{Trakt: 209}, FirstAired: ptr(at("2024-01-05T01:00:00Z"))},
		{Season: 2, Number: 10, Title: "Second Wind", IDs: trakt.IDs{Trakt: 210}, FirstAired: ptr(at("2024-01-05T01:00:00Z"))},
	}
	ms, uv, ut := Episodes(videos, eps)
	for video, want := range map[string]int64{"x:3:1": 209, "x:3:2": 210, "x:1:1": 1, "x:1:2": 2} {
		m, ok := find(ms, video)
		if !ok || m.TraktEpisodeID != want || m.By != "title" {
			t.Errorf("%s: match = %+v", video, m)
		}
	}
	if len(uv) != 0 || !slices.Equal(ut, []int64{101}) {
		t.Errorf("unmatched videos=%v trakt=%v", uv, ut)
	}
}

func TestTitleRefusesDuplicatesAndBlanks(t *testing.T) {
	day := at("2024-01-05T00:00:00Z")
	videos := []cinemeta.Video{
		{ID: "x:3:1", Season: 3, Episode: 1, Name: "Pilot", Released: day},
		{ID: "x:3:2", Season: 3, Episode: 2, Released: day},
		{ID: "x:3:3", Season: 3, Episode: 3, Name: "Twin", Released: day},
		{ID: "x:3:4", Season: 3, Episode: 4, Name: "Twin", Released: day},
	}
	eps := []trakt.Episode{
		{Season: 2, Number: 9, Title: "Pilot", IDs: trakt.IDs{Trakt: 209}, FirstAired: ptr(day)},
		{Season: 2, Number: 10, Title: "Pilot", IDs: trakt.IDs{Trakt: 210}, FirstAired: ptr(day)},
		{Season: 2, Number: 11, IDs: trakt.IDs{Trakt: 211}, FirstAired: ptr(day)},
		{Season: 2, Number: 12, Title: "Twin", IDs: trakt.IDs{Trakt: 212}, FirstAired: ptr(day)},
	}
	if ms, _, _ := Episodes(videos, eps); len(ms) != 0 {
		t.Errorf("matches = %+v", ms)
	}
}

func TestUnairedStaysUnmatched(t *testing.T) {
	videos := []cinemeta.Video{{ID: "tt9000008:3:12", Season: 3, Episode: 12, TVDBID: 7000021, Released: at("2023-06-23T14:00:00Z")}}
	eps := []trakt.Episode{
		{Season: 1, Number: 36, IDs: trakt.IDs{Trakt: 1036, TVDB: 7000021}, FirstAired: ptr(at("2023-06-23T15:00:00Z"))},
		{Season: 1, Number: 37, IDs: trakt.IDs{Trakt: 1037}, FirstAired: ptr(at("2023-06-30T15:00:00Z"))},
	}
	ms, uv, ut := Episodes(videos, eps)
	if len(ms) != 1 || ms[0].TraktEpisodeID != 1036 {
		t.Errorf("matches = %+v", ms)
	}
	if len(uv) != 0 || !slices.Equal(ut, []int64{1037}) {
		t.Errorf("unmatched videos=%v trakt=%v", uv, ut)
	}
}

func TestOneToOne(t *testing.T) {
	day := at("2024-01-05T12:00:00Z")
	videos := []cinemeta.Video{
		{ID: "x:1:1", Season: 1, Episode: 1, TVDBID: 77, Released: day},
		{ID: "x:1:2", Season: 1, Episode: 2, Released: day},
	}
	eps := []trakt.Episode{{Season: 1, Number: 1, IDs: trakt.IDs{Trakt: 1, TVDB: 77}, FirstAired: ptr(day)}}
	ms, uv, _ := Episodes(videos, eps)
	if len(ms) != 1 || ms[0].VideoID != "x:1:1" {
		t.Errorf("matches = %+v", ms)
	}
	if !slices.Equal(uv, []string{"x:1:2"}) {
		t.Errorf("unmatched videos = %v", uv)
	}
}

func TestNumberFallbackRefusesDistantAirDates(t *testing.T) {
	videos := []cinemeta.Video{
		{ID: "x:2:1", Season: 2, Episode: 1, Released: at("2021-07-16T15:00:00Z")},
		{ID: "x:2:2", Season: 2, Episode: 2, Released: at("2021-07-23T15:00:00Z")},
		{ID: "x:2:3", Season: 2, Episode: 3},
	}
	eps := []trakt.Episode{
		{Season: 2, Number: 1, IDs: trakt.IDs{Trakt: 201}, FirstAired: ptr(at("2015-10-05T15:00:00Z"))},
		{Season: 2, Number: 2, IDs: trakt.IDs{Trakt: 202}, FirstAired: ptr(at("2021-07-25T15:00:00Z"))},
		{Season: 2, Number: 3, IDs: trakt.IDs{Trakt: 203}, FirstAired: ptr(at("2021-07-30T15:00:00Z"))},
	}
	ms, _, _ := Episodes(videos, eps)
	if m, ok := find(ms, "x:2:1"); ok {
		t.Errorf("matched across numbering schemes: %+v", m)
	}
	if m, ok := find(ms, "x:2:2"); !ok || m.TraktEpisodeID != 202 || m.By != "number" {
		t.Errorf("x:2:2 = %+v, %v", m, ok)
	}
	if m, ok := find(ms, "x:2:3"); !ok || m.TraktEpisodeID != 203 {
		t.Errorf("x:2:3 without release date = %+v, %v", m, ok)
	}
}
