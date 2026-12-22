package alert

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

type fakeStore struct {
	ignored   map[string]time.Time
	issues    map[string]State
	issuesErr error
	replaced  [][]State
}

func (f *fakeStore) Ignored(context.Context) (map[string]time.Time, error) { return f.ignored, nil }

func (f *fakeStore) Issues(context.Context) (map[string]State, error) { return f.issues, f.issuesErr }

func (f *fakeStore) ReplaceIssues(_ context.Context, states []State) error {
	f.replaced = append(f.replaced, states)
	f.issues = map[string]State{}
	for _, s := range states {
		f.issues[s.Key] = s
	}
	return nil
}

type fakeSender struct{ texts []string }

func (f *fakeSender) Send(_ context.Context, text string) error {
	f.texts = append(f.texts, text)
	return nil
}

var notifyNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

func issue(key, group string) Issue {
	return Issue{Key: key, Group: group, Title: "Show " + group, Line: "Show " + group + " " + key + " watched on Trakt, not in Stremio"}
}

func seen(ago time.Duration, issues ...Issue) map[string]State {
	m := map[string]State{}
	for _, i := range issues {
		m[i.Key] = State{Key: i.Key, Group: i.Group, Line: i.Line, FirstSeen: notifyNow.Add(-ago)}
	}
	return m
}

func newNotifier(st *fakeStore, s Sender, now *time.Time, log *bytes.Buffer) *Notifier {
	return &Notifier{Store: st, Sender: s, Delay: 24 * time.Hour, Interval: 24 * time.Hour,
		Now: func() time.Time { return *now }, Log: slog.New(slog.NewTextHandler(log, nil))}
}

func TestNotifySendsDueOnce(t *testing.T) {
	old, fresh := issue("tt1:1:1", "tt1"), issue("tt2:1:1", "tt2")
	st := &fakeStore{issues: seen(25*time.Hour, old)}
	snd := &fakeSender{}
	now := notifyNow
	var log bytes.Buffer
	n := newNotifier(st, snd, &now, &log)

	if err := n.Notify(context.Background(), []Issue{fresh, old}); err != nil {
		t.Fatal(err)
	}
	if want := []string{Message([]Issue{old})}; !slices.Equal(snd.texts, want) {
		t.Errorf("sent %q, want %q", snd.texts, want)
	}
	if s := st.issues[old.Key]; !s.AlertedAt.Equal(now) {
		t.Errorf("old: %+v", s)
	}
	if s := st.issues[fresh.Key]; !s.AlertedAt.IsZero() || !s.FirstSeen.Equal(now) {
		t.Errorf("fresh: %+v", s)
	}

	now = now.Add(time.Hour)
	if err := n.Notify(context.Background(), []Issue{fresh, old}); err != nil {
		t.Fatal(err)
	}
	if len(snd.texts) != 1 {
		t.Errorf("resent: %q", snd.texts)
	}
}

func TestNotifyMarksTruncated(t *testing.T) {
	issues := []Issue{issue("tt1:1:1", "tt1"), issue("tt1:1:2", "tt1"), issue("tt1:1:3", "tt1"), issue("tt1:1:4", "tt1")}
	st := &fakeStore{issues: seen(25*time.Hour, issues...)}
	snd := &fakeSender{}
	now := notifyNow
	var log bytes.Buffer

	if err := newNotifier(st, snd, &now, &log).Notify(context.Background(), issues); err != nil {
		t.Fatal(err)
	}
	if len(snd.texts) != 1 || !strings.Contains(snd.texts[0], "1 more") {
		t.Fatalf("sent %q", snd.texts)
	}
	for _, i := range issues {
		if s := st.issues[i.Key]; !s.AlertedAt.Equal(now) {
			t.Errorf("%s: %+v", i.Key, s)
		}
	}
}

func TestNotifyIgnored(t *testing.T) {
	ign, other := issue("tt1:1:1", "tt1"), issue("tt2:1:1", "tt2")
	st := &fakeStore{ignored: map[string]time.Time{"tt1": notifyNow.Add(-time.Hour)}, issues: seen(25*time.Hour, ign)}
	snd := &fakeSender{}
	now := notifyNow
	var log bytes.Buffer

	if err := newNotifier(st, snd, &now, &log).Notify(context.Background(), []Issue{ign, other}); err != nil {
		t.Fatal(err)
	}
	if len(snd.texts) != 0 {
		t.Errorf("sent %q", snd.texts)
	}
	if r := st.replaced; len(r) != 1 || len(r[0]) != 1 || r[0][0].Key != other.Key {
		t.Errorf("replaced %+v", r)
	}
}

