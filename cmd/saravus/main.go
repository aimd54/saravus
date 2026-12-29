// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Command saravus serves the journey of data through a lakehouse, live.
// See docs/architecture.md for how the pieces fit together.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	_ "time/tzdata" // health.timeZone, where the system has no zone data

	"github.com/aimd54/saravus/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Execute(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
