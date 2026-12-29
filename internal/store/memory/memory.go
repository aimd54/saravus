// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package memory is a store held in memory, for tests and the demo. It
// follows the same contract as Postgres, including its microsecond
// precision for times.
package memory

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/merge"
)

// Store is safe for concurrent use.
type Store struct {
	mu      sync.Mutex
	events  map[string]store.Event
	rows    *merge.Rows
	changes changes
}

// New returns an empty store.
func New() *Store {
	return &Store{events: map[string]store.Event{}, rows: merge.New(), changes: newChanges()}
}

func (s *Store) Record(ctx context.Context, r store.Record) (bool, error) {
	out := s.RecordAll(ctx, []store.Record{r})[0]
	return out.Stored, out.Err
}

func (s *Store) RecordAll(_ context.Context, rs []store.Record) []store.Recorded {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]store.Recorded, len(rs))
	for i, r := range rs {
		out[i].Stored, out[i].Err = s.record(r)
	}
	return out
}

func (s *Store) record(r store.Record) (bool, error) {
	if err := r.Check(); err != nil {
		return false, err
	}
	if err := s.rows.Allow(r); err != nil {
		return false, err
	}
	if _, ok := s.events[r.Key]; ok {
		return false, nil
	}
	s.rows.Apply(r)
	s.events[r.Key] = store.Event{Key: r.Key, ReceivedAt: merge.Micros(r.ReceivedAt), Time: merge.Micros(r.Time), Sender: r.Sender, Team: r.Team, Raw: slices.Clone(r.Raw)}
	if r.Job != nil {
		id := ""
		if r.Run != nil {
			id = r.Run.ID
		}
		s.changes.note(store.HopRef{Kind: store.JobHop, Ref: r.Job.Ref}, id)
	}
	for _, d := range r.Datasets {
		s.changes.note(store.HopRef{Kind: store.DatasetHop, Ref: d.Ref}, "")
	}
	return true, nil
}

func bySeen[T any](seen func(T) time.Time, ref func(T) lineage.Ref) func(a, b T) int {
	return func(a, b T) int {
		return cmp.Or(seen(a).Compare(seen(b)),
			cmp.Compare(ref(a).Namespace, ref(b).Namespace), cmp.Compare(ref(a).Name, ref(b).Name))
	}
}

func (s *Store) Graph(context.Context) (store.Graph, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.graph(func(store.HopRef) bool { return true }), nil
}

// graph is the hops that named accepts, and the edges at either end of
// them.
func (s *Store) graph(named func(store.HopRef) bool) store.Graph {
	job := func(r lineage.Ref) bool { return named(store.HopRef{Kind: store.JobHop, Ref: r}) }
	dataset := func(r lineage.Ref) bool { return named(store.HopRef{Kind: store.DatasetHop, Ref: r}) }
	g := store.Graph{Datasets: []store.Dataset{}, Jobs: []store.Job{}, Edges: []store.Edge{}}
	for _, d := range s.rows.Datasets {
		if dataset(d.Ref) {
			g.Datasets = append(g.Datasets, *d)
		}
	}
	for _, j := range s.rows.Jobs {
		if job(j.Ref) {
			g.Jobs = append(g.Jobs, j.Job)
		}
	}
	for _, e := range s.rows.Edges {
		if job(e.Job) || dataset(e.Dataset) {
			g.Edges = append(g.Edges, *e)
		}
	}
	slices.SortFunc(g.Datasets, bySeen(func(d store.Dataset) time.Time { return d.FirstSeen }, func(d store.Dataset) lineage.Ref { return d.Ref }))
	slices.SortFunc(g.Jobs, bySeen(func(j store.Job) time.Time { return j.FirstSeen }, func(j store.Job) lineage.Ref { return j.Ref }))
	slices.SortFunc(g.Edges, store.CompareEdges)
	return g
}

func (s *Store) Owners(context.Context) (map[store.HopRef]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	owners := make(map[store.HopRef]string, len(s.rows.Datasets)+len(s.rows.Jobs))
	for r, d := range s.rows.Datasets {
		owners[store.HopRef{Kind: store.DatasetHop, Ref: r}] = d.Team
	}
	for r, j := range s.rows.Jobs {
		owners[store.HopRef{Kind: store.JobHop, Ref: r}] = j.Team
	}
	return owners, nil
}

func (s *Store) Hops(_ context.Context, refs []store.HopRef, limit int) (store.Hops, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hops(refs, limit), nil
}

func (s *Store) hops(refs []store.HopRef, limit int) store.Hops {
	named := make(map[store.HopRef]bool, len(refs))
	for _, r := range refs {
		named[r] = true
	}
	g := s.graph(func(r store.HopRef) bool { return named[r] })
	h := store.Hops{Graph: g, Runs: s.runsOf(func(r lineage.Ref) bool { return named[store.HopRef{Kind: store.JobHop, Ref: r}] }, limit)}
	h.Teams = s.teams(h.Others())
	return h
}

