// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"context"
	"errors"
	"log/slog"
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
			links, err := hopLinks(cfgPath)
			if err != nil {
				return err
			}
			kinds, err := datasetKinds(cfgPath)
			if err != nil {
				return err
			}
			source, err := sourceURL(cfgPath)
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
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			src := storesrc.New(st, rules, refresh, time.Now).Linking(links).WithKinds(kinds)
			if reader != nil {
				src.Reading(reader, within)
			}
			o := server.Options{Ready: src.Ready, Alive: alive, Login: login, Source: source, Stream: m.Streams()}
			if login == nil {
				o.Viewer = func(context.Context) view.Viewer { return view.Everything() }
			}
			m.Watch(ctx, st)
			m.Graph(src.Kept)
			return serveBeside(ctx, func(ctx context.Context) error {
				if err := bringUp(ctx, st, log); err != nil {
					return err
				}
				src.Keep(ctx, log)
				return nil
			}, func(ctx context.Context) error {
				return serve(ctx, ctx, cmd, "web", addr, server.New(m.Source(src), ui, log, o))
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&cfgPath, "config", "", "the configuration file, for its health, metrics, catalog, links, login and ownership sections, its sourceURL and the kinds of its datasets section")
	f.StringVar(&addr, "addr", "127.0.0.1:8080", "address to listen on")
	metricsAddr = metricsFlag(cmd)
	f.DurationVar(&refresh, "refresh", 15*time.Second, "how often open views are refreshed when no event arrives; above 5m, a quiet view says that its data is old")
	f.DurationVar(&alive, "alive-every", 10*time.Second, "how often a live stream says it is still there")
	return cmd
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

// hopLinks reads the links section of the file at path.
func hopLinks(path string) (config.Links, error) {
	if path == "" {
		return config.Links{}, nil
	}
	c, err := config.Load(path)
	if err != nil {
		return config.Links{}, err
	}
	return config.CompileLinks(c.Links)
}

// datasetKinds reads what datasets are from the file at path.
func datasetKinds(path string) (config.Kinds, error) {
	if path == "" {
		return config.Kinds{}, nil
	}
	c, err := config.Load(path)
	if err != nil {
		return config.Kinds{}, err
	}
	return config.CompileKinds(c.Datasets.Kinds)
}

// sourceURL reads where the source code is from the file at path; empty when
// it does not say.
func sourceURL(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	c, err := config.Load(path)
	return c.SourceURL, err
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
