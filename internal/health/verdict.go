// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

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
	// NoAnswer are the live reads that have no answer.
	NoAnswer []journey.NoAnswer
}

// Job is a job with its cadence and what is known of its outermost runs.
type Job struct {
	Name    string
	Kind    store.JobKind
	Cadence Cadence
	// Facts may be shared between jobs, and is never changed once made. It
	// is nil for a job nothing is known of.
	Facts *Facts
	// Unread is true when nobody has read the job's runs, so that nothing
	// said of them counts.
	Unread bool
}

// NewJob learns the cadence of a job from its runs, newest first, and sums
// them up. Only a batch job has a cadence.
func (r Rules) NewJob(name string, kind store.JobKind, runs []store.JobRun) Job {
	j := Job{Name: name, Kind: kind}
	if kind == store.Batch {
		j.Cadence = r.Learn(runs)
	}
	j.Facts = r.facts(j.Cadence, runs)
	return j
}

var noFacts Facts

// facts is never nil.
func (j Job) facts() *Facts {
	if j.Facts == nil {
		return &noFacts
	}
	return j.Facts
}

func unknown(figure, status, reason string) Verdict {
	return Verdict{State: journey.StateUnknown, Figure: journey.Figure{Text: figure}, Status: status, Reason: reason}
}

// notRead is the figure of a hop whose runs, or whose writer's, nobody has
// read.
const notRead = "not read"

// Unread is the verdict on a hop of which only the name is known.
func Unread() Verdict { return unknown(notRead, "Unknown", "it has not been read yet") }

// unread reports whether the runs of one of the jobs are not known, and says
// so.
func unread(jobs []Job) (reason string, some bool) {
	i := slices.IndexFunc(jobs, func(j Job) bool { return j.Unread })
	if i < 0 {
		return "", false
	}
	return "the runs of " + jobs[i].Name + " have not been read yet", true
}

// Topic is the verdict on a topic, which lineage alone cannot judge.
func Topic() Verdict {
	return unknown("no metrics", "Unknown", "a topic is judged by its consumers' lag, and no metrics are read")
}

// streaming reports whether the job is a stream whose newest run has not
// ended.
func (j Job) streaming() bool {
	f := j.facts()
	return j.Kind == store.Stream && f.Runs > 0 && f.Newest.End == nil
}

// Failed reports whether the newest run that ended did not complete. A
// stream started again has left its failure behind.
func (j Job) Failed() bool {
	last := j.facts().Ended
	return last.End != nil && last.Outcome != store.Completed && !j.streaming()
}

// overruns is when the newest run has lasted longer than it may.
func (j Job) overruns() (at time.Time, ok bool) {
	newest := j.facts().Newest
	if newest.End != nil || newest.Start == nil || j.Cadence.Longest <= 0 {
		return time.Time{}, false
	}
	return newest.Start.Add(j.Cadence.Longest), true
}

// LateAfter is when the job turns late; ok is false when it never does. A
// job that has failed stays failed.
func (r Rules) LateAfter(j Job) (at time.Time, ok bool) {
	if j.Kind == store.Stream || j.Kind == store.Dashboard || j.Failed() {
		return time.Time{}, false
	}
	at, ok = j.overruns()
	if f := j.facts(); f.HasDue {
		if due := f.Due.Add(j.Cadence.Tolerance); !ok || due.Before(at) {
			at, ok = due, true
		}
	}
	return at, ok
}

// Job judges a job by its runs. A failure stands until a run completes,
// so a retry under way does not hide it.
func (r Rules) Job(j Job, now time.Time) Verdict {
	f := j.facts()
	if j.Unread {
		return unknown(notRead, "Unknown", "its runs have not been read yet")
	}
	if f.Runs == 0 {
		return unknown("no run", "Unknown", "no run has been recorded")
	}
	last := f.Ended
	if j.Failed() {
		word := "Failed"
		if last.Outcome == store.Aborted {
			word = "Aborted"
		}
		return Verdict{State: journey.StateFailed, Figure: journey.Figure{Text: r.clock(*last.End, now)},
			Status: word + " at " + r.stamp(*last.End), Reason: cmp.Or(last.excerpt(), "its run gave no error message")}
	}
	switch j.Kind {
	case store.Stream:
		if j.streaming() {
			return unknown("", "Started, with no end recorded", "a stream is judged by its metrics, and none are read")
		}
		return unknown("ended", "Ended at "+r.stamp(*last.End), "the stream completed and nothing has run since")
	case store.Dashboard:
		return r.dashboard(last, now)
	}
	return r.batch(j, now)
}

func (r Rules) dashboard(last RunFacts, now time.Time) Verdict {
	if last.End == nil {
		return unknown("not viewed", "Unknown", "no view has been recorded")
	}
	v := Verdict{State: journey.StateOK, Figure: journey.Figure{Text: "viewed", Since: last.End},
		Status: "Viewed at " + r.stamp(*last.End)}
	if now.Sub(*last.End) > viewedWithin {
		v.State, v.Figure.Text, v.Reason = journey.StateUnknown, "", "not viewed in the last "+span(viewedWithin)
	}
	return v
}

