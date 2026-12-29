// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package graph

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/store"
)

func TestDifferingFindsEachKindOfDifference(t *testing.T) {
	open := func() *lake {
		l := newLake()
		in, out := l.table("team-a", "in", noon), l.table("team-a", "out", noon)
		j := l.job("team-a", "load", store.Completed)
		l.join(j, store.Reads, in, noon)
		l.join(j, store.Writes, out, noon)
		return l
	}
	in, out, load := datasetRef(table("in")), datasetRef(table("out")), jobRef(job("team-a", "load"))
	for _, tc := range []struct {
		name   string
		change func(*lake)
		want   []store.HopRef
	}{
		{"nothing", func(*lake) {}, nil},
		{"a team", func(l *lake) { d := l.datasets[in.Ref]; d.Team = "team-b"; l.datasets[in.Ref] = d }, []store.HopRef{in}},
		{"a time", func(l *lake) { j := l.jobs[load.Ref]; j.LastSeen = noon; l.jobs[load.Ref] = j }, []store.HopRef{load}},
		{"a run", func(l *lake) { l.runs[load.Ref][0].Outcome = store.Failed }, []store.HopRef{load}},
		{"an edge's time", func(l *lake) { l.edges[0].LastSeen = noon.Add(time.Minute) }, []store.HopRef{in, load}},
		{"an edge gone", func(l *lake) { l.edges = l.edges[1:] }, []store.HopRef{in, load}},
		{"an edge more", func(l *lake) { l.join(load.Ref, store.Reads, out.Ref, noon) }, []store.HopRef{out, load}},
		{"an edge the other way", func(l *lake) { l.edges[0].Access = store.Writes }, []store.HopRef{in, load}},
		// Its two datasets have lost an edge each.
		{"a job gone", func(l *lake) { l.remove(load) }, []store.HopRef{in, out, load}},
		// Its edge waits for a hop that is not held, which is the one that differs.
		{"a hop more", func(l *lake) { l.join(load.Ref, store.Writes, l.table("team-a", "new", noon), noon) }, []store.HopRef{datasetRef(table("new"))}},
	} {
		l := open()
		g := l.graph()
		tc.change(l)
		refs := append([]store.HopRef{in, out, load}, datasetRef(table("new")))
		got := g.Differing(refs, l.hops(refs), none)
		slices.SortFunc(got, store.CompareHops)
		slices.SortFunc(tc.want, store.CompareHops)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v differ, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCopyTakesOnlyWhatIsMissing(t *testing.T) {
	for seed := range uint64(50) {
		r := rand.New(rand.NewPCG(seed, 3))
		l := randomLake(r)
		from := l.graph()
		all := l.all()
		r.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
		some := all[:r.IntN(len(all))]
		rest := all[len(some):]
		g := New(health.Defaults())
		g.Apply(rest, l.hops(rest))
		g.Copy(from, append(slices.Clone(some), datasetRef(table("held by neither"))))
		sound(t, g)
		if differ := g.Differing(all, l.hops(all), none); len(differ) > 0 {
			t.Fatalf("seed %d: %v were not copied as they were", seed, differ)
		}

		// A hop that is held is newer than the one copied.
		old := l.graph()
		changed := l.change(r, 0)
		newer := l.graph()
		newer.Copy(old, slices.DeleteFunc(changed, func(h store.HopRef) bool { _, held := newer.refs[h]; return !held }))
		if differ := newer.Differing(l.all(), l.hops(l.all()), none); len(differ) > 0 {
			t.Fatalf("seed %d: %v were made older", seed, differ)
		}
	}
}

func none(store.HopRef) bool { return false }

// An edge to a hop that waits to be read is not compared, on either side.
func TestAnEdgeToAWaitingHopIsNoDifference(t *testing.T) {
	for _, change := range []func(*lake){
		func(l *lake) { l.edges = nil },
		func(l *lake) { l.edges[0].LastSeen = noon.Add(time.Minute) },
		func(l *lake) {
			l.edges = append(l.edges, store.Edge{Job: job("team-a", "load"), Dataset: table("in"), Access: store.Writes, FirstSeen: noon, LastSeen: noon})
		},
	} {
		l := newLake()
		l.join(l.job("team-a", "load", store.Completed), store.Reads, l.table("team-a", "in", noon), noon)
		g := l.graph()
		change(l)
		load := jobRef(job("team-a", "load"))
		waits := func(r store.HopRef) bool { return r == datasetRef(table("in")) }
		if got := g.Differing([]store.HopRef{load}, l.hops(l.all()), waits); got != nil {
			t.Errorf("%v differ", got)
		}
		if got := g.Differing([]store.HopRef{load}, l.hops(l.all()), none); len(got) != 1 {
			t.Errorf("with none waiting, %v differ", got)
		}
	}
}
