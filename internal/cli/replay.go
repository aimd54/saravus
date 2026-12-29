// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/aimd54/saravus/internal/replay"
)

func newReplayCmd() *cobra.Command {
	var o replay.Options
	cmd := &cobra.Command{
		Use:   "replay FILE...",
		Short: "Send events again to an intake, from .json, .ndjson or .log files (- for standard input)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var inputs []replay.Input
			for _, name := range args {
				if name == "-" {
					inputs = append(inputs, replay.Input{Name: "-", R: cmd.InOrStdin()})
					continue
				}
				f, err := os.Open(name) //nolint:gosec // G304: the operator names the files to replay
				if err != nil {
					return err
				}
				defer func() { _ = f.Close() }()
				inputs = append(inputs, replay.Input{Name: name, R: f})
			}
			res, err := replay.Run(cmd.Context(), o, inputs)
			fmt.Fprintf(cmd.OutOrStdout(), "sent %d, stored %d, already recorded %d", res.Sent, res.Stored, res.Duplicates)
			if res.Skipped > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), ", log lines without an event %d", res.Skipped)
			}
			fmt.Fprintln(cmd.OutOrStdout())
			return err
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Target, "target", "", "intake's base URL")
	f.StringVar(&o.TokenFile, "token-file", "", "a file holding the sender's token, read again before each event")
	_ = cmd.MarkFlagRequired("target")
	_ = cmd.MarkFlagRequired("token-file")
	return cmd
}
