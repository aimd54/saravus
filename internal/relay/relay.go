// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package relay turns what Trino's HTTP event listener says of ended
// queries into OpenLineage events, and sends them to intake with its own
// token. Trino is answered before anything is sent, so no query waits on
// intake; what waits is held in memory, and is lost with the process.
package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/token"
)

const (
	// readers bounds the events decoded at once, each held whole in
	// memory meanwhile.
	readers = 2
	// remembered is how many recorded queries' IDs are kept, to know an
	// event that Trino sends again.
	remembered = 1 << 16
	// reportEvery is how often changed counts are logged.
	reportEvery = time.Minute

	bodyTimeout = 30 * time.Second

	// unstorableInputs counts the inputs left out of recorded queries.
	unstorableInputs = "unstorableInputs"
)

// Relay takes Trino's events and sends lineage.
type Relay struct {
	cfg    config.Relay
	class  classer
	client *client
	queue  *queue
	log    *slog.Logger
	slots  chan struct{}

	mu     sync.Mutex
	seen   *recent
	counts map[string]int64
}

// New prepares a relay and sends nothing until Run.
func New(cfg config.Relay, owners owner.Rules, log *slog.Logger) (*Relay, error) {
	c, err := newClient(cfg.Target, cfg.CAFile, token.File(cfg.TokenFile), log)
	if err != nil {
		return nil, err
	}
	r := &Relay{cfg: cfg, class: classer{cfg: cfg, owners: owners}, client: c, queue: newQueue(cfg.Queue), log: log,
		slots: make(chan struct{}, readers), seen: newRecent(remembered), counts: map[string]int64{}}
	for _, name := range []string{"created", "repeated", "unreadable", "dropped", "sent", "refused", unstorableInputs,
		string(record), string(unrecorded), string(unproven), string(cancelled), string(unnamed), string(byAirflow), string(unstorable),
		string(throttled), string(mistagged), string(crowded)} {
		r.counts[name] = 0
	}
	if cfg.Dashboards != nil {
		r.class.dashboards = newDashboards(*cfg.Dashboards)
	}
	return r, nil
}

// Loopback refuses an address other machines could reach: what arrives is
// believed, since Trino's listener proves nothing about itself.
func Loopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip, err := netip.ParseAddr(host); err != nil || !ip.Unmap().IsLoopback() {
		return fmt.Errorf("%q is not a loopback address, such as 127.0.0.1: whoever reaches the relay can write lineage as any user", addr)
	}
	return nil
}

func (r *Relay) count(name string, n int) {
	r.mu.Lock()
	r.counts[name] += int64(n)
	r.mu.Unlock()
}

// snapshot copies the counts.
func (r *Relay) snapshot() map[string]int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.counts)
}

// local refuses a request that names another host than a loopback one: a
// page whose name was made to resolve to this machine could send it.
func local(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		host := req.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		ip, err := netip.ParseAddr(strings.Trim(host, "[]"))
		if !strings.EqualFold(host, "localhost") && (err != nil || !ip.Unmap().IsLoopback()) {
			text(w, http.StatusMisdirectedRequest, "the relay is addressed by a loopback address")
			return
		}
		next.ServeHTTP(w, req)
	})
}

// Handler gives the routes: Trino's events, the counts and the probes.
func (r *Relay) Handler() http.Handler {
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, _ *http.Request) { text(w, http.StatusOK, "ok") }
	mux.HandleFunc("POST /trino", r.take)
	mux.HandleFunc("GET /healthz", ok)
	mux.HandleFunc("GET /readyz", ok)
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(object{"waiting": r.queue.waiting(), "counts": r.snapshot()})
	})
	return local(mux)
}

func text(w http.ResponseWriter, status int, s string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintln(w, s)
}

// take reads one of Trino's events, queues what it is recorded as, and
// answers without waiting for intake.
func (r *Relay) take(w http.ResponseWriter, req *http.Request) {
	if mt, _, err := mime.ParseMediaType(req.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		text(w, http.StatusUnsupportedMediaType, "send the event as application/json")
		return
	}
	select {
	case r.slots <- struct{}{}:
	case <-req.Context().Done():
		text(w, http.StatusServiceUnavailable, "the relay is stopping")
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyTimeout))
	q, ended, err := read(http.MaxBytesReader(w, req.Body, r.cfg.MaxEventBytes))
	<-r.slots
	if err != nil {
		r.count("unreadable", 1)
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			r.log.Warn("Trino's event not read", "reason", "size", "limit", tooBig.Limit)
			text(w, http.StatusRequestEntityTooLarge, "the event is too large")
			return
		}
		var late net.Error
		if errors.As(err, &late) && late.Timeout() {
			r.log.Warn("Trino's event not read", "reason", "it did not arrive in time")
			text(w, http.StatusRequestTimeout, "the event did not arrive in time")
			return
		}
		// A decoding error can quote the event.
		r.log.Warn("Trino's event not read", "reason", "not an event of Trino's listener")
		text(w, http.StatusBadRequest, errEvent.Error())
		return
	}
	if ended {
		r.accept(q)
	} else {
		r.count("created", 1)
	}
	text(w, http.StatusOK, "ok")
}

