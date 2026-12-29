// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"

	"github.com/aimd54/saravus/internal/metrics"
)

// metricsFlag adds --metrics-addr to cmd.
func metricsFlag(cmd *cobra.Command) *string {
	return cmd.Flags().String("metrics-addr", "",
		"address to serve Prometheus metrics on, apart from --addr; without it there are none. Whoever reaches it can read them")
}

// metricsLimits keep whoever reaches the metrics address from holding the
// files that the role's own address needs.
type metricsLimits struct {
	read, write, idle time.Duration
	// connections is how many may be open at once; past it a new one is
	// closed.
	connections int64
}

var defaultMetricsLimits = metricsLimits{read: 10 * time.Second, write: 30 * time.Second, idle: 2 * time.Minute, connections: 16}

// metricsServer serves h within l.
func metricsServer(h http.Handler, l metricsLimits) *http.Server {
	var open atomic.Int64
	return &http.Server{Handler: h, ReadTimeout: l.read, WriteTimeout: l.write, IdleTimeout: l.idle,
		ConnState: func(c net.Conn, s http.ConnState) {
			switch s {
			case http.StateNew:
				if open.Add(1) > l.connections {
					_ = c.Close()
				}
			case http.StateClosed, http.StateHijacked:
				open.Add(-1)
			}
		}}
}

// serveMetrics serves a role's measures on addr until stop is called. An
// empty addr gives nil, which measures nothing.
func serveMetrics(cmd *cobra.Command, role, addr string) (m *metrics.Metrics, stop func(), err error) {
	if addr == "" {
		return nil, func() {}, nil
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, fmt.Errorf("--metrics-addr: %w", err)
	}
	m = metrics.New(role)
	srv := metricsServer(m.Handler(), defaultMetricsLimits)
	go func() { _ = srv.Serve(ln) }()
	fmt.Fprintf(cmd.ErrOrStderr(), "saravus %s metrics: http://%s/metrics\n", role, ln.Addr())
	return m, func() { _ = srv.Close() }, nil
}
