// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/iceberg"
	"github.com/aimd54/saravus/internal/live"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/prom"
	"github.com/aimd54/saravus/internal/server"
	"github.com/aimd54/saravus/internal/session"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/postgres"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/token"
	"github.com/aimd54/saravus/internal/view"
	"github.com/aimd54/saravus/web"
)

func newWebCmd() *cobra.Command {
	var addr, cfgPath string
	var metricsAddr *string
	var refresh, alive time.Duration
	cmd := &cobra.Command{
		Use:   "web",
		Short: "Serve the interface over the recorded journeys",
		Long: "Serve the interface and the journey API over the journeys recorded in Postgres.\n" +
			"It holds their hops in memory, and answers from there while Postgres cannot be reached.\n" +
			"Without a login section in its configuration it shows every team's names to whoever can\n" +
			"reach it, so it listens on loopback by default.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if refresh <= 0 {
				return errors.New("--refresh must be positive")
			}
			if alive <= 0 {
				return errors.New("--alive-every must be positive")
			}
			ctx := cmd.Context()
			rules, err := healthRules(cfgPath)
			if err != nil {
				return err
			}
			reader, within, err := liveReader(cfgPath, refresh)
			if err != nil {
				return err
			}
			log := slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), nil))
			login, err := webLogin(cfgPath, log)
			if err != nil {
				return err
			}
			url, err := config.DatabaseURL()
			if err != nil {
				return err
			}
			ui, err := web.FS()
			if err != nil {
				return err
			}
			m, unserve, err := serveMetrics(cmd, "web", *metricsAddr)
			if err != nil {
				return err
			}
			defer unserve()
			st, err := postgres.Open(ctx, url)
			if err != nil {
				return err
			}
			defer st.Close()
			src := storesrc.New(st, rules, refresh, time.Now)
			if reader != nil {
				src.Reading(reader, within)
			}
			o := server.Options{Ready: src.Ready, Alive: alive, Login: login, Stream: m.Streams()}
			if login == nil {
				o.Viewer = func(context.Context) view.Viewer { return view.Everything() }
			}
			ctx, stop := context.WithCancelCause(ctx)
			m.Watch(ctx, st)
			m.Graph(src.Kept)
			var kept sync.WaitGroup
			kept.Go(func() { stop(keepLevel(ctx, st, src, log)) })
			err = serve(ctx, ctx, cmd, "web", addr, server.New(m.Source(src), ui, log, o))
			stop(nil)
			kept.Wait()
			if cause := context.Cause(ctx); err == nil && !errors.Is(cause, context.Canceled) {
				err = cause
			}
			return err
		},
	}
	f := cmd.Flags()
	f.StringVar(&cfgPath, "config", "", "the configuration file, for its health, metrics, catalog, login and ownership sections")
	f.StringVar(&addr, "addr", "127.0.0.1:8080", "address to listen on")
	metricsAddr = metricsFlag(cmd)
	f.DurationVar(&refresh, "refresh", 15*time.Second, "how often open views are refreshed when no event arrives; above 5m, a quiet view says that its data is old")
	f.DurationVar(&alive, "alive-every", 10*time.Second, "how often a live stream says it is still there")
	return cmd
}

// keepLevel brings the database to this binary's schema, waiting for it to
// answer, then holds src level with it until ctx is done.
func keepLevel(ctx context.Context, st *postgres.Store, src *storesrc.Source, log *slog.Logger) error {
	wait := time.Second
	for {
		err := st.Migrate(ctx)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return nil
		}
		if !errors.Is(err, store.ErrUnavailable) {
			return fmt.Errorf("migrating the database: %w", err)
		}
		if wait == time.Second {
			log.Warn("the store cannot be reached yet", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		wait = min(2*wait, 10*time.Second)
	}
	src.Keep(ctx, log)
	return nil
}

// healthRules reads the health section of the file at path, or gives the
// defaults without one.
func healthRules(path string) (health.Rules, error) {
	if path == "" {
		return health.Defaults(), nil
	}
	c, err := config.Load(path)
	if err != nil {
		return health.Rules{}, err
	}
	zone, err := time.LoadLocation(c.Health.TimeZone)
	if err != nil {
		return health.Rules{}, err
	}
	return health.Rules{Zone: zone, Deviations: c.Health.Deviations, MinTolerance: c.Health.MinTolerance, FadeAfter: c.Health.FadeAfter,
		CheckpointLate: c.Metrics.Streams.LateAfter}, nil
}

// webLogin prepares the login the file at path describes; nil without one.
func webLogin(path string, log *slog.Logger) (*session.Manager, error) {
	if path == "" {
		return nil, nil
	}
	c, err := config.Load(path)
	if err != nil || c.Login == nil {
		return nil, err
	}
	teams, err := owner.Compile(c.Ownership)
	if err != nil {
		return nil, err
	}
	return session.New(*c.Login, teams.PersonTeams, log, time.Now)
}

// liveReader reads the metrics and catalog sections of the file at path,
// and gives a reader of what they name with the longest of their
// timeouts; nil when the file names neither. Beside a login it asks as
// each viewer, with their token exchanged for each section's audience.
func liveReader(path string, refresh time.Duration) (*live.Reader, time.Duration, error) {
	if path == "" {
		return nil, 0, nil
	}
	c, err := config.Load(path)
	if err != nil {
		return nil, 0, err
	}
	if c.Metrics.URL == "" && c.Catalog.URL == "" {
		return nil, 0, nil
	}
	tokens := func(file string) token.Source {
		if file == "" {
			return token.None
		}
		return token.File(file)
	}
	o := live.Options{Metrics: c.Metrics, CatalogExchange: c.Catalog.Exchange, AsViewer: c.Login != nil, Fresh: refresh, Now: time.Now}
	var within time.Duration
	if c.Metrics.URL != "" {
		if o.Prom, err = prom.New(c.Metrics.URL, prom.Options{Token: tokens(c.Metrics.TokenFile), Timeout: c.Metrics.Timeout}); err != nil {
			return nil, 0, err
		}
		within = c.Metrics.Timeout
	}
	if c.Catalog.URL != "" {
		o.Catalog, err = iceberg.New(c.Catalog.URL, c.Catalog.Warehouse, iceberg.Options{Token: tokens(c.Catalog.TokenFile), Timeout: c.Catalog.Timeout})
		if err != nil {
			return nil, 0, err
		}
		if o.Tables, err = config.CompileTables(c.Catalog.Tables); err != nil {
			return nil, 0, err
		}
		within = max(within, c.Catalog.Timeout)
	}
	return live.NewReader(o), within, nil
}
