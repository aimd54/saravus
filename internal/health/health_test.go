// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package health_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/store"
)

const minute = time.Minute

func at(month time.Month, day, h, m int) time.Time {
	return time.Date(2026, month, day, h, m, 0, 0, time.UTC)
}

func ptr[T any](v T) *T { return &v }

type change func(*store.JobRun)

// ran is a completed run; changes make it another.
func ran(start time.Time, lasted time.Duration, changes ...change) store.JobRun {
	r := store.JobRun{Run: store.Run{ID: start.Format(time.RFC3339), Start: &start, End: ptr(start.Add(lasted)), Outcome: store.Completed}}
	for _, c := range changes {
		c(&r)
	}
	return r
}

func scheduled(t time.Time) change { return func(r *store.JobRun) { r.Scheduled = &t } }

func failed(r *store.JobRun) { r.Outcome, r.Reason = store.Failed, "executor lost" }

func running(r *store.JobRun) { r.Outcome, r.End = store.Running, nil }

func rows(r *store.JobRun) { r.Rows = ptr(int64(1)) }

// newestFirst turns runs written in order into the store's order.
func newestFirst(runs ...store.JobRun) []store.JobRun {
	out := make([]store.JobRun, 0, len(runs))
	for i := len(runs) - 1; i >= 0; i-- {
		out = append(out, runs[i])
	}
	return out
}

// nights are scheduled runs at each time, each starting 5 seconds late and
// lasting 9 to 11 minutes.
func nights(times ...time.Time) []store.JobRun {
	runs := make([]store.JobRun, 0, len(times))
	for i, t := range times {
		runs = append(runs, ran(t.Add(5*time.Second), time.Duration(9+i%3)*minute, scheduled(t)))
	}
	return runs
}

// twice gives each run a failed attempt before it, for the same schedule.
func twice(runs []store.JobRun) []store.JobRun {
	var out []store.JobRun
	for _, r := range runs {
		out = append(out, ran(r.Start.Add(-time.Second), time.Second/2, scheduled(*r.Scheduled), failed), r)
	}
	return out
}

// every returns n times, every apart.
func every(from time.Time, d time.Duration, n int) []time.Time {
	out := make([]time.Time, n)
	for i := range out {
		out[i] = from.Add(time.Duration(i) * d)
	}
	return out
}

const day = 24 * time.Hour

func paris(t *testing.T) health.Rules {
	t.Helper()
	zone, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	r := health.Defaults()
	r.Zone = zone
	return r
}

