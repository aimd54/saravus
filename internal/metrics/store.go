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
	// OldestEvent is when the oldest raw event was received, to the
	// day, and zero when there is none.
	OldestEvent(ctx context.Context) (time.Time, error)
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
		pruned: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "saravus_store_pruned_total", Help: "What was removed for being past retention: rows, and whole days of raw events.",
		}, []string{"data"}),
		kept: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "saravus_store_retention_seconds", Help: "How long each kind of data is kept; 0 before the first pruning.",
		}, []string{"data"}),
		oldest: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "saravus_store_oldest_event_timestamp_seconds", Help: "When the oldest raw event was received, read after each pruning; 0 without one.",
		}),
	}
	for _, d := range removed(store.Pruned{}, store.Retention{}) {
		r.pruned.WithLabelValues(d.data)
		r.kept.WithLabelValues(d.data)
	}
	for _, task := range []string{prune, rotate} {
		r.last.WithLabelValues(task)
		for _, result := range []string{succeeded, failed} {
			r.runs.WithLabelValues(task, result)
		}
	}
	m.reg.MustRegister(r.record, r.runs, r.last, r.pruned, r.kept, r.oldest)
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
	pruned *prometheus.CounterVec
	kept   *prometheus.GaugeVec
	oldest prometheus.Gauge
}

type removal struct {
	data string
	n    int64
	kept time.Duration
}

// removed lists each kind of data, how much of it p counts, and how long it
// is kept.
func removed(p store.Pruned, keep store.Retention) []removal {
	return []removal{{"events", p.EventDays + p.OldEvents, keep.Events}, {"runs", p.Runs, keep.Runs},
		{"edges", p.Edges, keep.Hops}, {"jobs", p.Jobs, keep.Hops}, {"datasets", p.Datasets, keep.Hops}}
}

func (r *recording) Record(ctx context.Context, rec store.Record) (bool, error) {
	start := time.Now()
	stored, err := r.Postgres.Record(ctx, rec)
	r.record.Observe(time.Since(start).Seconds())
	return stored, err
}

func (r *recording) Prune(ctx context.Context, now time.Time, keep store.Retention) (store.Pruned, error) {
	for _, d := range removed(store.Pruned{}, keep) {
		r.kept.WithLabelValues(d.data).Set(d.kept.Seconds())
	}
	p, err := r.Postgres.Prune(ctx, now, keep)
	for _, d := range removed(p, keep) {
		r.pruned.WithLabelValues(d.data).Add(float64(d.n))
	}
	if !errors.Is(err, store.ErrPruning) {
		r.ran(ctx, prune, err)
	}
	if at, err := r.OldestEvent(ctx); err == nil && at.IsZero() {
		r.oldest.Set(0)
	} else if err == nil {
		r.oldest.Set(float64(at.UnixMilli()) / 1000)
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
