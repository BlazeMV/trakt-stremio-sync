package alert

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

func keys(issues []Issue) []string {
	var k []string
	for _, i := range issues {
		k = append(k, i.Key)
	}
	return k
}

func bullets(msg string) int { return strings.Count(msg, "\n  ignore: worker ignore add ") }

func TestOpenDropsIgnoredAndDedupes(t *testing.T) {
	issues := []Issue{
		{Key: "tt1:1:1", Group: "tt1"},
		{Key: "tt1:1:2", Group: "tt1"},
		{Key: "tt2:0:3", Group: "tt2"},
		{Key: "tt2:0:3", Group: "tt2"},
		{Key: "guard", Group: "guard"},
	}
	if got := keys(Open(issues, map[string]bool{"tt1": true})); !slices.Equal(got, []string{"guard", "tt2:0:3"}) {
		t.Errorf("ignore group: %v", got)
	}
	if got := keys(Open(issues, map[string]bool{"tt2:0:3": true})); !slices.Equal(got, []string{"guard", "tt1:1:1", "tt1:1:2"}) {
		t.Errorf("ignore key: %v", got)
	}
}

func TestMergeKeepsTimes(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	t0, t1 := now.Add(-72*time.Hour), now.Add(-48*time.Hour)
	prev := map[string]State{
		"a":    {Key: "a", Group: "a", Line: "old", FirstSeen: t0, AlertedAt: t1},
		"gone": {Key: "gone", Group: "gone", Line: "gone", FirstSeen: t0, AlertedAt: t1},
	}
	got := Merge(prev, []Issue{{Key: "a", Group: "a", Line: "new"}, {Key: "b", Group: "b", Line: "b"}}, now)
	want := []State{
		{Key: "a", Group: "a", Line: "new", FirstSeen: t0, AlertedAt: t1},
		{Key: "b", Group: "b", Line: "b", FirstSeen: now},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

func TestDue(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	h := time.Hour
	for _, c := range []struct {
		name  string
		s     State
		delay time.Duration
		due   bool
	}{
		{"new under delay", State{Key: "a", FirstSeen: now.Add(-23 * h)}, 24 * h, false},
		{"new at delay", State{Key: "a", FirstSeen: now.Add(-24 * h)}, 24 * h, true},
		{"alerted under interval", State{Key: "a", FirstSeen: now.Add(-72 * h), AlertedAt: now.Add(-23 * h)}, 24 * h, false},
		{"alerted at interval", State{Key: "a", FirstSeen: now.Add(-72 * h), AlertedAt: now.Add(-24 * h)}, 24 * h, true},
		{"guard skips delay", State{Key: GuardKey, Group: GuardKey, FirstSeen: now}, 24 * h, true},
		{"zero delay", State{Key: "a", FirstSeen: now}, 0, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := Due([]State{c.s}, now, c.delay, 24*h); (len(got) == 1) != c.due {
				t.Errorf("due = %v, want %v", got, c.due)
			}
		})
	}
}

func TestMessage(t *testing.T) {
	one := Issue{Key: "tt9000007:0:7", Group: "tt9000007", Title: "Example Anime Six", Line: "Example Anime Six S0E7: watched in Stremio, no matching Trakt episode"}
	want := "trakt-stremio-sync: 1 needs attention\n\n• Example Anime Six S0E7: watched in Stremio, no matching Trakt episode\n  ignore: worker ignore add tt9000007:0:7"
	if got := Message([]Issue{one}); got != want {
		t.Errorf("one:\n%q\nwant\n%q", got, want)
	}

	guard := Issue{Key: GuardKey, Group: GuardKey, Title: "Delete guard", Line: "Delete guard held 31 removals. Review with: worker once --dry-run --allow-deletes, then apply with: worker once --allow-deletes"}
	if got, want := Message([]Issue{guard}), "trakt-stremio-sync: 1 needs attention\n\n• "+guard.Line; got != want {
		t.Errorf("guard:\n%q\nwant\n%q", got, want)
	}

	var grouped []Issue
	for n := 1; n <= 5; n++ {
		grouped = append(grouped, Issue{Key: fmt.Sprintf("tt9000004:1:%d", n), Group: "tt9000004", Title: "Example Show Seven", Line: fmt.Sprintf("Example Show Seven S1E%d: watched on Trakt, not in Stremio", n)})
	}
	got := Message(grouped)
	if !strings.HasPrefix(got, "trakt-stremio-sync: 5 need attention\n\n") || bullets(got) != 3 ||
		!strings.Contains(got, "add tt9000004:1:3\n") || strings.Contains(got, "tt9000004:1:4") ||
		!strings.HasSuffix(got, "\n• Example Show Seven: 2 more (ignore all: worker ignore add tt9000004)") {
		t.Errorf("group overflow:\n%s", got)
	}

	var many []Issue
	for n := range 30 {
		id := fmt.Sprintf("tt%07d", n)
		many = append(many, Issue{Key: id, Group: id, Title: id, Line: id + ": watched in Stremio, can't sync this id"})
	}
	got = Message(many)
	if !strings.HasPrefix(got, "trakt-stremio-sync: 30 need attention\n\n") || bullets(got) != 20 ||
		!strings.HasSuffix(got, "\n…and 10 more. See: worker ignore list") {
		t.Errorf("bullet cap:\n%s", got)
	}
}

func TestMessageLimit(t *testing.T) {
	line := strings.Repeat("進😀", 150)
	var issues []Issue
	for n := range 300 {
		id := fmt.Sprintf("tt%07d", n)
		issues = append(issues, Issue{Key: id + ":1:1", Group: id, Title: line, Line: line})
	}
	msg := Message(issues)
	if n := len(utf16.Encode([]rune(msg))); n > 4096 {
		t.Errorf("%d utf-16 units", n)
	}
	if !utf8.ValidString(msg) {
		t.Error("invalid utf-8")
	}
	b := bullets(msg)
	if b == 0 || !strings.HasSuffix(msg, fmt.Sprintf("\n…and %d more. See: worker ignore list", 300-b)) {
		t.Errorf("%d bullets, tail %q", b, msg[max(0, len(msg)-60):])
	}
}

func TestKitsuGuard(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := State{Key: KitsuGuardKey, Group: KitsuGuardKey, FirstSeen: now}
	if got := Due([]State{s}, now, 24*time.Hour, 24*time.Hour); !slices.Equal(got, []State{s}) {
		t.Errorf("due = %+v", got)
	}
	msg := Message([]Issue{{Key: KitsuGuardKey, Group: KitsuGuardKey, Title: "Kitsu add guard", Line: "x"}})
	if want := "trakt-stremio-sync: 1 needs attention\n\n• x"; msg != want {
		t.Errorf("message:\n%q\nwant\n%q", msg, want)
	}
	for key, want := range map[string]bool{"guard": true, "kitsu-guard": true, "kitsu:1": false, "sync-failed": false} {
		if got := IsGuard(key); got != want {
			t.Errorf("IsGuard(%q) = %v", key, got)
		}
	}
	for key, want := range map[string]bool{"guard": true, "kitsu-guard": true, "sync-failed": true, "kitsu-pass": false} {
		if got := Unignorable(key); got != want {
			t.Errorf("Unignorable(%q) = %v", key, got)
		}
	}
}
