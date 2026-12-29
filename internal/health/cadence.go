// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package health judges hops from what was recorded about them. It reads
// nothing itself: callers pass the runs and the time. A hop is ok only on
// evidence, and what cannot be judged is unknown, with the reason in
// words.
package health

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/aimd54/saravus/internal/store"
)

const (
	// Window is how many runs a cadence is learned from.
	Window = 14
	// MinRuns is how many it takes.
	MinRuns = 5
)

// Rules are the thresholds health is judged by.
type Rules struct {
	// Zone is where clock times are read and days are counted, so a
	// schedule keeps its hour when the clocks change.
	Zone *time.Location
	// Deviations is how many median absolute deviations past the expected
	// time still count as on time, and MinTolerance the least tolerance.
	Deviations   float64
	MinTolerance time.Duration
	// FadeAfter is how long an edge is drawn after it was last seen, or
	// twice its job's interval when that is longer.
	FadeAfter time.Duration
	// CheckpointLate is the age past which a running stream's last
	// checkpoint makes it late.
	CheckpointLate time.Duration
}

// Defaults are the rules without any configuration.
func Defaults() Rules {
	return Rules{Zone: time.UTC, Deviations: 3, MinTolerance: 10 * time.Minute, FadeAfter: 7 * 24 * time.Hour, CheckpointLate: 10 * time.Minute}
}

// Cadence is when a job's runs usually end. Missing says why there is
// none; the other fields are then zero.
type Cadence struct {
	Missing string
	// Scheduled tells a cadence counted from scheduled starts from one
	// counted between ends.
	Scheduled bool
	// Every is the time between scheduled starts, or between ends.
	Every time.Duration
	// Delay is the time from a scheduled start to the run's end.
	Delay     time.Duration
	Tolerance time.Duration
	// Length is how long a run lasts, and Longest how long it may.
	Length, Longest time.Duration
}

func median(ds []time.Duration) time.Duration {
	s := slices.Sorted(slices.Values(ds))
	n := len(s)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return s[n/2]
	}
	return s[n/2-1] + (s[n/2]-s[n/2-1])/2
}

// spread is the median of ds and their tolerance around it, before the
// least tolerance applies.
func (r Rules) spread(ds []time.Duration) (mid, tolerance time.Duration) {
	mid = median(ds)
	off := make([]time.Duration, len(ds))
	for i, d := range ds {
		off[i] = (d - mid).Abs()
	}
	return mid, time.Duration(r.Deviations * float64(median(off)))
}

// step moves t on by every. An interval of whole days moves the date, so
// the hour stays the same in Zone when the clocks change.
func (r Rules) step(t time.Time, every time.Duration) time.Time {
	const day = 24 * time.Hour
	days := int(math.Round(float64(every) / float64(day)))
	rest := every - time.Duration(days)*day
	if days < 1 || rest.Abs() > r.MinTolerance {
		return t.Add(every)
	}
	return t.In(r.Zone).AddDate(0, 0, days).Add(rest).UTC()
}

// regular reads the interval between times, oldest first. It is not ok
// when the intervals vary by more than half of it, or when more than
// outliers of them fall outside the tolerance, as a weekday schedule's
// weekends do.
func (r Rules) regular(times []time.Time, outliers int) (every, tolerance time.Duration, ok bool) {
	gaps := make([]time.Duration, 0, len(times))
	for i := 1; i < len(times); i++ {
		gaps = append(gaps, times[i].Sub(times[i-1]))
	}
	every, tolerance = r.spread(gaps)
	if every <= 0 || tolerance > every/2 {
		return 0, 0, false
	}
	off := 0
	for i := 1; i < len(times); i++ {
		if times[i].Sub(r.step(times[i-1], every)).Abs() > max(tolerance, r.MinTolerance) {
			off++
		}
	}
	return every, tolerance, off <= outliers
}

