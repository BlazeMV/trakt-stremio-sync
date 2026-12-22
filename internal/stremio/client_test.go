package stremio

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/cinemeta"
)

const itemJSON = `{
 "_id": "tt9000008", "name": "Example Show One", "type": "series",
 "poster": "https://p/x.jpg", "posterShape": "poster", "removed": false, "temp": false,
 "_ctime": "2024-01-02T03:04:05.000Z", "_mtime": "2026-12-01T10:00:00.000Z",
 "state": {"lastWatched": "2026-11-01T00:00:00.000Z", "timeWatched": 10, "timeOffset": 5,
  "overallTimeWatched": 20, "timesWatched": 2, "flaggedWatched": 0, "duration": 5,
  "video_id": "tt9000008:3:5", "watched": "tt9000008:3:5:5:eJyTZwAAAEAAIA==", "noNotif": true},
 "behaviorHints": {"defaultVideoId": "x"}
}`

func TestItemRoundTripKeepsUnknownFields(t *testing.T) {
	var it Item
	if err := json.Unmarshal([]byte(itemJSON), &it); err != nil {
		t.Fatal(err)
	}
	if it.ID != "tt9000008" || it.Type != "series" || it.State.VideoID != "tt9000008:3:5" || it.State.TimeOffset != 5 || it.State.TimesWatched != 2 {
		t.Errorf("parsed = %+v", it)
	}
	if !it.MTime.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("mtime = %v", it.MTime)
	}
	it.State.TimeOffset = 7
	out, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	json.Unmarshal(out, &back)
	if back["behaviorHints"].(map[string]any)["defaultVideoId"] != "x" {
		t.Errorf("behaviorHints lost: %s", out)
	}
	st := back["state"].(map[string]any)
	if st["noNotif"] != true || st["duration"] != float64(5) || st["timeOffset"] != float64(7) {
		t.Errorf("state = %v", st)
	}
}

func TestNewHiddenHasRequiredFields(t *testing.T) {
	now := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	it := NewHidden(cinemeta.Meta{ID: "tt1", Type: "series", Name: "N", Poster: "https://p"}, now)
	out, _ := json.Marshal(it)
	var m map[string]any
	json.Unmarshal(out, &m)
	for _, k := range []string{"_id", "name", "type", "poster", "posterShape", "removed", "temp", "_ctime", "_mtime", "state"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing %s in %s", k, out)
		}
	}
	if m["removed"] != true || m["temp"] != true || m["posterShape"] != "poster" {
		t.Errorf("flags: %s", out)
	}
	st := m["state"].(map[string]any)
	for _, k := range []string{"timeWatched", "timeOffset", "overallTimeWatched", "timesWatched", "flaggedWatched", "duration"} {
		if _, ok := st[k]; !ok {
			t.Errorf("missing state.%s in %s", k, out)
		}
	}
}

func TestMovieWatched(t *testing.T) {
	var it Item
	if it.MovieWatched() {
		t.Error("zero item watched")
	}
	it.State.FlaggedWatched = 1
	if it.MovieWatched() {
		t.Error("flagged but timesWatched 0 counts as watched")
	}
	now := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	it.State.TimeOffset = 100
	it.SetMovieWatched(true, now)
	if !it.MovieWatched() || it.State.TimesWatched != 1 || it.State.FlaggedWatched != 1 || it.State.TimeOffset != 0 ||
		it.State.LastWatched == nil || !it.State.LastWatched.Equal(now) {
		t.Errorf("after set: %+v", it.State)
	}
	it.SetMovieWatched(false, now)
	if it.MovieWatched() || it.State.FlaggedWatched != 1 {
		t.Errorf("after unset: %+v", it.State)
	}
}

type recorder struct {
	mu     sync.Mutex
	bodies []map[string]json.RawMessage
	paths  []string
}

