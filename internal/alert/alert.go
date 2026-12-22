package alert

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	GuardKey      = "guard"
	KitsuGuardKey = "kitsu-guard"
	FailedKey     = "sync-failed"
)

func IsGuard(key string) bool { return key == GuardKey || key == KitsuGuardKey }

func Unignorable(key string) bool { return IsGuard(key) || key == FailedKey }

const (
	perGroup   = 3
	maxBullets = 20
	maxUnits   = 4096
)

type Issue struct{ Key, Group, Title, Line string }

type State struct {
	Key, Group, Line     string
	FirstSeen, AlertedAt time.Time
}

func Open(issues []Issue, ignored map[string]bool) []Issue {
	seen := map[string]bool{}
	var open []Issue
	for _, i := range issues {
		if seen[i.Key] || ignored[i.Key] || ignored[i.Group] {
			continue
		}
		seen[i.Key] = true
		open = append(open, i)
	}
	slices.SortFunc(open, func(a, b Issue) int {
		return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(a.Key, b.Key))
	})
	return open
}

func Merge(prev map[string]State, open []Issue, now time.Time) []State {
	var states []State
	for _, i := range open {
		s := State{Key: i.Key, Group: i.Group, Line: i.Line, FirstSeen: now}
		if p, ok := prev[i.Key]; ok {
			s.FirstSeen, s.AlertedAt = p.FirstSeen, p.AlertedAt
		}
		states = append(states, s)
	}
	return states
}

func Due(states []State, now time.Time, delay, interval time.Duration) []State {
	var due []State
	for _, s := range states {
		if isDue(s, now, delay, interval) {
			due = append(due, s)
		}
	}
	return due
}

func isDue(s State, now time.Time, delay, interval time.Duration) bool {
	switch {
	case !s.AlertedAt.IsZero():
		return now.Sub(s.AlertedAt) >= interval
	case IsGuard(s.Key):
		return true
	default:
		return now.Sub(s.FirstSeen) >= delay
	}
}

type entry struct {
	text   string
	issues int
}

func Message(due []Issue) string {
	var entries []entry
	shown := 0
	for start := 0; start < len(due) && shown < maxBullets; {
		end := start + 1
		for end < len(due) && due[end].Group == due[start].Group {
			end++
		}
		g := due[start:end]
		n := min(len(g), perGroup, maxBullets-shown)
		for _, i := range g[:n] {
			entries = append(entries, entry{bullet(i), 1})
		}
		shown += n
		if rest := len(g) - n; rest > 0 {
			entries = append(entries, entry{fmt.Sprintf("• %s: %d more (ignore all: worker ignore add %s)", g[0].Title, rest, g[0].Group), rest})
		}
		start = end
	}

	more := len(due)
	for _, e := range entries {
		more -= e.issues
	}
	msg := render(len(due), entries, more)
	for len(entries) > 0 && units(msg) > maxUnits {
		more += entries[len(entries)-1].issues
		entries = entries[:len(entries)-1]
		msg = render(len(due), entries, more)
	}
	return msg
}

func units(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func bullet(i Issue) string {
	if Unignorable(i.Key) {
		return "• " + i.Line
	}
	return "• " + i.Line + "\n  ignore: worker ignore add " + i.Key
}

func render(total int, entries []entry, more int) string {
	var b strings.Builder
	if total == 1 {
		b.WriteString("trakt-stremio-sync: 1 needs attention\n")
	} else {
		fmt.Fprintf(&b, "trakt-stremio-sync: %d need attention\n", total)
	}
	for _, e := range entries {
		b.WriteString("\n" + e.text)
	}
	if more > 0 {
		fmt.Fprintf(&b, "\n…and %d more. See: worker ignore list", more)
	}
	return b.String()
}
