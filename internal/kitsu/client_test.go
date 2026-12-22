package kitsu

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/cinemeta"
)

type fixtureServer struct {
	*httptest.Server
	mu     sync.Mutex
	agents []string
}

func newFixtureServer(t *testing.T) *fixtureServer {
	t.Helper()
	fs := &fixtureServer{}
	fs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fs.mu.Lock()
		fs.agents = append(fs.agents, r.Header.Get("User-Agent"))
		fs.mu.Unlock()
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/meta/"), ".json")
		_, id, _ := strings.Cut(name, "/")
		b, err := os.ReadFile("testdata/" + strings.ReplaceAll(id, ":", "_") + ".json")
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"err":"not found"}`))
			return
		}
		w.Write(b)
	}))
	t.Cleanup(fs.Close)
	return fs
}

func (fs *fixtureServer) userAgents() []string {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return slices.Clone(fs.agents)
}

func (fs *fixtureServer) client() *Client {
	return &Client{BaseURL: fs.URL, HTTP: fs.Client()}
}

func TestMetaSeries(t *testing.T) {
	fs := newFixtureServer(t)
	m, found, err := fs.client().Meta(context.Background(), "series", "kitsu:9004")
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if m.ID != "kitsu:9004" || m.Type != "series" || m.Name != "Example Anime Two Season 2" || m.IMDB != "tt9000005" {
		t.Errorf("meta = %+v", m)
	}
	want := Video{
		ID: "kitsu:9004:1", Name: "Episode 1", Season: 1, Episode: 1,
		Released: time.Date(2020, 1, 8, 15, 30, 0, 0, time.UTC),
		IMDB:     "tt9000005", IMDBSeason: 2, IMDBEpisode: 1, Mapped: true,
	}
	if len(m.Videos) != 2 || m.Videos[0] != want {
		t.Errorf("videos = %+v, want first %+v", m.Videos, want)
	}
	if got := fs.userAgents(); !slices.Equal(got, []string{"trakt-stremio-sync/0.1"}) {
		t.Errorf("user agents = %q", got)
	}
}

func TestMetaMal(t *testing.T) {
	fs := newFixtureServer(t)
	m, found, err := fs.client().Meta(context.Background(), "series", "mal:8001")
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if m.ID != "kitsu:9006" || m.IMDB != "tt9000008" || len(m.Videos) == 0 {
		t.Fatalf("meta = %+v", m)
	}
	if m.Videos[0].ID != "kitsu:9006:1" || m.Videos[0].IMDBSeason != 2 {
		t.Errorf("video = %+v", m.Videos[0])
	}
}

func TestMetaMovie(t *testing.T) {
	fs := newFixtureServer(t)
	m, found, err := fs.client().Meta(context.Background(), "movie", "kitsu:9001")
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if m.Type != "movie" || m.Name != "Example Movie" || m.IMDB != "tt9000011" {
		t.Errorf("meta = %+v", m)
	}
}

func TestMetaSeasonZeroAndUnmapped(t *testing.T) {
	fs := newFixtureServer(t)
	m, found, err := fs.client().Meta(context.Background(), "series", "kitsu:9007")
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	i := slices.IndexFunc(m.Videos, func(v Video) bool { return v.ID == "kitsu:9007" })
	if i < 0 {
		t.Fatal("video kitsu:9007 missing")
	}
	if v := m.Videos[i]; v.IMDBSeason != 0 || v.IMDBEpisode != 4 || !v.Mapped {
		t.Errorf("season 0 video = %+v", v)
	}

	m, found, err = fs.client().Meta(context.Background(), "series", "kitsu:9002")
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	i = slices.IndexFunc(m.Videos, func(v Video) bool { return v.ID == "kitsu:9002:40" })
	if i < 0 {
		t.Fatal("video kitsu:9002:40 missing")
	}
	if v := m.Videos[i]; v.Mapped || v.IMDB != "tt9000003" {
		t.Errorf("unmapped video = %+v", v)
	}
}

func TestMetaNotFound(t *testing.T) {
	fs := newFixtureServer(t)
	m, found, err := fs.client().Meta(context.Background(), "series", "kitsu:1")
	if found || err != nil || m.ID != "" {
		t.Errorf("meta=%+v found=%v err=%v", m, found, err)
	}
}

func TestMetaErrorsHideURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"err":"handler error"}`))
	}))
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	_, found, err := c.Meta(context.Background(), "series", "mal:99999999")
	if found || err == nil {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if msg := err.Error(); !strings.Contains(msg, "kitsu mal:99999999") || !strings.Contains(msg, "status 500") || strings.Contains(msg, srv.URL) {
		t.Errorf("err = %q", msg)
	}
	var se *StatusError
	if !errors.As(err, &se) {
		t.Fatalf("err is not a StatusError: %v", err)
	}
	if se.Code != 500 {
		t.Errorf("code = %d", se.Code)
	}

	srv.Close()
	_, found, err = c.Meta(context.Background(), "series", "kitsu:1")
	if found || err == nil {
		t.Fatalf("closed: found=%v err=%v", found, err)
	}
	if msg := err.Error(); !strings.Contains(msg, "kitsu kitsu:1") || strings.Contains(msg, srv.URL) {
		t.Errorf("closed err = %q", msg)
	}
	se = nil
	if errors.As(err, &se) {
		t.Errorf("closed err is a StatusError: %v", err)
	}
}

func TestMetaBadBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`<html>`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	_, found, err := c.Meta(context.Background(), "series", "kitsu:1")
	if found || err == nil || !strings.Contains(err.Error(), "kitsu kitsu:1") {
		t.Errorf("found=%v err=%v", found, err)
	}
}

type recordingTransport struct{ urls []string }

func (rt *recordingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rt.urls = append(rt.urls, r.URL.String())
	return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Header: http.Header{}, Request: r}, nil
}

func TestMetaDefaults(t *testing.T) {
	rt := &recordingTransport{}
	c := &Client{HTTP: &http.Client{Transport: rt}}
	if _, found, err := c.Meta(context.Background(), "series", "kitsu:1"); found || err != nil {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if want := []string{"https://anime-kitsu.strem.fun/meta/series/kitsu:1.json"}; !slices.Equal(rt.urls, want) {
		t.Errorf("urls = %v, want %v", rt.urls, want)
	}
	if got := (&Client{}).client().Timeout; got != Timeout {
		t.Errorf("default timeout = %v, want %v", got, Timeout)
	}
}

func TestCinemetaView(t *testing.T) {
	m := Meta{ID: "kitsu:1", Type: "series", Name: "Show", Videos: []Video{
		{ID: "kitsu:1:2", Name: "Two", Season: 1, Episode: 2, Released: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)},
		{ID: "kitsu:1:1", Name: "One", Season: 1, Episode: 1},
	}}
	cm := m.Cinemeta()
	if cm.ID != "kitsu:1" || cm.Type != "series" || cm.Name != "Show" {
		t.Errorf("view = %+v", cm)
	}
	if want := []string{"kitsu:1:1", "kitsu:1:2"}; !slices.Equal(cm.VideoIDs(), want) {
		t.Errorf("VideoIDs = %v, want %v", cm.VideoIDs(), want)
	}
	if want := (cinemeta.Video{ID: "kitsu:1:2", Name: "Two", Season: 1, Episode: 2, Released: m.Videos[0].Released}); !slices.Contains(cm.Videos, want) {
		t.Errorf("videos = %+v, missing %+v", cm.Videos, want)
	}
}
