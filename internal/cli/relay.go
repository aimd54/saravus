// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"errors"
	"log/slog"

	"github.com/spf13/cobra"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/relay"
)

func newRelayCmd() *cobra.Command {
	var cfgPath, addr string
	var metricsAddr *string
	cmd := &cobra.Command{
		Use:   "relay",
		Short: "Send Trino's finished queries to intake",
		Long: "Take the events of Trino's HTTP event listener, beside the coordinator, and send\n" +
			"them to intake as OpenLineage events. It listens on loopback only.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := relay.Loopback(addr); err != nil {
				return err
			}
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			if cfg.Relay == nil {
				return errors.New("the configuration has no relay section")
			}
			rules, err := owner.Compile(cfg.Ownership)
			if err != nil {
				return err
			}
			r, err := relay.New(*cfg.Relay, rules, slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), nil)))
			if err != nil {
				return err
			}
			m, stop, err := serveMetrics(cmd, "relay", *metricsAddr)
			if err != nil {
				return err
			}
			defer stop()
			m.Relay(r)
			m.Started()
			defer r.Start()()
			return serve(cmd.Context(), cmd.Context(), cmd, "relay", addr, r.Handler())
		},
	}
	f := cmd.Flags()
	f.StringVar(&cfgPath, "config", "", "the configuration file, for its relay and ownership sections")
	f.StringVar(&addr, "addr", "127.0.0.1:8082", "loopback address to listen on")
	metricsAddr = metricsFlag(cmd)
	_ = cmd.MarkFlagRequired("config")
	return cmd
}