func TestLearn(t *testing.T) {
	r := health.Defaults()
	weekdays := func() []time.Time {
		var out []time.Time
		for _, d := range every(at(11, 2, 2, 0), day, 20) { // the 2nd is a Monday
			if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
				out = append(out, d)
			}
		}
		return out
	}()
	missed := every(at(11, 1, 2, 0), day, 14)
	missed = append(missed[:6:6], missed[7:]...)
	byHand := func(times []time.Time) []store.JobRun {
		var out []store.JobRun
		for _, r := range nights(times...) {
			r.Scheduled = nil
			out = append(out, r)
		}
		return out
	}
	inARow := func(from time.Time, gap time.Duration, n int) []store.JobRun {
		var out []store.JobRun
		for _, t := range every(from, gap, n) {
			out = append(out, ran(t, 10*minute))
		}
		return out
	}
	for _, tc := range []struct {
		name      string
		runs      []store.JobRun
		every     time.Duration
		scheduled bool
		missing   string
	}{
		{"daily", nights(every(at(11, 1, 2, 0), day, 14)...), day, true, ""},
		{"weekly", nights(every(at(9, 1, 2, 0), 7*day, 10)...), 7 * day, true, ""},
		{"hourly, without a schedule", byHand(every(at(11, 1, 2, 0), time.Hour, 14)), time.Hour, false, ""},
		{"every 5 minutes", byHand(every(at(11, 1, 2, 0), 5*minute, 14)), 5 * minute, false, ""},
		{"five in a row by hand", inARow(at(11, 1, 2, 0), 6*time.Second, 5), 0, false, "even pace for more than 10 min"},
		{"five in a row, twice", append(inARow(at(11, 1, 2, 0), 6*time.Second, 5), inARow(at(11, 1, 9, 0), 6*time.Second, 5)...), 0, false, "even pace for more than 10 min"},
		{"every 20 seconds for longer", inARow(at(11, 1, 2, 0), 20*time.Second, 37), 20 * time.Second, false, ""},
		{"every 20 seconds, then a pause", append(inARow(at(11, 1, 2, 0), 20*time.Second, 37), inARow(at(11, 1, 9, 0), 20*time.Second, 5)...), 20 * time.Second, false, ""},
		{"a missed night", nights(missed...), day, true, ""},
		{"each night retried once", twice(nights(every(at(11, 1, 2, 0), day, 7)...)), day, true, ""},
		{"weekdays only", nights(weekdays...), 0, false, "irregular"},
		{"at random", byHand([]time.Time{at(11, 1, 2, 0), at(11, 1, 9, 0), at(11, 4, 3, 0), at(11, 4, 5, 0), at(11, 9, 1, 0), at(11, 9, 23, 0)}), 0, false, "irregular"},
		{"four runs", nights(every(at(11, 1, 2, 0), day, 4)...), 0, false, "4 runs completed"},
		{"no run", nil, 0, false, "0 runs completed"},
		// As recorded: three scheduled runs caught up, then two by hand.
		{"a schedule with runs by hand", append(nights(every(at(11, 1, 2, 0), day, 3)...), byHand(every(at(11, 3, 9, 0), 15*minute, 4))...), 0, false, "3 scheduled runs completed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := r.Learn(newestFirst(tc.runs...))
			if (tc.missing == "") != (c.Missing == "") || !strings.Contains(c.Missing, tc.missing) {
				t.Fatalf("missing %q, want %q", c.Missing, tc.missing)
			}
			// Ends vary by a minute or two around the interval.
			if off := (c.Every - tc.every).Abs(); off > 2*minute || c.Scheduled != tc.scheduled {
				t.Fatalf("every %v, scheduled %v; want %v, %v", c.Every, c.Scheduled, tc.every, tc.scheduled)
			}
			if tc.missing == "" && (c.Tolerance != 10*minute || c.Length < 9*minute || c.Length > 11*minute) {
				t.Fatalf("tolerance %v, length %v", c.Tolerance, c.Length)
			}
		})
	}
}

// Three deviations count once they pass the least tolerance.
func TestAWideSpreadWidensTheTolerance(t *testing.T) {
	var runs []store.JobRun
	for i, s := range every(at(11, 1, 2, 0), day, 14) {
		runs = append(runs, ran(s, []time.Duration{30, 40, 50}[i%3]*minute, scheduled(s)))
	}
	c := health.Defaults().Learn(newestFirst(runs...))
	if c.Delay != 40*minute || c.Tolerance != 30*minute {
		t.Fatalf("delay %v, tolerance %v; want 40m and 30m", c.Delay, c.Tolerance)
	}
}

// The clocks go back in Paris on 2026-10-25, so a job scheduled at 02:30
// there runs 25 hours after the one before.
func TestADayIsCountedInTheZone(t *testing.T) {
	r := paris(t)
	var times []time.Time
	for d := 12; d <= 24; d++ {
		times = append(times, time.Date(2026, 10, d, 4, 30, 0, 0, r.Zone).UTC())
	}
	runs := newestFirst(nights(times...)...)
	due, ok := r.Expected(r.Learn(runs), runs)
	if want := time.Date(2026, 10, 25, 4, 40, 5, 0, r.Zone); !ok || !due.Equal(want) {
		t.Fatalf("due %v, want %v", due.In(r.Zone), want)
	}
	utc := health.Defaults()
	if due, _ := utc.Expected(utc.Learn(runs), runs); !due.Equal(time.Date(2026, 10, 25, 3, 40, 5, 0, r.Zone)) {
		t.Fatalf("counted in UTC, due %v", due.In(r.Zone))
	}
	// The odd interval is not irregular.
	for d := 25; d <= 28; d++ {
		times = append(times, time.Date(2026, 10, d, 4, 30, 0, 0, r.Zone).UTC())
	}
	if c := r.Learn(newestFirst(nights(times...)...)); c.Missing != "" {
		t.Fatalf("after the change: %q", c.Missing)
	}
}

func TestExpectedAfterARunByHand(t *testing.T) {
	r := health.Defaults()
	runs := nights(every(at(11, 1, 2, 0), day, 9)...)
	failed(&runs[8]) // the night of the 9th
	expect := func(want time.Time) {
		t.Helper()
		list := newestFirst(runs...)
		if due, ok := r.Expected(r.Learn(list), list); !ok || !due.Equal(want) {
			t.Fatalf("due %v, want %v", due, want)
		}
	}
	expect(at(11, 9, 2, 10).Add(5 * time.Second)) // still owed
	runs = append(runs, ran(at(11, 9, 8, 0), 10*minute))
	expect(at(11, 10, 2, 10).Add(5 * time.Second))
}