func (r *recorder) server(t *testing.T, reply func(path string) string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		var body map[string]json.RawMessage
		if err := json.Unmarshal(b, &body); err != nil {
			t.Errorf("bad body: %s", b)
		}
		r.mu.Lock()
		r.bodies = append(r.bodies, body)
		r.paths = append(r.paths, req.URL.Path)
		r.mu.Unlock()
		io.WriteString(w, reply(req.URL.Path))
	}))
}

func TestMetaParses(t *testing.T) {
	var rec recorder
	srv := rec.server(t, func(string) string {
		return `{"result":[["tt1",1764583200123],["tt2","2026-12-02T10:00:00Z"]]}`
	})
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, AuthKey: "k", HTTP: srv.Client()}
	got, err := c.Meta(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got["tt2"].Equal(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)) || !got["tt1"].Equal(time.UnixMilli(1764583200123)) {
		t.Errorf("meta = %v", got)
	}
	if rec.paths[0] != "/datastoreMeta" || string(rec.bodies[0]["authKey"]) != `"k"` || string(rec.bodies[0]["collection"]) != `"libraryItem"` {
		t.Errorf("request = %s %v", rec.paths[0], rec.bodies[0])
	}
}

func TestGetSendsIDs(t *testing.T) {
	var rec recorder
	srv := rec.server(t, func(string) string { return `{"result":[` + itemJSON + `]}` })
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, AuthKey: "k", HTTP: srv.Client()}
	items, err := c.Get(context.Background(), []string{"tt9000008"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "tt9000008" {
		t.Errorf("items = %+v", items)
	}
	if rec.paths[0] != "/datastoreGet" || string(rec.bodies[0]["ids"]) != `["tt9000008"]` || string(rec.bodies[0]["all"]) != "false" {
		t.Errorf("request = %s %v", rec.paths[0], rec.bodies[0])
	}
}

func TestPutBatches(t *testing.T) {
	var rec recorder
	srv := rec.server(t, func(string) string { return `{"result":{"success":true}}` })
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, AuthKey: "k", HTTP: srv.Client()}
	items := make([]Item, 120)
	for i := range items {
		items[i] = NewHidden(cinemeta.Meta{ID: "tt" + strings.Repeat("1", i+1), Type: "series"}, time.Now())
	}
	if err := c.Put(context.Background(), items); err != nil {
		t.Fatal(err)
	}
	var sizes []int
	for i, b := range rec.bodies {
		var changes []json.RawMessage
		json.Unmarshal(b["changes"], &changes)
		sizes = append(sizes, len(changes))
		if rec.paths[i] != "/datastorePut" {
			t.Errorf("path = %s", rec.paths[i])
		}
	}
	if !slices.Equal(sizes, []int{50, 50, 20}) {
		t.Errorf("batches = %v", sizes)
	}
}

func TestAPIErrorSurfaces(t *testing.T) {
	var rec recorder
	srv := rec.server(t, func(string) string { return `{"error":{"message":"Session does not exist","code":1}}` })
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, AuthKey: "k", HTTP: srv.Client()}
	_, err := c.Meta(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Session does not exist") {
		t.Errorf("err = %v", err)
	}
}

func TestUserID(t *testing.T) {
	var rec recorder
	reply := `{"result":{"_id":"5f0000000000000000000001","email":"x@example.com"}}`
	srv := rec.server(t, func(string) string { return reply })
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, AuthKey: "k", HTTP: srv.Client()}
	id, err := c.UserID(context.Background())
	if err != nil || id != "5f0000000000000000000001" {
		t.Errorf("id = %q, err = %v", id, err)
	}
	if b := rec.bodies[0]; rec.paths[0] != "/getUser" || string(b["type"]) != `"GetUser"` || string(b["authKey"]) != `"k"` || b["collection"] != nil {
		t.Errorf("request = %s %v", rec.paths[0], b)
	}
	reply = `{"result":{}}`
	if _, err := c.UserID(context.Background()); err == nil {
		t.Error("no error for a user without an id")
	}
}
