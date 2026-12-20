// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package health

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/store"
)

// Snapshots is what the catalog answered about a table. Asked is false
// when it was not asked; Found is false when it has no such table.
type Snapshots struct {
	Asked bool
	Err   error
	Found bool
	// Last is the time of the current snapshot, nil when the table was
	// never written; Added the rows it added, when the catalog counts
	// them.
	Last  *time.Time
	Added *int64
	// EngineID and Engine name the writer: the engine's own ID for the
	// run, such as a Flink job ID, and the engine's name.
	EngineID, Engine string
	// Log is the time of every snapshot the catalog keeps.
	Log []time.Time
}

// Snapshot judges a table by its current snapshot and the jobs writing
// it. The snapshot's time, rows and writer replace those of the runs; a
// table written by a stream, or by no known job, is due again by the times
// of its snapshots. When the catalog could not be read, the runs judge it
// alone.
func (r Rules) Snapshot(s Snapshots, writers []Job, now time.Time) Verdict {
	if !s.Asked || (s.Err == nil && !s.Found) {
		return r.Table(writers, now)
	}
	if s.Err != nil {
		v := r.Table(writers, now)
		if v.State == journey.StateUnknown {
			v.Reason = strings.TrimPrefix(v.Reason+"; catalog unavailable: "+s.Err.Error(), "; ")
		}
		return v
	}
	if s.Last == nil {
		return unknown("no write", "Unknown", "the catalog holds no snapshot of it")
	}
	return r.table(writers, write{at: s.Last, by: writer(s, writers), added: s.Added}, s.Log, now)
}

// Neighbour judges another team's table by the catalog alone: its current
// snapshot, and the times of those it keeps. own are the viewer's jobs
// writing it, which only name the writer. Without the catalog's answer the
// table is unknown, whatever the runs say.
func (r Rules) Neighbour(s Snapshots, own []Job, now time.Time) Verdict {
	switch {
	case !s.Asked:
		return unknown("", "Unknown", "another team's table is judged by the catalog alone, and it was not read")
	case s.Err != nil:
		return unknown("", "Unknown", "another team's table is judged by the catalog alone; catalog unavailable: "+s.Err.Error())
	case !s.Found:
		return unknown("", "Unknown", "another team's table is judged by the catalog alone, which has no such table")
	case s.Last == nil:
		return unknown("no write", "Unknown", "the catalog holds no snapshot of it")
	}
	v := r.table(nil, write{at: s.Last, by: writer(s, own), added: s.Added}, s.Log, now)
	v.Reason = strings.TrimPrefix(v.Reason, noWriter)
	return v
}

// writer names the job whose run has the snapshot's engine ID, or else the
// engine.
func writer(s Snapshots, jobs []Job) string {
	if s.EngineID != "" {
		for _, j := range jobs {
			for _, run := range j.Runs {
				if strings.EqualFold(run.EngineID, s.EngineID) {
					return j.Name
				}
			}
		}
	}
	return s.Engine
}

// noCadence says why n snapshots give no cadence.
func noCadence(n int) string {
	if n < MinRuns {
		return fmt.Sprintf("%s kept, and a cadence takes %d", count(n, "snapshot"), MinRuns)
	}
	return "its snapshots are too irregular to expect the next one"
}

// commits turns snapshot times into completed runs, newest first, so that
// a cadence is learned from them as from a job without a schedule.
func commits(log []time.Time) []store.JobRun {
	times := slices.SortedFunc(slices.Values(log), func(a, b time.Time) int { return b.Compare(a) })
	runs := make([]store.JobRun, len(times))
	for i := range times {
		runs[i] = store.JobRun{Run: store.Run{Outcome: store.Completed, End: &times[i]}}
	}
	return runs
}
