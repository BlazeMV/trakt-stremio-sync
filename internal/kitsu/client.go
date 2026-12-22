package kitsu

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/cinemeta"
)

const (
	DefaultBaseURL = "https://anime-kitsu.strem.fun"
	Timeout        = 20 * time.Second
	userAgent      = "trakt-stremio-sync/0.1"
)

type StatusError struct{ Code int }

func (e *StatusError) Error() string { return "status " + strconv.Itoa(e.Code) }

type Video struct {
	ID, Name                string
	Season, Episode         int
	Released                time.Time
	IMDB                    string
	IMDBSeason, IMDBEpisode int
	Mapped                  bool
}

type Meta struct {
	ID, Type, Name, IMDB string
	Videos               []Video
}

type Client struct {
	BaseURL string
	HTTP    *http.Client
}

type rawVideo struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Released    string `json:"released"`
	Season      int    `json:"season"`
	Episode     int    `json:"episode"`
	IMDB        string `json:"imdb_id"`
	IMDBSeason  *int   `json:"imdbSeason"`
	IMDBEpisode *int   `json:"imdbEpisode"`
}

type rawMeta struct {
	Meta struct {
		ID     string     `json:"id"`
		Type   string     `json:"type"`
		Name   string     `json:"name"`
		IMDB   string     `json:"imdb_id"`
		Videos []rawVideo `json:"videos"`
	} `json:"meta"`
}

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: Timeout}
}

func (c *Client) Meta(ctx context.Context, typ, id string) (m Meta, found bool, err error) {
	base := cmp.Or(c.BaseURL, DefaultBaseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/meta/%s/%s.json", base, typ, id), nil)
	if err != nil {
		return Meta{}, false, fmt.Errorf("kitsu %s: %w", id, unwrapURL(err))
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.client().Do(req)
	if err != nil {
		return Meta{}, false, fmt.Errorf("kitsu %s: %w", id, unwrapURL(err))
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return Meta{}, false, nil
	default:
		return Meta{}, false, fmt.Errorf("kitsu %s: %w", id, &StatusError{Code: resp.StatusCode})
	}
	var raw rawMeta
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return Meta{}, false, fmt.Errorf("kitsu %s: %w", id, err)
	}
	rm := raw.Meta
	m = Meta{ID: rm.ID, Type: rm.Type, Name: rm.Name, IMDB: rm.IMDB}
	for _, rv := range rm.Videos {
		m.Videos = append(m.Videos, rv.video(rm.IMDB))
	}
	return m, true, nil
}

func unwrapURL(err error) error {
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return ue.Err
	}
	return err
}

func (rv rawVideo) video(metaIMDB string) Video {
	v := Video{
		ID:      rv.ID,
		Name:    rv.Title,
		Season:  rv.Season,
		Episode: rv.Episode,
		IMDB:    cmp.Or(rv.IMDB, metaIMDB),
	}
	if t, err := time.Parse(time.RFC3339, rv.Released); err == nil {
		v.Released = t.UTC()
	}
	if rv.IMDBSeason != nil && rv.IMDBEpisode != nil {
		v.IMDBSeason, v.IMDBEpisode, v.Mapped = *rv.IMDBSeason, *rv.IMDBEpisode, true
	}
	return v
}

func (m Meta) Cinemeta() cinemeta.Meta {
	cm := cinemeta.Meta{ID: m.ID, Type: m.Type, Name: m.Name}
	for _, v := range m.Videos {
		cm.Videos = append(cm.Videos, cinemeta.Video{
			ID: v.ID, Name: v.Name, Season: v.Season, Episode: v.Episode, Released: v.Released,
		})
	}
	return cm
}