func (s *Store) Teams(_ context.Context, refs []store.HopRef) (map[store.HopRef]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.teams(refs), nil
}

func (s *Store) teams(refs []store.HopRef) map[store.HopRef]string {
	out := make(map[store.HopRef]string, len(refs))
	for _, r := range refs {
		if r.Kind == store.JobHop {
			if j, ok := s.rows.Jobs[r.Ref]; ok {
				out[r] = j.Team
			}
		} else if d, ok := s.rows.Datasets[r.Ref]; ok {
			out[r] = d.Team
		}
	}
	return out
}

// reader reads a store that is locked meanwhile.
type reader struct{ s *Store }

func (r reader) JobRuns(_ context.Context, job lineage.Ref, limit int) ([]store.JobRun, error) {
	return r.s.jobRuns(job, limit), nil
}

func (r reader) Hops(_ context.Context, refs []store.HopRef, limit int) (store.Hops, error) {
	return r.s.hops(refs, limit), nil
}

func (r reader) Teams(_ context.Context, refs []store.HopRef) (map[store.HopRef]string, error) {
	return r.s.teams(refs), nil
}

func (s *Store) Read(ctx context.Context, f func(context.Context, store.Reader) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return f(ctx, reader{s})
}

// latest is the time a run is pruned by.
func latest(r *store.Run) time.Time {
	var t time.Time
	if r.Start != nil {
		t = *r.Start
	}
	if r.End != nil && r.End.After(t) {
		t = *r.End
	}
	return t
}

// started is the time runs are listed by: the start, else the end. A run
// known only from RUNNING or OTHER events has neither and sorts last, as
// Postgres's NULLS LAST does.
func started(r store.Run) time.Time {
	switch {
	case r.Start != nil:
		return *r.Start
	case r.End != nil:
		return *r.End
	}
	return time.Time{}
}

// newestFirst orders runs as they are listed.
func newestFirst(a, b store.Run) int {
	return cmp.Or(started(b).Compare(started(a)), cmp.Compare(b.ID, a.ID))
}

func (s *Store) Runs(_ context.Context, job lineage.Ref, limit int) ([]store.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []store.Run{}
	for _, r := range s.rows.Runs {
		if r.Job == job {
			out = append(out, r.Run)
		}
	}
	slices.SortFunc(out, newestFirst)
	return out[:min(limit, len(out))], nil
}

func (s *Store) JobRuns(_ context.Context, job lineage.Ref, limit int) ([]store.JobRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.jobRuns(job, limit), nil
}

func (s *Store) jobRuns(job lineage.Ref, limit int) []store.JobRun {
	if rs, ok := s.runsOf(func(r lineage.Ref) bool { return r == job }, limit)[job]; ok {
		return rs
	}
	return []store.JobRun{}
}

// runsOf is the outermost runs of the jobs that wanted accepts, in one pass
// over the runs.
func (s *Store) runsOf(wanted func(lineage.Ref) bool, limit int) map[lineage.Ref][]store.JobRun {
	out := map[lineage.Ref][]store.JobRun{}
	for _, r := range s.rows.Runs {
		if !wanted(r.Job) {
			continue
		}
		if jr, outermost := s.climb(r.Run); outermost {
			out[r.Job] = append(out[r.Job], jr)
		}
	}
	for job, rs := range out {
		slices.SortFunc(rs, func(a, b store.JobRun) int { return newestFirst(a.Run, b.Run) })
		out[job] = rs[:min(limit, len(rs))]
		for i, r := range out[job] {
			if r.Reason != "" {
				out[job][i].ReasonTeam = s.rows.Jobs[r.ReasonJob].Team
			}
		}
	}
	return out
}

func (s *Store) AllJobRuns(_ context.Context, limit int) (map[lineage.Ref][]store.JobRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runsOf(func(lineage.Ref) bool { return true }, limit), nil
}

// above is the key of r's parent, and false when r names none with its job.
func above(r store.Run) (merge.RunKey, bool) {
	return merge.RunKey{ID: r.Parent, Job: r.ParentJob}, r.Parent != "" && r.ParentJob.Name != ""
}

// climb reads the runs above r. It reports false when one of them is a run
// of the same job.
func (s *Store) climb(r store.Run) (store.JobRun, bool) {
	jr := store.JobRun{Run: r, Scheduled: r.NominalStart, Reason: r.Error}
	if r.NominalStart != nil {
		jr.ScheduledJob = r.Job
	}
	if r.Error != "" {
		jr.ReasonJob = r.Job
	}
	at := r
	for range store.MaxParents {
		k, named := above(at)
		p, ok := s.rows.Runs[k]
		if !named || !ok || k == (merge.RunKey{ID: r.ID, Job: r.Job}) {
			break
		}
		if p.Job == r.Job {
			return store.JobRun{}, false
		}
		if jr.Scheduled == nil && p.NominalStart != nil {
			jr.Scheduled, jr.ScheduledJob = p.NominalStart, p.Job
		}
		if jr.Reason == "" && r.Outcome == store.Failed && p.Error != "" {
			jr.Reason, jr.ReasonJob = p.Error, p.Job
		}
		at = p.Run
	}
	return jr, true
}

