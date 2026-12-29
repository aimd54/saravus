// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package health_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/store"
)

func TestSnapshot(t *testing.T) {
	r := health.Defaults()
	const id = "e3e2fec7cd98b33e3d5e1cf2e9445709"
	started := at(11, 10, 9, 0)
	stream := r.NewJob("ingest-orders", store.Stream, []store.JobRun{ran(started, 0, running, func(run *store.JobRun) { run.EngineID = id })})
	nameless := r.NewJob("nameless", store.Batch, []store.JobRun{ran(started, minute)})
	const dagRun = "scheduled__2026-11-10T09:00:00+00:00"
	taskOf := func(run string) health.Job {
		return r.NewJob("load", store.Batch, []store.JobRun{ran(started, minute, func(r *store.JobRun) { r.EngineID = store.EngineID("AIRFLOW", run) })})
	}
	task, lookalike := taskOf(dagRun), taskOf(id)
	history := nights(every(at(11, 1, 2, 0), day, 9)...)
	for i := range history {
		rows(&history[i])
	}
	batch := r.NewJob("append", store.Batch, newestFirst(history...))
	// The stream commits every 5 minutes; its last write is at 10:00.
	commits := every(at(11, 10, 9, 15), 5*minute, 10)
	last := commits[len(commits)-1]
	found := func(changes ...func(*health.Snapshots)) health.Snapshots {
		s := health.Snapshots{Asked: true, Found: true, Last: &last, Added: ptr(int64(1)), EngineID: id, Engine: "flink", Log: commits}
		for _, c := range changes {
			c(&s)
		}
		return s
	}
	written := last.Add(2 * minute)
	// These cases give the status in full.
	whole := map[string]bool{"no count": true, "no writer named": true}
	boom := errors.New("the catalog answered 500: boom")
	for _, tc := range []struct {
		name    string
		s       health.Snapshots
		writers []health.Job
		now     time.Time
		state   journey.State
		figure  string
		status  string
		reason  string
	}{
		{"its writer's ID, any case", found(func(s *health.Snapshots) { s.EngineID = strings.ToUpper(id) }), []health.Job{stream}, written,
			journey.StateOK, "written", "Written at 10 Nov 10:00 UTC by ingest-orders, 1 row added", ""},
		{"rows added", found(func(s *health.Snapshots) { s.Added = ptr(int64(2)) }), []health.Job{stream}, written,
			journey.StateOK, "written", "by ingest-orders, 2 rows added", ""},
		{"no count", found(func(s *health.Snapshots) { s.Added = nil }), []health.Job{stream}, written,
			journey.StateOK, "written", "Written at 10 Nov 10:00 UTC by ingest-orders", ""},
		{"a writer not recorded", found(func(s *health.Snapshots) { s.EngineID = "0000" }), []health.Job{stream}, written,
			journey.StateOK, "written", "by flink,", ""},
		{"a writer whose run has no ID", found(func(s *health.Snapshots) { s.EngineID = strings.Repeat("a", 1001) }), []health.Job{nameless}, written,
			journey.StateUnknown, "", "by flink,", "no job writing it has a cadence"},
		{"no writer named, and a run without an ID", found(func(s *health.Snapshots) { s.EngineID = "" }), []health.Job{nameless}, written,
			journey.StateUnknown, "", "by flink,", "no job writing it has a cadence"},
		{"a writer named as an Airflow DAG run is", found(func(s *health.Snapshots) { s.EngineID = dagRun }), []health.Job{task}, written,
			journey.StateUnknown, "", "by flink,", "no job writing it has a cadence"},
		{"a writer named as an Airflow DAG run is kept", found(func(s *health.Snapshots) { s.EngineID = "airflow/" + dagRun }), []health.Job{task}, written,
			journey.StateUnknown, "", "by flink,", "no job writing it has a cadence"},
		{"a DAG run with a Flink job's ID", found(), []health.Job{lookalike}, written,
			journey.StateUnknown, "", "by flink,", "no job writing it has a cadence"},
		{"no writer named", found(func(s *health.Snapshots) { s.EngineID, s.Engine, s.Added = "", "", nil }), []health.Job{stream}, written,
			journey.StateOK, "written", "Written at 10 Nov 10:00 UTC", ""},
		{"a stream's table past its commits", found(), []health.Job{stream}, last.Add(30 * minute),
			journey.StateLate, "due 10:05", "Late: expected by 10 Nov 10:05 UTC from ingest-orders", "Written at 10 Nov 10:00 UTC by ingest-orders"},
		{"within its tolerance", found(), []health.Job{stream}, last.Add(12 * minute),
			journey.StateOK, "written", "by ingest-orders", ""},
		// Only the newest 14 commits count: the irregular ones before them
		// are forgotten.
		{"a long log", found(func(s *health.Snapshots) {
			s.Log = append(append(every(at(11, 10, 1, 0), 47*minute, 3), every(at(11, 10, 5, 0), 13*minute, 3)...), every(at(11, 10, 8, 55), 5*minute, 14)...)
		}), []health.Job{stream}, written, journey.StateOK, "written", "by ingest-orders", ""},
		{"too few commits", found(func(s *health.Snapshots) { s.Log = commits[7:] }), []health.Job{stream}, written,
			journey.StateUnknown, "", "Written at", "no job writing it has a cadence"},
		{"never written", found(func(s *health.Snapshots) { s.Last, s.Added, s.Log = nil, nil, nil }), []health.Job{stream}, written,
			journey.StateUnknown, "no write", "Unknown", "the catalog holds no snapshot of it"},
		{"only rewrites kept", found(func(s *health.Snapshots) { s.Last, s.Added, s.Log, s.Rewrites = nil, nil, nil, 1 }), []health.Job{stream}, written,
			journey.StateUnknown, "no write", "Unknown", "the catalog keeps no write of it, only 1 snapshot that rewrote files"},
		// The batch job's last run ended at 02:11 on the 9th; the catalog
		// says the table was written at 03:00 on the 10th, by Spark.
		{"a batch writer past due", found(func(s *health.Snapshots) {
			s.Last, s.EngineID, s.Engine, s.Log = ptr(at(11, 10, 3, 0)), "", "spark", nil
		}), []health.Job{batch}, at(11, 10, 5, 0),
			journey.StateLate, "due 02:10", "from append", "Written at 10 Nov 03:00 UTC by spark, 1 row added"},
		{"a batch writer on time", found(func(s *health.Snapshots) {
			s.Last, s.EngineID, s.Engine, s.Log = ptr(at(11, 9, 3, 0)), "", "spark", nil
		}), []health.Job{batch}, at(11, 9, 12, 0),
			journey.StateOK, "written", "Written at 9 Nov 03:00 UTC by spark", ""},
		// The snapshots of a known batch writer's table give no cadence.
		{"a batch writer with too few runs", found(func(s *health.Snapshots) { s.EngineID, s.Engine = "", "spark" }),
			[]health.Job{r.NewJob("append", store.Batch, newestFirst(history[:2]...))}, last.Add(30 * minute),
			journey.StateUnknown, "", "Written at 10 Nov 10:00 UTC by spark", "no job writing it has a cadence"},
		{"an error, the runs on time", health.Snapshots{Asked: true, Err: boom}, []health.Job{batch}, at(11, 9, 12, 0),
			journey.StateOK, "written", "Written at 9 Nov 02:11 UTC by append", ""},
		{"an error, the runs saying nothing", health.Snapshots{Asked: true, Err: boom}, []health.Job{stream}, written,
			journey.StateUnknown, "no write", "Unknown", "no run that writes it has completed; catalog unavailable: the catalog answered 500: boom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := r.Snapshot(tc.s, tc.writers, tc.now)
			if v.State != tc.state || v.Figure.Text != tc.figure || !strings.Contains(v.Status, tc.status) || !strings.Contains(v.Reason, tc.reason) ||
				(whole[tc.name] && v.Status != tc.status) {
				t.Fatalf("got %+v", v)
			}
			if tc.state == journey.StateOK && tc.s.Last != nil && (v.Figure.Since == nil || !v.Figure.Since.Equal(*tc.s.Last)) {
				t.Fatalf("since %v, want the last write %v", v.Figure.Since, tc.s.Last)
			}
		})
	}
}

