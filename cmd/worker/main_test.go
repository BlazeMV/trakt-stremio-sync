package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/alert"
	"github.com/blazemv/trakt-stremio-sync/internal/config"
	"github.com/blazemv/trakt-stremio-sync/internal/kitsu"
	"github.com/blazemv/trakt-stremio-sync/internal/store"
	"github.com/blazemv/trakt-stremio-sync/internal/syncer"
)

func runWith(t *testing.T, vars map[string]string, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code := run(context.Background(), args, func(k string) string { return vars[k] }, strings.NewReader(""), &out)
	return code, out.String()
}

func TestHealthcheckStale(t *testing.T) {
	hb := filepath.Join(t.TempDir(), "heartbeat")
	vars := map[string]string{"HEARTBEAT_FILE": hb}

	if code, _ := runWith(t, vars, "healthcheck"); code == 0 {
		t.Error("missing heartbeat passed")
	}
	if err := os.WriteFile(hb, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := runWith(t, vars, "healthcheck"); code != 0 {
		t.Errorf("fresh heartbeat failed: %s", out)
	}
	old := time.Now().Add(-16 * time.Minute)
	if err := os.Chtimes(hb, old, old); err != nil {
		t.Fatal(err)
	}
	if code, _ := runWith(t, vars, "healthcheck"); code == 0 {
		t.Error("stale heartbeat passed")
	}
	vars["SYNC_INTERVAL"] = "10m"
	if code, _ := runWith(t, vars, "healthcheck"); code != 0 {
		t.Error("heartbeat within 3 intervals failed")
	}
}

func TestUnknownCommand(t *testing.T) {
	if code, out := runWith(t, nil, "frobnicate"); code != 2 || !bytes.Contains([]byte(out), []byte("usage")) {
		t.Errorf("code=%d out=%q", code, out)
	}
}

func TestPingKeepsURLOutOfLogs(t *testing.T) {
	var logs bytes.Buffer
	ping(context.Background(), slog.New(slog.NewTextHandler(&logs, nil)), "https://hc.example.test/ping/abc-123\n", false, "")
	if !strings.Contains(logs.String(), "healthcheck ping failed") || strings.Contains(logs.String(), "abc-123") {
		t.Errorf("log = %s", logs.String())
	}
}

func holdSyncLock(t *testing.T) map[string]string {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	st, err := store.Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	unlock, err := st.TryLock(context.Background(), syncLock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
	return map[string]string{"DATABASE_URL": url, "STREMIO_AUTH_KEY": "k", "TRAKT_CLIENT_ID": "i",
		"HEARTBEAT_FILE": filepath.Join(t.TempDir(), "heartbeat")}
}

func TestCommandsRefuseWhileSyncRuns(t *testing.T) {
	vars := holdSyncLock(t)
	for _, cmd := range []string{"once", "reset-state"} {
		if code, out := runWith(t, vars, cmd); code != 1 || !strings.Contains(out, "another sync is running") {
			t.Errorf("%s: code=%d out=%s", cmd, code, out)
		}
	}
}

func TestLoopSkipsWhileSyncRuns(t *testing.T) {
	vars := holdSyncLock(t)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	code := run(ctx, []string{"run"}, func(k string) string { return vars[k] }, strings.NewReader(""), &out)
	if code != 0 || !strings.Contains(out.String(), "another sync is running") || strings.Contains(out.String(), "cycle failed") {
		t.Errorf("code=%d out=%s", code, out.String())
	}
	if _, err := os.Stat(vars["HEARTBEAT_FILE"]); !os.IsNotExist(err) {
		t.Errorf("heartbeat touched on a skipped cycle: %v", err)
	}
}

type stubNotifier struct {
	calls    [][]alert.Issue
	failures []error
	err      error
}

func (s *stubNotifier) Notify(_ context.Context, issues []alert.Issue) error {
	s.calls = append(s.calls, issues)
	return s.err
}

func (s *stubNotifier) NotifyFailure(_ context.Context, cause error) error {
	s.failures = append(s.failures, cause)
	return s.err
}

func TestSyncCycleNotify(t *testing.T) {
	issues := []alert.Issue{{Key: "tt1:1:2", Group: "tt1", Title: "Show", Line: "Show S1E2: watched in Stremio, not on Trakt"}}
	errCycle := errors.New("stremio down")
	for name, tc := range map[string]struct {
		opts        syncer.Opts
		cycleErr    error
		notifyErr   error
		cancelled   bool
		wantNotify  bool
		wantFailure bool
		wantErr     error
		wantLogLine string
	}{
		"ok":             {wantNotify: true},
		"dryRun":         {opts: syncer.Opts{DryRun: true}},
		"dryRunError":    {opts: syncer.Opts{DryRun: true}, cycleErr: errCycle, wantErr: errCycle},
		"cycleError":     {cycleErr: errCycle, wantErr: errCycle, wantFailure: true},
		"cancelled":      {cycleErr: context.Canceled, cancelled: true, wantErr: context.Canceled},
		"notifyError":    {notifyErr: errors.New("db gone"), wantNotify: true, wantLogLine: "alerts failed"},
		"failAlertError": {cycleErr: errCycle, notifyErr: errors.New("db gone"), wantErr: errCycle, wantFailure: true, wantLogLine: "alerts failed"},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			n := &stubNotifier{err: tc.notifyErr}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancelled {
				cancel()
			}
			var gotOpts syncer.Opts
			cycle := func(_ context.Context, o syncer.Opts) (syncer.Report, error) {
				gotOpts = o
				return syncer.Report{Ticked: 1, Issues: issues}, tc.cycleErr
			}
			rep, err := syncCycle(ctx, cycle, n, slog.New(slog.NewTextHandler(&logs, nil)), tc.opts)
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) {
				t.Errorf("err = %v, want %v", err, tc.wantErr)
			}
			if gotOpts != tc.opts || rep.Ticked != 1 {
				t.Errorf("opts = %+v, rep = %+v", gotOpts, rep)
			}
			switch {
			case tc.wantNotify && (len(n.calls) != 1 || !slices.Equal(n.calls[0], issues)):
				t.Errorf("notify calls = %v, want one with %v", n.calls, issues)
			case !tc.wantNotify && len(n.calls) != 0:
				t.Errorf("notified: %v", n.calls)
			}
			if got := len(n.failures) == 1 && errors.Is(n.failures[0], errCycle); got != tc.wantFailure || len(n.failures) > 1 {
				t.Errorf("failure alerts = %v, want one: %v", n.failures, tc.wantFailure)
			}
			if tc.wantLogLine != "" && !strings.Contains(logs.String(), tc.wantLogLine) {
				t.Errorf("log = %q, want %q", logs.String(), tc.wantLogLine)
			}
		})
	}
}

