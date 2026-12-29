// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package cli holds saravus's commands.
package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/aimd54/saravus/internal/version"
)

// Execute runs the command line and returns the process's exit code.
func Execute(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	root := newRoot()
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(stderr, "saravus:", err)
		return 1
	}
	return 0
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "saravus",
		Short:         "A live view of data's journey through a lakehouse",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintln(cmd.OutOrStdout(), version.String())
		},
	})
	root.AddCommand(newDemoCmd())
	root.AddCommand(newIntakeCmd())
	root.AddCommand(newWebCmd())
	root.AddCommand(newReplayCmd())
	root.AddCommand(newRelayCmd())
	return root
}
