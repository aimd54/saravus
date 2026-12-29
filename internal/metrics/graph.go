// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package metrics

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/aimd54/saravus/internal/storesrc"
)

// Graph reads the figures of web's graph each time the measures are asked
// for. The role has started once kept gives a graph's.
func (m *Metrics) Graph(kept func() storesrc.Kept) {
	if m == nil {
		return
	}
	m.reg.MustRegister(held(kept))
	m.startedWhen(func() bool { return !kept().Level.IsZero() })
}

type held func() storesrc.Kept

var (
	graphLevel = prometheus.NewDesc("saravus_web_graph_level_timestamp_seconds",
		"The time journeys are drawn as of: what was recorded until then is shown, but for the hops that cannot be read. 0 until the first load is over.", nil, nil)
	graphLoads = prometheus.NewDesc("saravus_web_graph_loads_total",
		"Loads of the whole graph that ended: level with the store, or behind it since the list of changes could not be followed.", []string{"result"}, nil)
	graphTook   = prometheus.NewDesc("saravus_web_graph_load_duration_seconds", "How long the last load of the whole graph took; 0 until one is over.", nil, nil)
	graphUnread = prometheus.NewDesc("saravus_web_graph_unread_hops", "Hops that cannot be read, or were not in time for the first load. They are shown as they were last read, as not read yet, or not at all.", nil, nil)
)

func (h held) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{graphLevel, graphLoads, graphTook, graphUnread} {
		ch <- d
	}
}

func (h held) Collect(ch chan<- prometheus.Metric) {
	k, level := h(), 0.0
	if !k.Level.IsZero() {
		level = float64(k.Level.UnixMilli()) / 1000
	}
	ch <- prometheus.MustNewConstMetric(graphLevel, prometheus.GaugeValue, level)
	ch <- prometheus.MustNewConstMetric(graphLoads, prometheus.CounterValue, float64(k.Loads), "level")
	ch <- prometheus.MustNewConstMetric(graphLoads, prometheus.CounterValue, float64(k.Behind), "behind")
	ch <- prometheus.MustNewConstMetric(graphTook, prometheus.GaugeValue, k.Took.Seconds())
	ch <- prometheus.MustNewConstMetric(graphUnread, prometheus.GaugeValue, float64(k.Unread))
}
