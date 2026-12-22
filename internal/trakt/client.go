package trakt

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultBaseURL = "https://api.trakt.tv"
	DefaultAuthURL = "https://auth.trakt.tv"
	maxPages       = 200
	userAgent      = "trakt-stremio-sync/0.1"
	historyBatch   = 100
	postGap        = time.Second
	maxRetries     = 5
)

type Client struct {
	BaseURL      string
	AuthURL      string
	RedirectURI  string
	ClientID     string
	ClientSecret string
	HTTP         *http.Client
	Tokens       TokenStore

	now      func() time.Time
	sleep    func(context.Context, time.Duration) error
	mu       sync.Mutex
	lastPost time.Time
}

func (c *Client) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *Client) pause(ctx context.Context, d time.Duration) error {
	if c.sleep != nil {
		return c.sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) send(ctx context.Context, method, path string, body any, bearer string) (int, []byte, http.Header, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, nil, err
		}
		rd = bytes.NewReader(b)
	}
	if method == http.MethodPost {
		c.mu.Lock()
		wait := postGap - c.clock().Sub(c.lastPost)
		c.mu.Unlock()
		if wait > 0 && !c.lastPost.IsZero() {
			if err := c.pause(ctx, wait); err != nil {
				return 0, nil, nil, err
			}
		}
		c.mu.Lock()
		c.lastPost = c.clock()
		c.mu.Unlock()
	}
	base := cmp.Or(c.BaseURL, DefaultBaseURL)
	if strings.HasPrefix(path, "/oauth/") {
		base = c.authBase()
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, rd)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("trakt-api-version", "2")
	req.Header.Set("trakt-api-key", c.ClientID)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("trakt %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("trakt %s %s: %w", method, path, err)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		secs, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return resp.StatusCode, b, resp.Header, &rateLimited{after: time.Duration(max(secs, 1)) * time.Second}
	}
	return resp.StatusCode, b, resp.Header, nil
}

type rateLimited struct{ after time.Duration }

func (r *rateLimited) Error() string {
	return fmt.Sprintf("trakt: rate limited, retry after %s", r.after)
}

func (c *Client) token(ctx context.Context) (Token, error) {
	tok, err := c.Tokens.LoadToken(ctx)
	if err != nil {
		return Token{}, err
	}
	if tok.ExpiresAt.Sub(c.clock()) < time.Hour {
		return c.refresh(ctx, tok)
	}
	return tok, nil
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	b, _, err := c.doRaw(ctx, method, path, body)
	if err != nil || out == nil {
		return err
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("trakt %s %s: %w", method, path, err)
	}
	return nil
}