func TestJob(t *testing.T) {
	r := health.Defaults()
	history := nights(every(at(11, 1, 2, 0), day, 9)...) // the last on the 9th, ended 02:11:05
	with := func(more ...store.JobRun) []store.JobRun { return append(history[:9:9], more...) }
	tenth := at(11, 10, 2, 0)
	for _, tc := range []struct {
		name   string
		kind   store.JobKind
		runs   []store.JobRun
		now    time.Time
		state  journey.State
		figure string
		reason string
	}{
		{"on time", store.Batch, with(), at(11, 9, 12, 0), journey.StateOK, "ended", ""},
		{"due but within the tolerance", store.Batch, with(), at(11, 10, 2, 20), journey.StateOK, "ended", ""},
		{"never ran", store.Batch, with(), at(11, 10, 2, 21), journey.StateLate, "due 02:10", "9 Nov 02:11 UTC"},
		{"never ran, a day on", store.Batch, with(), at(11, 11, 1, 0), journey.StateLate, "due 10 Nov", ""},
		{"failed", store.Batch, with(ran(tenth, 4*minute, scheduled(tenth), failed)), at(11, 10, 2, 5), journey.StateFailed, "02:04", "executor lost"},
		{"a retry under way", store.Batch, with(ran(tenth, 4*minute, scheduled(tenth), failed), ran(tenth.Add(5*minute), 0, running)), at(11, 10, 2, 6), journey.StateFailed, "02:04", "executor lost"},
		{"recovered", store.Batch, with(ran(tenth, 4*minute, scheduled(tenth), failed), ran(tenth.Add(5*minute), 9*minute)), at(11, 10, 2, 30), journey.StateOK, "ended", ""},
		{"running", store.Batch, with(ran(tenth, 0, scheduled(tenth), running)), at(11, 10, 2, 8), journey.StateOK, "ended", ""},
		{"running too long", store.Batch, with(ran(tenth, 0, scheduled(tenth), running)), at(11, 10, 2, 21), journey.StateLate, "running", "usually lasts 10 min"},
		{"too few runs", store.Batch, history[:4], at(11, 4, 3, 0), journey.StateUnknown, "", "4 runs completed"},
		{"its first run", store.Batch, []store.JobRun{ran(tenth, 0, running)}, at(11, 10, 2, 5), journey.StateUnknown, "running", "no run has ended"},
		{"no run", store.Batch, nil, tenth, journey.StateUnknown, "no run", "no run has been recorded"},
		{"a stream running", store.Stream, []store.JobRun{ran(tenth, 0, running)}, at(11, 20, 0, 0), journey.StateUnknown, "", "none are read"},
		{"a stream failed", store.Stream, []store.JobRun{ran(tenth, minute, failed)}, at(11, 10, 3, 0), journey.StateFailed, "02:01", "executor lost"},
		{"a stream restarted", store.Stream, []store.JobRun{ran(tenth.Add(time.Hour), 0, running), ran(tenth, minute, failed)}, at(11, 10, 4, 0), journey.StateUnknown, "", ""},
		{"a dashboard viewed", store.Dashboard, []store.JobRun{ran(tenth, 0)}, at(11, 10, 12, 0), journey.StateOK, "viewed", ""},
		{"a dashboard not viewed lately", store.Dashboard, []store.JobRun{ran(tenth, 0)}, at(11, 12, 12, 0), journey.StateUnknown, "", "not viewed in the last 1 d"},
		{"a chart query failed", store.Dashboard, []store.JobRun{ran(tenth, 0, failed)}, at(11, 10, 12, 0), journey.StateFailed, "02:00", "executor lost"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs := tc.runs
			if tc.kind == store.Batch {
				runs = newestFirst(tc.runs...)
			}
			v := r.Job(r.NewJob("daily", tc.kind, runs), tc.now)
			if v.State != tc.state || v.Figure.Text != tc.figure || !strings.Contains(v.Reason, tc.reason) {
				t.Fatalf("got %+v", v)
			}
			if v.State != journey.StateOK && v.Reason == "" {
				t.Fatal("a hop that is not ok says why")
			}
		})
	}
}

