// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

// Package storesrc draws journeys from the store. It judges nothing:
// every hop is unknown, carrying what was recorded about it as dated
// evidence, until health rules exist.
package storesrc

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

const (
	figureText  = "not assessed"
	reason      = "saravus does not compute health yet: the evidence below is what it has recorded."
	recentRuns  = 14
	historyRuns = 500
	source      = "openlineage"
)

// Source is a server.Source over a store.
type Source struct {
	st      store.Store
	refresh time.Duration
	now     func() time.Time
}

// New returns a source that refreshes open views on every recorded event
// and every refresh.
func New(st store.Store, refresh time.Duration, now func() time.Time) *Source {
	return &Source{st: st, refresh: refresh, now: now}
}

func id(prefix string, r lineage.Ref) string {
	sum := sha256.Sum256([]byte(r.Namespace + "\x00" + r.Name))
	return prefix + "-" + hex.EncodeToString(sum[:6])
}

// DatasetID is a dataset's hop ID.
func DatasetID(r lineage.Ref) string { return id("d", r) }

// JobID is a job's hop ID.
func JobID(r lineage.Ref) string { return id("j", r) }

func wrap(err error) error {
	if errors.Is(err, store.ErrUnavailable) {
		return fmt.Errorf("%w: %w", journey.ErrUnavailable, err)
	}
	return err
}

type built struct {
	graph journey.Graph
	jobs  map[string]store.Job     // by hop ID
	sets  map[string]store.Dataset // by hop ID
	// writers lists the jobs writing each dataset, by the dataset's hop ID.
	writers map[string][]lineage.Ref
	// read marks datasets some job reads.
	read map[string]bool
}

func datasetLabel(d store.Dataset) (journey.Kind, string) {
	scheme, _, _ := strings.Cut(d.Namespace, "://")
	kind, word := journey.KindTable, "TABLE"
	if d.Topic {
		kind, word = journey.KindTopic, "TOPIC"
	}
	switch scheme {
	case "kafka":
		return kind, "KAFKA " + word
	case "iceberg":
		return kind, "ICEBERG " + word
	}
	return kind, word
}

func jobLabel(j store.Job) (journey.Role, journey.Kind, string) {
	switch j.Kind {
	case store.Dashboard:
		return journey.RoleDashboard, journey.KindDashboard, "DASHBOARD"
	case store.Stream:
		return journey.RoleJob, journey.KindStream, cmp.Or(j.Integration, "STREAM")
	}
	return journey.RoleJob, journey.KindBatch, cmp.Or(j.Integration, "BATCH")
}

func runState(o store.Outcome) journey.State {
	switch o {
	case store.Completed:
		return journey.StateOK
	case store.Failed, store.Aborted:
		return journey.StateFailed
	}
	return journey.StateUnknown
}

func runEvidence(r store.Run) []journey.Evidence {
	at := r.End
	if at == nil {
		at = r.Start
	}
	if at == nil {
		return nil
	}
	what := map[store.Outcome]string{store.Running: "started", store.Completed: "completed", store.Aborted: "aborted", store.Failed: "failed"}[r.Outcome]
	if r.Outcome == store.Failed && r.Error != "" {
		what += ": " + r.Error
	}
	return []journey.Evidence{{Source: source, ObservedAt: *at, Summary: "run " + r.ID + " " + what}}
}

func duration(r store.Run) int {
	if r.Start == nil || r.End == nil {
		return 0
	}
	return int(r.End.Sub(*r.Start).Seconds())
}

func unknown() (journey.State, *journey.Figure) {
	return journey.StateUnknown, &journey.Figure{Text: figureText}
}

