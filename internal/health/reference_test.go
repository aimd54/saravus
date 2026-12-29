// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package health

import (
	"cmp"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/store"
)

// runsJob and its functions judge a job from its runs each time. They are
// the reference that judging from Facts is compared with.
type runsJob struct {
	Name    string
	Kind    store.JobKind
	Runs    []store.JobRun
	Cadence Cadence
}

func (j runsJob) ended() (store.JobRun, bool) {
	for _, run := range j.Runs {
		if run.End != nil {
			return run, true
		}
	}
	return store.JobRun{}, false
}

func (j runsJob) streaming() bool {
	return j.Kind == store.Stream && len(j.Runs) > 0 && j.Runs[0].End == nil
}

func (j runsJob) failed() bool {
	run, ok := j.ended()
	return ok && run.Outcome != store.Completed && !j.streaming()
}

func (r Rules) runsJob(j runsJob, now time.Time) Verdict {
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
		return r.runsDashboard(last, ended, now)
	}
	return r.runsBatch(j, last, ended, now)
}

func (r Rules) runsDashboard(last store.JobRun, ended bool, now time.Time) Verdict {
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

func (r Rules) runsBatch(j runsJob, last store.JobRun, ended bool, now time.Time) Verdict {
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

func runsWriters(jobs []runsJob) []runsJob {
	var counted []runsJob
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

func (r Rules) runsTable(jobs []runsJob, now time.Time) Verdict {
	if len(jobs) == 0 {
		return unknown("no writer", "Unknown", "no job has been seen writing it")
	}
	var w write
	for _, j := range runsWriters(jobs) {
		for _, run := range j.Runs {
			if run.Outcome == store.Completed && run.End != nil && (w.at == nil || run.End.After(*w.at)) {
				w.at, w.by = run.End, j.Name
			}
		}
	}
	if w.at == nil {
		return unknown("no write", "Unknown", "no run that writes it has completed")
	}
	return r.runsWritten(jobs, w, nil, now)
}

func (r Rules) runsWritten(jobs []runsJob, w write, log []time.Time, now time.Time) Verdict {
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
	for _, j := range runsWriters(jobs) {
		if j.Kind == store.Batch {
			due, ok := r.Expected(j.Cadence, j.Runs)
			expect(j.Name, due, ok, j.Cadence.Tolerance)
		}
	}
	missing := "no job writing it has a cadence, so nothing says when the next write is due"
	stream := slices.IndexFunc(jobs, func(j runsJob) bool { return j.Kind == store.Stream })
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

// runsSnapshot is for an answer that holds a last write.
func (r Rules) runsSnapshot(s Snapshots, jobs []runsJob, now time.Time) Verdict {
	return r.runsWritten(jobs, write{at: s.Last, by: runsWriter(s, jobs), added: s.Added}, s.Log, now)
}

func (r Rules) runsNeighbour(s Snapshots, own []runsJob, now time.Time) Verdict {
	v := r.runsWritten(nil, write{at: s.Last, by: runsWriter(s, own), added: s.Added}, s.Log, now)
	v.Reason = strings.TrimPrefix(v.Reason, noWriter)
	return v
}

func runsWriter(s Snapshots, jobs []runsJob) string {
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

func (r Rules) runsFaded(j runsJob, seen, now time.Time) bool {
	if j.streaming() {
		return false
	}
	if last, ok := j.ended(); ok && j.Kind == store.Dashboard {
		now = *last.End
	}
	every := j.Cadence.Every
	if every == 0 {
		for i := 1; i < len(j.Runs); i++ {
			if a, b := j.Runs[i].End, j.Runs[i-1].End; a != nil && b != nil {
				every = max(every, b.Sub(*a))
			}
		}
	}
	return now.Sub(seen) > max(2*every, r.FadeAfter)
}

func (j runsJob) Flow(a store.Access, now time.Time, refresh time.Duration) journey.Flow {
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

func (r Rules) runsStream(j runsJob, a StreamAnswers, now time.Time) Verdict {
	base := r.runsJob(j, now)
	if base.State == journey.StateFailed {
		return base
	}
	if names := a.Alerts.firing(); len(names) > 0 {
		word := "Alert firing: "
		if len(names) > 1 {
			word = "Alerts firing: "
		}
		return Verdict{State: journey.StateFailed, Figure: journey.Figure{Text: "alert"}, Status: word + strings.Join(names, ", "),
			Reason: "an alert's labels name this job"}
	}
	if !j.streaming() || !a.CheckpointAge.Asked {
		return base
	}
	if reason, bad := a.CheckpointAge.unusable(""); bad {
		return unknown("", base.Status, reason)
	}
	var age float64
	for _, s := range a.CheckpointAge.Series {
		age = max(age, s.Value)
	}
	last := now.Add(-time.Duration(age * float64(time.Second))).Truncate(time.Second)
	v := Verdict{State: journey.StateOK, Figure: journey.Figure{Since: &last}, Status: "Checkpointed at " + r.stamp(last)}
	if now.Sub(last) > r.CheckpointLate {
		v.State, v.Status, v.Reason = journey.StateLate, "Late: last checkpoint at "+r.stamp(last),
			"a checkpoint older than "+span(r.CheckpointLate)+" counts as late"
	}
	if a.Alerts.Err != nil && v.State == journey.StateOK {
		return unknown("", v.Status, "alerts unavailable: "+a.Alerts.Err.Error())
	}
	return v
}

// randomRuns are 0 to 42 runs, newest first, most of them regular enough
// to have a cadence.
func randomRuns(r *rand.Rand, from time.Time) []store.JobRun {
	some := func(in int) bool { return r.IntN(in) == 0 }
	every := []time.Duration{time.Hour, 24 * time.Hour, 7 * 24 * time.Hour, 5 * 24 * time.Hour}[r.IntN(4)]
	n, noise := r.IntN(43), int64(1+r.IntN(20))
	if some(4) {
		n = r.IntN(7)
	}
	scheduled, withRows, engines, faulty := some(2), some(2), some(3), 1+r.IntN(12)
	id := fmt.Sprintf("Engine%d", r.IntN(6))
	runs := make([]store.JobRun, 0, n)
	for i := range n {
		at := from.Add(-time.Duration(i) * every)
		start := at.Add(time.Duration(r.Int64N(noise)) * time.Minute)
		end := start.Add(10*time.Minute + time.Duration(r.Int64N(noise*60))*time.Second)
		run := store.JobRun{Run: store.Run{ID: fmt.Sprint("run", i), Start: &start, End: &end, Outcome: store.Completed}}
		if scheduled && !some(15) {
			run.Scheduled = &at
		}
		if withRows && some(3) {
			rows := r.Int64N(100)
			run.Rows = &rows
		}
		if engines {
			run.EngineID = id
			if some(3) {
				id = fmt.Sprintf("Engine%d", r.IntN(6))
			}
		}
		switch {
		case i == 0 && some(3), some(25):
			run.End, run.Outcome = nil, store.Running
		case some(faulty):
			run.Outcome = []store.Outcome{store.Failed, store.Aborted}[r.IntN(2)]
			run.Reason = []string{"", " \n", "disk full", "command\njava.io.IOException: gone\nmore"}[r.IntN(4)]
		}
		if some(25) {
			run.Start = nil
		}
		if run.End != nil && some(25) {
			// It outlasts the runs after it.
			end = end.Add(2 * every)
		}
		runs = append(runs, run)
	}
	return runs
}

// around gives each instant, and the nanoseconds before and after it.
func around(ats ...time.Time) []time.Time {
	var out []time.Time
	for _, at := range ats {
		out = append(out, at.Add(-1), at, at.Add(1))
	}
	return out
}

func TestFactsJudgeAsRunsDo(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	rules := Defaults()
	rules.Zone = zone
	const refresh = 15 * time.Second
	seen := map[string]int{}
	for seed := range uint64(6000) {
		r := rand.New(rand.NewPCG(seed, 1))
		// The clocks change on 25 October.
		from := time.Date(2026, 10, 27, 2, 0, 0, 0, time.UTC).Add(-time.Duration(r.IntN(96)) * time.Hour)
		random := func() time.Time { return from.Add(time.Duration(r.Int64N(int64(40*24*time.Hour))) - 5*24*time.Hour) }
		equal := func(what string, now time.Time, got, want any) {
			t.Helper()
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("seed %d, %s at %v:\n got %+v\nwant %+v", seed, what, now, got, want)
			}
		}
		var jobs []Job
		var olds []runsJob
		tables := []time.Time{random(), random()}
		for i := range r.IntN(5) {
			kind := []store.JobKind{store.Batch, store.Batch, store.Batch, store.Stream, store.Dashboard}[r.IntN(5)]
			runs := randomRuns(r, from.Add(-time.Duration(r.IntN(48))*time.Hour))
			j := rules.NewJob(fmt.Sprint("job", i), kind, runs)
			old := runsJob{Name: j.Name, Kind: kind, Runs: runs, Cadence: j.Cadence}
			jobs, olds = append(jobs, j), append(olds, old)

			// A table turns late when a job is past due, failed or not.
			if due, ok := rules.Expected(j.Cadence, runs); ok && kind == store.Batch {
				tables = append(tables, around(due.Add(j.Cadence.Tolerance))...)
			}
			times := []time.Time{random(), random()}
			late, turns := rules.LateAfter(j)
			if turns {
				times = append(times, around(late)...)
				if got := rules.runsJob(old, late).State; got == journey.StateLate {
					t.Fatalf("seed %d: late at %v, the last instant it is not", seed, late)
				}
				if got := rules.runsJob(old, late.Add(1)).State; got != journey.StateLate {
					t.Fatalf("seed %d: %s after %v, want late", seed, got, late)
				}
				seen["turns late"]++
			}
			if last, ok := old.ended(); ok {
				times = append(times, around(last.End.Add(viewedWithin), last.End.Add(refresh))...)
			}
			for _, now := range times {
				want := rules.runsJob(old, now)
				equal("job", now, rules.Job(j, now), want)
				seen["job "+string(want.State)]++
				if want.State == journey.StateLate && !turns {
					t.Fatalf("seed %d: late at %v, and LateAfter gives no time", seed, now)
				}
				if j.Failed() != (want.State == journey.StateFailed) {
					t.Fatalf("seed %d: failed %v, judged %s", seed, j.Failed(), want.State)
				}
				for _, a := range []store.Access{store.Reads, store.Writes} {
					flow := old.Flow(a, now, refresh)
					equal("flow", now, j.Flow(a, now, refresh), flow)
					seen["flow "+string(flow)]++
				}
				if kind == store.Stream {
					answers := StreamAnswers{CheckpointAge: Answer{Asked: r.IntN(4) > 0, Series: []Series{{Value: float64(r.IntN(1200))}}}}
					if r.IntN(4) == 0 {
						answers.Alerts = Answer{Asked: true, Series: []Series{{Name: "Down"}}}
					}
					want := rules.runsStream(old, answers, now)
					equal("stream", now, rules.Stream(j, answers, now), want)
					seen["stream "+string(want.State)]++
				}
			}
			edges := []time.Time{from.Add(-time.Duration(r.Int64N(int64(60 * 24 * time.Hour))))}
			if last, ok := old.ended(); ok && kind == store.Dashboard {
				// The last view decides, whatever the time.
				edges = append(edges, around(last.End.Add(-max(2*j.Facts.Gap, rules.FadeAfter)))...)
			}
			for _, at := range edges {
				times := []time.Time{random(), random()}
				fades, ok := rules.FadesAfter(j, at)
				if ok && !fades.IsZero() {
					times = append(times, around(fades)...)
					if rules.runsFaded(old, at, fades) || !rules.runsFaded(old, at, fades.Add(1)) {
						t.Fatalf("seed %d: an edge does not fade after %v", seed, fades)
					}
				}
				for _, now := range times {
					want := rules.runsFaded(old, at, now)
					equal("faded", now, rules.Faded(j, at, now), want)
					seen[fmt.Sprint(kind, " faded ", want)]++
				}
			}
		}
		log := []time.Time{}
		for i := range r.IntN(20) {
			log = append(log, from.Add(-time.Duration(i)*24*time.Hour+time.Duration(r.IntN(9))*time.Minute))
		}
		last, added := from, int64(3)
		answer := Snapshots{Asked: true, Found: true, Last: &last, Added: &added, Engine: "spark", Log: log,
			EngineID: []string{"", "ENGINE1", "engine2", "Engine3"}[r.IntN(4)]}
		for _, now := range tables {
			want := rules.runsTable(olds, now)
			equal("table", now, rules.Table(jobs, now), want)
			seen["table "+string(want.State)]++
			want = rules.runsSnapshot(answer, olds, now)
			equal("snapshot", now, rules.Snapshot(answer, jobs, now), want)
			seen["snapshot "+string(want.State)]++
			if strings.Contains(want.Status, " by job") {
				seen["snapshot by a job"]++
			}
			equal("neighbour", now, rules.Neighbour(answer, jobs, now), rules.runsNeighbour(answer, olds, now))
			down := Snapshots{Asked: true, Err: errors.New("down")}
			if v := rules.Snapshot(down, jobs, now); v.State != rules.runsTable(olds, now).State {
				t.Fatalf("seed %d: %+v without the catalog", seed, v)
			}
		}
	}
	t.Logf("compared %v", seen)
	for _, what := range []string{"turns late", "job ok", "job late", "job failed", "job unknown", "flow idle", "flow flowing", "flow missing",
		"stream ok", "stream late", "stream failed", "stream unknown", "table ok", "table late", "table unknown",
		"snapshot ok", "snapshot late", "snapshot unknown", "snapshot by a job", "batch faded true", "batch faded false",
		"stream faded true", "stream faded false", "dashboard faded true", "dashboard faded false"} {
		if seen[what] < 1000 {
			t.Errorf("%s was compared %d times, too few to say anything", what, seen[what])
		}
	}
}
