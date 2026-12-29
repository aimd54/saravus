// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
)

// sent is a store that recordAll gives events to in groups.
type sent struct {
	store.Store
	groups func(rs []store.Record) [][]store.Record
}

// ways are how recordAll hands a list of events to a store. Each leaves the
// same rows.
var ways = []struct {
	name   string
	groups func(t *testing.T) func(rs []store.Record) [][]store.Record
}{
	{"OneAtATime", func(*testing.T) func([]store.Record) [][]store.Record {
		return func(rs []store.Record) (out [][]store.Record) {
			for _, r := range rs {
				out = append(out, []store.Record{r})
			}
			return out
		}
	}},
	{"InOneGroup", func(*testing.T) func([]store.Record) [][]store.Record {
		return func(rs []store.Record) [][]store.Record { return [][]store.Record{rs} }
	}},
	{"InRandomGroups", func(t *testing.T) func([]store.Record) [][]store.Record {
		r := random(t)
		return func(rs []store.Record) [][]store.Record { return cut(r, repeated(r, mixed(r, rs))) }
	}},
}

// random is a source whose seed the test logs.
func random(t *testing.T) *rand.Rand {
	seed := rand.Uint64() //nolint:gosec // G404: an order for tests
	t.Logf("seed %d", seed)
	return rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // G404: an order for tests
}

// mixed is rs in another order, in which one job's events keep theirs.
func mixed(r *rand.Rand, rs []store.Record) []store.Record {
	var jobs []lineage.Ref
	of := map[lineage.Ref][]store.Record{}
	for i, rec := range rs {
		job := lineage.Ref{Namespace: "no job", Name: fmt.Sprint(i)}
		if rec.Job != nil {
			job = rec.Job.Ref
		}
		if of[job] == nil {
			jobs = append(jobs, job)
		}
		of[job] = append(of[job], rec)
	}
	var out []store.Record
	for len(jobs) > 0 {
		i := r.IntN(len(jobs))
		job := jobs[i]
		out = append(out, of[job][0])
		if of[job] = of[job][1:]; len(of[job]) == 0 {
			jobs = slices.Delete(jobs, i, i+1)
		}
	}
	return out
}

// repeated is rs with some events sent again, at any place after the first.
func repeated(r *rand.Rand, rs []store.Record) []store.Record {
	out := slices.Clone(rs)
	for _, rec := range rs {
		if r.IntN(3) == 0 {
			first := slices.IndexFunc(out, func(o store.Record) bool { return o.Key == rec.Key })
			out = slices.Insert(out, first+1+r.IntN(len(out)-first), rec)
		}
	}
	return out
}

func cut(r *rand.Rand, rs []store.Record) (out [][]store.Record) {
	for len(rs) > 0 {
		n := 1 + r.IntN(len(rs))
		out, rs = append(out, rs[:n]), rs[n:]
	}
	return out
}

