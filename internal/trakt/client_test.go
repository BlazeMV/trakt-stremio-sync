package trakt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type memTokens struct {
	mu  sync.Mutex
	tok *Token
}

func (m *memTokens) LoadToken(context.Context) (Token, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tok == nil {
		return Token{}, ErrNoToken
	}
	return *m.tok, nil
}

func (m *memTokens) SaveToken(_ context.Context, t Token) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tok = &t
	return nil
}

type call struct {
	method, path, auth string
	body               []byte
}

type fake struct {
	mu    sync.Mutex
	calls []call
	route func(c call, n int) (int, string, http.Header)
}

func (f *fake) start(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c := call{r.Method, r.URL.RequestURI(), r.Header.Get("Authorization"), b}
		if r.Header.Get("trakt-api-key") != "cid" || r.Header.Get("trakt-api-version") != "2" {
			t.Errorf("missing trakt headers on %s", c.path)
		}
		f.mu.Lock()
		f.calls = append(f.calls, c)
		n := len(f.calls)
		f.mu.Unlock()
		status, body, hdr := f.route(c, n)
		for k, v := range hdr {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *fake) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		out = append(out, c.method+" "+c.path)
	}
	return out
}

func newClient(srv *httptest.Server, tokens TokenStore, now time.Time) *Client {
	c := &Client{BaseURL: srv.URL, AuthURL: srv.URL, ClientID: "cid", ClientSecret: "sec", HTTP: srv.Client(), Tokens: tokens}
	c.now = func() time.Time { return now }
	c.sleep = func(context.Context, time.Duration) error { return nil }
	return c
}

var now = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

