// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package graph

import (
	"reflect"
	"slices"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
)

// Refs is the name of every hop held, in no order.
func (g *Graph) Refs() []store.HopRef {
	g.mu.RLock()
	defer g.mu.RUnlock()
	refs := make([]store.HopRef, 0, len(g.refs))
	for r := range g.refs {
		refs = append(refs, r)
	}
	return refs
}

// Differing returns the hops named by refs that are held otherwise than h,
// the store's answer for refs, gives them. An edge to a hop that is not held
// does not count: that hop is the one that differs. Neither does one to a hop
// that waits accepts, which is about to be read.
func (g *Graph) Differing(refs []store.HopRef, h store.Hops, waits func(store.HopRef) bool) []store.HopRef {
	type key struct {
		store.HopRef // the other end
		store.Access
	}
	given := map[store.HopRef]*node{}
	for _, d := range h.Datasets {
		given[datasetRef(d.Ref)] = datasetNode(d)
	}
	for _, j := range h.Jobs {
		given[jobRef(j.Ref)] = jobNode(g.rules, j, h.Runs[j.Ref], h.Teams)
	}

	g.mu.RLock()
	defer g.mu.RUnlock()
	edges := map[store.HopRef]map[key]store.Edge{}
	for _, e := range h.Edges {
		job, dataset := jobRef(e.Job), datasetRef(e.Dataset)
		for _, ends := range [2][2]store.HopRef{{job, dataset}, {dataset, job}} {
			if _, held := g.refs[ends[1]]; !held || waits(ends[1]) {
				continue
			}
			if edges[ends[0]] == nil {
				edges[ends[0]] = map[key]store.Edge{}
			}
			edges[ends[0]][key{ends[1], e.Access}] = e
		}
	}
	same := func(r store.HopRef) bool {
		n := given[r]
		i, held := g.refs[r]
		if !held || n == nil {
			return !held && n == nil
		}
		if !reflect.DeepEqual(asRead(n, g.slots[i].node), g.slots[i].node) {
			return false
		}
		compared := 0
		for _, e := range g.edges(i) {
			other := jobRef(e.Job)
			if r.Kind == store.JobHop {
				other = datasetRef(e.Dataset)
			}
			if waits(other) {
				continue
			}
			if compared++; edges[r][key{other, e.Access}] != e {
				return false
			}
		}
		return compared == len(edges[r])
	}
	var out []store.HopRef
	for _, r := range refs {
		if !same(r) {
			out = append(out, r)
		}
	}
	return out
}

// asRead is n with the reasons and schedules that held took from a job nobody
// owned given that team: the job may have gained one since, which is no change
// to n.
func asRead(n, held *node) *node {
	if n.job == nil || held.job == nil {
		return n
	}
	out := *n
	give := func(to, from judged) judged {
		to.facts.Facts = to.facts.Facts.Clone()
		f, h := to.facts.Facts, from.facts.Facts
		for _, r := range [2][2]*health.RunFacts{{&f.Newest, &h.Newest}, {&f.Ended, &h.Ended}} {
			if r[1].ReasonTeam == owner.Unowned && r[0].ReasonJob == r[1].ReasonJob {
				r[0].ReasonTeam = owner.Unowned
			}
		}
		return to
	}
	out.judged = give(n.judged, held.judged)
	if n.alone != nil && held.alone != nil {
		alone := give(*n.alone, *held.alone)
		out.alone = &alone
	}
	out.schedulers = slices.Clone(n.schedulers)
	for i := range out.schedulers {
		if i < len(held.schedulers) && held.schedulers[i] == (scheduler{out.schedulers[i].job, owner.Unowned}) {
			out.schedulers[i].team = owner.Unowned
		}
	}
	return &out
}