func TestNewRunnerKitsu(t *testing.T) {
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	if r := newRunner(config.Config{}, nil, log); r.Kitsu != nil {
		t.Errorf("Kitsu = %+v with KitsuSync off", r.Kitsu)
	}
	r := newRunner(config.Config{KitsuSync: true, KitsuAddonURL: "https://addon.example.test/x", KitsuAddLimit: 50}, nil, log)
	if r.Kitsu == nil || r.Kitsu.AddLimit != 50 {
		t.Fatalf("Kitsu = %+v", r.Kitsu)
	}
	c, ok := r.Kitsu.Addon.(*kitsu.Client)
	if !ok || c.BaseURL != "https://addon.example.test/x" || c.HTTP == nil || c.HTTP.Timeout != kitsu.Timeout {
		t.Errorf("Addon = %+v", r.Kitsu.Addon)
	}
}

func TestOnceAllowAdds(t *testing.T) {
	if code, out := runWith(t, nil, "once", "--allow-adds"); code != 1 || !strings.Contains(out, "missing env") {
		t.Errorf("--allow-adds: code=%d out=%q", code, out)
	}
	if code, out := runWith(t, nil, "once", "--allow-everything"); code != 2 || !strings.Contains(out, "usage") {
		t.Errorf("--allow-everything: code=%d out=%q", code, out)
	}
	if !strings.Contains(usage, "once [--dry-run] [--allow-deletes] [--allow-adds]") {
		t.Errorf("usage = %q", usage)
	}
}

