// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package health

import (
	"strings"
	"time"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

// recentRuns is how many runs Facts.Recent holds at most.
const recentRuns = 14

// Facts are what judging needs of a job's outermost runs.
type Facts struct {
	Runs int
	// Newest is the newest run, and Ended the newest that has ended; its
	// End is nil when none has.
	Newest, Ended RunFacts
	// Completed is the latest end of a completed run.
	Completed *time.Time
	// Due is when the next run should end, before any tolerance.
	Due    time.Time
	HasDue bool
	// Rows tells whether a run reported the rows it wrote.
	Rows bool
	// Gap is the longest time between the ends of two runs in a row.
	Gap time.Duration
	// Recent are the last runs, newest first.
	Recent []RecentRun

	// engines are the Flink job IDs of the runs, each once. Ran compares
	// them, and nothing gives them all out.
	engines []string
}

// Clone is a copy of f that shares nothing which can be written.
func (f *Facts) Clone() *Facts {
	// One allocation holds all of it.
	c := &struct {
		Facts
		times  [5]time.Time
		rows   [2]int64
		recent [recentRuns]RecentRun
	}{Facts: *f}
	for i, t := range []**time.Time{&c.Newest.Start, &c.Newest.End, &c.Ended.Start, &c.Ended.End, &c.Completed} {
		if *t != nil {
			c.times[i] = **t
			*t = &c.times[i]
		}
	}
	for i, n := range []**int64{&c.Newest.Rows, &c.Ended.Rows} {
		if *n != nil {
			c.rows[i] = **n
			*n = &c.rows[i]
		}
	}
	if f.Recent != nil {
		c.Recent = append(c.recent[:0], f.Recent...)
	}
	return &c.Facts
}

// RunFacts is one run of a job.
type RunFacts struct {
	ID         string
	Start, End *time.Time
	Outcome    store.Outcome
	Rows       *int64
	// Reason is the Excerpt of the run's error. It is one space when the
	// error is blank, and empty without an error.
	Reason string
	// ReasonJob is the job whose run gave the error, and ReasonTeam the team
	// that owned it then.
	ReasonJob  lineage.Ref
	ReasonTeam string
	// EngineID is the ID the engine gave the run, as store.EngineID writes it.
	EngineID string
}

// RecentRun is a run as its bar shows it. Seconds is 0 when its start or
// its end is not known.
type RecentRun struct {
	Outcome store.Outcome
	Seconds int
}

func runFacts(run store.JobRun) RunFacts {
	f := RunFacts{ID: run.ID, Start: run.Start, End: run.End, Outcome: run.Outcome, Rows: run.Rows, ReasonJob: run.ReasonJob, ReasonTeam: run.ReasonTeam, EngineID: run.EngineID}
	if run.Reason != "" {
		if f.Reason = Excerpt(run.Reason); f.Reason == "" {
			f.Reason = " "
		}
	}
	return f
}

// excerpt is the run's error, empty when it is blank.
func (f RunFacts) excerpt() string { return strings.TrimSpace(f.Reason) }

// facts sums up runs, newest first, whose cadence is c.
func (r Rules) facts(c Cadence, runs []store.JobRun) *Facts {
	f := &Facts{Runs: len(runs)}
	if len(runs) == 0 {
		return f
	}
	f.Newest = runFacts(runs[0])
	f.Due, f.HasDue = r.Expected(c, runs)
	f.Recent = make([]RecentRun, 0, min(len(runs), recentRuns))
	engines := map[string]bool{}
	for i, run := range runs {
		if run.End != nil {
			if f.Ended.End == nil {
				f.Ended = runFacts(run)
			}
			if run.Outcome == store.Completed && (f.Completed == nil || run.End.After(*f.Completed)) {
				f.Completed = run.End
			}
			if i > 0 && runs[i-1].End != nil {
				f.Gap = max(f.Gap, runs[i-1].End.Sub(*run.End))
			}
		}
		f.Rows = f.Rows || run.Rows != nil
		if store.IsFlinkJob(run.EngineID) && !engines[run.EngineID] {
			engines[run.EngineID] = true
			f.engines = append(f.engines, run.EngineID)
		}
		if len(f.Recent) < recentRuns {
			recent := RecentRun{Outcome: run.Outcome}
			if run.Start != nil && run.End != nil {
				recent.Seconds = int(run.End.Sub(*run.Start).Seconds())
			}
			f.Recent = append(f.Recent, recent)
		}
	}
	return f
}
