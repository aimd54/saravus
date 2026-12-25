// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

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
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
)

// recordedJob is a recorded job with the listed sender that first recorded
// it, empty for any other, and the time of the event its kind and
// integration come from, zero when no event gave them.
type recordedJob struct {
	store.Job
	sender string
	kindAt time.Time
}

// recordedRun is a recorded run with the event times its parent, nominal
// start and engine ID came from.
type recordedRun struct {
	store.Run
	parentAt, nominalAt, engineAt time.Time
}

// runKey is a run's identity.
type runKey struct {
	id  string
	job lineage.Ref
}

type edgeKey struct {
	job, dataset lineage.Ref
	access       store.Access
}

// Store is safe for concurrent use.
type Store struct {
	mu       sync.Mutex
	events   map[string]store.Event
	datasets map[lineage.Ref]*store.Dataset
	jobs     map[lineage.Ref]*recordedJob
	edges    map[edgeKey]*store.Edge
	runs     map[runKey]*recordedRun
	changes  changes
}

// New returns an empty store.
func New() *Store {
	return &Store{
		events: map[string]store.Event{}, datasets: map[lineage.Ref]*store.Dataset{},
		jobs: map[lineage.Ref]*recordedJob{}, edges: map[edgeKey]*store.Edge{},
		runs: map[runKey]*recordedRun{}, changes: newChanges(),
	}
}

