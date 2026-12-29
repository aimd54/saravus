// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package live

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/iceberg"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/oidc"
	"github.com/aimd54/saravus/internal/prom"
	"github.com/aimd54/saravus/internal/token"
	"github.com/aimd54/saravus/internal/view"
)

var (
	// ErrNoAudience is an API, beside a login, with no audience to
	// exchange the viewer's token for: it is not asked.
	ErrNoAudience = errors.New("no audience is configured")
	// ErrNobody is a question, beside a login, that names nobody to ask as.
	ErrNobody = errors.New("nobody is logged in to ask as")
)

// miss says why a question that failed with err has no answer. One that
// nobody could be asked is neither a failure nor a refusal.
func miss(err error) health.Miss {
	switch {
	case errors.Is(err, prom.ErrRefused), errors.Is(err, iceberg.ErrRefused), errors.Is(err, oidc.ErrRefused):
		return health.Refused
	case errors.Is(err, ErrNoAudience), errors.Is(err, ErrNobody):
		return health.Unsaid
	}
	return health.Failed
}

// Options are what a Reader asks and how long an answer is reused. A nil
// Prom asks no metrics; a nil Catalog reads no table.
type Options struct {
	Prom    *prom.Client
	Metrics config.Metrics
	Catalog *iceberg.Client
	// CatalogExchange is the catalog section's audience and scope.
	CatalogExchange config.Exchange
	Tables          config.Tables
	// AsViewer asks every question with the viewer's own token, exchanged
	// for the API's audience, and keeps each person's answers apart.
	// Without it the clients send their own token and every view shares
	// the answers.
	AsViewer bool
	// Fresh is how long an answer, or a failure, is reused.
	Fresh time.Duration
	Now   func() time.Time
}

// Reader asks the metrics and the catalog about hops, and shares each
// answer between the views that ask the same question while it is fresh,
// and beside a login only between those of one person.
type Reader struct {
	metrics  *Metrics
	catalog  *iceberg.Client
	exchange config.Exchange
	asViewer bool
	tables   config.Tables
	fresh    time.Duration
	now      func() time.Time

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
	r := &Reader{catalog: o.Catalog, exchange: o.CatalogExchange, asViewer: o.AsViewer, tables: o.Tables,
		fresh: o.Fresh, now: o.Now, asked: map[string]*asking{}}
	r.metrics = NewMetrics(nil, o.Metrics)
	if o.Prom != nil {
		r.metrics.query = func(ctx context.Context, c view.Credential, q string) ([]prom.Sample, error) {
			who, err := r.as(c, o.Metrics.Exchange)
			if err != nil {
				return nil, err
			}
			v, err := r.once(ctx, who.key+"\x00metrics\x00"+q, func(ctx context.Context) any {
				s, err := o.Prom.QueryAs(ctx, who.tok, q)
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

// asker is who one API is asked as: key keeps their answers apart from
// other people's, tok gives their token. The zero asker is web itself.
type asker struct {
	key string
	tok token.Source
}

// as gives who a question to the API reached through e is asked as.
func (r *Reader) as(c view.Credential, e config.Exchange) (asker, error) {
	switch {
	case !r.asViewer:
		return asker{}, nil
	case c == nil:
		return asker{}, ErrNobody
	case e.Audience == "":
		return asker{}, ErrNoAudience
	}
	return asker{key: strconv.Quote(c.Key()), tok: func(ctx context.Context) (string, error) {
		return c.Token(ctx, e.Audience, e.Scope)
	}}, nil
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
func (r *Reader) Stream(ctx context.Context, as view.Credential, job, team string) (health.StreamAnswers, []journey.Number) {
	return r.metrics.Stream(ctx, as, job, team)
}

// Lag asks for the lag of a stream reading a topic.
func (r *Reader) Lag(ctx context.Context, as view.Credential, job, team string) health.Answer {
	return r.metrics.Lag(ctx, as, job, team)
}

// Table reads the writes and rewrites of the table a dataset is, when a
// table map names it.
func (r *Reader) Table(ctx context.Context, as view.Credential, d lineage.Ref) health.Snapshots {
	if r.catalog == nil {
		return health.Snapshots{}
	}
	namespace, name, ok := r.tables.Locate(d.Namespace + "/" + d.Name)
	if !ok {
		return health.Snapshots{}
	}
	who, err := r.as(as, r.exchange)
	if err != nil {
		return health.Snapshots{Asked: true, Err: err, Miss: miss(err)}
	}
	v, err := r.once(ctx, who.key+"\x00catalog\x00"+strings.Join(namespace, "\x1f")+"\x00"+name, func(ctx context.Context) any {
		t, err := r.catalog.TableAs(ctx, who.tok, namespace, name)
		return table{t, err}
	})
	if err != nil {
		return health.Snapshots{Asked: true, Err: err, Miss: miss(err)}
	}
	t := v.(table)
	if errors.Is(t.err, iceberg.ErrNoTable) {
		return health.Snapshots{Asked: true}
	}
	if t.err != nil {
		return health.Snapshots{Asked: true, Err: t.err, Miss: miss(t.err)}
	}
	tb := t.table
	s := health.Snapshots{Asked: true, Found: tb.Found, Log: tb.Writes, Rewrites: len(tb.Log) - len(tb.Writes)}
	if w := tb.LastWrite; w != nil {
		s.Last, s.Added, s.EngineID, s.Engine = &w.At, w.AddedRecords, w.FlinkJobID, w.Engine
	}
	return s
}
