// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package metrics

import (
	"context"
	"errors"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/postgres"
)

// pingEvery is how often the store is asked whether it answers.
const pingEvery = 10 * time.Second

// Postgres is the store in Postgres, as the roles use it.
type Postgres interface {
	store.Store
	Rotate(ctx context.Context) error
	Pool() postgres.Pool
}

// Recording measures st as intake uses it, until ctx ends.
func (m *Metrics) Recording(ctx context.Context, st Postgres) Postgres {
	if m == nil {
		return st
	}
	m.watch(ctx, st)
	r := &recording{
		Postgres: st,
		record: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "saravus_store_record_duration_seconds", Help: "Time to save one event, its wait for others included, whether or not that succeeded.",
			Buckets: []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5},
		}),
		runs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "saravus_store_task_runs_total", Help: "Times a regular task ran: prune removes what is past retention, rotate renews the list of changes.",
		}, []string{"task", "result"}),
		last: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "saravus_store_task_last_success_timestamp_seconds", Help: "When a regular task last succeeded in this process; 0 before that.",
		}, []string{"task"}),
	}
	for _, task := range []string{prune, rotate} {
		r.last.WithLabelValues(task)
		for _, result := range []string{succeeded, failed} {
			r.runs.WithLabelValues(task, result)
		}
	}
	m.reg.MustRegister(r.record, r.runs, r.last)
	return r
}

const (
	prune     = "prune"
	rotate    = "rotate"
	succeeded = "ok"
	failed    = "failed"
)

type recording struct {
	Postgres
	record prometheus.Histogram
	runs   *prometheus.CounterVec
	last   *prometheus.GaugeVec
}

func (r *recording) Record(ctx context.Context, rec store.Record) (bool, error) {
	start := time.Now()
	stored, err := r.Postgres.Record(ctx, rec)
	r.record.Observe(time.Since(start).Seconds())
	return stored, err
}

func (r *recording) Prune(ctx context.Context, now time.Time, keep store.Retention) (store.Pruned, error) {
	p, err := r.Postgres.Prune(ctx, now, keep)
	if !errors.Is(err, store.ErrPruning) {
		r.ran(ctx, prune, err)
	}
	return p, err
}

func (r *recording) Rotate(ctx context.Context) error {
	err := r.Postgres.Rotate(ctx)
	r.ran(ctx, rotate, err)
	return err
}

// ran counts a task that ended with err, unless the process is stopping.
func (r *recording) ran(ctx context.Context, task string, err error) {
	switch {
	case err == nil:
		r.runs.WithLabelValues(task, succeeded).Inc()
		r.last.WithLabelValues(task).SetToCurrentTime()
	case ctx.Err() == nil:
		r.runs.WithLabelValues(task, failed).Inc()
	}
}

// Watch measures st as web uses it, until ctx ends.
func (m *Metrics) Watch(ctx context.Context, st Postgres) {
	if m != nil {
		m.watch(ctx, st)
	}
}

// watch measures the store's connections, and asks it every pingEvery
// whether it answers. A scrape reads the last answer, so it never waits for
// the database.
func (m *Metrics) watch(ctx context.Context, st Postgres) {
	reachable := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "saravus_store_reachable", Help: "1 when Postgres answered the last ping, sent every 10 seconds; 0 otherwise.",
	})
	m.reg.MustRegister(reachable, pool{st})
	go func() {
		t := time.NewTicker(pingEvery)
		defer t.Stop()
		for {
			if err := st.Ping(ctx); err == nil {
				reachable.Set(1)
			} else if ctx.Err() == nil {
				reachable.Set(0)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

type pool struct{ st Postgres }

var (
	poolConnections = prometheus.NewDesc("saravus_store_pool_connections", "Connections to Postgres, in use and idle.", []string{"state"}, nil)
	poolMax         = prometheus.NewDesc("saravus_store_pool_max_connections", "How many connections to Postgres may be open.", nil, nil)
	poolWaited      = prometheus.NewDesc("saravus_store_pool_wait_seconds_total",
		"Time all callers together spent waiting for a connection when none was idle.", nil, nil)
)

func (p pool) Describe(ch chan<- *prometheus.Desc) {
	ch <- poolConnections
	ch <- poolMax
	ch <- poolWaited
}

func (p pool) Collect(ch chan<- prometheus.Metric) {
	n := p.st.Pool()
	ch <- prometheus.MustNewConstMetric(poolConnections, prometheus.GaugeValue, float64(n.InUse), "in_use")
	ch <- prometheus.MustNewConstMetric(poolConnections, prometheus.GaugeValue, float64(n.Idle), "idle")
	ch <- prometheus.MustNewConstMetric(poolMax, prometheus.GaugeValue, float64(n.Max))
	ch <- prometheus.MustNewConstMetric(poolWaited, prometheus.CounterValue, n.Waited.Seconds())
}