func (c *Client) doRaw(ctx context.Context, method, path string, body any) ([]byte, http.Header, error) {
	tok, err := c.token(ctx)
	if err != nil {
		return nil, nil, err
	}
	refreshed := false
	for attempt := 0; ; attempt++ {
		status, b, hdr, err := c.send(ctx, method, path, body, tok.Access)
		if rl, ok := err.(*rateLimited); ok && attempt < maxRetries {
			if err := c.pause(ctx, rl.after); err != nil {
				return nil, nil, err
			}
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if status == http.StatusUnauthorized && !refreshed {
			refreshed = true
			if tok, err = c.refresh(ctx, tok); err != nil {
				return nil, nil, err
			}
			continue
		}
		if status < 200 || status > 299 {
			return nil, nil, fmt.Errorf("trakt %s %s: status %d: %.200s", method, path, status, b)
		}
		return b, hdr, nil
	}
}

func getPages[T any](ctx context.Context, c *Client, path string, limit int) ([]T, error) {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	var all []T
	for page := 1; page <= maxPages; page++ {
		p := fmt.Sprintf("%s%spage=%d&limit=%d", path, sep, page, limit)
		b, hdr, err := c.doRaw(ctx, http.MethodGet, p, nil)
		if err != nil {
			return nil, err
		}
		var items []T
		if err := json.Unmarshal(b, &items); err != nil {
			return nil, fmt.Errorf("trakt GET %s: %w", p, err)
		}
		all = append(all, items...)
		count, err := strconv.Atoi(hdr.Get("X-Pagination-Page-Count"))
		if len(items) == 0 || (err == nil && page >= count) || (err != nil && len(items) < limit) {
			return all, nil
		}
	}
	return nil, fmt.Errorf("trakt GET %s: more than %d pages", path, maxPages)
}

func (c *Client) WatchedShows(ctx context.Context) ([]WatchedShow, error) {
	raw, err := getPages[struct {
		Show struct {
			Title string `json:"title"`
			IDs   IDs    `json:"ids"`
		} `json:"show"`
		Seasons []WatchedSeason `json:"seasons"`
	}](ctx, c, "/sync/watched/shows?extended=progress", 100)
	if err != nil {
		return nil, err
	}
	out := make([]WatchedShow, len(raw))
	for i, r := range raw {
		out[i] = WatchedShow{Show: r.Show.IDs, Title: r.Show.Title, Seasons: r.Seasons}
	}
	return out, nil
}

func (c *Client) WatchedMovies(ctx context.Context) ([]WatchedMovie, error) {
	raw, err := getPages[struct {
		Plays         int       `json:"plays"`
		LastWatchedAt time.Time `json:"last_watched_at"`
		Movie         struct {
			Title string `json:"title"`
			IDs   IDs    `json:"ids"`
		} `json:"movie"`
	}](ctx, c, "/sync/watched/movies", 250)
	if err != nil {
		return nil, err
	}
	out := make([]WatchedMovie, len(raw))
	for i, r := range raw {
		out[i] = WatchedMovie{Movie: r.Movie.IDs, Title: r.Movie.Title, Plays: r.Plays, LastWatchedAt: r.LastWatchedAt}
	}
	return out, nil
}

func (c *Client) UserID(ctx context.Context) (string, error) {
	var s struct {
		User struct {
			IDs struct {
				UUID string `json:"uuid"`
			} `json:"ids"`
		} `json:"user"`
	}
	if err := c.do(ctx, http.MethodGet, "/users/settings", nil, &s); err != nil {
		return "", err
	}
	if s.User.IDs.UUID == "" {
		return "", errors.New("trakt GET /users/settings: no user uuid")
	}
	return s.User.IDs.UUID, nil
}

func (c *Client) ShowByIMDB(ctx context.Context, imdb string) (IDs, bool, error) {
	var raw []struct {
		Type string `json:"type"`
		Show struct {
			IDs IDs `json:"ids"`
		} `json:"show"`
	}
	if err := c.do(ctx, http.MethodGet, "/search/imdb/"+url.PathEscape(imdb)+"?type=show", nil, &raw); err != nil {
		return IDs{}, false, err
	}
	for _, r := range raw {
		if r.Type == "show" && r.Show.IDs.Trakt != 0 {
			return r.Show.IDs, true, nil
		}
	}
	return IDs{}, false, nil
}

func (c *Client) Episodes(ctx context.Context, showID int64) ([]Episode, error) {
	var seasons []struct {
		Episodes []Episode `json:"episodes"`
	}
	path := fmt.Sprintf("/shows/%d/seasons?extended=episodes,full", showID)
	if err := c.do(ctx, http.MethodGet, path, nil, &seasons); err != nil {
		return nil, err
	}
	var out []Episode
	for _, s := range seasons {
		out = append(out, s.Episodes...)
	}
	return out, nil
}

func (c *Client) AddHistory(ctx context.Context, h History) (notFound History, err error) {
	return c.history(ctx, "/sync/history", h)
}

func (c *Client) RemoveHistory(ctx context.Context, h History) error {
	_, err := c.history(ctx, "/sync/history/remove", h)
	return err
}

func (c *Client) history(ctx context.Context, path string, h History) (History, error) {
	var notFound History
	for _, part := range []struct {
		key   string
		items []HistoryItem
	}{{"movies", h.Movies}, {"episodes", h.Episodes}} {
		for start := 0; start < len(part.items); start += historyBatch {
			batch := part.items[start:min(start+historyBatch, len(part.items))]
			var resp struct {
				NotFound struct {
					Movies   []HistoryItem `json:"movies"`
					Episodes []HistoryItem `json:"episodes"`
				} `json:"not_found"`
			}
			if err := c.do(ctx, http.MethodPost, path, map[string]any{part.key: batch}, &resp); err != nil {
				return notFound, err
			}
			notFound.Movies = append(notFound.Movies, resp.NotFound.Movies...)
			notFound.Episodes = append(notFound.Episodes, resp.NotFound.Episodes...)
		}
	}
	return notFound, nil
}

func (c *Client) authBase() string { return cmp.Or(c.AuthURL, DefaultAuthURL) }
