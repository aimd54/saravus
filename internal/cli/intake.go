// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/time/rate"

	"github.com/aimd54/saravus/internal/alias"
	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/intake"
	"github.com/aimd54/saravus/internal/metrics"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/recorder"
	"github.com/aimd54/saravus/internal/sender"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/postgres"
)

func newIntakeCmd() *cobra.Command {
	var cfgPath, addr string
	var metricsAddr *string
	cmd := &cobra.Command{
		Use:   "intake",
		Short: "Receive OpenLineage events and record them",
		Long: "Receive OpenLineage events and record them in Postgres.\n" +
			"It listens at once, and answers 503 to every event until it has reached Postgres and brought\n" +
			"the schema up to date.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			if len(cfg.Senders) == 0 {
				return errors.New("the configuration lists no senders, so intake would accept nothing")
			}
			rules, err := owner.Compile(cfg.Ownership)
			if err != nil {
				return err
			}
			aliases, err := alias.Compile(cfg.Datasets.Aliases)
			if err != nil {
				return err
			}
			url, err := config.DatabaseURL()
			if err != nil {
				return err
			}
			v, err := sender.New(cfg.Senders)
			if err != nil {
				return err
			}
			m, stop, err := serveMetrics(cmd, "intake", *metricsAddr)
			if err != nil {
				return err
			}
			defer stop()
			st, err := postgres.Open(ctx, url)
			if err != nil {
				return err
			}
			defer st.Close()
			keep := retention(cfg.Retention)
			if keep.Events == 0 {
				st.KeepNoEvents()
			}
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			log := slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), nil))
			// Requests have ended when serve returns, or given up on: the
			// events they left are saved before the store closes. The handler
			// gives the recorder none until started is set.
			rec := recorder.New(st)
			defer rec.Close()
			kept := m.Recording(ctx, grouped{st, rec})
			var started, keyed atomic.Bool
			// Requests still being answered after a signal can wait for a fetch.
			fetching, stopFetching := context.WithCancel(context.WithoutCancel(ctx))
			var keys sync.WaitGroup
			keys.Go(func() { holdKeys(fetching, v, keysWithin, func() { keyed.Store(true) }, log) })
			defer keys.Wait()
			defer stopFetching()
			h := intake.New(intake.Options{
				Verifier: v, Owners: rules, Listed: owner.List(cfg.Senders), Aliases: aliases, Store: kept, Started: started.Load, Keyed: keyed.Load, Log: log,
				MaxBytes: cfg.Intake.MaxEventBytes, Rate: rate.Limit(cfg.Intake.Rate.PerSecond), Burst: cfg.Intake.Rate.Burst, Count: m.Intake(),
			})
			return serveBeside(ctx, func(ctx context.Context) error {
				if err := bringUp(ctx, st, log); err != nil || ctx.Err() != nil {
					return err
				}
				// An event makes the part it lacks, so this can fail.
				if err := st.AddParts(ctx, time.Now()); err != nil && ctx.Err() == nil {
					log.Warn("making the parts for raw events failed; trying again with the first one", "err", err)
				}
				started.Store(true)
				m.Started()
				var tasks sync.WaitGroup
				tasks.Go(func() { prune(ctx, kept, keep, log) })
				tasks.Go(func() { rotate(ctx, kept, log) })
				tasks.Wait()
				return nil
			}, func(ctx context.Context) error {
				return serve(ctx, context.WithoutCancel(ctx), cmd, "intake", addr, h)
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&cfgPath, "config", "", "the configuration file")
	f.StringVar(&addr, "addr", "127.0.0.1:8081", "address to listen on")
	metricsAddr = metricsFlag(cmd)
	_ = cmd.MarkFlagRequired("config")
	return cmd
}

// day is as long whatever the time zone, as the store has times in UTC.
const day = 24 * time.Hour

func retention(r config.Retention) store.Retention {
	return store.Retention{
		Events: time.Duration(*r.RawEventsDays) * day,
		Runs:   time.Duration(*r.RunsDays) * day,
		Hops:   time.Duration(*r.HopsDays) * day,
	}
}

// announce says what goes before any of it does.
func announce(keep store.Retention, now time.Time, log *slog.Logger) {
	before := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339) }
	events := "all, none is kept"
	if from, none := keep.EventsFrom(now); !none {
		events = from.Format(time.RFC3339)
	}
	log.Info("about to remove what is older than its limit, now and every hour", "events_before", events,
		"runs_before", before(keep.Runs), "runs_kept_of_each_job", store.KeptRuns, "hops_unseen_since", before(keep.Hops))
	if keep.Hops < 367*day {
		log.Warn("retention.hopsDays is under 367: a job that runs once a year leaves its journey between two runs, and another team can take its name",
			"hopsDays", int(keep.Hops/day))
	}
}

// prune removes what is past retention, now and every hour, unless another
// process does.
func prune(ctx context.Context, st store.Store, keep store.Retention, log *slog.Logger) {
	announce(keep, time.Now(), log)
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		p, err := st.Prune(ctx, time.Now(), keep)
		if err != nil && !errors.Is(err, store.ErrPruning) && ctx.Err() == nil {
			log.Warn("pruning failed; trying again in an hour", "err", err)
		}
		if p != (store.Pruned{}) {
			log.Info("pruned", "event_days", p.EventDays, "runs", p.Runs, "edges", p.Edges, "jobs", p.Jobs, "datasets", p.Datasets)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// rotate keeps the list of changes to its size and age, now and every ten
// seconds.
func rotate(ctx context.Context, st metrics.Postgres, log *slog.Logger) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		if err := st.Rotate(ctx); err != nil && ctx.Err() == nil {
			log.Warn("rotating the list of changes failed; trying again in 10 seconds", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