func (s *Source) build(ctx context.Context) (built, error) {
	g, err := s.st.Graph(ctx)
	if err != nil {
		return built{}, wrap(err)
	}
	b := built{jobs: map[string]store.Job{}, sets: map[string]store.Dataset{}, writers: map[string][]lineage.Ref{}, read: map[string]bool{}}
	inputs, outputs := map[string][]string{}, map[string][]string{}
	latest := map[string]store.Edge{} // the newest edge naming each dataset, writes first
	for _, e := range g.Edges {
		d, j := DatasetID(e.Dataset), JobID(e.Job)
		if e.Access == store.Reads {
			b.read[d] = true
			inputs[j] = append(inputs[j], e.Dataset.Name)
			outputs[d] = append(outputs[d], e.Job.Name)
			b.graph.Edges = append(b.graph.Edges, journey.Edge{ID: d + ">" + j, From: d, To: j, Flow: journey.FlowIdle})
		} else {
			b.writers[d] = append(b.writers[d], e.Job)
			outputs[j] = append(outputs[j], e.Dataset.Name)
			inputs[d] = append(inputs[d], e.Job.Name)
			b.graph.Edges = append(b.graph.Edges, journey.Edge{ID: j + ">" + d, From: j, To: d, Flow: journey.FlowIdle})
		}
		cur, ok := latest[d]
		better := !ok || (e.Access == store.Writes && cur.Access == store.Reads) ||
			(e.Access == cur.Access && e.LastSeen.After(cur.LastSeen))
		if better {
			latest[d] = e
		}
	}
	type node struct {
		first time.Time
		ref   lineage.Ref
		hop   journey.Hop
	}
	var nodes []node
	for _, d := range g.Datasets {
		hid := DatasetID(d.Ref)
		b.sets[hid] = d
		kind, label := datasetLabel(d)
		st, fig := unknown()
		h := journey.Hop{ID: hid, Role: journey.RoleDataset, Kind: kind, KindLabel: label, Name: d.Name, Team: d.Team, State: st, Figure: fig,
			Detail: &journey.Detail{Status: "unknown", Reason: reason, Inputs: inputs[hid], Outputs: outputs[hid]}}
		if e, ok := latest[hid]; ok {
			verb := "read by "
			if e.Access == store.Writes {
				verb = "written by "
			}
			h.Evidence = []journey.Evidence{{Source: source, ObservedAt: e.LastSeen, Summary: verb + e.Job.Name}}
		}
		nodes = append(nodes, node{d.FirstSeen, d.Ref, h})
	}
	for _, j := range g.Jobs {
		hid := JobID(j.Ref)
		b.jobs[hid] = j
		runs, err := s.st.Runs(ctx, j.Ref, recentRuns)
		if err != nil {
			return built{}, wrap(err)
		}
		role, kind, label := jobLabel(j)
		st, fig := unknown()
		d := &journey.Detail{Status: "unknown", Reason: reason, Inputs: inputs[hid], Outputs: outputs[hid]}
		for i := len(runs) - 1; i >= 0; i-- {
			d.Runs = append(d.Runs, journey.Run{State: runState(runs[i].Outcome), DurationSeconds: duration(runs[i])})
		}
		h := journey.Hop{ID: hid, Role: role, Kind: kind, KindLabel: label, Name: j.Name, Team: j.Team, State: st, Figure: fig, Detail: d}
		if len(runs) > 0 {
			h.Evidence = runEvidence(runs[0])
			d.Numbers = append(d.Numbers, journey.Number{Label: "last run", Value: runs[0].ID, Machine: true})
			if runs[0].Rows != nil {
				d.Numbers = append(d.Numbers, journey.Number{Label: "rows written", Value: strconv.FormatInt(*runs[0].Rows, 10)})
			}
		}
		nodes = append(nodes, node{j.FirstSeen, j.Ref, h})
	}
	// Hops in the order they were first seen, so a layout seeded with this
	// order keeps old hops in place as new ones arrive.
	slices.SortStableFunc(nodes, func(a, b node) int {
		return cmp.Or(a.first.Compare(b.first), cmp.Compare(a.ref.Namespace, b.ref.Namespace), cmp.Compare(a.ref.Name, b.ref.Name))
	})
	b.graph.Hops = make([]journey.Hop, 0, len(nodes))
	for _, n := range nodes {
		b.graph.Hops = append(b.graph.Hops, n.hop)
	}
	return b, nil
}

func (s *Source) Journey(ctx context.Context, root string, dir journey.Direction, depth int) (journey.Journey, error) {
	b, err := s.build(ctx)
	if err != nil {
		return journey.Journey{}, err
	}
	return b.graph.Walk(root, dir, depth, s.now().UTC())
}

func (s *Source) Summaries(ctx context.Context) (journey.Summaries, error) {
	b, err := s.build(ctx)
	if err != nil {
		return journey.Summaries{}, err
	}
	out := journey.Summaries{ObservedAt: s.now().UTC(), Journeys: []journey.Summary{}}
	for _, h := range b.graph.Hops {
		end := h.Role == journey.RoleDashboard || (h.Role == journey.RoleDataset && !b.read[h.ID])
		if !end {
			continue
		}
		out.Journeys = append(out.Journeys, journey.Summary{ID: h.ID, Role: h.Role, Kind: h.Kind, KindLabel: h.KindLabel,
			Name: h.Name, Team: h.Team, State: h.State, Figure: h.Figure})
	}
	slices.SortStableFunc(out.Journeys, func(a, b journey.Summary) int {
		return cmp.Or(cmp.Compare(journey.Severity(a.State), journey.Severity(b.State)), cmp.Compare(a.Name, b.Name))
	})
	return out, nil
}

func (s *Source) History(ctx context.Context, hopID string) (journey.History, error) {
	b, err := s.build(ctx)
	if err != nil {
		return journey.History{}, err
	}
	var hop journey.Hop
	found := false
	for _, h := range b.graph.Hops {
		if h.ID == hopID {
			hop, found = h, true
		}
	}
	if !found {
		return journey.History{}, fmt.Errorf("%w: %s", journey.ErrNotFound, hopID)
	}
	var jobs []lineage.Ref
	if j, ok := b.jobs[hopID]; ok {
		jobs = []lineage.Ref{j.Ref}
	} else {
		jobs = b.writers[hopID]
	}
	var runs []store.Run
	for _, j := range jobs {
		rs, err := s.st.Runs(ctx, j, historyRuns)
		if err != nil {
			return journey.History{}, wrap(err)
		}
		runs = append(runs, rs...)
	}
	at := func(r store.Run) time.Time {
		if r.Start != nil {
			return *r.Start
		}
		if r.End != nil {
			return *r.End
		}
		return time.Time{}
	}
	slices.SortStableFunc(runs, func(a, b store.Run) int { return cmp.Or(at(b).Compare(at(a)), cmp.Compare(b.ID, a.ID)) })
	h := journey.History{Hop: hop, ObservedAt: s.now().UTC(), Runs: []journey.HistoryRun{}}
	for _, r := range runs[:min(len(runs), historyRuns)] {
		start, end := at(r), at(r)
		if r.End != nil {
			end = *r.End
		}
		h.Runs = append(h.Runs, journey.HistoryRun{ID: r.ID, Start: start, End: end, State: runState(r.Outcome), Rows: r.Rows, Reason: r.Error})
	}
	return h, nil
}

// Subscribe ticks after every recorded event and every refresh.
func (s *Source) Subscribe() (<-chan struct{}, func()) {
	changes, stop := s.st.Changes()
	out := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(s.refresh)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-changes:
			case <-t.C:
			}
			select {
			case out <- struct{}{}:
			default:
			}
		}
	}()
	var once sync.Once
	return out, func() { once.Do(func() { stop(); close(done) }) }
}