func TestTable(t *testing.T) {
	r := health.Defaults()
	history := nights(every(at(11, 1, 2, 0), day, 9)...)
	for i := range history {
		rows(&history[i])
	}
	tenth := at(11, 10, 2, 0)
	job := func(name string, runs ...store.JobRun) health.Job {
		return r.NewJob(name, store.Batch, newestFirst(runs...))
	}
	broken := job("append", append(history[:9:9], ran(tenth, 4*minute, scheduled(tenth), failed))...)
	// The job that only creates the table completes on the failing night too.
	creates := append(nights(every(at(11, 1, 2, 0), day, 9)...), ran(tenth, minute, scheduled(tenth)))
	for _, tc := range []struct {
		name   string
		jobs   []health.Job
		now    time.Time
		state  journey.State
		figure string
		words  string
	}{
		{"on time", []health.Job{job("append", history...)}, at(11, 9, 12, 0), journey.StateOK, "written", "Written at 9 Nov 02:11 UTC by append"},
		{"its job failed, not due yet", []health.Job{broken}, at(11, 10, 2, 5), journey.StateOK, "written", "9 Nov"},
		{"its job failed, past due", []health.Job{broken}, at(11, 10, 2, 21), journey.StateLate, "due 02:10", "from append"},
		{"a job that only creates it completed", []health.Job{job("create", creates...), broken}, at(11, 10, 2, 5), journey.StateOK, "written", "9 Nov 02:11 UTC by append"},
		{"a job that only creates it stopped", []health.Job{job("create", nights(every(at(11, 1, 2, 0), day, 5)...)...), job("append", history...)},
			at(11, 9, 12, 0), journey.StateOK, "written", "by append"},
		{"one writer of two is late", []health.Job{job("hand", ran(tenth, minute, rows)), broken}, at(11, 10, 2, 21), journey.StateLate, "due 02:10", "from append"},
		{"written once", []health.Job{job("query", ran(tenth, minute))}, at(11, 10, 3, 0), journey.StateUnknown, "", "by query"},
		{"written by a stream", []health.Job{r.NewJob("stream", store.Stream, []store.JobRun{ran(tenth, 0, running)})}, tenth, journey.StateUnknown, "no write", ""},
		{"no writer", nil, tenth, journey.StateUnknown, "no writer", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := r.Table(tc.jobs, tc.now)
			if v.State != tc.state || v.Figure.Text != tc.figure || !strings.Contains(v.Status, tc.words) {
				t.Fatalf("got %+v", v)
			}
		})
	}
}

// Whatever a history holds, a hop is ok only with a run that completed
// and, for a batch job, a cadence that says the next is not due.
func TestOKOnlyOnEvidence(t *testing.T) {
	r := health.Defaults()
	changes := map[string][]change{"completed": nil, "failed": {failed}, "running": {running},
		"aborted": {func(r *store.JobRun) { r.Outcome = store.Aborted }}}
	seen := 0
	for _, kind := range []store.JobKind{store.Batch, store.Stream, store.Dashboard} {
		for n := range 8 {
			for name, cs := range changes {
				runs := nights(every(at(11, 1, 2, 0), day, n)...)
				for i := range runs {
					for _, c := range cs {
						c(&runs[i])
					}
				}
				for _, after := range []time.Duration{time.Hour, 36 * time.Hour, 300 * day} {
					now := at(11, max(n, 1), 2, 0).Add(after)
					j := r.NewJob("job", kind, newestFirst(runs...))
					evidence := name == "completed" && n > 0 && after == time.Hour &&
						(kind == store.Dashboard || (kind == store.Batch && n >= health.MinRuns))
					if v := r.Job(j, now); (v.State == journey.StateOK) != evidence {
						t.Errorf("%s, %d runs %s, %v on: %+v", kind, n, name, after, v)
					} else if evidence {
						seen++
					}
					if v := r.Table([]health.Job{j}, now); v.State == journey.StateOK && (!evidence || kind != store.Batch) {
						t.Errorf("a table written by %s, %d runs %s, %v on: %+v", kind, n, name, after, v)
					}
				}
			}
		}
	}
	if seen != 10 { // 7 dashboards, and batch jobs of 5, 6 and 7 runs
		t.Errorf("%d histories were ok, want 10", seen)
	}
}