// Until the catalog is asked, or when it has no such table, a table is
// judged by its writers' runs alone. So it is when the catalog fails and
// the runs say ok or late.
func TestSnapshotWithoutTheCatalog(t *testing.T) {
	r := health.Defaults()
	history := nights(every(at(11, 1, 2, 0), day, 9)...)
	for i := range history {
		rows(&history[i])
	}
	writers := []health.Job{r.NewJob("append", store.Batch, newestFirst(history...))}
	for _, now := range []time.Time{at(11, 9, 12, 0), at(11, 10, 5, 0)} {
		want := r.Table(writers, now)
		if want.State == journey.StateUnknown {
			t.Fatalf("at %v the runs say %+v", now, want)
		}
		for _, s := range []health.Snapshots{{}, {Asked: true}, {Asked: true, Err: errors.New("boom")}} {
			if got := r.Snapshot(s, writers, now); !reflect.DeepEqual(got, want) {
				t.Errorf("%+v at %v: %+v, want %+v", s, now, got, want)
			}
		}
	}
}

// With no job known to write it, a table is due again by the times of its
// snapshots alone, and no writer is named as the one waited for.
func TestSnapshotWithNoKnownWriter(t *testing.T) {
	r := health.Defaults()
	nightly := every(at(11, 1, 2, 0), day, 9)
	last := nightly[len(nightly)-1]
	for _, tc := range []struct {
		name                   string
		log                    []time.Time
		now                    time.Time
		state                  journey.State
		figure, status, reason string
	}{
		{"its next write not due", nightly, last.Add(12 * time.Hour),
			journey.StateOK, "written", "Written at 9 Nov 02:00 UTC by spark, 3 rows added", ""},
		{"at its tolerance", nightly, last.Add(day + 10*minute),
			journey.StateOK, "written", "Written at 9 Nov 02:00 UTC by spark, 3 rows added", ""},
		{"past its tolerance", nightly, last.Add(day + 11*minute),
			journey.StateLate, "due 02:00", "Late: expected by 10 Nov 02:00 UTC", "Written at 9 Nov 02:00 UTC by spark, 3 rows added"},
		{"enough snapshots", nightly[4:], last.Add(2 * day),
			journey.StateLate, "due 10 Nov", "Late: expected by 10 Nov 02:00 UTC", "Written at 9 Nov 02:00 UTC by spark, 3 rows added"},
		{"too few writes", nightly[5:], last.Add(30 * day),
			journey.StateUnknown, "", "Written at 9 Nov 02:00 UTC by spark, 3 rows added", "no job has been seen writing it: 4 writes kept, and a cadence takes 5"},
		{"one write", nightly[8:], last.Add(30 * day),
			journey.StateUnknown, "", "Written at 9 Nov 02:00 UTC by spark, 3 rows added", "no job has been seen writing it: 1 write kept, and a cadence takes 5"},
		{"writes in a row", every(last.Add(-4*time.Minute), time.Minute, 5), last.Add(30 * day),
			journey.StateUnknown, "", "Written at 9 Nov 02:00 UTC by spark, 3 rows added", "no job has been seen writing it: its writes have not come at an even pace for more than 10 min"},
		{"irregular writes", []time.Time{at(11, 1, 2, 0), at(11, 1, 3, 0), at(11, 4, 9, 0), at(11, 4, 9, 30), at(11, 8, 1, 0), last}, last.Add(30 * day),
			journey.StateUnknown, "", "Written at 9 Nov 02:00 UTC by spark, 3 rows added", "no job has been seen writing it: its writes are too irregular to expect the next one"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := health.Snapshots{Asked: true, Found: true, Last: &last, Added: ptr(int64(3)), Engine: "spark", Log: tc.log}
			v := r.Snapshot(s, nil, tc.now)
			if v.State != tc.state || v.Figure.Text != tc.figure || v.Status != tc.status || v.Reason != tc.reason {
				t.Fatalf("got %+v", v)
			}
		})
	}
}

