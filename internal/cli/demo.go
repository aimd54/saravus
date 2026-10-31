// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	"github.com/aimd54/saravus/internal/demo"
	"github.com/aimd54/saravus/internal/server"
	"github.com/aimd54/saravus/web"
)

func newDemoCmd() *cobra.Command {
	o := demo.Options{}
	var addr string
	cmd := &cobra.Command{
		Use:   "demo",
		Short: "Serve the interface over scripted journeys, without a cluster",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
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
			ln, err := net.Listen("tcp", addr)
			if err != nil {
				return err
			}
			srv := &http.Server{
				Handler:           server.New(d, ui, log),
				ReadHeaderTimeout: 10 * time.Second,
				// Requests end with the command, so live streams close on
				// shutdown instead of holding it open.
				BaseContext: func(net.Listener) context.Context { return ctx },
			}
			go d.Run(ctx)
			errc := make(chan error, 1)
			go func() { errc <- srv.Serve(ln) }()
			fmt.Fprintf(cmd.ErrOrStderr(), "saravus demo: http://%s\n", ln.Addr())
			select {
			case err := <-errc:
				return err
			case <-ctx.Done():
			}
			shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := srv.Shutdown(shut); err != nil && !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&addr, "addr", "127.0.0.1:8080", "address to listen on")
	f.IntVar(&o.Step, "step", 0, "timeline step to start at: 0 before the nightly run, 1 failed, 2 recovered")
	f.BoolVar(&o.Advance, "advance", true, "move along the timeline every --advance-every refreshes")
	f.IntVar(&o.AdvanceEvery, "advance-every", 4, "refreshes per timeline step")
	f.DurationVar(&o.Refresh, "refresh", 15*time.Second, "how often open views are refreshed")
	return cmd
}
