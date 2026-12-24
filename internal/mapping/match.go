package mapping

import (
	"strings"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/cinemeta"
	"github.com/blazemv/trakt-stremio-sync/internal/trakt"
)

type Match struct {
	VideoID        string
	TraktEpisodeID int64
	TraktSeason    int
	TraktNumber    int
	By             string
}

func Episodes(videos []cinemeta.Video, eps []trakt.Episode) (m []Match, unmatchedVideos []string, unmatchedTrakt []int64) {
	usedV := make([]bool, len(videos))
	usedE := make([]bool, len(eps))
	pair := func(vi, ei int, by string) {
		usedV[vi], usedE[ei] = true, true
		e := eps[ei]
		m = append(m, Match{VideoID: videos[vi].ID, TraktEpisodeID: e.IDs.Trakt, TraktSeason: e.Season, TraktNumber: e.Number, By: by})
	}

	byTVDB := map[int64]int{}
	for ei, e := range eps {
		if e.IDs.TVDB != 0 {
			byTVDB[e.IDs.TVDB] = ei
		}
	}
	for vi, v := range videos {
		if ei, ok := byTVDB[v.TVDBID]; ok && v.TVDBID != 0 && !usedE[ei] {
			pair(vi, ei, "tvdb")
		}
	}

	sameAirDate := func(vi, ei int) bool {
		return eps[ei].FirstAired != nil && sameDay(videos[vi].Released, *eps[ei].FirstAired)
	}
	pairUnique := func(by string, fits func(vi, ei int) bool) {
		for vi := range videos {
			if usedV[vi] {
				continue
			}
			var found []int
			for ei := range eps {
				if !usedE[ei] && fits(vi, ei) {
					found = append(found, ei)
				}
			}
			if len(found) != 1 {
				continue
			}
			n := 0
			for other := range videos {
				if !usedV[other] && fits(other, found[0]) {
					n++
				}
			}
			if n == 1 {
				pair(vi, found[0], by)
			}
		}
	}
	pairUnique("airdate", sameAirDate)
	pairUnique("title", func(vi, ei int) bool {
		return sameAirDate(vi, ei) && sameTitle(videos[vi].Name, eps[ei].Title)
	})

	for vi, v := range videos {
		if usedV[vi] {
			continue
		}
		for ei, e := range eps {
			if !usedE[ei] && e.Season == v.Season && e.Number == v.Episode {
				if e.FirstAired == nil || v.Released.IsZero() || v.Released.Sub(*e.FirstAired).Abs() <= numberDateSlack {
					pair(vi, ei, "number")
				}
				break
			}
		}
	}

	for vi, v := range videos {
		if !usedV[vi] {
			unmatchedVideos = append(unmatchedVideos, v.ID)
		}
	}
	for ei, e := range eps {
		if !usedE[ei] {
			unmatchedTrakt = append(unmatchedTrakt, e.IDs.Trakt)
		}
	}
	return m, unmatchedVideos, unmatchedTrakt
}

const numberDateSlack = 3 * 24 * time.Hour

func sameDay(a, b time.Time) bool {
	if a.IsZero() || b.IsZero() {
		return false
	}
	da := a.UTC().Truncate(24 * time.Hour)
	db := b.UTC().Truncate(24 * time.Hour)
	d := da.Sub(db)
	return d >= -24*time.Hour && d <= 24*time.Hour
}

func sameTitle(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	return a != "" && strings.EqualFold(a, b)
}
