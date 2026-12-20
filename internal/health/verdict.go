// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package health

import (
	"cmp"
	"slices"
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/store"
)

// viewedWithin is how old a dashboard's last view may be and still count.
const viewedWithin = 24 * time.Hour

// Verdict is a hop's state with its figure and the words for it. An
// unknown hop's figure is short or empty, since "unknown" takes most of a
// card's line.
type Verdict struct {
	State          journey.State
	Figure         journey.Figure
	Status, Reason string
}

// Job is a job with its outermost runs, newest first, and its cadence.
type Job struct {
	Name    string
	Kind    store.JobKind
	Runs    []store.JobRun
	Cadence Cadence
}

// NewJob learns the cadence of a job's runs. Only a batch job has one.
func (r Rules) NewJob(name string, kind store.JobKind, runs []store.JobRun) Job {
	j := Job{Name: name, Kind: kind, Runs: runs}
	if kind == store.Batch {
		j.Cadence = r.Learn(runs)
	}
	return j
}

func unknown(figure, status, reason string) Verdict {
	return Verdict{State: journey.StateUnknown, Figure: journey.Figure{Text: figure}, Status: status, Reason: reason}
}

// Topic is the verdict on a topic, which lineage alone cannot judge.
func Topic() Verdict {
	return unknown("no metrics", "Unknown", "a topic is judged by its consumers' lag, and no metrics are read")
}

// ended is the newest run that has ended.
func (j Job) ended() (store.JobRun, bool) {
	for _, run := range j.Runs {
		if run.End != nil {
			return run, true
		}
	}
	return store.JobRun{}, false
}

// streaming reports whether the job is a stream whose newest run has not
// ended.
func (j Job) streaming() bool {
	return j.Kind == store.Stream && len(j.Runs) > 0 && j.Runs[0].End == nil
}

// failed reports whether the newest run that ended did not complete. A
// stream started again has left its failure behind.
func (j Job) failed() bool {
	run, ok := j.ended()
	return ok && run.Outcome != store.Completed && !j.streaming()
}

// Job judges a job by its runs. A failure stands until a run completes,
// so a retry under way does not hide it.
func (r Rules) Job(j Job, now time.Time) Verdict {
	if len(j.Runs) == 0 {
		return unknown("no run", "Unknown", "no run has been recorded")
	}
	last, ended := j.ended()
	if j.failed() {
		word := "Failed"
		if last.Outcome == store.Aborted {
			word = "Aborted"
		}
		return Verdict{State: journey.StateFailed, Figure: journey.Figure{Text: r.clock(*last.End, now)},
			Status: word + " at " + r.stamp(*last.End), Reason: cmp.Or(Excerpt(last.Reason), "its run gave no error message")}
	}
	switch j.Kind {
	case store.Stream:
		if j.streaming() {
			return unknown("", "Started, with no end recorded", "a stream is judged by its metrics, and none are read")
		}
		return unknown("ended", "Ended at "+r.stamp(*last.End), "the stream completed and nothing has run since")
	case store.Dashboard:
		return r.dashboard(last, ended, now)
	}
	return r.batch(j, last, ended, now)
}

func (r Rules) dashboard(last store.JobRun, ended bool, now time.Time) Verdict {
	if !ended {
		return unknown("not viewed", "Unknown", "no view has been recorded")
	}
	v := Verdict{State: journey.StateOK, Figure: journey.Figure{Text: "viewed", Since: last.End},
		Status: "Viewed at " + r.stamp(*last.End)}
	if now.Sub(*last.End) > viewedWithin {
		v.State, v.Figure.Text, v.Reason = journey.StateUnknown, "", "not viewed in the last "+span(viewedWithin)
	}
	return v
}

func (r Rules) batch(j Job, last store.JobRun, ended bool, now time.Time) Verdict {
	if newest := j.Runs[0]; newest.End == nil && newest.Start != nil && j.Cadence.Longest > 0 {
		if lasted := now.Sub(*newest.Start); lasted > j.Cadence.Longest {
			return Verdict{State: journey.StateLate, Figure: journey.Figure{Text: "running"},
				Status: "Late: running for " + span(lasted), Reason: "it usually lasts " + span(j.Cadence.Length)}
		}
	}
	if !ended {
		return unknown("running", "Started, with no end recorded", "no run has ended yet")
	}
	status := "Completed at " + r.stamp(*last.End)
	due, ok := r.Expected(j.Cadence, j.Runs)
	switch {
	case !ok:
		return unknown("", status, cmp.Or(j.Cadence.Missing, "no schedule to count from"))
	case now.After(due.Add(j.Cadence.Tolerance)):
		return Verdict{State: journey.StateLate, Figure: journey.Figure{Text: "due " + r.clock(due, now)},
			Status: "Late: expected by " + r.stamp(due), Reason: "the last run completed at " + r.stamp(*last.End)}
	}
	return Verdict{State: journey.StateOK, Figure: journey.Figure{Text: "ended", Since: last.End}, Status: status}
}

