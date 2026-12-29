// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package graph

import (
	"slices"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
)

// risk is what risk is worked out from, on hops numbered anew: the drawn
// ones as in the drawing, then the others upstream of them.
type risk struct {
	next [][]int32
	// ranked are the drawn hops and the others that are late or failed, in
	// the graph's order.
	ranked []int32
	ids    map[int32]hopID // of the others in ranked
}

// Risk gives for each hop drawn the ID of the late or failed one its risk
// comes from, as health.MarkRisk does, or nothing when it is not at risk.
// states are the drawn hops' as judged. The cause may be a hop that is not
// drawn, but never one the viewer does not see.
func (d *Drawing) Risk(states []journey.State) []string {
	causes := make([]string, len(d.Hops))
	var bad []int32
	for _, n := range d.risk.ranked {
		if int(n) >= len(d.Hops) || states[n] == journey.StateLate || states[n] == journey.StateFailed {
			bad = append(bad, n)
		}
	}
	if len(bad) == 0 {
		return causes
	}
	for k, origin := range health.Spread(d.risk.next, bad)[:len(d.Hops)] {
		switch {
		case origin < 0:
		case int(origin) < len(d.Hops):
			causes[k] = d.Hops[origin].ID
		default:
			causes[k] = d.risk.ids[origin].String()
		}
	}
	return causes
}

// risks consults every hop the viewer sees upstream of those drawn, going
// through none that is hidden.
func (s *sight) risks(drawn []int32) risk {
	type pair struct{ from, to int32 }
	hops := slices.Clone(drawn)
	for k, i := range hops {
		s.consulted.add(i)
		s.place[i] = int32(k) //nolint:gosec // G115: a graph has far fewer hops than an int32 counts
	}
	var pairs []pair
	for k := 0; k < len(hops); k++ {
		for _, e := range s.at(hops[k]).in {
			if s.faded(e) || s.hidden(e.to) {
				continue
			}
			if s.consulted.add(e.to) {
				s.place[e.to] = int32(len(hops)) //nolint:gosec // G115: as above
				hops = append(hops, e.to)
			}
			pairs = append(pairs, pair{s.place[e.to], int32(k)}) //nolint:gosec // G115: as above
		}
	}
	r := risk{ids: map[int32]hopID{}}

	// Every list of next is a part of one array.
	fed := make([]int, len(hops))
	for _, p := range pairs {
		fed[p.from]++
	}
	r.next = make([][]int32, len(hops))
	all := make([]int32, len(pairs))
	for k, n := range fed {
		r.next[k], all = all[:0:n], all[n:]
	}
	for _, p := range pairs {
		r.next[p.from] = append(r.next[p.from], p.to)
	}

	ranked := slices.Clone(drawn)
	for k, i := range hops[len(drawn):] {
		if s.bad(i) {
			ranked = append(ranked, i)
			r.ids[int32(len(drawn)+k)] = s.at(i).id //nolint:gosec // G115: as above
		}
	}
	s.order(ranked)
	r.ranked = make([]int32, len(ranked))
	for k, i := range ranked {
		r.ranked[k] = s.place[i]
	}
	return r
}
