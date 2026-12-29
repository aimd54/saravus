// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package merge folds accepted events into rows. The memory store keeps the
// rows; the Postgres store folds a group of events into one row each before
// it writes them.
package merge

import (
	"cmp"
	"time"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
)

// Owner is the team that owns a job, and the listed sender that first
// recorded it, empty for any other.
type Owner struct{ Team, Sender string }

// Job is a job with its owner's sender, and the time of the event its kind
// and integration come from, zero when no event gave them.
type Job struct {
	store.Job
	Sender string
	KindAt time.Time
}

// Owner is the job's owner.
func (j *Job) Owner() Owner { return Owner{j.Team, j.Sender} }

// Run is a run with the event times its parent, nominal start and engine ID
// came from.
type Run struct {
	store.Run
	ParentAt, NominalAt, EngineAt time.Time
}

// RunKey is a run's identity.
type RunKey struct {
	ID  string
	Job lineage.Ref
}

// EdgeKey is an edge's identity.
type EdgeKey struct {
	Job, Dataset lineage.Ref
	Access       store.Access
}

// Rows are what events left. It is not safe for concurrent use.
type Rows struct {
	Datasets map[lineage.Ref]*store.Dataset
	Jobs     map[lineage.Ref]*Job
	Edges    map[EdgeKey]*store.Edge
	Runs     map[RunKey]*Run
	// Owners are the owners of jobs recorded elsewhere, which Jobs lacks
	// until an event names them.
	Owners map[lineage.Ref]Owner
}

// New returns no rows.
func New() *Rows {
	return &Rows{
		Datasets: map[lineage.Ref]*store.Dataset{}, Jobs: map[lineage.Ref]*Job{}, Edges: map[EdgeKey]*store.Edge{},
		Runs: map[RunKey]*Run{}, Owners: map[lineage.Ref]Owner{},
	}
}

// owner is who owns r's job: a new job is its first event's own.
func (w *Rows) owner(r store.Record) Owner {
	if j, ok := w.Jobs[r.Job.Ref]; ok {
		return j.Owner()
	}
	if o, ok := w.Owners[r.Job.Ref]; ok {
		return o
	}
	return Owner{r.Team, r.JobSender()}
}

// Allow gives ErrClaimed for an event that may not write to its job.
func (w *Rows) Allow(r store.Record) error {
	if r.Job == nil {
		return nil
	}
	if o := w.owner(r); !r.MayWrite(o.Team, o.Sender) {
		return store.ErrClaimed
	}
	return nil
}

// Micros is t to the microsecond, as Postgres keeps it.
func Micros(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

func microsp(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := Micros(*t)
	return &v
}

// Apply merges an event that Allow let through.
func (w *Rows) Apply(r store.Record) {
	t, minute := Micros(r.Time), store.Minute(r.Time)
	for _, d := range r.Datasets {
		cur, ok := w.Datasets[d.Ref]
		if !ok {
			cur = &store.Dataset{Ref: d.Ref, Team: d.Team, Topic: d.Topic, FirstSeen: t, LastSeen: minute}
			w.Datasets[d.Ref] = cur
		}
		if cmp.Or(minute.Compare(cur.LastSeen), byOwner(d, *cur)) > 0 {
			cur.Team, cur.Topic = d.Team, d.Topic
		}
		cur.FirstSeen, cur.LastSeen = minT(cur.FirstSeen, t), maxT(cur.LastSeen, minute)
	}
	if r.Job != nil {
		w.applyJob(r, t, minute)
	}
	if r.Run != nil {
		w.applyRun(r.Job.Ref, *r.Run, t)
	}
}

func (w *Rows) applyJob(r store.Record, t, minute time.Time) {
	j, ok := w.Jobs[r.Job.Ref]
	if !ok {
		o := w.owner(r)
		j = &Job{Job: store.Job{Ref: r.Job.Ref, Team: o.Team, Kind: store.Batch, FirstSeen: t, LastSeen: minute}, Sender: o.Sender}
		w.Jobs[r.Job.Ref] = j
	}
	if j.Team == owner.Unowned {
		j.Team = r.Team
	}
	if r.Job.Kind != "" && cmp.Or(t.Compare(j.KindAt),
		cmp.Compare(r.Job.Kind, j.Kind), cmp.Compare(r.Job.Integration, j.Integration)) > 0 {
		j.Kind, j.Integration, j.KindAt = r.Job.Kind, r.Job.Integration, t
	}
	j.FirstSeen, j.LastSeen = minT(j.FirstSeen, t), maxT(j.LastSeen, minute)
	for _, e := range r.Edges {
		k := EdgeKey{r.Job.Ref, e.Dataset, e.Access}
		cur, ok := w.Edges[k]
		if !ok {
			cur = &store.Edge{Job: k.Job, Dataset: k.Dataset, Access: k.Access, FirstSeen: t, LastSeen: t}
			w.Edges[k] = cur
		}
		cur.FirstSeen, cur.LastSeen = minT(cur.FirstSeen, t), maxT(cur.LastSeen, t)
	}
}

func (w *Rows) applyRun(job lineage.Ref, u store.RunUpdate, t time.Time) {
	k := RunKey{u.ID, job}
	run, ok := w.Runs[k]
	if !ok {
		run = &Run{Run: store.Run{ID: u.ID, Job: job}}
		w.Runs[k] = run
	}
	if u.Parent != "" && (run.Parent == "" || cmp.Or(t.Compare(run.ParentAt), cmp.Compare(u.Parent, run.Parent),
		cmp.Compare(u.ParentJob.Namespace, run.ParentJob.Namespace), cmp.Compare(u.ParentJob.Name, run.ParentJob.Name)) > 0) {
		run.Parent, run.ParentJob, run.ParentAt = u.Parent, u.ParentJob, t
	}
	if n := microsp(u.NominalStart); n != nil && (run.NominalStart == nil || cmp.Or(t.Compare(run.NominalAt), n.Compare(*run.NominalStart)) > 0) {
		run.NominalStart, run.NominalAt = n, t
	}
	if u.EngineID != "" && (run.EngineID == "" || cmp.Or(t.Compare(run.EngineAt), cmp.Compare(u.EngineID, run.EngineID)) > 0) {
		run.EngineID, run.EngineAt = u.EngineID, t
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