// accept queues an ended query's run. A query already seen is left out,
// so one Trino sends again keeps the run it was given.
func (r *Relay) accept(q query) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen.has(q.id) {
		r.counts["repeated"]++
		return
	}
	q = r.class.leaveOut(q)
	j, v := r.class.class(q)
	log := r.log.With("query", q.id)
	switch v {
	case record:
	case unproven:
		log.Info("query not recorded: Trino refused it before its user was proven", "error", q.failure())
	case unstorable:
		log.Warn("query not recorded: its output, its job or all it reads has a name intake cannot hold")
	case crowded:
		if r.counts[string(crowded)] == 0 {
			log.Warn("a dashboard is not recorded: relay.dashboards.maxOthers others are already", "limit", r.cfg.Dashboards.MaxOthers)
		}
	case unnamed:
		log.Info("write not recorded: it names neither a task nor a table", "error", q.failure())
	}
	r.counts[string(v)]++
	if v != record {
		return
	}
	if q.leftOut > 0 {
		log.Warn("query recorded without inputs whose names intake cannot hold", "inputs", q.leftOut)
		r.counts[unstorableInputs] += int64(q.leftOut)
	}
	r.seen.add(q.id)
	id := newRunID()
	start, end, err := encode(q, j, r.cfg.DatasetNamespace, id)
	if err != nil {
		log.Error("query not recorded", "err", err)
		return
	}
	// Queued under the lock, so runs are sent in the order they came.
	if n := r.queue.add(&run{job: j, id: id, query: q.id, start: start, end: end}); n > 0 {
		if r.counts["dropped"] == 0 {
			log.Warn("the queue is full: queries are dropped, and counted")
		}
		r.counts["dropped"] += int64(n)
	}
}

// Run sends what is queued, one event at a time and each job's in order,
// until ctx ends or the queue is closed and empty.
func (r *Relay) Run(ctx context.Context) {
	go r.report(ctx)
	for {
		next, ok := r.queue.next(ctx)
		if !ok {
			return
		}
		r.deliver(ctx, next)
	}
}

// deliver sends a run's START, then its end, unless intake refuses the
// first: an end alone would be a run without its beginning.
func (r *Relay) deliver(ctx context.Context, next *run) {
	for {
		o, pause := r.client.send(ctx, next)
		switch o {
		case stored:
			if next.started {
				r.count("sent", 1)
				r.queue.done(next)
				return
			}
			next.started, next.maybe, next.errored, next.wait = true, false, 0, 0
		case refused:
			r.count("refused", 1)
			r.queue.done(next)
			return
		case later:
			r.queue.retry(next, time.Now().Add(pause))
			return
		case paused:
			select {
			case <-ctx.Done():
				// Put back, to be counted with the others that wait.
				r.queue.retry(next, time.Time{})
				return
			case <-time.After(pause):
			}
		}
	}
}

// report logs the counts while they change.
func (r *Relay) report(ctx context.Context) {
	t := time.NewTicker(reportEvery)
	defer t.Stop()
	last := r.snapshot()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if now := r.snapshot(); !maps.Equal(last, now) {
			r.logCounts("queries")
			last = now
		}
	}
}

func (r *Relay) logCounts(msg string) {
	r.log.Info(msg, "waiting", r.queue.waiting(), "counts", r.snapshot())
}

// Start runs the relay until the function it returns is called, which goes
// on sending what waits for at most the configured drain.
func (r *Relay) Start() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }()
	return func() {
		before := r.snapshot()["dropped"]
		r.queue.close()
		select {
		case <-done:
		case <-time.After(r.cfg.Drain):
		}
		cancel()
		<-done
		r.count("dropped", r.queue.waiting())
		if n := r.snapshot()["dropped"] - before; n > 0 {
			r.log.Warn("stopping with queries unsent", "lost", n)
		}
		r.logCounts("stopped")
	}
}
