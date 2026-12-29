// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package health_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/store"
)

func read(values ...float64) health.Answer {
	a := health.Answer{Asked: true, Series: []health.Series{}}
	for _, v := range values {
		a.Series = append(a.Series, health.Series{Value: v})
	}
	return a
}

func firing(names ...string) health.Answer {
	a := health.Answer{Asked: true, Series: []health.Series{}}
	for _, n := range names {
		a.Series = append(a.Series, health.Series{Name: n, Value: 1})
	}
	return a
}

var down = health.Answer{Asked: true, Err: errors.New("the metrics API answered 502: Bad Gateway")}

func TestStream(t *testing.T) {
	now := at(12, 15, 10, 0)
	r := health.Defaults()
	stream := func(runs ...store.JobRun) health.Job {
		return r.NewJob("ingest-orders", store.Stream, newestFirst(runs...))
	}
	live := stream(ran(at(12, 1, 8, 0), 0, running))
	crashed := stream(ran(at(12, 1, 8, 0), 2*time.Hour, failed))
	cases := []struct {
		name          string
		job           health.Job
		age, alerts   health.Answer
		state         journey.State
		figure, words string
	}{
		{"a fresh checkpoint", live, read(10.9), firing(), journey.StateOK, "", "Checkpointed at 15 Dec 09:59 UTC"},
		{"the oldest series counts", live, read(1200, 10.9), firing(), journey.StateLate, "", "older than 10 min counts as late"},
		{"an old checkpoint", live, read(3 * 3600), firing(), journey.StateLate, "", "Late: last checkpoint at 15 Dec 07:00 UTC"},
		{"no series", live, read(), firing(), journey.StateUnknown, "", "no series for this job"},
		{"no answer", live, down, firing(), journey.StateUnknown, "", "metrics unavailable: the metrics API answered 502"},
		{"no metrics read", live, health.Answer{}, health.Answer{}, journey.StateUnknown, "", "none are read"},
		{"a firing alert", live, read(10.9), firing("StreamLagging", "StreamDown"), journey.StateFailed, "alert", "Alerts firing: StreamDown, StreamLagging"},
		{"an alert on a stream that ended", stream(ran(at(12, 1, 8, 0), time.Hour)), health.Answer{}, firing("StreamDown"), journey.StateFailed, "alert", "Alert firing: StreamDown"},
		{"alerts unavailable", live, read(10.9), down, journey.StateUnknown, "", "alerts unavailable: the metrics API answered 502"},
		{"a crash stands, alert or not", crashed, read(10.9), firing("StreamDown"), journey.StateFailed, "1 Dec", "executor lost"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := r.Stream(c.job, health.StreamAnswers{CheckpointAge: c.age, Alerts: c.alerts}, now)
			words := v.Status + " / " + v.Reason
			if v.State != c.state || v.Figure.Text != c.figure || !strings.Contains(words, c.words) {
				t.Fatalf("Stream() = %s %q %q; want %s %q with %q", v.State, v.Figure.Text, words, c.state, c.figure, c.words)
			}
			if v.State != journey.StateOK && v.Reason == "" {
				t.Fatalf("Stream() = %s without a reason", v.State)
			}
		})
	}
}

func TestAFreshCheckpointIsDated(t *testing.T) {
	now := at(12, 15, 10, 0)
	r := health.Defaults()
	j := r.NewJob("ingest-orders", store.Stream, []store.JobRun{ran(at(12, 1, 8, 0), 0, running)})
	v := r.Stream(j, health.StreamAnswers{CheckpointAge: read(90), Alerts: firing()}, now)
	if v.Figure.Since == nil || !v.Figure.Since.Equal(now.Add(-90*time.Second)) {
		t.Fatalf("Since = %v; want 90 s before now", v.Figure.Since)
	}
}

