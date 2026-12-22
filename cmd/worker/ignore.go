package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/alert"
	"github.com/blazemv/trakt-stremio-sync/internal/store"
)

func ignoreArgsOK(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "add", "remove":
		return len(args) > 1
	case "list":
		return len(args) == 1
	}
	return false
}

func ignore(ctx context.Context, st *store.Store, sub string, keys []string, out io.Writer) error {
	switch sub {
	case "add":
		for _, k := range keys {
			if alert.Unignorable(k) {
				return refusal(k)
			}
		}
		if err := st.Ignore(ctx, keys, time.Now()); err != nil {
			return err
		}
		fmt.Fprintf(out, "ignored: %s\n", strings.Join(keys, " "))
	case "remove":
		n, err := st.Unignore(ctx, keys)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "removed %d of %d from the ignore list\n", n, len(keys))
	case "list":
		return ignoreList(ctx, st, out)
	}
	return nil
}

func refusal(key string) error {
	switch key {
	case alert.FailedKey:
		return errors.New("sync-failed can't be ignored: cycles are failing; fix the error in the alert or the log")
	case alert.KitsuGuardKey:
		return errors.New("kitsu-guard can't be ignored: held Trakt adds need action; raise KITSU_ADD_LIMIT or run `once --allow-adds`")
	}
	return errors.New("guard can't be ignored: held removals need action; review with `once --dry-run --allow-deletes`, then apply with `once --allow-deletes`")
}

func ignoreList(ctx context.Context, st *store.Store, out io.Writer) error {
	ignored, err := st.Ignored(ctx)
	if err != nil {
		return err
	}
	issues, err := st.Issues(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "ignored:")
	for _, k := range slices.Sorted(maps.Keys(ignored)) {
		fmt.Fprintf(out, "  %s  since %s\n", k, ignored[k].Format(time.DateOnly))
	}
	if len(ignored) == 0 {
		fmt.Fprintln(out, "  none")
	}
	fmt.Fprintln(out, "open issues (last sync):")
	shown := 0
	for _, k := range slices.Sorted(maps.Keys(issues)) {
		i := issues[k]
		_, byKey := ignored[i.Key]
		_, byGroup := ignored[i.Group]
		if byKey || byGroup {
			continue
		}
		fmt.Fprintf(out, "  %s  %s\n", k, i.Line)
		shown++
	}
	if shown == 0 {
		fmt.Fprintln(out, "  none")
	}
	return nil
}
