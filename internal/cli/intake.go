// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/time/rate"

	"github.com/aimd54/saravus/internal/alias"
	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/intake"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/sender"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/postgres"
)

func newIntakeCmd() *cobra.Command {
	var cfgPath, addr string
	cmd := &cobra.Command{
		Use:   "intake",
		Short: "Receive OpenLineage events and record them",
		Args:  cobra.NoArgs,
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
			st, err := openStore(ctx, url)
			if err != nil {
				return err
			}
			defer st.Close()
			log := slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), nil))
			go prune(ctx, st, log)
			go rotate(ctx, st, log)
			return serve(ctx, context.WithoutCancel(ctx), cmd, "intake", addr, intake.New(intake.Options{
				Verifier: v, Owners: rules, Listed: owner.List(cfg.Senders), Aliases: aliases, Store: st, Log: log, MaxBytes: cfg.Intake.MaxEventBytes,
				Rate: rate.Limit(cfg.Intake.Rate.PerSecond), Burst: cfg.Intake.Rate.Burst,
			}))
		},
	}
	f := cmd.Flags()
	f.StringVar(&cfgPath, "config", "", "the configuration file")
	f.StringVar(&addr, "addr", "127.0.0.1:8081", "address to listen on")
	_ = cmd.MarkFlagRequired("config")
	return cmd
}

// openStore opens Postgres and brings its schema up to date.
func openStore(ctx context.Context, url string) (*postgres.Store, error) {
	st, err := postgres.Open(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := st.Migrate(ctx); err != nil {
		st.Close()
		return nil, fmt.Errorf("migrating the database: %w", err)
	}
	return st, nil
}

// prune removes what is past retention, now and every hour.
func prune(ctx context.Context, st store.Store, log *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		p, err := st.Prune(ctx, time.Now())
		if err != nil {
			log.Warn("pruning failed", "err", err)
		} else if p != (store.Pruned{}) {
			log.Info("pruned", "events", p.Events, "runs", p.Runs, "edges", p.Edges, "jobs", p.Jobs, "datasets", p.Datasets)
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
func rotate(ctx context.Context, st *postgres.Store, log *slog.Logger) {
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