func TestLag(t *testing.T) {
	cases := []struct {
		name          string
		consumers     []string
		lags          []health.Answer
		state         journey.State
		figure, words string
	}{
		{"no consumer", nil, nil, journey.StateUnknown, "no metrics", "judged by its consumers' lag"},
		{"one consumer", []string{"ingest-orders"}, []health.Answer{read(0)}, journey.StateOK, "lag 0", "Lag 0 records: ingest-orders 0"},
		{"summed per consumer", []string{"a", "b"}, []health.Answer{read(1000, 234), read(5_600_000)}, journey.StateOK, "lag 5.6M", "a 1234, b 5600000"},
		{"one without series", []string{"a", "b"}, []health.Answer{read(1), read()}, journey.StateUnknown, "", "no series for b"},
		{"one unavailable", []string{"a", "b"}, []health.Answer{down, read(1)}, journey.StateUnknown, "", "metrics unavailable for a: the metrics API"},
		{"not asked", []string{"a"}, []health.Answer{{}}, journey.StateUnknown, "no metrics", "no metrics are read"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := health.Lag(c.consumers, c.lags)
			words := v.Status + " / " + v.Reason
			if v.State != c.state || v.Figure.Text != c.figure || !strings.Contains(words, c.words) {
				t.Fatalf("Lag() = %s %q %q; want %s %q with %q", v.State, v.Figure.Text, words, c.state, c.figure, c.words)
			}
		})
	}
}

func TestCompactFigures(t *testing.T) {
	for v, want := range map[float64]string{0: "0", 999: "999", 1234: "1.2k", 12_345: "12k", 999_999: "1M", 5_600_000: "5.6M", 2.4e9: "2.4G"} {
		if got := health.Compact(v); got != want {
			t.Errorf("Compact(%v) = %q; want %q", v, got, want)
		}
	}
}

// Every read that was refused is named, whatever decides the state. One that
// failed is named only where the reason is a read without an answer.
func TestAVerdictNamesTheReadsWithoutAnAnswer(t *testing.T) {
	r, now := health.Defaults(), time.Now()
	at := now.Add(-time.Hour)
	up := r.NewJob("s", store.Stream, []store.JobRun{ran(at, 0, running)})
	fell := r.NewJob("s", store.Stream, []store.JobRun{ran(at, time.Minute, func(run *store.JobRun) { run.Outcome = store.Failed })})
	lost := func(m health.Miss) health.Answer { return health.Answer{Asked: true, Err: errors.New("no"), Miss: m} }
	failed, refused, unsaid := lost(health.Failed), lost(health.Refused), lost(health.Unsaid)
	firing := health.Answer{Asked: true, Series: []health.Series{{Name: "Down"}}}
	stream := func(j health.Job, age, alerts health.Answer) health.Verdict {
		return r.Stream(j, health.StreamAnswers{CheckpointAge: age, Alerts: alerts}, now)
	}
	lag := func(lags ...health.Answer) health.Verdict { return health.Lag(make([]string, len(lags)), lags) }
	for name, tc := range map[string]struct {
		got  health.Verdict
		want string
	}{
		"both answer":                            {stream(up, read(1), read()), "[]"},
		"no series":                              {stream(up, read(), read()), "[]"},
		"no series, alerts failed":               {stream(up, read(), failed), "[]"},
		"no series, alerts refused":              {stream(up, read(), refused), "[{alerts true}]"},
		"checkpoints refused, alerts failed":     {stream(up, refused, failed), "[{checkpoints true} {alerts false}]"},
		"checkpoints failed, alerts refused":     {stream(up, failed, refused), "[{checkpoints false} {alerts true}]"},
		"alerts refused":                         {stream(up, read(1), refused), "[{alerts true}]"},
		"alerts failed":                          {stream(up, read(1), failed), "[{alerts false}]"},
		"a late checkpoint, alerts refused":      {stream(up, read(3000), refused), "[{alerts true}]"},
		"a late checkpoint, alerts failed":       {stream(up, read(3000), failed), "[]"},
		"a failed run, both refused":             {stream(fell, refused, refused), "[{checkpoints true} {alerts true}]"},
		"a failed run, both failed":              {stream(fell, failed, failed), "[]"},
		"an alert firing, checkpoints refused":   {stream(up, refused, firing), "[{checkpoints true}]"},
		"one lag failed":                         {lag(read(1), failed), "[{lag false}]"},
		"a lag refused after one failed":         {lag(failed, refused), "[{lag true}]"},
		"a lag failed after one refused":         {lag(refused, failed), "[{lag true}]"},
		"a lag refused after one without series": {lag(read(), refused), "[{lag true}]"},
		"a lag failed after one without series":  {lag(read(), failed), "[]"},
		"a hidden job's lag":                     {lag(unsaid), "[]"},
		"a hidden job's lag, before one failed":  {lag(unsaid, failed), "[]"},
		"a hidden job's lag, after one failed":   {lag(failed, unsaid), "[{lag false}]"},
	} {
		if got := fmt.Sprint(tc.got.NoAnswer); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
}
