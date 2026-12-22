package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	neturl "net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/blazemv/trakt-stremio-sync/internal/alert"
	"github.com/blazemv/trakt-stremio-sync/internal/cinemeta"
	"github.com/blazemv/trakt-stremio-sync/internal/config"
	"github.com/blazemv/trakt-stremio-sync/internal/kitsu"
	"github.com/blazemv/trakt-stremio-sync/internal/store"
	"github.com/blazemv/trakt-stremio-sync/internal/stremio"
	"github.com/blazemv/trakt-stremio-sync/internal/syncer"
	"github.com/blazemv/trakt-stremio-sync/internal/trakt"
)

const usage = `usage: worker <command>
  migrate                                             apply database migrations
  auth                                                link Trakt in the browser (paste back the URL it lands on)
  run                                                 sync every SYNC_INTERVAL
  once [--dry-run] [--allow-deletes] [--allow-adds]   one sync cycle
  healthcheck                                         fail if the last good cycle is too old
  reset-state                                         forget agreed state; next cycle unions, no deletes
  ignore add <key>...                                 stop alerting about a key or a whole show/item id
  ignore remove <key>...                              alert about it again
  ignore list                                         ignored keys, then open issues from the last sync
`

var (
	dbVars   = []string{"DATABASE_URL"}
	authVars = []string{"DATABASE_URL", "TRAKT_CLIENT_ID"}
	syncVars = []string{"DATABASE_URL", "STREMIO_AUTH_KEY", "TRAKT_CLIENT_ID"}
)

const syncLock = 0x7473735f73796e63

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdin, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, getenv func(string) string, in io.Reader, out io.Writer) int {
	log := slog.New(slog.NewTextHandler(out, nil))
	if len(args) == 0 {
		fmt.Fprint(out, usage)
		return 2
	}
	var err error
	switch args[0] {
	case "healthcheck":
		err = healthcheck(getenv)
	case "migrate":
		err = withStore(ctx, getenv, dbVars, func(st *store.Store, _ config.Config) error { return st.Migrate(ctx) })
	case "reset-state":
		err = withStore(ctx, getenv, dbVars, func(st *store.Store, _ config.Config) error {
			return locked(ctx, st, func() error { return st.Reset(ctx) })
		})
	case "ignore":
		if !ignoreArgsOK(args[1:]) {
			fmt.Fprint(out, usage)
			return 2
		}
		err = withStore(ctx, getenv, dbVars, func(st *store.Store, _ config.Config) error {
			return ignore(ctx, st, args[1], args[2:], out)
		})
	case "auth":
		err = withStore(ctx, getenv, authVars, func(st *store.Store, cfg config.Config) error {
			if err := newTrakt(cfg, st).Authorize(ctx, in, out); err != nil {
				return err
			}
			fmt.Fprintln(out, "Trakt linked.")
			return nil
		})
	case "once":
		fs := flag.NewFlagSet("once", flag.ContinueOnError)
		fs.SetOutput(out)
		dry := fs.Bool("dry-run", false, "compute and log actions, write nothing")
		allow := fs.Bool("allow-deletes", false, "apply removals over DELETE_LIMIT")
		allowAdds := fs.Bool("allow-adds", false, "apply Kitsu Trakt adds over KITSU_ADD_LIMIT")
		if fs.Parse(args[1:]) != nil {
			fmt.Fprint(out, usage)
			return 2
		}
		err = withStore(ctx, getenv, syncVars, func(st *store.Store, cfg config.Config) error {
			return locked(ctx, st, func() error {
				rep, err := syncCycle(ctx, newRunner(cfg, st, log).Cycle, newNotifier(cfg, st, log), log, syncer.Opts{DryRun: *dry, AllowDeletes: *allow, AllowAdds: *allowAdds})
				logReport(log, rep, true)
				return err
			})
		})
	case "run":
		err = withStore(ctx, getenv, syncVars, func(st *store.Store, cfg config.Config) error {
			r, n := newRunner(cfg, st, log), newNotifier(cfg, st, log)
			return loop(ctx, cfg, log, func(opts syncer.Opts) (rep syncer.Report, err error) {
				err = locked(ctx, st, func() error {
					rep, err = syncCycle(ctx, r.Cycle, n, log, opts)
					return err
				})
				return rep, err
			})
		})
	default:
		fmt.Fprint(out, usage)
		return 2
	}
	if err != nil {
		log.Error(args[0]+" failed", "err", err)
		return 1
	}
	return 0
}

func withStore(ctx context.Context, getenv func(string) string, required []string, fn func(*store.Store, config.Config) error) error {
	cfg, err := config.Load(getenv, required...)
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	return fn(st, cfg)
}

func healthcheck(getenv func(string) string) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	fi, err := os.Stat(cfg.HeartbeatFile)
	if err != nil {
		return fmt.Errorf("no successful cycle yet: %w", err)
	}
	limit := max(15*time.Minute, 3*cfg.SyncInterval)
	if age := time.Since(fi.ModTime()); age > limit {
		return fmt.Errorf("last successful cycle %s ago (limit %s)", age.Round(time.Second), limit)
	}
	return nil
}

