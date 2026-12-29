// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc

import (
	"context"
	"hash/fnv"
	"maps"
	"slices"
	"time"

	"github.com/aimd54/saravus/internal/graph"
	"github.com/aimd54/saravus/internal/store"
)

const (
	// Every checkEvery one of the checkParts parts of the hops is compared
	// with the store, whether or not others wait to be read. A part that
	// cannot be read is tried again, partTries times in all.
	checkEvery = time.Minute
	checkParts = 60
	partTries  = 3
)

// notAsRecorded is logged of a hop that differs from what the store records
// with no change noted for it.
const notAsRecorded = "a hop was not as the store records it, and is read again"

// checks is when hops were compared with the store.
type checks struct {
	part uint32 // the next one
	last time.Time
	// failed counts the times the next part could not be compared.
	failed int
}

func (c *checks) start() { c.last = time.Now() }

// partOf is the part of the hops r is compared with.
func partOf(r store.HopRef) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(string(r.Kind) + "\x00" + r.Namespace + "\x00" + r.Name))
	return h.Sum32() % checkParts
}

// check compares a part of the hops with the store when it is time to.
func (k *keeper) check(ctx context.Context) bool {
	c := &k.checks
	if k.load != nil || k.overdue || time.Since(c.last) < checkEvery {
		return true
	}
	c.last = time.Now()
	ok := k.compare(ctx, c.part)
	if !ok {
		if ctx.Err() != nil {
			return false
		}
		if c.failed++; c.failed < partTries {
			return false
		}
		k.log.Error("a part of the hops could not be compared with the store", "part", c.part)
	}
	c.part, c.failed = (c.part+1)%checkParts, 0
	return ok
}

// compare reads the hops of a part and looks for one that is held otherwise
// than it is recorded, with no change noted to say why. The list is read after
// the hops, so that it names whatever changed before they were read. The hops
// that wait, those it names among them, are not compared.
func (k *keeper) compare(ctx context.Context, part uint32) bool {
	owners, err := k.s.st.Owners(ctx)
	if err != nil {
		k.fail(ctx, err)
		return false
	}
	refs := slices.AppendSeq(k.graph.Refs(), maps.Keys(owners))
	refs = slices.DeleteFunc(refs, func(r store.HopRef) bool { return partOf(r) != part || k.queue.holds(r) })
	slices.SortFunc(refs, store.CompareHops)
	refs = slices.Compact(refs)
	answers, errs := k.hops(ctx, split(refs), judgedRuns, nil)
	for _, err := range errs {
		if err != nil {
			k.fail(ctx, err)
			return false
		}
	}
	if !k.list(ctx) {
		return false
	}
	if k.load != nil || k.overdue {
		return true
	}
	for _, r := range k.graph.Differing(refs, merge(answers), k.queue.holds) {
		if !k.queue.holds(r) {
			k.log.Error(notAsRecorded, "hop", graph.ID(r))
			k.queue.add(r, k.listed)
		}
	}
	return true
}

// split cuts refs into portions for one read each.
func split(refs []store.HopRef) [][]store.HopRef {
	q := newQueue()
	for _, r := range refs {
		q.add(r, time.Time{})
	}
	var out [][]store.HopRef
	for !q.idle() {
		portions := q.take(time.Time{})
		for _, p := range portions {
			var hops []store.HopRef
			for _, w := range p {
				hops = append(hops, w.hop)
			}
			out = append(out, hops)
		}
		q.done(portions, make([]bool, len(portions)), time.Time{})
	}
	return out
}