// lasted reports whether the ends came every so often for longer than the
// least tolerance: a few runs by hand in a row say nothing about a next one.
// A gap of up to two intervals does not break a row.
func (r Rules) lasted(ends []time.Time, every time.Duration) bool {
	first := 0
	for i := 1; i < len(ends); i++ {
		if ends[i].Sub(ends[i-1]) > 2*every {
			first = i
		}
		if ends[i].Sub(ends[first]) > r.MinTolerance {
			return true
		}
	}
	return false
}

// Learn reads a job's cadence from its runs, newest first.
func (r Rules) Learn(runs []store.JobRun) Cadence { return r.learn(runs, false) }

// learn is Learn; steady says that what ran keeps its pace, as a stream does,
// however short a time it is known for.
func (r Rules) learn(runs []store.JobRun, steady bool) Cadence {
	var all, ends, starts []time.Time // all is every end, past the window
	var lengths, delays []time.Duration
	for _, run := range runs {
		if run.Scheduled != nil && len(starts) < Window && !slices.ContainsFunc(starts, run.Scheduled.Equal) {
			starts = append(starts, *run.Scheduled)
		}
		if run.Outcome != store.Completed || run.End == nil {
			continue
		}
		all = append(all, *run.End)
		if len(ends) == Window {
			continue
		}
		ends = append(ends, *run.End)
		if run.Start != nil {
			lengths = append(lengths, run.End.Sub(*run.Start))
		}
		if run.Scheduled != nil {
			delays = append(delays, run.End.Sub(*run.Scheduled))
		}
	}
	if len(ends) < MinRuns {
		return Cadence{Missing: fmt.Sprintf("%s completed, and a cadence takes %d", count(len(ends), "run"), MinRuns)}
	}
	// A job with a schedule is judged by it alone: runs by hand say
	// nothing about when the next is due.
	if len(starts) > 0 && len(delays) < MinRuns {
		return Cadence{Missing: fmt.Sprintf("%s completed, and a cadence takes %d", count(len(delays), "scheduled run"), MinRuns)}
	}
	slices.SortFunc(starts, time.Time.Compare)
	slices.SortFunc(ends, time.Time.Compare)
	var c Cadence
	var ok bool
	if len(starts) > 0 {
		c.Scheduled = true
		// One odd interval is a missed night.
		c.Every, _, ok = r.regular(starts, 1)
		c.Delay, c.Tolerance = r.spread(delays)
	} else {
		// One late end makes two odd intervals.
		c.Every, c.Tolerance, ok = r.regular(ends, 2)
	}
	if !ok {
		return Cadence{Missing: "its runs are too irregular to expect the next one"}
	}
	slices.SortFunc(all, time.Time.Compare)
	if !c.Scheduled && !steady && !r.lasted(all, c.Every) {
		return Cadence{Missing: r.tooShort("runs")}
	}
	c.Tolerance = max(c.Tolerance, r.MinTolerance)
	if len(lengths) >= MinRuns {
		length, tolerance := r.spread(lengths)
		c.Length, c.Longest = length, length+max(tolerance, r.MinTolerance)
	}
	return c
}

// Expected is when the run after the last completed one should end,
// before any tolerance. A run started by hand stands for the schedule
// before it.
func (r Rules) Expected(c Cadence, runs []store.JobRun) (time.Time, bool) {
	if c.Missing != "" {
		return time.Time{}, false
	}
	var end, start, scheduled time.Time
	for _, run := range runs {
		if run.Outcome != store.Completed || run.End == nil {
			continue
		}
		end = later(end, *run.End)
		if run.Scheduled != nil {
			scheduled = later(scheduled, *run.Scheduled)
		} else if run.Start != nil {
			start = later(start, *run.Start)
		}
	}
	if !c.Scheduled {
		return r.step(end, c.Every), !end.IsZero()
	}
	for _, run := range runs {
		if run.Scheduled != nil && !run.Scheduled.After(start) {
			scheduled = later(scheduled, *run.Scheduled)
		}
	}
	return r.step(scheduled, c.Every).Add(c.Delay), !scheduled.IsZero()
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
