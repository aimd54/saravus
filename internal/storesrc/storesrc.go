// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package storesrc draws journeys from the store. Each hop carries what
// was recorded about it as dated evidence, and the state the health rules
// give it.
package storesrc

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"github.com/aimd54/saravus/internal/config"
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
	judgedRuns  = store.JudgedRuns
	historyRuns = 500
	source      = "openlineage"
)

// Source is a server.Source over a store.
type Source struct {
	st      store.Store
	drawn   atomic.Pointer[drawn] // nil until a whole graph is held
	kept    atomic.Pointer[Kept]
	boards  *boards
	now     func() time.Time
	refresh time.Duration
	rules   health.Rules
	live    Live
	within  time.Duration
	links   config.Links
	kinds   config.Kinds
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

// Linking makes s give the hops of each journey the links that l holds.
func (s *Source) Linking(l config.Links) *Source {
	s.links = l
	return s
}

// WithKinds makes s take what a dataset is, and what its card calls it, from
// k, whenever the dataset was recorded. One that k does not cover is what the
// store says it is. It is called before Keep.
func (s *Source) WithKinds(k config.Kinds) *Source {
	s.kinds = k
	return s
}

// New returns a source that judges hops by rules, and refreshes open
// views within a second or so of a recorded event, and every refresh. It
// draws nothing until Keep has loaded the graph.
func New(st store.Store, rules health.Rules, refresh time.Duration, now func() time.Time) *Source {
	key := make([]byte, 32)
	_, _ = rand.Read(key) // never fails
	return &Source{st: st, rules: rules, refresh: refresh, now: now, key: key, boards: newBoards()}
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
	held, err := s.current()
	if err != nil {
		return journey.Journey{}, err
	}
	q := graph.Query{Now: held.level, Clock: s.now(), Root: root, Direction: dir, Depth: depth, Through: through}
	d, err := s.around(held.graph, v, q)
	if err != nil {
		return journey.Journey{}, err
	}
	if s.live != nil {
		d = s.read(ctx, v, q.Now, d)
	}
	return s.journey(q, d), nil
}

// around draws the hops of the journey the recorded events alone give.
func (s *Source) around(g *graph.Graph, v view.Viewer, q graph.Query) (*drawing, error) {
	q.Viewer = v
	d, err := g.Around(q)
	if err != nil {
		return nil, err
	}
	out := s.draw(d, q.Now)
	s.link(out)
	return out, nil
}

func (s *Source) Summaries(_ context.Context, v view.Viewer) (journey.Summaries, error) {
	held, err := s.current()
	if err != nil {
		return journey.Summaries{}, err
	}
	g, now := held.graph, held.level
	out := journey.Summaries{ObservedAt: now.UTC(), Journeys: []journey.Summary{}}
	for _, h := range s.draw(g.Ends(v, now, s.now()), now).hops {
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
func (s *Source) withhold(v view.Viewer, full bool, r store.JobRun) store.JobRun {
	if !full {
		// Two jobs' runs of one ID get two pseudonyms.
		r.ID = view.Pseudonym(s.key, "r", r.ID+"\x00"+r.Job.Namespace+"\x00"+r.Job.Name)
		r.Parent, r.ParentJob, r.Error, r.Reason, r.Rows = "", lineage.Ref{}, "", "", nil
	}
	if !v.Admin && !v.Owns(r.ReasonTeam) {
		r.Reason = ""
	}
	return r
}

func jobRef(r lineage.Ref) store.HopRef { return store.HopRef{Kind: store.JobHop, Ref: r} }

// runs reads the runs a history of hop lists, with whatever v may not read
// removed. Who may read them is decided from the same read of the store as
// gives them, and never from the graph held, which may be older: the hop can
// have gone to another team since.
func (s *Source) runs(ctx context.Context, v view.Viewer, now time.Time, hop store.HopRef) ([]store.JobRun, error) {
	var out []store.JobRun
	err := s.st.Read(ctx, func(ctx context.Context, r store.Reader) error {
		h, err := r.Hops(ctx, []store.HopRef{hop}, judgedRuns)
		if err != nil {
			return err
		}
		// What v sees of a dataset follows from the jobs that wrote it, or
		// for another team's from their own jobs.
		var jobs []store.HopRef
		if len(h.Datasets) > 0 {
			full := v.Admin || v.Owns(h.Datasets[0].Team)
			for _, e := range h.Edges {
				if j := jobRef(e.Job); full && e.Access == store.Writes || !full && v.Owns(h.Teams[j]) {
					jobs = append(jobs, j)
				}
			}
		}
		g := graph.New(s.rules)
		g.Apply([]store.HopRef{hop}, h)
		if len(jobs) > 0 {
			around, err := r.Hops(ctx, jobs, judgedRuns)
			if err != nil {
				return err
			}
			g.Apply(jobs, around)
		}
		d, err := g.Hop(v, now, now, graph.ID(hop))
		if err != nil {
			return err
		}
		read := func(job lineage.Ref, full bool) error {
			rs, err := r.JobRuns(ctx, job, historyRuns)
			for _, run := range rs {
				out = append(out, s.withhold(v, full, run))
			}
			return err
		}
		if hop.Kind == store.JobHop {
			return read(hop.Ref, true)
		}
		for _, l := range d.Hops[0].Links {
			if l.Edge.Access == store.Writes {
				if err := read(l.Ask(), l.Full); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return out, wrap(err)
}

func (s *Source) History(ctx context.Context, v view.Viewer, hopID string) (journey.History, error) {
	held, err := s.current()
	if err != nil {
		return journey.History{}, err
	}
	now, clock := held.level, s.now()
	d, err := held.graph.Hop(v, now, clock, hopID)
	if err != nil {
		return journey.History{}, err
	}
	runs, err := s.runs(ctx, v, clock, d.Hops[0].Ref())
	if err != nil {
		return journey.History{}, err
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
		h.Runs = append(h.Runs, journey.HistoryRun{ID: r.ID, Start: start, End: end, State: runState(r.Outcome), Rows: r.Rows, Reason: lineage.WithoutArguments(r.Reason)})
	}
	return h, nil
}
