// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"errors"
	"log/slog"
	"time"

	"github.com/spf13/cobra"

	"github.com/aimd54/saravus/internal/demo"
	"github.com/aimd54/saravus/internal/server"
	"github.com/aimd54/saravus/web"
)

func newDemoCmd() *cobra.Command {
	o := demo.Options{}
	var addr string
	var alive time.Duration
	cmd := &cobra.Command{
		Use:   "demo",
		Short: "Serve the interface over scripted journeys, without a cluster",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if alive <= 0 {
				return errors.New("--alive-every must be positive")
			}
			d, err := demo.New(o)
			if err != nil {
				return err
			}
			ui, err := web.FS()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			log := slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), nil))
			go d.Run(ctx)
			return serve(ctx, ctx, cmd, "demo", addr, server.New(d, ui, log, server.Options{Alive: alive, Now: d.Now}))
		},
	}
	f := cmd.Flags()
	f.StringVar(&addr, "addr", "127.0.0.1:8080", "address to listen on")
	f.IntVar(&o.Step, "step", 0, "timeline step to start at: 0 before the nightly run, 1 failed, 2 recovered")
	f.BoolVar(&o.Advance, "advance", true, "move along the timeline every --advance-every refreshes")
	f.IntVar(&o.AdvanceEvery, "advance-every", 4, "refreshes per timeline step")
	f.DurationVar(&o.Refresh, "refresh", 15*time.Second, "how often open views are refreshed")
	f.DurationVar(&alive, "alive-every", 10*time.Second, "how often a live stream says it is still there")
	return cmd
}
