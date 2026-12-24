// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

// Package storesrc draws journeys from the store. Each hop carries what
// was recorded about it as dated evidence, and the state the health rules
// give it.
package storesrc

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/graph"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/view"
)

const (
	// judgedRuns leaves room for failed runs and runs by hand beside the
	// ones a cadence is learned from.
	judgedRuns  = 3 * health.Window
	historyRuns = 500
	source      = "openlineage"
)

// Source is a server.Source over a store.
type Source struct {
	st      store.Store
	changes watch
	now     func() time.Time
	refresh time.Duration
	rules   health.Rules
	live    Live
	within  time.Duration
	// key names boxes and other teams' runs. It lives as long as the
	// source, so a restart gives them new names.
	key []byte
}

// Live answers questions about hops as they stand, from metrics and a
// catalog, asked as as: the viewer's credential, or nil for web itself.
// What the catalog answers about another team's table is shown to the
// viewer, so beside a login it is asked with the viewer's own rights.
type Live interface {
	Stream(ctx context.Context, as view.Credential, job, team string) (health.StreamAnswers, []journey.Number)
	Lag(ctx context.Context, as view.Credential, job, team string) health.Answer
	Table(ctx context.Context, as view.Credential, dataset lineage.Ref) health.Snapshots
}

// Reading makes s ask l about the hops of each journey it draws, every
// question within one deadline.
func (s *Source) Reading(l Live, within time.Duration) *Source {
	s.live, s.within = l, within
	return s
}

// New returns a source that judges hops by rules, and refreshes open
// views within a second or so of a recorded event, and every refresh.
func New(st store.Store, rules health.Rules, refresh time.Duration, now func() time.Time) *Source {
	key := make([]byte, 32)
	_, _ = rand.Read(key) // never fails
	return &Source{st: st, changes: watch{st: st}, rules: rules, refresh: refresh, now: now, key: key}
}

// DatasetID is a dataset's hop ID.
func DatasetID(r lineage.Ref) string { return graph.ID(store.HopRef{Kind: store.DatasetHop, Ref: r}) }

// JobID is a job's hop ID.
func JobID(r lineage.Ref) string { return graph.ID(store.HopRef{Kind: store.JobHop, Ref: r}) }

func wrap(err error) error {
	if errors.Is(err, store.ErrUnavailable) {
		return fmt.Errorf("%w: %w", journey.ErrUnavailable, err)
	}
	return err
}

func (s *Source) Journey(ctx context.Context, v view.Viewer, root string, dir journey.Direction, depth int, through ...journey.Through) (journey.Journey, error) {
	j, _, err := s.Follow(ctx, v, root, dir, depth, through...)
	return j, err
}

// Follow is Journey, with what tells whether the recorded events still draw
// it the same.
func (s *Source) Follow(ctx context.Context, v view.Viewer, root string, dir journey.Direction, depth int, through ...journey.Through) (journey.Journey, func(context.Context, view.Viewer) (bool, error), error) {
	q := graph.Query{Now: s.now(), Root: root, Direction: dir, Depth: depth, Through: through}
	d, err := s.around(ctx, v, q)
	if err != nil {
		return journey.Journey{}, nil, err
	}
	j := s.journey(q, d)
	drawn, err := digest(j)
	if err != nil {
		return journey.Journey{}, nil, err
	}
	// Judged at the same instant, two drawings differ only by what was
	// recorded between them.
	same := func(ctx context.Context, v view.Viewer) (bool, error) {
		d, err := s.around(ctx, v, q)
		if err != nil {
			return false, err
		}
		again, err := digest(s.journey(q, d))
		return again == drawn, err
	}
	if s.live != nil {
		j = s.journey(q, s.read(ctx, v, q.Now, d))
	}
	return j, same, nil
}

// digest stands for everything a journey says.
func digest(j journey.Journey) ([sha256.Size]byte, error) {
	b, err := json.Marshal(j)
	return sha256.Sum256(b), err
}

// recorded reads the whole graph from the store.
func (s *Source) recorded(ctx context.Context) (*graph.Graph, error) {
	g, err := s.st.Graph(ctx)
	if err != nil {
		return nil, wrap(err)
	}
	runs, err := s.st.AllJobRuns(ctx, judgedRuns)
	if err != nil {
		return nil, wrap(err)
	}
	refs := make([]store.HopRef, 0, len(g.Datasets)+len(g.Jobs))
	for _, d := range g.Datasets {
		refs = append(refs, store.HopRef{Kind: store.DatasetHop, Ref: d.Ref})
	}
	for _, j := range g.Jobs {
		refs = append(refs, store.HopRef{Kind: store.JobHop, Ref: j.Ref})
	}
	out := graph.New(s.rules)
	out.Apply(refs, store.Hops{Graph: g, Runs: runs})
	return out, nil
}