func us(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

func usp(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := us(*t)
	return &v
}

func (s *Store) Record(_ context.Context, r store.Record) (bool, error) {
	if err := r.Check(); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Job != nil {
		// A new job is its first event's own.
		team, sender := r.Team, r.JobSender()
		if j, ok := s.jobs[r.Job.Ref]; ok {
			team, sender = j.Team, j.sender
		}
		if !r.MayWrite(team, sender) {
			return false, store.ErrClaimed
		}
	}
	if _, ok := s.events[r.Key]; ok {
		return false, nil
	}
	t, minute := us(r.Time), store.Minute(r.Time)
	// Checks are done; nothing below fails.
	for _, d := range r.Datasets {
		cur, ok := s.datasets[d.Ref]
		if !ok {
			cur = &store.Dataset{Ref: d.Ref, Team: d.Team, Topic: d.Topic, FirstSeen: t, LastSeen: minute}
			s.datasets[d.Ref] = cur
		}
		if cmp.Or(minute.Compare(cur.LastSeen), byOwner(d, *cur)) > 0 {
			cur.Team, cur.Topic = d.Team, d.Topic
		}
		cur.FirstSeen, cur.LastSeen = minT(cur.FirstSeen, t), maxT(cur.LastSeen, minute)
	}
	if r.Job != nil {
		j, ok := s.jobs[r.Job.Ref]
		if !ok {
			j = &recordedJob{Job: store.Job{Ref: r.Job.Ref, Team: r.Team, Kind: store.Batch, FirstSeen: t, LastSeen: minute}, sender: r.JobSender()}
			s.jobs[r.Job.Ref] = j
		}
		if j.Team == owner.Unowned {
			j.Team = r.Team
		}
		if r.Job.Kind != "" && cmp.Or(t.Compare(j.kindAt),
			cmp.Compare(r.Job.Kind, j.Kind), cmp.Compare(r.Job.Integration, j.Integration)) > 0 {
			j.Kind, j.Integration, j.kindAt = r.Job.Kind, r.Job.Integration, t
		}
		j.FirstSeen, j.LastSeen = minT(j.FirstSeen, t), maxT(j.LastSeen, minute)
		for _, e := range r.Edges {
			k := edgeKey{r.Job.Ref, e.Dataset, e.Access}
			cur, ok := s.edges[k]
			if !ok {
				cur = &store.Edge{Job: k.job, Dataset: k.dataset, Access: k.access, FirstSeen: t, LastSeen: t}
				s.edges[k] = cur
			}
			cur.FirstSeen, cur.LastSeen = minT(cur.FirstSeen, t), maxT(cur.LastSeen, t)
		}
	}
	if r.Run != nil {
		s.applyRun(r.Job.Ref, *r.Run, t)
	}
	s.events[r.Key] = store.Event{Key: r.Key, ReceivedAt: us(r.ReceivedAt), Time: t, Sender: r.Sender, Team: r.Team, Raw: slices.Clone(r.Raw)}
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

func (s *Store) applyRun(job lineage.Ref, u store.RunUpdate, t time.Time) {
	k := runKey{u.ID, job}
	run, ok := s.runs[k]
	if !ok {
		run = &recordedRun{Run: store.Run{ID: u.ID, Job: job}}
		s.runs[k] = run
	}
	if u.Parent != "" && (run.Parent == "" || cmp.Or(t.Compare(run.parentAt), cmp.Compare(u.Parent, run.Parent),
		cmp.Compare(u.ParentJob.Namespace, run.ParentJob.Namespace), cmp.Compare(u.ParentJob.Name, run.ParentJob.Name)) > 0) {
		run.Parent, run.ParentJob, run.parentAt = u.Parent, u.ParentJob, t
	}
	if n := usp(u.NominalStart); n != nil && (run.NominalStart == nil || cmp.Or(t.Compare(run.nominalAt), n.Compare(*run.NominalStart)) > 0) {
		run.NominalStart, run.nominalAt = n, t
	}
	if u.EngineID != "" && (run.EngineID == "" || cmp.Or(t.Compare(run.engineAt), cmp.Compare(u.EngineID, run.EngineID)) > 0) {
		run.EngineID, run.engineAt = u.EngineID, t
	}
	switch u.Type {
	case lineage.Start:
		if run.Start == nil || t.Before(*run.Start) {
			run.Start = &t
		}
	case lineage.Complete, lineage.Fail, lineage.Abort:
		outcome := map[lineage.Type]store.Outcome{lineage.Complete: store.Completed, lineage.Fail: store.Failed, lineage.Abort: store.Aborted}[u.Type]
		end := store.Run{End: &t, Outcome: outcome, Error: u.Error, Rows: u.Rows}
		if run.End == nil || byEnd(end, run.Run) > 0 {
			run.End, run.Outcome, run.Error, run.Rows = end.End, end.Outcome, end.Error, end.Rows
		}
	}
}

// byOwner orders what two events of one minute say of a dataset: a team
// over none, then by value.
func byOwner(a, b store.Dataset) int {
	return cmp.Or(compareBool(a.Team != owner.Unowned, b.Team != owner.Unowned),
		cmp.Compare(a.Team, b.Team), compareBool(a.Topic, b.Topic))
}

// byEnd orders two ends of a run, the one to keep last: a FAIL or an ABORT
// over a COMPLETE, then the later one, then by value.
func byEnd(a, b store.Run) int {
	return cmp.Or(compareBool(a.Outcome != store.Completed, b.Outcome != store.Completed),
		a.End.Compare(*b.End), cmp.Compare(a.Outcome, b.Outcome), cmp.Compare(a.Error, b.Error), byRows(a.Rows, b.Rows))
}

// byRows orders any count over none.
func byRows(a, b *int64) int {
	if a == nil || b == nil {
		return compareBool(a != nil, b != nil)
	}
	return cmp.Compare(*a, *b)
}

// compareBool orders false before true, as Postgres does.
func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

func minT(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func maxT(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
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
	for _, d := range s.datasets {
		if dataset(d.Ref) {
			g.Datasets = append(g.Datasets, *d)
		}
	}
	for _, j := range s.jobs {
		if job(j.Ref) {
			g.Jobs = append(g.Jobs, j.Job)
		}
	}
	for _, e := range s.edges {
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
	owners := make(map[store.HopRef]string, len(s.datasets)+len(s.jobs))
	for r, d := range s.datasets {
		owners[store.HopRef{Kind: store.DatasetHop, Ref: r}] = d.Team
	}
	for r, j := range s.jobs {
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
			if j, ok := s.jobs[r.Ref]; ok {
				out[r] = j.Team
			}
		} else if d, ok := s.datasets[r.Ref]; ok {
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

// latest is the time a run is ordered and pruned by.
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

func (s *Store) Runs(_ context.Context, job lineage.Ref, limit int) ([]store.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []store.Run{}
	for _, r := range s.runs {
		if r.Job == job {
			out = append(out, r.Run)
		}
	}
	slices.SortFunc(out, func(a, b store.Run) int { return cmp.Or(started(b).Compare(started(a)), cmp.Compare(b.ID, a.ID)) })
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
	for _, r := range s.runs {
		if !wanted(r.Job) {
			continue
		}
		if jr, outermost := s.climb(r.Run); outermost {
			out[r.Job] = append(out[r.Job], jr)
		}
	}
	for job, rs := range out {
		slices.SortFunc(rs, func(a, b store.JobRun) int {
			return cmp.Or(started(b.Run).Compare(started(a.Run)), cmp.Compare(b.ID, a.ID))
		})
		out[job] = rs[:min(limit, len(rs))]
		for i, r := range out[job] {
			if r.Reason != "" {
				out[job][i].ReasonTeam = s.jobs[r.ReasonJob].Team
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
func above(r store.Run) (runKey, bool) {
	return runKey{r.Parent, r.ParentJob}, r.Parent != "" && r.ParentJob.Name != ""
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
		p, ok := s.runs[k]
		if !named || !ok || k == (runKey{r.ID, r.Job}) {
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

func (s *Store) Prune(_ context.Context, now time.Time) (store.Pruned, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var p store.Pruned
	raw, old := now.Add(-store.RawRetention), now.Add(-store.RunRetention)
	for k, e := range s.events {
		if e.ReceivedAt.Before(raw) {
			delete(s.events, k)
			p.Events++
		}
	}
	for k, r := range s.runs {
		// A run with neither time goes with its job, as Postgres's
		// foreign key takes it.
		if t := latest(&r.Run); !t.IsZero() && t.Before(old) {
			delete(s.runs, k)
			s.changes.note(store.HopRef{Kind: store.JobHop, Ref: r.Job}, k.id)
			p.Runs++
		}
	}
	named := map[lineage.Ref]bool{}
	for k, e := range s.edges {
		if e.LastSeen.Before(old) {
			delete(s.edges, k)
			s.changes.note(store.HopRef{Kind: store.JobHop, Ref: k.job}, "")
			s.changes.note(store.HopRef{Kind: store.DatasetHop, Ref: k.dataset}, "")
			p.Edges++
			continue
		}
		named[e.Job], named[e.Dataset] = true, true
	}
	for k, j := range s.jobs {
		if j.LastSeen.Before(old) && !named[k] {
			delete(s.jobs, k)
			s.changes.note(store.HopRef{Kind: store.JobHop, Ref: k}, "")
			p.Jobs++
			for rk := range s.runs {
				if rk.job == k {
					delete(s.runs, rk) // not counted, as a cascade is not
					s.changes.note(store.HopRef{Kind: store.JobHop, Ref: k}, rk.id)
				}
			}
		}
	}
	for k, d := range s.datasets {
		if d.LastSeen.Before(old) && !named[k] {
			delete(s.datasets, k)
			s.changes.note(store.HopRef{Kind: store.DatasetHop, Ref: k}, "")
			p.Datasets++
		}
	}
	return p, nil
}

func (s *Store) Ping(context.Context) error { return nil }

func (s *Store) Close() {}

var _ store.Store = (*Store)(nil)
