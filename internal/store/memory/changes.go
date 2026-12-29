// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package memory

import (
	"context"
	"crypto/rand"
	"fmt"
	"strconv"
	"strings"

	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/merge"
)

// maxNotes is how many notes a store keeps before it drops the older half.
const maxNotes = 100_000

// note says that a hop changed, and for a job by which run, if by one.
type note struct {
	hop store.HopRef
	run string
}

// changes is the list of changes. A place in it is how many notes were
// written before.
type changes struct {
	// id tells this store's cursors from another's.
	id      string
	dropped int
	notes   []note
}

func newChanges() changes { return changes{id: rand.Text()} }

func (c *changes) note(hop store.HopRef, run string) {
	if len(c.notes) == maxNotes {
		c.dropped += maxNotes / 2
		c.notes = append([]note(nil), c.notes[maxNotes/2:]...)
	}
	c.notes = append(c.notes, note{hop, run})
}

func (c *changes) end() int { return c.dropped + len(c.notes) }

// since returns the notes after a cursor, and false when they are not all
// here.
func (c *changes) since(at store.Cursor) ([]note, bool) {
	id, place, _ := strings.Cut(string(at), " ")
	n, err := strconv.Atoi(place)
	if err != nil || id != c.id || n < c.dropped || n > c.end() {
		return nil, false
	}
	return c.notes[n-c.dropped:], true
}

func (s *Store) Changed(_ context.Context, since store.Cursor) ([]store.HopRef, store.Cursor, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := store.Cursor(fmt.Sprintf("%s %d", s.changes.id, s.changes.end()))
	notes, ok := s.changes.since(since)
	if !ok {
		return nil, next, true, nil
	}
	seen := map[store.HopRef]bool{}
	level := map[merge.RunKey]bool{}
	for _, n := range notes {
		seen[n.hop] = true
		if n.run != "" {
			level[merge.RunKey{ID: n.run, Job: n.hop.Ref}] = true
		}
	}
	for depth := 0; depth < store.MaxParents && len(level) > 0; depth++ {
		below := map[merge.RunKey]bool{}
		for k, r := range s.rows.Runs {
			if parent, named := above(r.Run); named && level[parent] {
				below[k] = true
				seen[store.HopRef{Kind: store.JobHop, Ref: r.Job}] = true
			}
		}
		level = below
	}
	hops := make([]store.HopRef, 0, len(seen))
	for h := range seen {
		hops = append(hops, h)
	}
	return hops, next, false, nil
}