var httpClient = &http.Client{Timeout: time.Minute}

func newTrakt(cfg config.Config, st *store.Store) *trakt.Client {
	return &trakt.Client{ClientID: cfg.TraktClientID, ClientSecret: cfg.TraktClientSecret, RedirectURI: cfg.TraktRedirectURI, HTTP: httpClient, Tokens: st}
}

func newRunner(cfg config.Config, st *store.Store, log *slog.Logger) *syncer.Runner {
	r := &syncer.Runner{
		Stremio:     &stremio.Client{AuthKey: cfg.StremioAuthKey, HTTP: httpClient},
		Trakt:       newTrakt(cfg, st),
		Cinemeta:    &cinemeta.Client{HTTP: httpClient},
		Store:       st,
		DeleteLimit: cfg.DeleteLimit,
		Log:         log,
	}
	if cfg.KitsuSync {
		r.Kitsu = &syncer.Kitsu{
			Addon:    &kitsu.Client{BaseURL: cfg.KitsuAddonURL, HTTP: &http.Client{Timeout: kitsu.Timeout}},
			AddLimit: cfg.KitsuAddLimit,
		}
	}
	return r
}

func newNotifier(cfg config.Config, st *store.Store, log *slog.Logger) *alert.Notifier {
	n := &alert.Notifier{Store: st, Delay: cfg.AlertDelay, Interval: cfg.AlertInterval, Log: log}
	if cfg.TelegramBotToken != "" {
		n.Sender = &alert.Telegram{Token: cfg.TelegramBotToken, ChatID: cfg.TelegramChatID, HTTP: httpClient}
	}
	return n
}

type notifier interface {
	Notify(ctx context.Context, issues []alert.Issue) error
	NotifyFailure(ctx context.Context, cause error) error
}

func syncCycle(ctx context.Context, cycle func(context.Context, syncer.Opts) (syncer.Report, error),
	n notifier, log *slog.Logger, opts syncer.Opts) (syncer.Report, error) {
	rep, err := cycle(ctx, opts)
	if opts.DryRun || ctx.Err() != nil {
		return rep, err
	}
	var nerr error
	if err != nil {
		nerr = n.NotifyFailure(ctx, err)
	} else {
		nerr = n.Notify(ctx, rep.Issues)
	}
	if nerr != nil {
		log.Error("alerts failed", "err", nerr)
	}
	return rep, err
}

func locked(ctx context.Context, st *store.Store, fn func() error) error {
	unlock, err := st.TryLock(ctx, syncLock)
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}

func loop(ctx context.Context, cfg config.Config, log *slog.Logger, cycle func(syncer.Opts) (syncer.Report, error)) error {
	t := time.NewTicker(cfg.SyncInterval)
	defer t.Stop()
	for {
		rep, err := cycle(syncer.Opts{})
		if ctx.Err() != nil {
			return nil
		}
		switch {
		case errors.Is(err, store.ErrLocked):
			log.Warn("another sync is running, skipping this cycle")
		case err != nil:
			logReport(log, rep, false)
			log.Error("cycle failed", "err", err)
			ping(ctx, log, cfg.HealthcheckURL, true, err.Error())
		case rep.Guarded:
			logReport(log, rep, false)
			touch(log, cfg.HeartbeatFile)
			ping(ctx, log, cfg.HealthcheckURL, true, "delete guard held removals; review with `once --dry-run --allow-deletes`, then apply with `once --allow-deletes`")
		default:
			logReport(log, rep, false)
			touch(log, cfg.HeartbeatFile)
			ping(ctx, log, cfg.HealthcheckURL, false, "")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func logReport(log *slog.Logger, rep syncer.Report, titles bool) {
	log.Info("cycle done", "marked", rep.Ticked, "unmarked", rep.Unticked, "added", rep.Added, "removed", rep.Removed,
		"created", rep.Created, "kept_alive", rep.KeptAlive, "unmatched", rep.Unmatched, "skipped", rep.Skipped, "guarded", rep.Guarded)
	if rep.Kitsu != (syncer.KitsuReport{}) {
		k := rep.Kitsu
		log.Info("kitsu done", "entries", k.Entries, "marked", k.Marked, "added", k.Added, "unmatched", k.Unmatched, "held", k.Held, "failed", k.Failed)
	}
	if titles && len(rep.UnmatchedTitles) > 0 {
		log.Info("unmatched titles", "titles", strings.Join(rep.UnmatchedTitles, "; "))
	}
}

func touch(log *slog.Logger, path string) {
	if err := os.WriteFile(path, []byte(time.Now().UTC().Format(time.RFC3339)), 0o644); err != nil {
		log.Error("heartbeat write failed", "err", err)
	}
}

func ping(ctx context.Context, log *slog.Logger, url string, fail bool, body string) {
	if url == "" {
		return
	}
	if fail {
		url += "/fail"
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		log.Warn("healthcheck ping failed", "err", withoutURL(err))
		return
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Warn("healthcheck ping failed", "err", withoutURL(err))
		return
	}
	resp.Body.Close()
}

func withoutURL(err error) error {
	if ue, ok := err.(*neturl.Error); ok {
		return ue.Err
	}
	return err
}
