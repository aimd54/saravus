// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package graph

import (
	"slices"
	"time"

	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/view"
)

// Hop is one hop alone, whose links hold every job that wrote it, those of
// faded edges included. It gives journey.ErrNotFound for a hop the viewer
// does not see. now and clock are those of a Query.
func (g *Graph) Hop(v view.Viewer, now, clock time.Time, id string) (*Drawing, error) {
	s, done := g.look(v, now, clock)
	defer done()
	i, err := s.find(id)
	if err != nil {
		return nil, err
	}
	return s.alone([]int32{i}, true), nil
}

// Ends are the dashboards the viewer sees, and the datasets nobody reads,
// hidden jobs included.
func (g *Graph) Ends(v view.Viewer, now, clock time.Time) *Drawing {
	s, done := g.look(v, now, clock)
	defer done()
	var hops []int32
	for k := range g.slots {
		i := int32(k) //nolint:gosec // G115: slots are numbered by int32
		n := s.at(i)
		if n.node == nil || n.job != nil && n.job.Kind != store.Dashboard ||
			n.dataset != nil && slices.ContainsFunc(n.out, func(e end) bool { return !s.faded(e) }) || s.hidden(i) {
			continue
		}
		hops = append(hops, i)
	}
	return s.alone(hops, false)
}

// alone draws hops without what joins them.
func (s *sight) alone(hops []int32, faded bool) *Drawing {
	s.order(hops)
	d := &Drawing{Hops: make([]Hop, len(hops))}
	for k, i := range hops {
		d.Hops[k] = s.hop(i, faded)
	}
	d.risk = s.risks(hops)
	return d
}
