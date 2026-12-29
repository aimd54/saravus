// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package health

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aimd54/saravus/internal/journey"
)

// Series is one series of an answer: its value, and the alert's name for
// an alert.
type Series struct {
	Name  string
	Value float64
}

// Miss says why a question has no answer, as far as the viewer may be told.
type Miss int

const (
	// Unsaid is every other case, a job the viewer may not see among them.
	Unsaid Miss = iota
	// Failed is an API that could not be reached, or gave no usable answer.
	Failed
	// Refused is an API, or a token exchange for it, that said no.
	Refused
)

// The live reads a verdict can lack, as a journey names them.
const (
	fromCheckpoints = "checkpoints"
	fromAlerts      = "alerts"
	fromLag         = "lag"
	fromCatalog     = "catalog"
)

// read is a live read of a hop, and why it has no answer.
type read struct {
	from string
	miss Miss
}

// unanswered marks each read that was refused, and with failures each that
// failed too.
func unanswered(failures bool, reads ...read) []journey.NoAnswer {
	var out []journey.NoAnswer
	for _, r := range reads {
		if r.miss == Refused || r.miss == Failed && failures {
			out = append(out, journey.NoAnswer{From: r.from, Refused: r.miss == Refused})
		}
	}
	return out
}

// Answer is what an adapter gave for one question about a hop. Asked is
// false when nothing is configured to ask; Series is empty, not nil, when
// the adapter answered without data.
type Answer struct {
	Asked  bool
	Err    error
	Miss   Miss
	Series []Series
}

// StreamAnswers are the answers a stream is judged by.
type StreamAnswers struct {
	CheckpointAge, Alerts Answer
}

// unusable gives the reason an answer about a job cannot be judged; an
// empty job is the hop's own.
func (a Answer) unusable(job string) (string, bool) {
	of := ""
	if job != "" {
		of = " for " + job
	}
	switch {
	case a.Err != nil:
		return "metrics unavailable" + of + ": " + a.Err.Error(), true
	case len(a.Series) == 0:
		return "no series for " + cmp.Or(job, "this job"), true
	}
	return "", false
}

// firing is the sorted names of the alerts an answer holds.
func (a Answer) firing() []string {
	if a.Err != nil {
		return nil
	}
	var names []string
	for _, s := range a.Series {
		names = append(names, s.Name)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// Stream judges a stream by its runs, its checkpoints and its alerts. A
// failure recorded in its runs stands; a firing alert fails it; a running
// stream is ok while its last checkpoint is younger than CheckpointLate. A
// refused read is marked whatever decides, and one that failed only when the
// reason is a read without an answer.
func (r Rules) Stream(j Job, a StreamAnswers, now time.Time) Verdict {
	v, missing := r.stream(j, a, now)
	v.NoAnswer = unanswered(missing, read{fromCheckpoints, a.CheckpointAge.Miss}, read{fromAlerts, a.Alerts.Miss})
	return v
}

// stream also reports whether the verdict's reason is a read without an answer.
func (r Rules) stream(j Job, a StreamAnswers, now time.Time) (v Verdict, missing bool) {
	base := r.Job(j, now)
	if base.State == journey.StateFailed {
		return base, false
	}
	if names := a.Alerts.firing(); len(names) > 0 {
		word := "Alert firing: "
		if len(names) > 1 {
			word = "Alerts firing: "
		}
		return Verdict{State: journey.StateFailed, Figure: journey.Figure{Text: "alert"}, Status: word + strings.Join(names, ", "),
			Reason: "an alert's labels name this job"}, false
	}
	if !j.streaming() || !a.CheckpointAge.Asked {
		return base, false
	}
	if reason, bad := a.CheckpointAge.unusable(""); bad {
		return unknown("", base.Status, reason), a.CheckpointAge.Err != nil
	}
	var age float64
	for _, s := range a.CheckpointAge.Series {
		age = max(age, s.Value)
	}
	last := now.Add(-time.Duration(age * float64(time.Second))).Truncate(time.Second)
	v = Verdict{State: journey.StateOK, Figure: journey.Figure{Since: &last}, Status: "Checkpointed at " + r.stamp(last)}
	if now.Sub(last) > r.CheckpointLate {
		v.State, v.Status, v.Reason = journey.StateLate, "Late: last checkpoint at "+r.stamp(last),
			"a checkpoint older than "+span(r.CheckpointLate)+" counts as late"
	}
	if a.Alerts.Err != nil && v.State == journey.StateOK {
		return unknown("", v.Status, "alerts unavailable: "+a.Alerts.Err.Error()), true
	}
	return v, false
}

// Lag judges a topic by the lag of the streams reading it, consumers and
// lags in the same order: ok once every consumer's lag is read.
func Lag(consumers []string, lags []Answer) Verdict {
	if len(consumers) == 0 || !slices.ContainsFunc(lags, func(a Answer) bool { return a.Asked }) {
		return Topic()
	}
	var total float64
	var each []string
	for i, a := range lags {
		if reason, bad := a.unusable(consumers[i]); bad {
			v := unknown("", "Unknown", reason)
			why := a.Miss
			if slices.ContainsFunc(lags, func(a Answer) bool { return a.Miss == Refused }) {
				why = Refused
			}
			v.NoAnswer = unanswered(true, read{fromLag, why})
			return v
		}
		var sum float64
		for _, s := range a.Series {
			sum += s.Value
		}
		total += sum
		each = append(each, fmt.Sprintf("%s %.0f", consumers[i], sum))
	}
	return Verdict{State: journey.StateOK, Figure: journey.Figure{Text: "lag " + Compact(total)},
		Status: fmt.Sprintf("Lag %.0f records: %s", total, strings.Join(each, ", "))}
}

// Compact writes a count in at most three digits and a unit.
func Compact(v float64) string {
	if v < 999.5 {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	for _, u := range []struct {
		size float64
		name string
	}{{1e3, "k"}, {1e6, "M"}, {1e9, "G"}, {1e12, "T"}} {
		x, digits := v/u.size, 0
		if x < 9.95 {
			digits = 1
		}
		s := strings.TrimSuffix(strconv.FormatFloat(x, 'f', digits, 64), ".0")
		if f, _ := strconv.ParseFloat(s, 64); f < 1000 {
			return s + u.name
		}
	}
	return strconv.FormatFloat(v, 'g', 3, 64)
}
