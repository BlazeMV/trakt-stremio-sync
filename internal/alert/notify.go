package alert

import (
	"cmp"
	"context"
	"log/slog"
	"time"
)

type Store interface {
	Ignored(ctx context.Context) (map[string]time.Time, error)
	Issues(ctx context.Context) (map[string]State, error)
	ReplaceIssues(ctx context.Context, states []State) error
}

type Sender interface {
	Send(ctx context.Context, text string) error
}

type Notifier struct {
	Store           Store
	Sender          Sender
	Delay, Interval time.Duration
	Now             func() time.Time
	Log             *slog.Logger
}

func (n *Notifier) NotifyFailure(ctx context.Context, cause error) error {
	prev, err := n.Store.Issues(ctx)
	if err != nil {
		return err
	}
	issues := []Issue{{Key: FailedKey, Group: FailedKey, Title: "Sync", Line: "Sync cycles are failing: " + cause.Error()}}
	for _, s := range prev {
		if s.Key != FailedKey {
			issues = append(issues, Issue{Key: s.Key, Group: s.Group, Title: s.Group, Line: s.Line})
		}
	}
	return n.Notify(ctx, issues)
}

func (n *Notifier) Notify(ctx context.Context, issues []Issue) error {
	nowFn := time.Now
	if n.Now != nil {
		nowFn = n.Now
	}
	now := nowFn().UTC().Truncate(time.Millisecond)
	log := cmp.Or(n.Log, slog.Default())

	ign, err := n.Store.Ignored(ctx)
	if err != nil {
		return err
	}
	ignored := make(map[string]bool, len(ign))
	for k := range ign {
		ignored[k] = true
	}
	open := Open(issues, ignored)
	prev, err := n.Store.Issues(ctx)
	if err != nil {
		return err
	}
	states := Merge(prev, open, now)

	dueKeys := map[string]bool{}
	for _, s := range Due(states, now, n.Delay, n.Interval) {
		dueKeys[s.Key] = true
	}
	var due []Issue
	for _, i := range open {
		if dueKeys[i.Key] {
			due = append(due, i)
		}
	}
	if len(due) > 0 && n.deliver(ctx, log, due) {
		for i := range states {
			if dueKeys[states[i].Key] {
				states[i].AlertedAt = now
			}
		}
	}
	return n.Store.ReplaceIssues(ctx, states)
}

func (n *Notifier) deliver(ctx context.Context, log *slog.Logger, due []Issue) bool {
	if n.Sender == nil {
		for _, i := range due {
			log.Warn("needs attention", "key", i.Key, "issue", i.Line)
		}
		return true
	}
	if err := n.Sender.Send(ctx, Message(due)); err != nil {
		log.Warn("telegram send failed, retrying next cycle", "err", err)
		return false
	}
	return true
}
