// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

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
	Miss  Miss
	Found bool
	// Last is the time of the last write, nil when the catalog keeps
	// none; Added the rows it added, when the catalog counts them.
	Last  *time.Time
	Added *int64
	// EngineID and Engine name the writer: the engine's own ID for the
	// run, such as a Flink job ID, and the engine's name.
	EngineID, Engine string
	// Log is the time of every write the catalog keeps.
	Log []time.Time
	// Rewrites is how many kept snapshots only rewrote files.
	Rewrites int
}

// Snapshot judges a table by its last write and the jobs writing it. The
// write's time, rows and writer replace those of the runs; a table written
// by a stream, or by no known job, is due again by the times of its
// writes. When the catalog could not be read, the runs judge it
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
		v.NoAnswer = unanswered(true, read{fromCatalog, s.Miss})
		return v
	}
	if s.Last == nil {
		return unknown("no write", "Unknown", noWrite(s.Rewrites))
	}
	return r.table(writers, write{at: s.Last, by: writer(s, writers), added: s.Added}, s.Log, now)
}

// Neighbour judges another team's table by the catalog alone: its last
// write, and the times of the writes it keeps. own are the viewer's jobs
// writing it, which only name the writer. Without the catalog's answer the
// table is unknown, whatever the runs say.
func (r Rules) Neighbour(s Snapshots, own []Job, now time.Time) Verdict {
	switch {
	case !s.Asked:
		return unknown("", "Unknown", "another team's table is judged by the catalog alone, and it was not read")
	case s.Err != nil:
		v := unknown("", "Unknown", "another team's table is judged by the catalog alone; catalog unavailable: "+s.Err.Error())
		v.NoAnswer = unanswered(true, read{fromCatalog, s.Miss})
		return v
	case !s.Found:
		return unknown("", "Unknown", "another team's table is judged by the catalog alone, which has no such table")
	case s.Last == nil:
		return unknown("no write", "Unknown", noWrite(s.Rewrites))
	}
	v := r.table(nil, write{at: s.Last, by: writer(s, own), added: s.Added}, s.Log, now)
	v.Reason = strings.TrimPrefix(v.Reason, noWriter)
	return v
}

// writer names the job whose run has the write's engine ID, or else the
// engine.
func writer(s Snapshots, jobs []Job) string {
	if s.EngineID != "" {
		for _, j := range jobs {
			if j.Ran(s.EngineID) {
				return j.Name
			}
		}
	}
	return s.Engine
}

// Ran reports whether Flink gave a run of j this ID. The IDs of other engines
// never count.
func (j Job) Ran(engineID string) bool {
	return slices.ContainsFunc(j.facts().engines, func(id string) bool { return strings.EqualFold(id, engineID) })
}

// noWrite says why the catalog gives no last write.
func noWrite(rewrites int) string {
	if rewrites == 0 {
		return "the catalog holds no snapshot of it"
	}
	return "the catalog keeps no write of it, only " + count(rewrites, "snapshot") + " that rewrote files"
}

// noCadence says why n writes give no cadence, c being what they taught.
func (r Rules) noCadence(n int, c Cadence) string {
	if n < MinRuns {
		return fmt.Sprintf("%s kept, and a cadence takes %d", count(n, "write"), MinRuns)
	}
	if c.Missing == r.tooShort("runs") {
		return r.tooShort("writes")
	}
	return "its writes are too irregular to expect the next one"
}

// commits turns write times into completed runs, newest first, so that
// a cadence is learned from them as from a job without a schedule.
func commits(log []time.Time) []store.JobRun {
	times := slices.SortedFunc(slices.Values(log), func(a, b time.Time) int { return b.Compare(a) })
	runs := make([]store.JobRun, len(times))
	for i := range times {
		runs[i] = store.JobRun{Run: store.Run{Outcome: store.Completed, End: &times[i]}}
	}
	return runs
}