// writers are the jobs whose runs tell when a table was written: those
// that have reported rows, if any has, since a job that only creates the
// table completes without writing to it.
func writers(jobs []Job) []Job {
	var counted []Job
	for _, j := range jobs {
		for _, run := range j.Runs {
			if run.Rows != nil {
				counted = append(counted, j)
				break
			}
		}
	}
	if counted != nil {
		return counted
	}
	return jobs
}

// Table judges a table by the jobs writing it: late once one of them is
// past due, whether it failed or never ran, and ok when a job with a
// cadence is on time.
func (r Rules) Table(jobs []Job, now time.Time) Verdict {
	if len(jobs) == 0 {
		return unknown("no writer", "Unknown", "no job has been seen writing it")
	}
	var w write
	for _, j := range writers(jobs) {
		for _, run := range j.Runs {
			if run.Outcome == store.Completed && run.End != nil && (w.at == nil || run.End.After(*w.at)) {
				w.at, w.by = run.End, j.Name
			}
		}
	}
	if w.at == nil {
		return unknown("no write", "Unknown", "no run that writes it has completed")
	}
	return r.table(jobs, w, nil, now)
}

// noWriter starts the reason of a table without a known writer whose
// snapshots give no cadence.
const noWriter = "no job has been seen writing it: "

// write is a table's last write: when, by whom, and how many rows it
// added when that is known.
type write struct {
	at    *time.Time
	by    string
	added *int64
}

func (r Rules) written(w write) string {
	s := "Written at " + r.stamp(*w.at)
	if w.by != "" {
		s += " by " + w.by
	}
	if w.added != nil {
		s += ", " + count(int(*w.added), "row") + " added"
	}
	return s
}

// table judges a table written last by w. The batch jobs among its
// writers say when the next write is due, and so does log, the times of
// its writes, when a stream writes it or no job is known to.
func (r Rules) table(jobs []Job, w write, log []time.Time, now time.Time) Verdict {
	var overdue time.Time
	var waiting string
	onTime := false
	expect := func(name string, due time.Time, ok bool, tolerance time.Duration) {
		switch {
		case !ok:
		case !now.After(due.Add(tolerance)):
			onTime = true
		case overdue.IsZero() || due.Before(overdue):
			overdue, waiting = due, name
		}
	}
	for _, j := range writers(jobs) {
		if j.Kind == store.Batch {
			due, ok := r.Expected(j.Cadence, j.Runs)
			expect(j.Name, due, ok, j.Cadence.Tolerance)
		}
	}
	missing := "no job writing it has a cadence, so nothing says when the next write is due"
	stream := slices.IndexFunc(jobs, func(j Job) bool { return j.Kind == store.Stream })
	if len(jobs) == 0 || stream >= 0 && len(log) > 0 {
		runs := commits(log)
		c := r.Learn(runs)
		due, ok := r.Expected(c, runs)
		name := ""
		if stream >= 0 {
			name = jobs[stream].Name
		} else {
			missing = noWriter + noCadence(len(log))
		}
		expect(name, due, ok, c.Tolerance)
	}
	if !overdue.IsZero() {
		status := "Late: expected by " + r.stamp(overdue)
		if waiting != "" {
			status += " from " + waiting
		}
		return Verdict{State: journey.StateLate, Figure: journey.Figure{Text: "due " + r.clock(overdue, now)},
			Status: status, Reason: r.written(w)}
	}
	v := Verdict{State: journey.StateOK, Figure: journey.Figure{Text: "written", Since: w.at}, Status: r.written(w)}
	if !onTime {
		v.State, v.Figure.Text, v.Reason = journey.StateUnknown, "", missing
	}
	return v
}

// Faded reports whether an edge last seen at seen is no longer drawn. A
// stream names its datasets when it starts, so its edges stay while it
// runs. A dashboard names them when viewed, so its edges fade only once it
// has been viewed for that long without them.
func (r Rules) Faded(j Job, seen, now time.Time) bool {
	if j.streaming() {
		return false
	}
	if last, ok := j.ended(); ok && j.Kind == store.Dashboard {
		now = *last.End
	}
	every := j.Cadence.Every
	if every == 0 {
		// Without a cadence, the longest time between two runs.
		for i := 1; i < len(j.Runs); i++ {
			if a, b := j.Runs[i].End, j.Runs[i-1].End; a != nil && b != nil {
				every = max(every, b.Sub(*a))
			}
		}
	}
	return now.Sub(seen) > max(2*every, r.FadeAfter)
}

// Flow is what an edge of j shows: a missing write after a failure, and
// data flowing when a run completed within the last refresh.
func (j Job) Flow(a store.Access, now time.Time, refresh time.Duration) journey.Flow {
	last, ended := j.ended()
	if !ended {
		return journey.FlowIdle
	}
	if j.failed() && a == store.Writes {
		return journey.FlowMissing
	}
	if last.Outcome == store.Completed && now.Sub(*last.End) <= refresh {
		return journey.FlowFlowing
	}
	return journey.FlowIdle
}
