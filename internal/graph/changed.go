// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package graph

import (
	"slices"

	"github.com/aimd54/saravus/internal/store"
)

// set is a set of slots, a bit for each.
type set []uint64

func newSet(slots int) set { return make(set, (slots+63)/64) }

func (s set) has(i int32) bool { return int(i/64) < len(s) && s[i/64]&(1<<(i%64)) != 0 }

// add adds a slot that s has room for.
func (s set) add(i int32) { s[i/64] |= 1 << (i % 64) }

// Consulted is what a drawing follows from: the hops whose record or edges
// were looked at, hidden ones among them, by their slots.
//
// Every hop a drawing reads is one whose class it asked for, a neighbour of
// one, or a job asked for by name. A neighbour that changes is an end of an
// edge read again, which changes the hop beside it too.
type Consulted struct {
	hops set
	// absent are the jobs asked for by name that are not held.
	absent []store.HopRef
}

// Changed is what changed in a graph over some calls of Apply, Copy, Name,
// Outline and Remove: the hops they named, and those at the other ends of
// their edges, before and after.
type Changed struct {
	hops []int32
	seen set
	// names are the hops named, those not held included.
	names []store.HopRef
}

func (c *Changed) add(i int32) {
	if c.seen.has(i) {
		return
	}
	if n := int(i/64) + 1; n > len(c.seen) {
		c.seen = append(c.seen, make(set, n-len(c.seen))...)
	}
	c.seen.add(i)
	c.hops = append(c.hops, i)
}

// TakeChanged gives what changed since it was last called.
func (g *Graph) TakeChanged() Changed {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.changed
	g.changed = Changed{}
	return c
}

// Meets reports whether a drawing that consulted d, of the graph c is from and
// from before c, can differ from now on. When it is false, the same Query
// gives the same drawing.
func (c Changed) Meets(d Consulted) bool {
	return slices.ContainsFunc(c.hops, d.hops.has) ||
		len(d.absent) > 0 && slices.ContainsFunc(c.names, func(r store.HopRef) bool { return slices.Contains(d.absent, r) })
}