func tokenJSON(access string) string {
	return `{"access_token":"` + access + `","refresh_token":"r-` + access + `","expires_in":86400,"created_at":` +
		json.Number(itoa(now.Unix())).String() + `}`
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestRefreshesBeforeExpiry(t *testing.T) {
	f := &fake{route: func(c call, n int) (int, string, http.Header) {
		switch c.path {
		case "/oauth/token":
			var b map[string]string
			json.Unmarshal(c.body, &b)
			if b["grant_type"] != "refresh_token" || b["refresh_token"] != "r-old" || b["redirect_uri"] != "http://localhost" {
				t.Errorf("refresh body = %s", c.body)
			}
			return 200, tokenJSON("new"), nil
		case "/sync/watched/movies?page=1&limit=250":
			if c.auth != "Bearer new" {
				t.Errorf("auth = %q", c.auth)
			}
			return 200, `[]`, nil
		}
		return 404, ``, nil
	}}
	srv := f.start(t)
	store := &memTokens{tok: &Token{Access: "old", Refresh: "r-old", ExpiresAt: now.Add(10 * time.Minute)}}
	if _, err := newClient(srv, store, now).WatchedMovies(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p := f.paths(); len(p) != 2 || p[0] != "POST /oauth/token" {
		t.Errorf("calls = %v", p)
	}
	tok, _ := store.LoadToken(context.Background())
	if tok.Access != "new" {
		t.Errorf("saved = %+v", tok)
	}
}

func TestRefreshOn401(t *testing.T) {
	f := &fake{route: func(c call, n int) (int, string, http.Header) {
		switch {
		case c.path == "/oauth/token":
			return 200, tokenJSON("new"), nil
		case c.auth == "Bearer old":
			return 401, ``, nil
		default:
			return 200, `[]`, nil
		}
	}}
	srv := f.start(t)
	store := &memTokens{tok: &Token{Access: "old", Refresh: "r-old", ExpiresAt: now.Add(48 * time.Hour)}}
	if _, err := newClient(srv, store, now).WatchedShows(context.Background()); err != nil {
		t.Fatal(err)
	}
	shows := "GET /sync/watched/shows?extended=progress&page=1&limit=100"
	want := []string{shows, "POST /oauth/token", shows}
	if p := f.paths(); strings.Join(p, ",") != strings.Join(want, ",") {
		t.Errorf("calls = %v", p)
	}
}

func TestRefreshRejectedIsError(t *testing.T) {
	f := &fake{route: func(c call, n int) (int, string, http.Header) {
		if c.path == "/oauth/token" {
			return 401, `{"error":"invalid_grant"}`, nil
		}
		return 200, `[]`, nil
	}}
	srv := f.start(t)
	store := &memTokens{tok: &Token{Access: "old", Refresh: "r-old", ExpiresAt: now.Add(-time.Hour)}}
	_, err := newClient(srv, store, now).WatchedShows(context.Background())
	if err == nil {
		t.Fatal("want error")
	}
	if p := f.paths(); len(p) != 1 {
		t.Errorf("calls after rejected refresh = %v", p)
	}
}

func TestNoTokenIsError(t *testing.T) {
	f := &fake{route: func(call, int) (int, string, http.Header) { return 200, `[]`, nil }}
	srv := f.start(t)
	_, err := newClient(srv, &memTokens{}, now).WatchedShows(context.Background())
	if !errors.Is(err, ErrNoToken) {
		t.Errorf("err = %v", err)
	}
}

func authed() *memTokens {
	return &memTokens{tok: &Token{Access: "a", Refresh: "r", ExpiresAt: now.Add(48 * time.Hour)}}
}

func TestWatchedShowsParses(t *testing.T) {
	f := &fake{route: func(c call, n int) (int, string, http.Header) {
		return 200, `[{"plays":2,"show":{"title":"Example Show One","ids":{"trakt":200,"slug":"example-show-one","tvdb":420000,"imdb":"tt9000008","tmdb":6001}},
		"seasons":[{"number":1,"episodes":[{"number":29,"plays":1,"last_watched_at":"2026-12-10T10:00:00.000Z"}]}]}]`, nil
	}}
	srv := f.start(t)
	shows, err := newClient(srv, authed(), now).WatchedShows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	s := shows[0]
	if s.Show.IMDB != "tt9000008" || s.Show.Trakt != 200 || s.Seasons[0].Episodes[0].Number != 29 || s.Seasons[0].Episodes[0].Plays != 1 {
		t.Errorf("shows = %+v", shows)
	}
}

func TestShowByIMDB(t *testing.T) {
	f := &fake{route: func(c call, n int) (int, string, http.Header) {
		if c.path == "/search/imdb/tt9000008?type=show" {
			return 200, `[{"type":"show","show":{"title":"x","ids":{"trakt":200,"imdb":"tt9000008"}}}]`, nil
		}
		return 200, `[]`, nil
	}}
	srv := f.start(t)
	c := newClient(srv, authed(), now)
	ids, ok, err := c.ShowByIMDB(context.Background(), "tt9000008")
	if err != nil || !ok || ids.Trakt != 200 {
		t.Errorf("ids=%+v ok=%v err=%v", ids, ok, err)
	}
	if _, ok, err := c.ShowByIMDB(context.Background(), "tt0"); ok || err != nil {
		t.Errorf("missing: ok=%v err=%v", ok, err)
	}
}

func TestEpisodesFlatten(t *testing.T) {
	f := &fake{route: func(c call, n int) (int, string, http.Header) {
		if c.path != "/shows/200/seasons?extended=episodes,full" {
			t.Errorf("path = %s", c.path)
		}
		return 200, `[{"number":0,"episodes":[{"season":0,"number":1,"title":"S","ids":{"trakt":9}}]},
		{"number":1,"episodes":[{"season":1,"number":29,"title":"Episode 53","ids":{"trakt":1029,"tvdb":7000014},"first_aired":"2023-05-05T15:00:00.000Z"}]}]`, nil
	}}
	srv := f.start(t)
	eps, err := newClient(srv, authed(), now).Episodes(context.Background(), 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 2 {
		t.Fatalf("eps = %+v", eps)
	}
	e := eps[1]
	if e.Season != 1 || e.Number != 29 || e.IDs.Trakt != 1029 || e.IDs.TVDB != 7000014 || e.FirstAired == nil || !e.FirstAired.Equal(time.Date(2023, 5, 5, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("episode = %+v", e)
	}
	if eps[0].FirstAired != nil {
		t.Errorf("unaired special has first_aired %v", eps[0].FirstAired)
	}
}

func TestHistoryRetriesOn429(t *testing.T) {
	f := &fake{route: func(c call, n int) (int, string, http.Header) {
		if n == 1 {
			return 429, ``, http.Header{"Retry-After": {"1"}}
		}
		return 201, `{"added":{"episodes":1}}`, nil
	}}
	srv := f.start(t)
	c := newClient(srv, authed(), now)
	var slept []time.Duration
	c.sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }
	at := now
	_, err := c.AddHistory(context.Background(), History{Episodes: []HistoryItem{{IDs: IDs{Trakt: 1029}, WatchedAt: &at}}})
	if err != nil {
		t.Fatal(err)
	}
	p := f.paths()
	if len(p) != 2 || p[1] != "POST /sync/history" {
		t.Errorf("calls = %v", p)
	}
	if len(slept) == 0 || slept[0] < time.Second {
		t.Errorf("slept = %v", slept)
	}
	var body map[string][]map[string]any
	json.Unmarshal(f.calls[1].body, &body)
	ids := body["episodes"][0]["ids"].(map[string]any)
	if ids["trakt"] != float64(1029) || len(ids) != 1 || body["episodes"][0]["watched_at"] == nil {
		t.Errorf("body = %s", f.calls[1].body)
	}
}

func TestHistoryBatches(t *testing.T) {
	f := &fake{route: func(call, int) (int, string, http.Header) { return 200, `{}`, nil }}
	srv := f.start(t)
	items := make([]HistoryItem, 250)
	for i := range items {
		items[i] = HistoryItem{IDs: IDs{IMDB: "tt" + itoa(int64(i))}}
	}
	if err := newClient(srv, authed(), now).RemoveHistory(context.Background(), History{Movies: items}); err != nil {
		t.Fatal(err)
	}
	p := f.paths()
	if len(p) != 3 || p[0] != "POST /sync/history/remove" {
		t.Errorf("calls = %v", p)
	}
}

func TestAddHistoryReportsNotFound(t *testing.T) {
	f := &fake{route: func(c call, n int) (int, string, http.Header) {
		if n == 1 {
			return 201, `{"added":{"movies":99,"episodes":0},"not_found":{"movies":[{"ids":{"imdb":"tt0000111"}}],"shows":[],"seasons":[],"episodes":[],"people":[]}}`, nil
		}
		return 201, `{"added":{"movies":1,"episodes":0},"not_found":{"movies":[],"episodes":[{"ids":{"trakt":42}}]}}`, nil
	}}
	srv := f.start(t)
	items := make([]HistoryItem, 101)
	for i := range items {
		items[i] = HistoryItem{IDs: IDs{IMDB: "tt" + itoa(int64(i))}}
	}
	nf, err := newClient(srv, authed(), now).AddHistory(context.Background(), History{Movies: items})
	if err != nil {
		t.Fatal(err)
	}
	if len(nf.Movies) != 1 || nf.Movies[0].IDs.IMDB != "tt0000111" || len(nf.Episodes) != 1 || nf.Episodes[0].IDs.Trakt != 42 {
		t.Errorf("not found = %+v", nf)
	}
}

func pagedWatched(t *testing.T, base string, limit int, pages []string) *fake {
	return &fake{route: func(c call, n int) (int, string, http.Header) {
		for i, body := range pages {
			if c.path == fmt.Sprintf("%spage=%d&limit=%d", base, i+1, limit) {
				return 200, body, http.Header{"X-Pagination-Page-Count": {strconv.Itoa(len(pages))}}
			}
		}
		t.Errorf("unexpected call %s", c.path)
		return 200, `[]`, nil
	}}
}

func TestWatchedShowsPaginatesWithProgress(t *testing.T) {
	show := func(id int) string {
		return fmt.Sprintf(`{"show":{"title":"S%d","ids":{"trakt":%d,"imdb":"tt%d"}},"seasons":[{"number":1,"episodes":[{"number":1,"plays":1}]}]}`, id, id, id)
	}
	f := pagedWatched(t, "/sync/watched/shows?extended=progress&", 100, []string{"[" + show(1) + "," + show(2) + "]", "[" + show(3) + "]"})
	shows, err := newClient(f.start(t), authed(), now).WatchedShows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(shows) != 3 || shows[2].Show.Trakt != 3 || len(shows[2].Seasons) != 1 {
		t.Errorf("shows = %+v", shows)
	}
	if len(f.paths()) != 2 {
		t.Errorf("calls = %v", f.paths())
	}
}

func TestWatchedMoviesPaginates(t *testing.T) {
	movie := func(id int) string {
		return fmt.Sprintf(`{"plays":1,"movie":{"title":"M%d","ids":{"trakt":%d,"imdb":"tt%d"}}}`, id, id, id)
	}
	f := pagedWatched(t, "/sync/watched/movies?", 250, []string{"[" + movie(1) + "]", "[" + movie(2) + "]"})
	movies, err := newClient(f.start(t), authed(), now).WatchedMovies(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 2 || movies[1].Movie.IMDB != "tt2" {
		t.Errorf("movies = %+v", movies)
	}
}

func TestUserID(t *testing.T) {
	body := `{"user":{"username":"someone","ids":{"slug":"someone","uuid":"b6589fc6ab0dc82cf12099d1c2d40ab994e8410c"}},"account":{}}`
	f := &fake{route: func(c call, n int) (int, string, http.Header) {
		if c.path != "/users/settings" {
			t.Errorf("path = %s", c.path)
		}
		return 200, body, nil
	}}
	srv := f.start(t)
	c := newClient(srv, authed(), now)
	if id, err := c.UserID(context.Background()); err != nil || id != "b6589fc6ab0dc82cf12099d1c2d40ab994e8410c" {
		t.Errorf("id = %q, err = %v", id, err)
	}
	body = `{"user":{"username":"someone","ids":{"slug":"someone"}}}`
	if _, err := c.UserID(context.Background()); err == nil {
		t.Error("no error without a uuid")
	}
}
