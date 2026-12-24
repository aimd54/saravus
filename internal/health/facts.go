// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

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
	// Engines are the IDs engines gave the runs, each once.
	Engines []string
	// Recent are the last runs, newest first.
	Recent []RecentRun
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
	// ReasonJob is the job whose run gave the error.
	ReasonJob lineage.Ref
}

// RecentRun is a run as its bar shows it. Seconds is 0 when its start or
// its end is not known.
type RecentRun struct {
	Outcome store.Outcome
	Seconds int
}

func runFacts(run store.JobRun) RunFacts {
	f := RunFacts{ID: run.ID, Start: run.Start, End: run.End, Outcome: run.Outcome, Rows: run.Rows, ReasonJob: run.ReasonJob}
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
		if run.EngineID != "" && !engines[run.EngineID] {
			engines[run.EngineID] = true
			f.Engines = append(f.Engines, run.EngineID)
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