func TestUsageMatchesDocs(t *testing.T) {
	doc, err := os.ReadFile("../../docs/configuration.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), "```\n"+usage+"```\n") {
		t.Error("docs/configuration.md Commands block differs from usage")
	}
}

func TestLogReport(t *testing.T) {
	var logs bytes.Buffer
	logReport(slog.New(slog.NewTextHandler(&logs, nil)), syncer.Report{Ticked: 2, Unticked: 1, Added: 3}, false)
	if want := `msg="cycle done" marked=2 unmarked=1 added=3 `; !strings.Contains(logs.String(), want) {
		t.Errorf("log = %s, want %s", logs.String(), want)
	}
}

func TestLogReportKitsu(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	logReport(log, syncer.Report{Kitsu: syncer.KitsuReport{Entries: 3, Marked: 5, Added: 2, Unmatched: 1}}, false)
	if want := `msg="kitsu done" entries=3 marked=5 added=2 unmatched=1 held=false failed=false`; !strings.Contains(logs.String(), want) {
		t.Errorf("log = %s, want %s", logs.String(), want)
	}
	logs.Reset()
	logReport(log, syncer.Report{}, false)
	if strings.Contains(logs.String(), "kitsu done") {
		t.Errorf("log = %s", logs.String())
	}
}

func TestIgnoreCommands(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	vars := map[string]string{"DATABASE_URL": url}
	if code, out := runWith(t, vars, "migrate"); code != 0 {
		t.Fatalf("migrate: %s", out)
	}
	key := fmt.Sprintf("tt-test-%d", time.Now().UnixNano())
	t.Cleanup(func() { runWith(t, vars, "ignore", "remove", key) })

	st, err := store.Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	now := time.Now()
	if err := st.ReplaceIssues(context.Background(), []alert.State{
		{Key: key + ":1:2", Group: key, Line: "hidden by group", FirstSeen: now},
		{Key: "kitsu:1", Group: "kitsu:1", Line: "Some anime: can't sync this id", FirstSeen: now},
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.ReplaceIssues(context.Background(), nil) })

	if code, out := runWith(t, vars, "ignore", "add", "guard"); code != 1 || !strings.Contains(out, "can't be ignored") {
		t.Errorf("add guard: code=%d out=%s", code, out)
	}
	if code, out := runWith(t, vars, "ignore", "add", "sync-failed"); code != 1 || !strings.Contains(out, "can't be ignored") {
		t.Errorf("ignore add sync-failed: code=%d out=%q", code, out)
	}
	if code, out := runWith(t, vars, "ignore", "add", "kitsu-guard"); code != 1 || !strings.Contains(out, "can't be ignored") || !strings.Contains(out, "--allow-adds") {
		t.Errorf("add kitsu-guard: code=%d out=%s", code, out)
	}
	if code, out := runWith(t, vars, "ignore", "add", key); code != 0 {
		t.Errorf("add: code=%d out=%s", code, out)
	}
	code, out := runWith(t, vars, "ignore", "list")
	if code != 0 || !strings.Contains(out, "  "+key+"  since "+now.Format(time.DateOnly)) || strings.Contains(out, "hidden by group") ||
		!strings.Contains(out, "  kitsu:1  Some anime: can't sync this id") || strings.Contains(out, "  guard") {
		t.Errorf("list after add: code=%d out=%s", code, out)
	}
	if code, out := runWith(t, vars, "ignore", "remove", key); code != 0 {
		t.Errorf("remove: code=%d out=%s", code, out)
	}
	if code, out := runWith(t, vars, "ignore", "list"); code != 0 || strings.Contains(out, "  "+key+"  since") || !strings.Contains(out, "hidden by group") {
		t.Errorf("list after remove: code=%d out=%s", code, out)
	}
	for _, args := range [][]string{{"ignore"}, {"ignore", "frob"}, {"ignore", "add"}, {"ignore", "list", "x"}} {
		if code, out := runWith(t, vars, args...); code != 2 || !strings.Contains(out, "usage") {
			t.Errorf("%v: code=%d out=%s", args, code, out)
		}
	}
}