// history is n events of a few jobs, runs and datasets within five minutes,
// from senders of several teams, some of them listed. Some events are
// refused, and some cannot be recorded.
func history(r *rand.Rand, n int) []store.Record {
	pick := func(from ...string) string { return from[r.IntN(len(from))] }
	var out []store.Record
	for i := range n {
		at := At(7, 9, 0, r.IntN(300))
		rec := store.Record{Key: fmt.Sprint("h", i), ReceivedAt: at.Add(time.Duration(i) * time.Second), Time: at,
			Team: pick("team-a", "team-a", "team-b", owner.Unowned), Sender: pick(relay, other), Listed: r.IntN(4) > 0, Raw: []byte(fmt.Sprint(i))}
		for range r.IntN(4) {
			d := store.Dataset{Ref: lineage.Ref{Namespace: "ns", Name: pick("a", "B", "c", "D", "e")}, Team: pick("team-a", "Team-b", owner.Unowned), Topic: r.IntN(2) == 0}
			rec.Datasets = append(rec.Datasets, d)
		}
		if len(rec.Datasets) > 0 && r.IntN(10) == 0 {
			out = append(out, rec)
			continue
		}
		job := func() lineage.Ref { return lineage.Ref{Namespace: "jobs", Name: pick("a", "B", "c", "D", "e", "F")} }
		rec.Job = &store.JobClaim{Ref: job()}
		if r.IntN(3) > 0 {
			rec.Job.Kind, rec.Job.Integration = store.JobKind(pick("batch", "stream", "dashboard")), pick("SPARK", "flink", "TRINO")
		}
		for _, d := range rec.Datasets {
			rec.Edges = append(rec.Edges, store.EdgeClaim{Dataset: d.Ref, Access: store.Access(pick("reads", "writes"))})
		}
		u := &store.RunUpdate{ID: RunID(r.IntN(6)), EngineID: store.EngineID(pick("FLINK", "SPARK", "AIRFLOW"), pick("", "", "x", "Y")),
			Type: lineage.Type(pick(string(lineage.Start), string(lineage.Running), string(lineage.Complete), string(lineage.Fail), string(lineage.Abort)))}
		if r.IntN(2) == 0 {
			u.Parent, u.ParentJob = RunID(r.IntN(6)), job()
		}
		if r.IntN(3) == 0 {
			u.NominalStart = ptr(At(7, r.IntN(9), 0, 0))
		}
		if u.Type != lineage.Start && r.IntN(2) == 0 {
			u.Rows = ptr(int64(r.IntN(3)))
		}
		if u.Type == lineage.Fail {
			u.Error = pick("", "no space", "Not found")
		}
		if r.IntN(12) > 0 {
			rec.Run = u
		}
		if r.IntN(10) == 0 {
			rec.Job.Integration = "\x00"
		}
		out = append(out, rec)
	}
	return out
}

// kinds of answer to an event.
func answered(o store.Recorded) string {
	switch {
	case o.Err == nil && o.Stored:
		return "stored"
	case o.Err == nil:
		return "duplicate"
	case errors.Is(o.Err, store.ErrClaimed):
		return "claimed"
	case errors.Is(o.Err, store.ErrInvalid):
		return "invalid"
	}
	return o.Err.Error()
}

// A random history gives each event the same answer, and leaves the same
// rows, as in memory one event after the other: in one group, and in groups
// cut at random, with repeats and the jobs mixed.
func groupsChangeNothing(t *testing.T, s store.Store) {
	r := random(t)
	for round := range 6 {
		// Each round has names of its own, and is compared alone.
		reference, rs := memory.New(), history(r, 150)
		for i := range rs {
			rs[i].Key = fmt.Sprint(round, rs[i].Key)
			rename := func(ref *lineage.Ref) { ref.Namespace = fmt.Sprint(ref.Namespace, round) }
			for j := range rs[i].Datasets {
				rename(&rs[i].Datasets[j].Ref)
			}
			for j := range rs[i].Edges {
				rename(&rs[i].Edges[j].Dataset)
			}
			if rs[i].Job != nil {
				rename(&rs[i].Job.Ref)
			}
			if rs[i].Run != nil && rs[i].Run.Parent != "" {
				rename(&rs[i].Run.ParentJob)
			}
		}
		want, count := map[string]string{}, map[string]int{}
		var accepted, others []store.Record
		for _, rec := range rs {
			stored, err := reference.Record(ctx, rec)
			want[rec.Key] = answered(store.Recorded{Stored: stored, Err: err})
			count[want[rec.Key]]++
			if stored {
				accepted = append(accepted, rec)
			} else {
				others = append(others, rec)
			}
		}
		if count["stored"] < 30 || count["claimed"] < 10 || count["invalid"] == 0 || len(count) != 3 {
			t.Fatalf("round %d is answered %v, too few of one kind to say anything", round, count)
		}
		groups := [][]store.Record{rs}
		if round > 0 {
			groups = cut(r, mixed(r, rs))
		}
		seen := map[string]bool{}
		for _, g := range groups {
			// An event of the group, or of one before it, comes again at its end.
			for range 5 {
				again := accepted[r.IntN(len(accepted))]
				if seen[again.Key] || slices.ContainsFunc(g, func(o store.Record) bool { return o.Key == again.Key }) {
					g = append(slices.Clone(g), again)
				}
			}
			for i, o := range s.RecordAll(ctx, g) {
				switch key, got := g[i].Key, answered(o); {
				case !seen[key] && got != want[key]:
					t.Fatalf("round %d: %s is answered %s, want %s", round, key, got, want[key])
				case seen[key] && got == "stored":
					t.Fatalf("round %d: %s is stored twice", round, key)
				}
				seen[g[i].Key] = true
			}
		}
		if len(seen) != len(accepted)+len(others) {
			t.Fatalf("round %d: %d events sent, want %d", round, len(seen), len(rs))
		}
		equal(t, fmt.Sprintf("round %d", round), only(snap(t, s), round), only(snap(t, reference), round))
	}
}