func TestFaded(t *testing.T) {
	r := health.Defaults()
	daily := r.NewJob("daily", store.Batch, newestFirst(nights(every(at(11, 1, 2, 0), day, 9)...)...))
	weekly := r.NewJob("weekly", store.Batch, newestFirst(nights(every(at(9, 1, 2, 0), 7*day, 9)...)...))
	monthly := r.NewJob("monthly", store.Batch, newestFirst(nights(every(at(9, 1, 2, 0), 30*day, 3)...)...))
	once := r.NewJob("query", store.Batch, newestFirst(ran(at(11, 1, 2, 0), minute)))
	stream := r.NewJob("stream", store.Stream, []store.JobRun{ran(at(9, 1, 2, 0), 0, running)})
	stopped := r.NewJob("stream", store.Stream, []store.JobRun{ran(at(9, 1, 2, 0), minute)})
	view := func(after time.Duration) health.Job {
		return r.NewJob("revenue", store.Dashboard, []store.JobRun{ran(at(11, 1, 0, 0).Add(after), 0)})
	}
	for _, tc := range []struct {
		name  string
		job   health.Job
		after time.Duration
		want  bool
	}{
		{"daily, six days", daily, 6 * day, false}, {"daily, eight days", daily, 8 * day, true},
		{"weekly, thirteen days", weekly, 13 * day, false}, {"weekly, fifteen days", weekly, 15 * day, true},
		{"monthly without a cadence, fifty days", monthly, 50 * day, false}, {"monthly, seventy days", monthly, 70 * day, true},
		{"one query, eight days", once, 8 * day, true},
		{"a running stream, a year", stream, 365 * day, false}, {"a stopped stream, eight days", stopped, 8 * day, true},
		{"a dashboard not viewed since, a year", view(0), 365 * day, false}, {"one viewed since without the table", view(8 * day), 9 * day, true},
	} {
		if got := r.Faded(tc.job, at(11, 1, 0, 0), at(11, 1, 0, 0).Add(tc.after)); got != tc.want {
			t.Errorf("%s: faded %v", tc.name, got)
		}
	}
}

func TestFlow(t *testing.T) {
	r := health.Defaults()
	start, refresh := at(11, 1, 2, 0), 15*time.Second
	job := func(runs ...store.JobRun) health.Job { return r.NewJob("job", store.Batch, runs) }
	for _, tc := range []struct {
		name          string
		job           health.Job
		after         time.Duration
		reads, writes journey.Flow
	}{
		{"just completed", job(ran(start, minute)), minute + 10*time.Second, journey.FlowFlowing, journey.FlowFlowing},
		{"completed before the last refresh", job(ran(start, minute)), 2 * minute, journey.FlowIdle, journey.FlowIdle},
		{"failed", job(ran(start, minute, failed)), time.Hour, journey.FlowIdle, journey.FlowMissing},
		{"running", job(ran(start, 0, running)), minute, journey.FlowIdle, journey.FlowIdle},
		{"a stream restarted after a failure", r.NewJob("s", store.Stream, []store.JobRun{ran(start.Add(minute), 0, running), ran(start, minute, failed)}), minute + 5*time.Second, journey.FlowIdle, journey.FlowIdle},
	} {
		now := start.Add(tc.after)
		if reads, writes := tc.job.Flow(store.Reads, now, refresh), tc.job.Flow(store.Writes, now, refresh); reads != tc.reads || writes != tc.writes {
			t.Errorf("%s: reads %s, writes %s", tc.name, reads, writes)
		}
	}
}

func TestMarkRisk(t *testing.T) {
	for _, tc := range []struct {
		name  string
		hops  string // id:state, state being one of o, l, f, u, or c for a collapsed box
		edges string
		want  string // hop<cause
	}{
		{"nothing wrong", "a:o b:u", "a>b", ""},
		{"down to the end", "a:o b:f c:o d:u", "a>b b>c c>d", "c<b d<b"},
		{"the origin, not the nearest", "job:f table:l dash:o", "job>table table>dash", "table<job dash<job"},
		{"the nearest of two origins", "a:f b:o c:l d:o", "a>b b>d c>d", "b<a d<c"},
		{"not out of a box", "a:f t:c b:o", "a>t t>b", ""},
		{"around a cycle", "a:f b:l c:o", "a>b b>a b>c", "b<a c<a"},
		{"a cycle fed from outside", "a:f b:l c:l", "a>b b>a c>a", "a<c b<c"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			states := map[string]journey.State{"o": journey.StateOK, "l": journey.StateLate, "f": journey.StateFailed, "u": journey.StateUnknown}
			var g journey.Graph
			for _, h := range strings.Fields(tc.hops) {
				id, s, _ := strings.Cut(h, ":")
				hop := journey.Hop{ID: id, Role: journey.RoleJob, State: states[s]}
				if s == "c" {
					hop.Role = journey.RoleCollapsed
				}
				g.Hops = append(g.Hops, hop)
			}
			for _, e := range strings.Fields(tc.edges) {
				from, to, _ := strings.Cut(e, ">")
				g.Edges = append(g.Edges, journey.Edge{ID: e, From: from, To: to})
			}
			health.MarkRisk(&g)
			var got []string
			for _, h := range g.Hops {
				if h.AtRisk != nil {
					got = append(got, fmt.Sprintf("%s<%s", h.ID, h.AtRisk.Cause))
				}
			}
			if s := strings.Join(got, " "); s != tc.want {
				t.Fatalf("got %q, want %q", s, tc.want)
			}
		})
	}
}

