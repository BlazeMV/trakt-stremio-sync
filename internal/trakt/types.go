package trakt

import (
	"context"
	"errors"
	"time"
)

var ErrNoToken = errors.New("trakt: not authorized, run `worker auth`")

type Token struct {
	Access    string
	Refresh   string
	ExpiresAt time.Time
}

type TokenStore interface {
	LoadToken(ctx context.Context) (Token, error)
	SaveToken(ctx context.Context, t Token) error
}

type IDs struct {
	Trakt int64  `json:"trakt,omitempty"`
	Slug  string `json:"slug,omitempty"`
	TVDB  int64  `json:"tvdb,omitempty"`
	IMDB  string `json:"imdb,omitempty"`
	TMDB  int64  `json:"tmdb,omitempty"`
}

type WatchedEpisode struct {
	Number        int       `json:"number"`
	Plays         int       `json:"plays"`
	LastWatchedAt time.Time `json:"last_watched_at"`
}

type WatchedSeason struct {
	Number   int              `json:"number"`
	Episodes []WatchedEpisode `json:"episodes"`
}

type WatchedShow struct {
	Show    IDs
	Title   string
	Seasons []WatchedSeason
}

type WatchedMovie struct {
	Movie         IDs
	Title         string
	Plays         int
	LastWatchedAt time.Time
}

type Episode struct {
	Season     int        `json:"season"`
	Number     int        `json:"number"`
	Title      string     `json:"title"`
	IDs        IDs        `json:"ids"`
	FirstAired *time.Time `json:"first_aired"`
}

type HistoryItem struct {
	IDs       IDs        `json:"ids"`
	WatchedAt *time.Time `json:"watched_at,omitempty"`
}

type History struct {
	Movies   []HistoryItem
	Episodes []HistoryItem
}