// around draws the hops of the journey the recorded events alone give.
func (s *Source) around(ctx context.Context, v view.Viewer, q graph.Query) (*drawing, error) {
	g, err := s.recorded(ctx)
	if err != nil {
		return nil, err
	}
	q.Viewer = v
	d, err := g.Around(q)
	if err != nil {
		return nil, err
	}
	return s.draw(d, q.Now), nil
}

func (s *Source) Summaries(ctx context.Context, v view.Viewer) (journey.Summaries, error) {
	g, err := s.recorded(ctx)
	if err != nil {
		return journey.Summaries{}, err
	}
	now := s.now()
	out := journey.Summaries{ObservedAt: now.UTC(), Journeys: []journey.Summary{}}
	for _, h := range s.draw(g.Ends(v, now), now).hops {
		out.Journeys = append(out.Journeys, journey.Summary{ID: h.ID, Role: h.Role, Kind: h.Kind, KindLabel: h.KindLabel,
			Name: h.Name, Team: h.Team, State: h.State, Figure: h.Figure, AtRisk: h.AtRisk})
	}
	slices.SortStableFunc(out.Journeys, func(a, b journey.Summary) int {
		return cmp.Or(cmp.Compare(a.Rank(), b.Rank()), cmp.Compare(a.Name, b.Name))
	})
	return out, nil
}

// withhold removes from a run what the viewer may not read: the ID, the
// parent, the error and the rows of a hidden job's run, whose count covers
// every table it wrote, and the reason a run takes from one.
func (s *Source) withhold(g *graph.Graph, v view.Viewer, full bool, r store.JobRun) store.JobRun {
	if !full {
		// Two jobs' runs of one ID get two pseudonyms.
		r.ID = view.Pseudonym(s.key, "r", r.ID+"\x00"+r.Job.Namespace+"\x00"+r.Job.Name)
		r.Parent, r.ParentJob, r.Error, r.Reason, r.Rows = "", lineage.Ref{}, "", "", nil
	}
	if !g.Named(v, r.ReasonJob) {
		r.Reason = ""
	}
	return r
}

func (s *Source) History(ctx context.Context, v view.Viewer, hopID string) (journey.History, error) {
	g, err := s.recorded(ctx)
	if err != nil {
		return journey.History{}, err
	}
	now := s.now()
	d, err := g.Hop(v, now, hopID)
	if err != nil {
		return journey.History{}, err
	}
	hop := d.Hops[0]
	type writer struct {
		job  lineage.Ref
		full bool
	}
	var jobs []writer
	if hop.Job != nil {
		jobs = []writer{{hop.Job.Ref, true}}
	}
	for _, l := range hop.Links {
		if hop.Dataset != nil && l.Edge.Access == store.Writes {
			jobs = append(jobs, writer{l.Ask(), l.Full})
		}
	}
	var runs []store.JobRun
	for _, j := range jobs {
		rs, err := s.st.JobRuns(ctx, j.job, historyRuns)
		if err != nil {
			return journey.History{}, wrap(err)
		}
		for _, r := range rs {
			runs = append(runs, s.withhold(g, v, j.full, r))
		}
	}
	at := func(r store.JobRun) time.Time {
		if r.Start != nil {
			return *r.Start
		}
		if r.End != nil {
			return *r.End
		}
		return time.Time{}
	}
	slices.SortStableFunc(runs, func(a, b store.JobRun) int { return cmp.Or(at(b).Compare(at(a)), cmp.Compare(b.ID, a.ID)) })
	h := journey.History{Hop: s.draw(d, now).hops[0], ObservedAt: now.UTC(), Runs: []journey.HistoryRun{}}
	for _, r := range runs[:min(len(runs), historyRuns)] {
		start, end := at(r), at(r)
		if r.End != nil {
			end = *r.End
		}
		h.Runs = append(h.Runs, journey.HistoryRun{ID: r.ID, Start: start, End: end, State: runState(r.Outcome), Rows: r.Rows, Reason: r.Reason})
	}
	return h, nil
}

// Subscribe tells of refreshes and of recorded events, each on its own
// channel, so that one waiting to be taken never stands for the other.
func (s *Source) Subscribe() (refreshes, events <-chan struct{}, stop func()) {
	changes, unsubscribe := s.changes.subscribe()
	ticks, recorded := make(chan struct{}, 1), make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(s.refresh)
		defer t.Stop()
		for {
			var out chan struct{}
			select {
			case <-done:
				return
			case <-changes:
				out = recorded
			case <-t.C:
				out = ticks
			}
			select {
			case out <- struct{}{}:
			default:
			}
		}
	}()
	var once sync.Once
	return ticks, recorded, func() { once.Do(func() { unsubscribe(); close(done) }) }
}
