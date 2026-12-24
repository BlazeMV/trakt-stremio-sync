package cinemeta

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"
)

const DefaultBaseURL = "https://v3-cinemeta.strem.io"

type Video struct {
	ID       string
	Season   int
	Episode  int
	Released time.Time
	TVDBID   int64
	Name     string
}

type Meta struct {
	ID     string
	Type   string
	Name   string
	Poster string
	Videos []Video
}

type Client struct {
	BaseURL string
	HTTP    *http.Client
}

type rawVideo struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Title      string          `json:"title"`
	Season     int             `json:"season"`
	Episode    *int            `json:"episode"`
	Number     *int            `json:"number"`
	Released   string          `json:"released"`
	FirstAired string          `json:"firstAired"`
	TVDBID     json.RawMessage `json:"tvdb_id"`
}

type rawMeta struct {
	Meta struct {
		ID     string     `json:"id"`
		Type   string     `json:"type"`
		Name   string     `json:"name"`
		Poster string     `json:"poster"`
		Videos []rawVideo `json:"videos"`
	} `json:"meta"`
}

func (c *Client) Meta(ctx context.Context, typ, id string) (Meta, error) {
	base := cmp.Or(c.BaseURL, DefaultBaseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/meta/%s/%s.json", base, typ, id), nil)
	if err != nil {
		return Meta{}, err
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return Meta{}, fmt.Errorf("cinemeta %s: %w", id, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return Meta{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return Meta{}, fmt.Errorf("cinemeta %s: status %d", id, resp.StatusCode)
	}
	var raw rawMeta
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return Meta{}, fmt.Errorf("cinemeta %s: %w", id, err)
	}
	m := Meta{ID: raw.Meta.ID, Type: raw.Meta.Type, Name: raw.Meta.Name, Poster: raw.Meta.Poster}
	for _, rv := range raw.Meta.Videos {
		m.Videos = append(m.Videos, rv.video())
	}
	return m, nil
}

func (rv rawVideo) video() Video {
	v := Video{ID: rv.ID, Name: cmp.Or(rv.Name, rv.Title), Season: rv.Season, TVDBID: parseID(rv.TVDBID)}
	switch {
	case rv.Episode != nil:
		v.Episode = *rv.Episode
	case rv.Number != nil:
		v.Episode = *rv.Number
	}
	if t, err := time.Parse(time.RFC3339, cmp.Or(rv.Released, rv.FirstAired)); err == nil {
		v.Released = t.UTC()
	}
	return v
}

func parseID(raw json.RawMessage) int64 {
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return n
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		n, _ = strconv.ParseInt(s, 10, 64)
	}
	return n
}

func (m Meta) VideoIDs() []string {
	vs := slices.Clone(m.Videos)
	slices.SortStableFunc(vs, func(a, b Video) int {
		return cmp.Or(
			cmp.Compare(a.Season, b.Season),
			cmp.Compare(a.Episode, b.Episode),
			a.Released.Compare(b.Released),
		)
	})
	ids := make([]string, len(vs))
	for i, v := range vs {
		ids[i] = v.ID
	}
	return ids
}