// Another team's table is judged by the catalog alone: the viewer's own
// runs never give it a state, and only name the writer.
func TestNeighbour(t *testing.T) {
	r := health.Defaults()
	nightly := every(at(11, 1, 2, 0), day, 9)
	last := nightly[len(nightly)-1]
	own := r.NewJob("mine", store.Batch, []store.JobRun{ran(last, minute, func(run *store.JobRun) { run.EngineID = "abc" })})
	found := health.Snapshots{Asked: true, Found: true, Last: &last, Added: ptr(int64(3)), Engine: "spark", Log: nightly}
	with := func(change func(*health.Snapshots)) health.Snapshots { s := found; change(&s); return s }
	for _, tc := range []struct {
		name                   string
		s                      health.Snapshots
		now                    time.Time
		state                  journey.State
		figure, status, reason string
	}{
		{"not asked", health.Snapshots{}, last, journey.StateUnknown, "", "Unknown", "another team's table is judged by the catalog alone, and it was not read"},
		{"refused", health.Snapshots{Asked: true, Err: errors.New("the catalog refused the request (403)")}, last, journey.StateUnknown, "", "Unknown",
			"another team's table is judged by the catalog alone; catalog unavailable: the catalog refused the request (403)"},
		{"no such table", health.Snapshots{Asked: true}, last, journey.StateUnknown, "", "Unknown", "another team's table is judged by the catalog alone, which has no such table"},
		{"never written", with(func(s *health.Snapshots) { s.Last, s.Log = nil, nil }), last, journey.StateUnknown, "no write", "Unknown", "the catalog holds no snapshot of it"},
		{"only rewrites kept", with(func(s *health.Snapshots) { s.Last, s.Log, s.Rewrites = nil, nil, 3 }), last, journey.StateUnknown, "no write", "Unknown",
			"the catalog keeps no write of it, only 3 snapshots that rewrote files"},
		{"on time", found, last.Add(12 * time.Hour), journey.StateOK, "written", "Written at 9 Nov 02:00 UTC by spark, 3 rows added", ""},
		{"written by the viewer's job", with(func(s *health.Snapshots) { s.EngineID = "ABC" }), last.Add(12 * time.Hour), journey.StateOK, "written",
			"Written at 9 Nov 02:00 UTC by mine, 3 rows added", ""},
		{"overdue", found, last.Add(day + 11*minute), journey.StateLate, "due 02:00", "Late: expected by 10 Nov 02:00 UTC", "Written at 9 Nov 02:00 UTC by spark, 3 rows added"},
		{"too few writes", with(func(s *health.Snapshots) { s.Log = nightly[6:] }), last, journey.StateUnknown, "",
			"Written at 9 Nov 02:00 UTC by spark, 3 rows added", "3 writes kept, and a cadence takes 5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := r.Neighbour(tc.s, []health.Job{own}, tc.now)
			if v.State != tc.state || v.Figure.Text != tc.figure || v.Status != tc.status || v.Reason != tc.reason {
				t.Fatalf("got %+v", v)
			}
		})
	}
}

// A stream's writes keep their pace, so that few of them are enough.
func TestAStreamsWritesAreExpectedAtOnce(t *testing.T) {
	r := health.Defaults()
	writes := every(at(11, 10, 9, 0), 20*time.Second, 5)
	last := writes[len(writes)-1]
	s := health.Snapshots{Asked: true, Found: true, Last: &last, Log: writes}
	stream := []health.Job{r.NewJob("ingest-orders", store.Stream, []store.JobRun{ran(at(11, 10, 8, 59), 0, running)})}
	for now, want := range map[time.Time]journey.State{last.Add(minute): journey.StateOK, last.Add(time.Hour): journey.StateLate} {
		if got := r.Snapshot(s, stream, now); got.State != want {
			t.Errorf("at %v: %+v, want %s", now, got, want)
		}
	}
}
