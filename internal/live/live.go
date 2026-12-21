// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package live

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/iceberg"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/prom"
)

// Options are what a Reader asks and how long an answer is reused. A nil
// Prom asks no metrics; a nil Catalog reads no table.
type Options struct {
	Prom    *prom.Client
	Metrics config.Metrics
	Catalog *iceberg.Client
	Tables  config.Tables
	// Fresh is how long an answer, or a failure, is reused.
	Fresh time.Duration
	Now   func() time.Time
}

// Reader asks the metrics and the catalog about hops, and shares each
// answer between the views that ask the same question while it is fresh.
type Reader struct {
	metrics *Metrics
	catalog *iceberg.Client
	tables  config.Tables
	fresh   time.Duration
	now     func() time.Time

	mu    sync.Mutex
	asked map[string]*asking
}

// asking is one question: done closes once value holds its answer.
type asking struct {
	done  chan struct{}
	at    time.Time
	value any
}

type samples struct {
	samples []prom.Sample
	err     error
}

type table struct {
	table iceberg.Table
	err   error
}

// NewReader returns a reader that asks what o names.
func NewReader(o Options) *Reader {
	r := &Reader{catalog: o.Catalog, tables: o.Tables, fresh: o.Fresh, now: o.Now, asked: map[string]*asking{}}
	r.metrics = NewMetrics(nil, o.Metrics)
	if o.Prom != nil {
		r.metrics.query = func(ctx context.Context, q string) ([]prom.Sample, error) {
			v, err := r.once(ctx, "metrics\x00"+q, func(ctx context.Context) any {
				s, err := o.Prom.Query(ctx, q)
				return samples{s, err}
			})
			if err != nil {
				return nil, err
			}
			s := v.(samples)
			return s.samples, s.err
		}
	}
	return r
}

// once gives the answer to the question key: a fresh one already given,
// the one in flight, or a new one from ask. ask runs apart from ctx, so a
// caller that leaves ends only its own wait.
func (r *Reader) once(ctx context.Context, key string, ask func(context.Context) any) (any, error) {
	r.mu.Lock()
	a, ok := r.asked[key]
	if ok {
		select {
		case <-a.done:
			ok = r.now().Sub(a.at) < r.fresh
		default:
		}
	}
	if !ok {
		r.forget()
		a = &asking{done: make(chan struct{})}
		r.asked[key] = a
		go func() {
			v := ask(context.WithoutCancel(ctx))
			r.mu.Lock()
			a.value, a.at = v, r.now()
			r.mu.Unlock()
			close(a.done)
		}()
	}
	r.mu.Unlock()
	select {
	case <-a.done:
		return a.value, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// forget drops the answers that are no longer fresh. r.mu is held.
func (r *Reader) forget() {
	for key, a := range r.asked {
		select {
		case <-a.done:
			if r.now().Sub(a.at) >= r.fresh {
				delete(r.asked, key)
			}
		default:
		}
	}
}

// Stream asks about a stream job.
func (r *Reader) Stream(ctx context.Context, job, team string) (health.StreamAnswers, []journey.Number) {
	return r.metrics.Stream(ctx, job, team)
}

// Lag asks for the lag of a stream reading a topic.
func (r *Reader) Lag(ctx context.Context, job, team string) health.Answer {
	return r.metrics.Lag(ctx, job, team)
}

// Table reads the writes and rewrites of the table a dataset is, when a
// table map names it.
func (r *Reader) Table(ctx context.Context, d lineage.Ref) health.Snapshots {
	if r.catalog == nil {
		return health.Snapshots{}
	}
	namespace, name, ok := r.tables.Locate(d.Namespace + "/" + d.Name)
	if !ok {
		return health.Snapshots{}
	}
	v, err := r.once(ctx, "catalog\x00"+strings.Join(namespace, "\x1f")+"\x00"+name, func(ctx context.Context) any {
		t, err := r.catalog.Table(ctx, namespace, name)
		return table{t, err}
	})
	if err != nil {
		return health.Snapshots{Asked: true, Err: err}
	}
	t := v.(table)
	if errors.Is(t.err, iceberg.ErrNoTable) {
		return health.Snapshots{Asked: true}
	}
	if t.err != nil {
		return health.Snapshots{Asked: true, Err: t.err}
	}
	tb := t.table
	s := health.Snapshots{Asked: true, Found: tb.Found, Log: make([]time.Time, len(tb.Writes)), Rewrites: len(tb.Log) - len(tb.Writes)}
	for i, at := range tb.Writes {
		s.Log[i] = at.UTC()
	}
	if w := tb.LastWrite; w != nil {
		at := w.At.UTC()
		s.Last, s.Added, s.EngineID, s.Engine = &at, w.AddedRecords, w.FlinkJobID, w.Engine
	}
	return s
}