func TestNotifySendFailureRetries(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	iss := issue("tt1:1:1", "tt1")
	st := &fakeStore{issues: seen(25*time.Hour, iss)}
	now := notifyNow
	var log bytes.Buffer
	n := newNotifier(st, &Telegram{Token: "123:SECRET", ChatID: "42", BaseURL: srv.URL}, &now, &log)

	if err := n.Notify(context.Background(), []Issue{iss}); err != nil {
		t.Fatal(err)
	}
	if s := st.issues[iss.Key]; !s.AlertedAt.IsZero() {
		t.Errorf("alerted after failure: %+v", s)
	}
	if l := log.String(); !strings.Contains(l, "telegram send failed") || strings.Contains(l, "SECRET") {
		t.Errorf("log: %s", l)
	}

	snd := &fakeSender{}
	n.Sender = snd
	now = now.Add(5 * time.Minute)
	if err := n.Notify(context.Background(), []Issue{iss}); err != nil {
		t.Fatal(err)
	}
	if len(snd.texts) != 1 {
		t.Errorf("sent %q", snd.texts)
	}
	if s := st.issues[iss.Key]; !s.AlertedAt.Equal(now) {
		t.Errorf("not alerted after retry: %+v", s)
	}
}

func TestNotifyWithoutSender(t *testing.T) {
	a, b, fresh := issue("tt1:1:1", "tt1"), issue("tt2:0:5", "tt2"), issue("tt3:1:1", "tt3")
	st := &fakeStore{issues: seen(25*time.Hour, a, b)}
	now := notifyNow
	var log bytes.Buffer

	if err := newNotifier(st, nil, &now, &log).Notify(context.Background(), []Issue{a, b, fresh}); err != nil {
		t.Fatal(err)
	}
	l := log.String()
	if n := strings.Count(l, `level=WARN msg="needs attention"`); n != 2 {
		t.Errorf("%d warn lines: %s", n, l)
	}
	if !strings.Contains(l, "key="+a.Key) || !strings.Contains(l, "key="+b.Key) || strings.Contains(l, fresh.Key) {
		t.Errorf("log: %s", l)
	}
	for _, i := range []Issue{a, b} {
		if s := st.issues[i.Key]; !s.AlertedAt.Equal(now) {
			t.Errorf("%s: %+v", i.Key, s)
		}
	}
	if s := st.issues[fresh.Key]; !s.AlertedAt.IsZero() {
		t.Errorf("fresh: %+v", s)
	}
}

func TestNotifyStoreError(t *testing.T) {
	boom := errors.New("boom")
	st := &fakeStore{issuesErr: boom}
	snd := &fakeSender{}
	now := notifyNow
	var log bytes.Buffer

	if err := newNotifier(st, snd, &now, &log).Notify(context.Background(), []Issue{issue("tt1:1:1", "tt1")}); !errors.Is(err, boom) {
		t.Errorf("err = %v", err)
	}
	if len(st.replaced) != 0 || len(snd.texts) != 0 {
		t.Errorf("replaced %v, sent %q", st.replaced, snd.texts)
	}
}

func TestNotifyFailure(t *testing.T) {
	old := issue("tt1:1:1", "tt1")
	st := &fakeStore{issues: seen(25*time.Hour, old)}
	snd := &fakeSender{}
	now := notifyNow
	var log bytes.Buffer
	n := newNotifier(st, snd, &now, &log)
	failed := func(cause string) Issue {
		return Issue{Key: FailedKey, Group: FailedKey, Title: "Sync", Line: "Sync cycles are failing: " + cause}
	}

	if err := n.NotifyFailure(context.Background(), errors.New("stremio down")); err != nil {
		t.Fatal(err)
	}
	kept := Issue{Key: old.Key, Group: old.Group, Title: old.Group, Line: old.Line}
	if want := []string{Message([]Issue{kept})}; !slices.Equal(snd.texts, want) {
		t.Errorf("sent %q, want %q", snd.texts, want)
	}
	if s := st.issues[old.Key]; !s.FirstSeen.Equal(notifyNow.Add(-25 * time.Hour)) {
		t.Errorf("old: %+v", s)
	}
	if s := st.issues[FailedKey]; !s.FirstSeen.Equal(now) || s.Line != failed("stremio down").Line {
		t.Errorf("failure: %+v", s)
	}

	now = now.Add(25 * time.Hour)
	if err := n.NotifyFailure(context.Background(), errors.New("trakt down")); err != nil {
		t.Fatal(err)
	}
	if len(snd.texts) != 2 || !strings.Contains(snd.texts[1], "• "+failed("trakt down").Line+"\n") || strings.Contains(snd.texts[1], "ignore add "+FailedKey) {
		t.Errorf("sent %q", snd.texts)
	}
	if s := st.issues[FailedKey]; !s.FirstSeen.Equal(notifyNow) {
		t.Errorf("failure first seen = %v, want %v", s.FirstSeen, notifyNow)
	}

	if err := n.Notify(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.issues[FailedKey]; ok {
		t.Error("failure still open after a good cycle")
	}
}
