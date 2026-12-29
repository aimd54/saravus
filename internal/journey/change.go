// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package journey

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"time"
)

// Change is what differs in an open journey from what its stream sent before:
// when it was observed, and each hop and edge that is not the same, whole.
type Change struct {
	// After counts the changes sent since the whole journey.
	After      int       `json:"after"`
	ObservedAt time.Time `json:"observedAt"`
	Hops       []Hop     `json:"hops"`
	Edges      []Edge    `json:"edges"`
}

// Sent is what one stream has sent of its journey. Its zero value has sent
// nothing.
type Sent struct {
	started     bool
	observedAt  time.Time
	hops, edges []part
	after       int
}

// part stands for a hop or an edge as it was sent.
type part struct {
	id   string
	says [sha256.Size]byte
}

// Next takes the journey as it stands, and gives what brings the stream's
// reader level with it: a change, the whole journey, or neither when nothing
// differs. A hop or an edge that joins, leaves or moves needs the whole.
func (s *Sent) Next(j Journey) (c *Change, whole bool, err error) {
	now := Sent{started: true, observedAt: j.ObservedAt}
	if now.hops, err = parts(j.Hops, func(h Hop) string { return h.ID }); err != nil {
		return nil, false, err
	}
	if now.edges, err = parts(j.Edges, func(e Edge) string { return e.ID }); err != nil {
		return nil, false, err
	}
	was := *s
	if !was.started || !sameIDs(was.hops, now.hops) || !sameIDs(was.edges, now.edges) {
		*s = now
		return nil, true, nil
	}
	c = &Change{After: was.after, ObservedAt: j.ObservedAt, Hops: differing(j.Hops, was.hops, now.hops), Edges: differing(j.Edges, was.edges, now.edges)}
	if len(c.Hops) == 0 && len(c.Edges) == 0 && was.observedAt.Equal(now.observedAt) {
		return nil, false, nil
	}
	now.after = was.after + 1
	*s = now
	return c, false, nil
}

func parts[T any](all []T, id func(T) string) ([]part, error) {
	out := make([]part, len(all))
	for i, x := range all {
		b, err := json.Marshal(x)
		if err != nil {
			return nil, err
		}
		out[i] = part{id(x), sha256.Sum256(b)}
	}
	return out, nil
}

func sameIDs(a, b []part) bool {
	return slices.EqualFunc(a, b, func(x, y part) bool { return x.id == y.id })
}

// differing gives those of all that were not sent as they are now. was and now
// name the same parts in the same order.
func differing[T any](all []T, was, now []part) []T {
	out := []T{}
	for i := range all {
		if was[i].says != now[i].says {
			out = append(out, all[i])
		}
	}
	return out
}