func (r Rules) batch(j Job, now time.Time) Verdict {
	if at, ok := r.LateAfter(j); ok && now.After(at) {
		return r.late(j, now)
	}
	last := j.facts().Ended
	if last.End == nil {
		return unknown("running", "Started, with no end recorded", "no run has ended yet")
	}
	status := "Completed at " + r.stamp(*last.End)
	if !j.facts().HasDue {
		return unknown("", status, cmp.Or(j.Cadence.Missing, "no schedule to count from"))
	}
	return Verdict{State: journey.StateOK, Figure: journey.Figure{Text: "ended", Since: last.End}, Status: status}
}

// late says why a batch job is late: its newest run lasts too long, or no
// run has ended in time.
func (r Rules) late(j Job, now time.Time) Verdict {
	f := j.facts()
	if at, ok := j.overruns(); ok && now.After(at) {
		return Verdict{State: journey.StateLate, Figure: journey.Figure{Text: "running"},
			Status: "Late: running for " + span(now.Sub(*f.Newest.Start)), Reason: "it usually lasts " + span(j.Cadence.Length)}
	}
	return Verdict{State: journey.StateLate, Figure: journey.Figure{Text: "due " + r.clock(f.Due, now)},
		Status: "Late: expected by " + r.stamp(f.Due), Reason: "the last run completed at " + r.stamp(*f.Ended.End)}
}

// writers are the jobs whose runs tell when a table was written: those
// that have reported rows, if any has, since a job that only creates the
// table completes without writing to it.
func writers(jobs []Job) []Job {
	var counted []Job
	for _, j := range jobs {
		if j.facts().Rows {
			counted = append(counted, j)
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
		if at := j.facts().Completed; at != nil && (w.at == nil || at.After(*w.at)) {
			w.at, w.by = at, j.Name
		}
	}
	if reason, some := unread(jobs); some && w.at == nil {
		return unknown(notRead, "Unknown", reason)
	}
	if w.at == nil {
		return unknown("no write", "Unknown", "no run that writes it has completed")
	}
	return r.table(jobs, w, nil, now)
}

// noWriter starts the reason of a table without a known writer whose
// writes give no cadence.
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
			f := j.facts()
			expect(j.Name, f.Due, f.HasDue, j.Cadence.Tolerance)
		}
	}
	missing := "no job writing it has a cadence, so nothing says when the next write is due"
	stream := slices.IndexFunc(jobs, func(j Job) bool { return j.Kind == store.Stream })
	if len(jobs) == 0 || stream >= 0 && len(log) > 0 {
		runs := commits(log)
		c := r.learn(runs, stream >= 0)
		due, ok := r.Expected(c, runs)
		name := ""
		if stream >= 0 {
			name = jobs[stream].Name
		} else {
			missing = noWriter + r.noCadence(len(log), c)
		}
		expect(name, due, ok, c.Tolerance)
	}
	reason, some := unread(jobs)
	// Without one that reports rows, the unread job may be the only one that
	// counts.
	if some && !slices.ContainsFunc(jobs, func(j Job) bool { return j.facts().Rows }) {
		overdue = time.Time{}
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
	if some {
		onTime, missing = false, reason
	}
	if !onTime {
		v.State, v.Figure.Text, v.Reason = journey.StateUnknown, "", missing
	}
	return v
}

// FadesAfter is when an edge of j last seen at seen stops being drawn. A
// stream names its datasets when it starts, so its edges stay while it
// runs. A dashboard names them when viewed, so its edges fade only once it
// has been viewed for that long without them: whatever the time, such an
// edge has faded, which the zero time says, or never does.
func (r Rules) FadesAfter(j Job, seen time.Time) (at time.Time, ok bool) {
	if j.streaming() {
		return time.Time{}, false
	}
	f := j.facts()
	// Without a cadence, the longest time between two runs.
	every := cmp.Or(j.Cadence.Every, f.Gap)
	at = seen.Add(max(2*every, r.FadeAfter))
	if j.Kind == store.Dashboard && f.Ended.End != nil {
		return time.Time{}, f.Ended.End.After(at)
	}
	return at, true
}

// Faded reports whether an edge last seen at seen is no longer drawn.
func (r Rules) Faded(j Job, seen, now time.Time) bool {
	at, ok := r.FadesAfter(j, seen)
	return ok && now.After(at)
}

// Flow is what an edge of j shows: a missing write after a failure, and
// data flowing when a run completed within the last refresh.
func (j Job) Flow(a store.Access, now time.Time, refresh time.Duration) journey.Flow {
	last := j.facts().Ended
	if last.End == nil {
		return journey.FlowIdle
	}
	if j.Failed() && a == store.Writes {
		return journey.FlowMissing
	}
	if last.Outcome == store.Completed && now.Sub(*last.End) <= refresh {
		return journey.FlowFlowing
	}
	return journey.FlowIdle
}