func (s *Store) Events(_ context.Context, limit int) ([]store.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []store.Event{}
	for _, e := range s.events {
		e.Raw = slices.Clone(e.Raw)
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b store.Event) int {
		return cmp.Or(b.ReceivedAt.Compare(a.ReceivedAt), cmp.Compare(b.Key, a.Key))
	})
	return out[:min(limit, len(out))], nil
}

func (s *Store) Prune(_ context.Context, now time.Time, keep store.Retention) (store.Pruned, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var p store.Pruned
	from, none := keep.EventsFrom(now)
	days := map[time.Time]bool{}
	for k, e := range s.events {
		if day := store.Day(e.ReceivedAt); none || day.Before(from) {
			delete(s.events, k)
			days[day] = true
		}
	}
	p.EventDays = int64(len(days))
	old := now.Add(-keep.Hops)
	p.Runs = s.pruneRuns(now.Add(-keep.Runs))
	named := map[store.HopRef]bool{}
	open := s.openStreams()
	for k, e := range s.rows.Edges {
		job, dataset := store.HopRef{Kind: store.JobHop, Ref: k.Job}, store.HopRef{Kind: store.DatasetHop, Ref: k.Dataset}
		if e.LastSeen.Before(old) && !open[k.Job] {
			delete(s.rows.Edges, k)
			s.changes.note(job, "")
			s.changes.note(dataset, "")
			p.Edges++
			continue
		}
		named[job], named[dataset] = true, true
	}
	for k, j := range s.rows.Jobs {
		hop := store.HopRef{Kind: store.JobHop, Ref: k}
		if !j.LastSeen.Before(old) || named[hop] || open[k] {
			continue
		}
		delete(s.rows.Jobs, k)
		s.changes.note(hop, "")
		p.Jobs++
		for rk := range s.rows.Runs {
			if rk.Job == k {
				delete(s.rows.Runs, rk) // not counted, as a cascade is not
				s.changes.note(hop, rk.ID)
			}
		}
	}
	for k, d := range s.rows.Datasets {
		hop := store.HopRef{Kind: store.DatasetHop, Ref: k}
		if d.LastSeen.Before(old) && !named[hop] {
			delete(s.rows.Datasets, k)
			s.changes.note(hop, "")
			p.Datasets++
		}
	}
	return p, nil
}

// runsByJob is every job's runs, newest first.
func (s *Store) runsByJob() map[lineage.Ref][]store.Run {
	of := map[lineage.Ref][]store.Run{}
	for _, r := range s.rows.Runs {
		of[r.Job] = append(of[r.Job], r.Run)
	}
	for _, rs := range of {
		slices.SortFunc(rs, newestFirst)
	}
	return of
}

// pruneRuns deletes the runs that started and ended before old, but for the
// newest of each job and those above another run. A run with neither time goes
// with its job, as Postgres's foreign key takes it.
func (s *Store) pruneRuns(old time.Time) (gone int64) {
	var due []merge.RunKey
	for job, rs := range s.runsByJob() {
		for _, r := range rs[min(store.KeptRuns, len(rs)):] {
			if t := latest(&r); !t.IsZero() && t.Before(old) {
				due = append(due, merge.RunKey{ID: r.ID, Job: job})
			}
		}
	}
	below := map[merge.RunKey]int{}
	parent := func(k merge.RunKey) (merge.RunKey, bool) {
		p, named := above(s.rows.Runs[k].Run)
		return p, named && p != k
	}
	for k := range s.rows.Runs {
		if p, named := parent(k); named {
			below[p]++
		}
	}
	// A run deleted may have been the last one below another.
	for again := true; again; {
		again = false
		due = slices.DeleteFunc(due, func(k merge.RunKey) bool {
			if below[k] > 0 {
				return false
			}
			if p, named := parent(k); named {
				below[p]--
			}
			delete(s.rows.Runs, k)
			s.changes.note(store.HopRef{Kind: store.JobHop, Ref: k.Job}, "")
			gone, again = gone+1, true
			return true
		})
	}
	return gone
}

// openStreams is the streams whose newest run has no end.
func (s *Store) openStreams() map[lineage.Ref]bool {
	open := map[lineage.Ref]bool{}
	for job, rs := range s.runsByJob() {
		if j, ok := s.rows.Jobs[job]; ok && j.Kind == store.Stream && rs[0].End == nil {
			open[job] = true
		}
	}
	return open
}

func (s *Store) Ping(context.Context) error { return nil }

func (s *Store) Close() {}

var _ store.Store = (*Store)(nil)
