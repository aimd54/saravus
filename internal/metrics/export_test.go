// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package metrics

import "github.com/prometheus/client_golang/prometheus"

// Register adds a measure of a test's.
func (m *Metrics) Register(c prometheus.Collector) { m.reg.MustRegister(c) }
