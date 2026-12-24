package cinemeta

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"
)

func TestMetaParses(t *testing.T) {
	fixture, err := os.ReadFile("testdata/tt9000008.json")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/meta/series/tt9000008.json" {
			http.NotFound(w, r)
			return
		}
		w.Write(fixture)
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	m, err := c.Meta(context.Background(), "series", "tt9000008")
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "tt9000008" || m.Type != "series" || m.Name != "Example Show One" || m.Poster == "" {
		t.Errorf("meta = %+v", m)
	}
	i := slices.IndexFunc(m.Videos, func(v Video) bool { return v.ID == "tt9000008:3:5" })
	if i < 0 {
		t.Fatal("3:5 missing")
	}
	v := m.Videos[i]
	if v.Season != 3 || v.Episode != 5 || v.TVDBID != 7000014 || v.Name != "Episode 5" {
		t.Errorf("video = %+v", v)
	}
	if want := time.Date(2023, 5, 5, 14, 0, 0, 0, time.UTC); !v.Released.Equal(want) {
		t.Errorf("released = %v", v.Released)
	}
}

func TestMetaErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream down", http.StatusBadGateway)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	if _, err := c.Meta(context.Background(), "series", "tt0"); err == nil {
		t.Error("want error on 502")
	}
}

func TestMetaNotFoundIsEmpty(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
	m, err := c.Meta(context.Background(), "series", "tt1234567890")
	if err != nil || m.ID != "" {
		t.Errorf("404: meta=%+v err=%v", m, err)
	}
}

func TestVideoIDsOrder(t *testing.T) {
	d := func(day int) time.Time { return time.Date(2024, 1, day, 0, 0, 0, 0, time.UTC) }
	m := Meta{Videos: []Video{
		{ID: "x:1:2", Season: 1, Episode: 2, Released: d(2)},
		{ID: "x:0:1", Season: 0, Episode: 1, Released: d(9)},
		{ID: "x:2:1", Season: 2, Episode: 1, Released: d(5)},
		{ID: "x:1:1b", Season: 1, Episode: 1, Released: d(3)},
		{ID: "x:1:1a", Season: 1, Episode: 1, Released: d(1)},
	}}
	got := m.VideoIDs()
	want := []string{"x:0:1", "x:1:1a", "x:1:1b", "x:1:2", "x:2:1"}
	if !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestVideoNameFallsBackToTitle(t *testing.T) {
	for in, want := range map[string]string{
		`{"title":"First Light"}`:                      "First Light",
		`{"name":"Second Wind","title":"First Light"}`: "Second Wind",
	} {
		var rv rawVideo
		if err := json.Unmarshal([]byte(in), &rv); err != nil {
			t.Fatal(err)
		}
		if got := rv.video().Name; got != want {
			t.Errorf("%s: name = %q, want %q", in, got, want)
		}
	}
}