// only is what one round of groupsChangeNothing left.
func only(sn snapshot, round int) snapshot {
	ends := fmt.Sprint(round)
	theirs := func(ref lineage.Ref) bool { return ref.Namespace != "ns"+ends && ref.Namespace != "jobs"+ends }
	sn.Graph.Datasets = slices.DeleteFunc(sn.Graph.Datasets, func(d store.Dataset) bool { return theirs(d.Ref) })
	sn.Graph.Jobs = slices.DeleteFunc(sn.Graph.Jobs, func(j store.Job) bool { return theirs(j.Ref) })
	sn.Graph.Edges = slices.DeleteFunc(sn.Graph.Edges, func(e store.Edge) bool { return theirs(e.Job) })
	runs := map[string][]store.Run{}
	for _, j := range sn.Graph.Jobs {
		runs[j.String()] = sn.Runs[j.String()]
	}
	sn.Runs = runs
	sn.Events = slices.DeleteFunc(sn.Events, func(key string) bool { return key[:1] != ends })
	return sn
}

// Of a group, the event of another team and the one that cannot be held are
// refused, each with its own answer, and the others are recorded. The first
// event of a new job decides its team for the rest of the group. A refused
// event's key stays free for its owner.
func aRefusedEventFailsAlone(t *testing.T, s store.Store) {
	mine := rec("1", At(5, 9, 0, 0), "team-sales", spark, run(1, lineage.Start), in, gold)
	taken := rec("3", At(5, 9, 5, 0), "team-ingest", spark, run(2, lineage.Start), in, nil)
	freed := rec("3", At(5, 9, 5, 0), "team-sales", spark, run(2, lineage.Start), nil, gold)
	broken := rec("2", At(5, 9, 9, 0), "team-sales", spark, run(3, lineage.Start), in, gold)
	broken.Run.EngineID = "\x00"
	last := rec("4", At(5, 9, 1, 0), "team-sales", dash, nil, gold, nil)
	out := s.RecordAll(ctx, []store.Record{mine, broken, taken, freed, mine, last})
	var got []string
	for _, o := range out {
		got = append(got, answered(o))
	}
	if want := []string{"stored", "invalid", "claimed", "stored", "duplicate", "stored"}; !slices.Equal(got, want) {
		t.Fatalf("answers %v, want %v", got, want)
	}
	sn := snap(t, s)
	equal(t, "the events", sn.Events, []string{"1", "3", "4"})
	if len(sn.Graph.Jobs) != 2 || len(sn.Graph.Datasets) != 2 || len(sn.Graph.Edges) != 3 || len(sn.Runs[Spark.String()]) != 2 {
		t.Fatalf("recorded %+v", sn)
	}
	if out := s.RecordAll(ctx, nil); len(out) != 0 {
		t.Fatalf("no event gives %v", out)
	}
}

// What each event of a group changes is noted, each run of one job too: the
// dashboard's run is below the second.
func aGroupNotesItsHops(t *testing.T, s store.Store) {
	recordAll(t, s, []store.Record{rec("below", At(5, 9, 0, 0), "team-sales", dash, under(9, lineage.Start, 1, Spark), nil, nil)})
	at := now(t, s)
	refused := rec("3", At(5, 9, 0, 0), "team-ingest", spark, nil, nil, []lineage.Ref{Topic})
	s.RecordAll(ctx, []store.Record{
		rec("0", At(5, 9, 0, 0), "team-sales", spark, run(2, lineage.Start), nil, gold),
		rec("1", At(5, 9, 0, 0), "team-sales", spark, run(1, lineage.Start), nil, gold),
		rec("2", At(5, 9, 0, 0), "team-ingest", flink, nil, nil, in), refused,
	})
	at = wantChanged(t, s, "a group", at, jobHop(Spark), jobHop(Flink), jobHop(Dash), datasetHop(Gold), datasetHop(Ingest))
	wantChanged(t, s, "read already", at)
}