func TestTheCadenceInWords(t *testing.T) {
	r := health.Defaults()
	for want, runs := range map[string][]store.JobRun{
		"usually ends 10 min 5 s after its scheduled start, every 1 d; late after 10 min more": nights(every(at(11, 1, 2, 0), day, 14)...),
		"no cadence: 1 run completed, and a cadence takes 5":                                   nights(at(11, 1, 2, 0)),
	} {
		if got := r.Learn(newestFirst(runs...)).Text(); got != want {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	}
}

func TestExcerpt(t *testing.T) {
	long := strings.Repeat("é", 400)
	for message, want := range map[string]string{
		"": "", "task_failure": "task_failure", "\n  Division by zero\n": "Division by zero",
		"Cannot execute: spark-submit --master local. Error code is: 1.\nLast output:\npyspark.SparkRuntimeException: deliberate failure\nINFO done": "pyspark.SparkRuntimeException: deliberate failure",
		"Cannot execute: spark-submit --conf spark.key=k3y app.py. Error code is: 1.":                                                                "Cannot execute: spark-submit (arguments left out). Error code is: 1.",
		"SparkException: Job aborted: PythonException: Traceback (most recent call last):\n  File \"a.py\"\nValueError: bad amount":                  "ValueError: bad amount",
		long: strings.Repeat("é", 297) + "...",
	} {
		if got := health.Excerpt(message); got != want {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	}
}

// Nothing is said of runs that were not read, and a table written by such a
// job is judged only where another job settles it.
func TestUnread(t *testing.T) {
	r := health.Defaults()
	var times []time.Time
	for d := range 8 {
		times = append(times, at(3, 1+d, 2, 0))
	}
	counted := nights(times...)
	for i := range counted {
		rows(&counted[i])
	}
	plain := r.NewJob("plain", store.Batch, newestFirst(nights(times...)...))
	counting := r.NewJob("counting", store.Batch, newestFirst(counted...))
	hidden := health.Job{Name: "a job of team-b", Kind: store.Batch, Unread: true}
	onTime, past := at(3, 8, 12, 0), at(3, 9, 12, 0)
	const why = "the runs of a job of team-b have not been read yet"
	wrote := onTime.Add(-time.Hour)
	catalog := health.Snapshots{Asked: true, Found: true, Last: &wrote}
	for _, tc := range []struct {
		what   string
		got    health.Verdict
		state  journey.State
		reason string
	}{
		{"the job", r.Job(hidden, onTime), journey.StateUnknown, "its runs have not been read yet"},
		{"its table", r.Table([]health.Job{hidden}, onTime), journey.StateUnknown, why},
		{"beside a job on time", r.Table([]health.Job{plain, hidden}, onTime), journey.StateUnknown, why},
		{"beside one past due", r.Table([]health.Job{plain, hidden}, past), journey.StateUnknown, why},
		{"beside one past due that reports rows", r.Table([]health.Job{counting, hidden}, past), journey.StateLate, ""},
		{"with the catalog", r.Snapshot(catalog, []health.Job{plain, hidden}, onTime), journey.StateUnknown, why},
		{"a job on time alone", r.Table([]health.Job{plain}, onTime), journey.StateOK, ""},
		{"a job past due alone", r.Table([]health.Job{plain}, past), journey.StateLate, ""},
	} {
		if tc.got.State != tc.state || tc.reason != "" && tc.got.Reason != tc.reason {
			t.Errorf("%s: %+v, want %s because %q", tc.what, tc.got, tc.state, tc.reason)
		}
	}
}
