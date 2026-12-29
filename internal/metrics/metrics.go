// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package metrics measures a running saravus, for Prometheus to read.
//
// Whoever reads the measures may not be allowed to see the hops behind
// them. Every label's values therefore come from a list fixed in the code:
// no team, job, dataset, sender, person, issuer or ID is ever one.
//
// A nil *Metrics measures nothing: what it is asked to measure comes back
// as it was given.
package metrics

import (
	"net/http"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/aimd54/saravus/internal/intake"
	"github.com/aimd54/saravus/internal/relay"
	"github.com/aimd54/saravus/internal/version"
)

// Metrics holds the measures of one process.
type Metrics struct {
	reg     *prometheus.Registry
	started atomic.Pointer[func() bool] // nil until something says
}

// New returns the measures every role has: its build and its process.
func New(role string) *Metrics {
	m := &Metrics{reg: prometheus.NewRegistry()}
	build := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "saravus_build_info", Help: "Always 1, for each running process, with its role, version and commit.",
		ConstLabels: prometheus.Labels{"role": role, "version": version.Number(), "commit": version.Commit()},
	})
	build.Set(1)
	started := prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "saravus_started", Help: "1 once the process is ready to do its role's work; 0 while it prepares, as when it waits for the schema or loads the graph.",
	}, func() float64 {
		if f := m.started.Load(); f != nil && (*f)() {
			return 1
		}
		return 0
	})
	m.reg.MustRegister(build, started, collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// Started says that the role has what it needs to work.
func (m *Metrics) Started() {
	if m != nil {
		m.startedWhen(func() bool { return true })
	}
}

// startedWhen makes ready say whether the role has what it needs to work.
func (m *Metrics) startedWhen(ready func() bool) { m.started.Store(&ready) }

// Handler serves the measures at /metrics, and nothing else.
func (m *Metrics) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{MaxRequestsInFlight: 4, Timeout: 10 * time.Second}))
	return mux
}

// Intake gives what counts the events sent to intake.
func (m *Metrics) Intake() func(intake.Result) {
	if m == nil {
		return nil
	}
	events := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "saravus_intake_events_total", Help: "Events sent to intake, by how they were answered and, for those not recorded, why.",
	}, []string{"outcome", "reason"})
	m.reg.MustRegister(events)
	for _, r := range intake.Results() {
		events.WithLabelValues(r.Outcome, r.Reason)
	}
	return func(r intake.Result) { events.WithLabelValues(r.Outcome, r.Reason).Inc() }
}

// Relay reads r's figures each time the measures are asked for.
func (m *Metrics) Relay(r *relay.Relay) {
	if m != nil {
		m.reg.MustRegister(relayed{r})
	}
}

type relayed struct{ r *relay.Relay }

var (
	relayEvents = prometheus.NewDesc("saravus_relay_events_total",
		"Events taken from Trino, by what became of them.", []string{"verdict"}, nil)
	relayQueries = prometheus.NewDesc("saravus_relay_queries_total",
		"Queued queries that left the queue: sent, refused by intake, or dropped.", []string{"outcome"}, nil)
	relayQueue = prometheus.NewDesc("saravus_relay_queue_queries", "Queries waiting to be sent to intake.", nil, nil)
	relayLimit = prometheus.NewDesc("saravus_relay_queue_max_queries", "How many queries may wait.", nil, nil)
)

func (c relayed) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{relayEvents, relayQueries, relayQueue, relayLimit} {
		ch <- d
	}
}

func (c relayed) Collect(ch chan<- prometheus.Metric) {
	n := c.r.Counts()
	for verdict, v := range n.Events {
		ch <- prometheus.MustNewConstMetric(relayEvents, prometheus.CounterValue, float64(v), verdict)
	}
	for outcome, v := range n.Queries {
		ch <- prometheus.MustNewConstMetric(relayQueries, prometheus.CounterValue, float64(v), outcome)
	}
	ch <- prometheus.MustNewConstMetric(relayQueue, prometheus.GaugeValue, float64(n.Waiting))
	ch <- prometheus.MustNewConstMetric(relayLimit, prometheus.GaugeValue, float64(n.Limit))
}
