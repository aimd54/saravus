// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package demo is a scripted source of journeys, for documentation
// screenshots and for working on the interface without a cluster. It holds
// seven scenarios: an incident on a timeline, a large journey, a larger one
// whose hops change on the timeline, a table with 300 readers, a degraded
// journey, one that crosses other teams' parts and a table with no lineage.
package demo

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/view"
)

// Options sets the demo's timeline.
type Options struct {
	// Step is the timeline step to start at: 0 before the nightly run, 1
	// failed, 2 recovered.
	Step int
	// Advance moves to the next step every AdvanceEvery refreshes, looping.
	Advance      bool
	AdvanceEvery int
	// Refresh is how often open views are refreshed; each refresh moves the
	// observation time on by Refresh.
	Refresh time.Duration
}

// Demo serves the scenarios. It is safe for concurrent use.
type Demo struct {
	opts Options

	mu   sync.Mutex
	cur  int // the current step
	tick int // refreshes since the current step began
	subs map[chan struct{}]struct{}
}

// New checks the options and returns a demo at its first step.
func New(o Options) (*Demo, error) {
	var errs []error
	if o.Step < 0 || o.Step >= len(steps) {
		errs = append(errs, fmt.Errorf("step %d: the timeline has steps 0 to %d", o.Step, len(steps)-1))
	}
	if o.Refresh <= 0 {
		errs = append(errs, fmt.Errorf("refresh %v: must be positive", o.Refresh))
	}
	if o.AdvanceEvery < 1 {
		errs = append(errs, fmt.Errorf("advance every %d refreshes: must be at least 1", o.AdvanceEvery))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return &Demo{opts: o, cur: o.Step, subs: map[chan struct{}]struct{}{}}, nil
}

// Run refreshes every Refresh until ctx ends.
func (d *Demo) Run(ctx context.Context) {
	t := time.NewTicker(d.opts.Refresh)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.refresh()
		}
	}
}

// refresh moves the observation time on, advances the timeline when its
// turn has come, and tells every subscriber.
func (d *Demo) refresh() {
	d.mu.Lock()
	d.tick++
	if d.opts.Advance && d.tick >= d.opts.AdvanceEvery {
		d.cur, d.tick = (d.cur+1)%len(steps), 0
	}
	for c := range d.subs {
		select {
		case c <- struct{}{}:
		default: // a refresh is already waiting; one is enough
		}
	}
	d.mu.Unlock()
}

func (d *Demo) step() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cur
}

// subscribe returns a channel told of every refresh, and a function that stops
// it.
func (d *Demo) subscribe() (refreshes <-chan struct{}, stop func()) {
	c := make(chan struct{}, 1)
	d.mu.Lock()
	d.subs[c] = struct{}{}
	d.mu.Unlock()
	return c, func() {
		d.mu.Lock()
		delete(d.subs, c)
		d.mu.Unlock()
	}
}

// box is a team's box upstream of root, named after the team, or the one
// downstream of it.
func box(_ string, side journey.Direction, team string) journey.Hop {
	if side == journey.Downstream {
		return view.Box(team+"-downstream", team)
	}
	return view.Box(team, team)
}

// now is the current step, and the time the demo is at.
func (d *Demo) now() (int, time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cur, steps[d.cur].Add(time.Duration(d.tick) * d.opts.Refresh)
}

// Now is the time the demo is at, which its journeys are observed at.
func (d *Demo) Now() time.Time {
	_, now := d.now()
	return now
}

// graph is every scenario as observed now.
func (d *Demo) graph() (journey.Graph, time.Time) {
	step, now := d.now()
	g := journey.Graph{Box: box}
	add := func(h []journey.Hop, e []journey.Edge) {
		g.Hops = append(g.Hops, h...)
		g.Edges = append(g.Edges, e...)
	}
	add(incident(step, now))
	add(large(now))
	add(degraded(now))
	add(crossing(now))
	add(lone())
	add(release(step, now))
	add(readers(step, now))
	return g, now
}

// Follow gives a journey again at every refresh. The demo records no events, so
// nothing changes one in between.
func (d *Demo) Follow(root string, dir journey.Direction, depth int, through ...journey.Through) (told <-chan struct{}, next func(context.Context, view.Viewer) (journey.Journey, bool, error), stop func()) {
	told, stop = d.subscribe()
	return told, func(ctx context.Context, v view.Viewer) (journey.Journey, bool, error) {
		j, err := d.Journey(ctx, v, root, dir, depth, through...)
		return j, err == nil, err
	}, stop
}

// Journey walks the graph from root.
func (d *Demo) Journey(_ context.Context, _ view.Viewer, root string, dir journey.Direction, depth int, through ...journey.Through) (journey.Journey, error) {
	g, now := d.graph()
	return g.Walk(root, dir, depth, now, through...)
}

// Summaries lists dashboards and end tables, then by name within each rank:
// failed, late, at risk, unknown, ok. The readers of gold.orders are left out:
// they would outnumber the rest of the list by far.
func (d *Demo) Summaries(_ context.Context, _ view.Viewer) (journey.Summaries, error) {
	g, now := d.graph()
	feeds := map[string]bool{}
	for _, e := range g.Edges {
		feeds[e.From] = true
	}
	s := journey.Summaries{ObservedAt: now, Journeys: []journey.Summary{}}
	for _, h := range g.Hops {
		if isReader(h.ID) {
			continue
		}
		if h.Role == journey.RoleDashboard || (h.Role == journey.RoleDataset && !feeds[h.ID]) {
			s.Journeys = append(s.Journeys, journey.Summary{ID: h.ID, Role: h.Role, Kind: h.Kind, KindLabel: h.KindLabel,
				Name: h.Name, Team: h.Team, State: h.State, Figure: h.Figure, AtRisk: h.AtRisk})
		}
	}
	slices.SortStableFunc(s.Journeys, func(a, b journey.Summary) int {
		return cmp.Or(cmp.Compare(a.Rank(), b.Rank()), cmp.Compare(a.Name, b.Name))
	})
	return s, nil
}

// History is a hop's full history: 90 runs for a batch job, none otherwise.
func (d *Demo) History(_ context.Context, _ view.Viewer, id string) (journey.History, error) {
	g, now := d.graph()
	for _, h := range g.Hops {
		if h.ID != id || h.Role == journey.RoleCollapsed {
			continue
		}
		hist := journey.History{Hop: h, ObservedAt: now, Runs: []journey.HistoryRun{}}
		if h.Kind == journey.KindBatch {
			hist.Runs = runHistory(h.ID, h.State, now.Add(-30*time.Minute))
		}
		return hist, nil
	}
	return journey.History{}, fmt.Errorf("%w: %s", journey.ErrNotFound, id)
}
