// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

// Package storesrc draws journeys from the store. Each hop carries what
// was recorded about it as dated evidence, and the state the health rules
// give it.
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

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

const (
	recentRuns = 14
	// judgedRuns leaves room for failed runs and runs by hand beside the
	// ones a cadence is learned from.
	judgedRuns  = 3 * health.Window
	historyRuns = 500
	source      = "openlineage"
)

// Source is a server.Source over a store.
type Source struct {
	st      store.Store
	now     func() time.Time
	refresh time.Duration
	rules   health.Rules
	live    Live
	within  time.Duration
}

// Live answers questions about hops as they stand, from metrics and a
// catalog.
type Live interface {
	Stream(ctx context.Context, job, team string) (health.StreamAnswers, []journey.Number)
	Lag(ctx context.Context, job, team string) health.Answer
	Table(ctx context.Context, dataset lineage.Ref) health.Snapshots
}

// Reading makes s ask l about the hops of each journey it draws, every
// question within one deadline.
func (s *Source) Reading(l Live, within time.Duration) *Source {
	s.live, s.within = l, within
	return s
}

// New returns a source that judges hops by rules, and refreshes open
// views on every recorded event and every refresh.
func New(st store.Store, rules health.Rules, refresh time.Duration, now func() time.Time) *Source {
	return &Source{st: st, rules: rules, refresh: refresh, now: now}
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
	// writers lists every job that wrote each dataset, faded or not, by the dataset's hop ID.
	writers map[string][]lineage.Ref
	// read marks datasets some job reads.
	read map[string]bool
	now  time.Time
	// What the live answers are judged with, by hop ID: each job's runs,
	// the jobs writing each table, the streams reading each topic, and
	// where each hop is in the graph.
	judged    map[string]health.Job
	writing   map[string][]health.Job
	consumers map[string][]store.Job
	at        map[string]int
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

func runEvidence(r store.JobRun) []journey.Evidence {
	at := r.End
	if at == nil {
		at = r.Start
	}
	if at == nil {
		return nil
	}
	what := map[store.Outcome]string{store.Running: "started", store.Completed: "completed", store.Aborted: "aborted", store.Failed: "failed"}[r.Outcome]
	if r.Outcome == store.Failed && r.Reason != "" {
		what += ": " + health.Excerpt(r.Reason)
	}
	return []journey.Evidence{{Source: source, ObservedAt: *at, Summary: "run " + r.ID + " " + what}}
}

func duration(r store.JobRun) int {
	if r.Start == nil || r.End == nil {
		return 0
	}
	return int(r.End.Sub(*r.Start).Seconds())
}

// judge puts a verdict on a hop.
func judge(h *journey.Hop, v health.Verdict) {
	h.State, h.Figure = v.State, nil
	if v.Figure != (journey.Figure{}) {
		h.Figure = &v.Figure
	}
	h.Detail.Status, h.Detail.Reason = v.Status, v.Reason
}

func (s *Source) build(ctx context.Context) (built, error) {
	g, err := s.st.Graph(ctx)
	if err != nil {
		return built{}, wrap(err)
	}
	now := s.now()
	b := built{jobs: map[string]store.Job{}, sets: map[string]store.Dataset{}, writers: map[string][]lineage.Ref{}, read: map[string]bool{},
		now: now, judged: map[string]health.Job{}, consumers: map[string][]store.Job{}, at: map[string]int{}}
	jobs := map[lineage.Ref]health.Job{}
	byRef := map[lineage.Ref]store.Job{}
	for _, j := range g.Jobs {
		byRef[j.Ref] = j
		runs, err := s.st.JobRuns(ctx, j.Ref, judgedRuns)
		if err != nil {
			return built{}, wrap(err)
		}
		jobs[j.Ref] = s.rules.NewJob(j.Name, j.Kind, runs)
	}
	inputs, outputs := map[string][]string{}, map[string][]string{}
	writing := map[string][]health.Job{} // by the dataset's hop ID
	latest := map[string]store.Edge{}    // the newest edge naming each dataset, writes first
	for _, e := range g.Edges {
		d, j := DatasetID(e.Dataset), JobID(e.Job)
		if e.Access == store.Writes {
			b.writers[d] = append(b.writers[d], e.Job)
		}
		job := jobs[e.Job]
		if s.rules.Faded(job, e.LastSeen, now) {
			continue
		}
		flow := job.Flow(e.Access, now, s.refresh)
		if e.Access == store.Reads {
			b.read[d] = true
			if byRef[e.Job].Kind == store.Stream {
				b.consumers[d] = append(b.consumers[d], byRef[e.Job])
			}
			inputs[j] = append(inputs[j], e.Dataset.Name)
			outputs[d] = append(outputs[d], e.Job.Name)
			b.graph.Edges = append(b.graph.Edges, journey.Edge{ID: d + ">" + j, From: d, To: j, Flow: flow})
		} else {
			writing[d] = append(writing[d], job)
			outputs[j] = append(outputs[j], e.Dataset.Name)
			inputs[d] = append(inputs[d], e.Job.Name)
			b.graph.Edges = append(b.graph.Edges, journey.Edge{ID: j + ">" + d, From: j, To: d, Flow: flow})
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
		h := journey.Hop{ID: hid, Role: journey.RoleDataset, Kind: kind, KindLabel: label, Name: d.Name, Team: d.Team,
			Detail: &journey.Detail{Inputs: inputs[hid], Outputs: outputs[hid]}}
		if d.Topic {
			judge(&h, health.Topic())
		} else {
			judge(&h, s.rules.Table(writing[hid], now))
		}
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
		hid, job := JobID(j.Ref), jobs[j.Ref]
		b.jobs[hid], b.judged[hid] = j, job
		role, kind, label := jobLabel(j)
		d := &journey.Detail{Inputs: inputs[hid], Outputs: outputs[hid]}
		if j.Kind == store.Batch {
			d.Cadence = job.Cadence.Text()
		}
		for _, r := range slices.Backward(job.Runs[:min(len(job.Runs), recentRuns)]) {
			d.Runs = append(d.Runs, journey.Run{State: runState(r.Outcome), DurationSeconds: duration(r)})
		}
		h := journey.Hop{ID: hid, Role: role, Kind: kind, KindLabel: label, Name: j.Name, Team: j.Team, Detail: d}
		judge(&h, s.rules.Job(job, now))
		if len(job.Runs) > 0 {
			last := job.Runs[0]
			h.Evidence = runEvidence(last)
			d.Numbers = append(d.Numbers, journey.Number{Label: "last run", Value: last.ID, Machine: true})
			if last.Rows != nil {
				d.Numbers = append(d.Numbers, journey.Number{Label: "rows written", Value: strconv.FormatInt(*last.Rows, 10)})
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
	for i, n := range nodes {
		b.at[n.hop.ID] = i
		b.graph.Hops = append(b.graph.Hops, n.hop)
	}
	b.writing = writing
	health.MarkRisk(&b.graph)
	return b, nil
}

func (s *Source) Journey(ctx context.Context, root string, dir journey.Direction, depth int) (journey.Journey, error) {
	b, err := s.build(ctx)
	if err != nil {
		return journey.Journey{}, err
	}
	j, err := b.graph.Walk(root, dir, depth, b.now.UTC())
	if err != nil || s.live == nil {
		return j, err
	}
	s.read(ctx, &b, j.Hops)
	return b.graph.Walk(root, dir, depth, b.now.UTC())
}

// read asks about hops all at once, within one deadline, judges them
// again by the answers and marks risk again.
func (s *Source) read(ctx context.Context, b *built, hops []journey.Hop) {
	ctx, cancel := context.WithTimeout(ctx, s.within)
	defer cancel()
	type reading struct {
		asked   bool
		verdict health.Verdict
		numbers []journey.Number
	}
	got := make([]reading, len(hops))
	var wg sync.WaitGroup
	for i, h := range hops {
		switch h.Kind {
		case journey.KindStream:
			j, runs := b.jobs[h.ID], b.judged[h.ID]
			wg.Go(func() {
				a, numbers := s.live.Stream(ctx, j.Name, j.Team)
				got[i] = reading{true, s.rules.Stream(runs, a, b.now), numbers}
			})
		case journey.KindTopic:
			consumers := b.consumers[h.ID]
			wg.Go(func() {
				names, lags := make([]string, len(consumers)), make([]health.Answer, len(consumers))
				for k, c := range consumers {
					names[k], lags[k] = c.Name, s.live.Lag(ctx, c.Name, c.Team)
				}
				got[i] = reading{asked: true, verdict: health.Lag(names, lags)}
			})
		case journey.KindTable:
			d, writers := b.sets[h.ID], b.writing[h.ID]
			wg.Go(func() {
				got[i] = reading{asked: true, verdict: s.rules.Snapshot(s.live.Table(ctx, d.Ref), writers, b.now)}
			})
		}
	}
	wg.Wait()
	for i, h := range hops {
		if !got[i].asked {
			continue
		}
		hop := &b.graph.Hops[b.at[h.ID]]
		judge(hop, got[i].verdict)
		hop.Detail.Numbers = append(hop.Detail.Numbers, got[i].numbers...)
	}
	// A live answer never turns a hop the runs found failed or late
	// good, so marking again only adds to the risk already marked.
	health.MarkRisk(&b.graph)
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
			Name: h.Name, Team: h.Team, State: h.State, Figure: h.Figure, AtRisk: h.AtRisk})
	}
	slices.SortStableFunc(out.Journeys, func(a, b journey.Summary) int {
		return cmp.Or(cmp.Compare(a.Rank(), b.Rank()), cmp.Compare(a.Name, b.Name))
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
	var runs []store.JobRun
	for _, j := range jobs {
		rs, err := s.st.JobRuns(ctx, j, historyRuns)
		if err != nil {
			return journey.History{}, wrap(err)
		}
		runs = append(runs, rs...)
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
	h := journey.History{Hop: hop, ObservedAt: s.now().UTC(), Runs: []journey.HistoryRun{}}
	for _, r := range runs[:min(len(runs), historyRuns)] {
		start, end := at(r), at(r)
		if r.End != nil {
			end = *r.End
		}
		h.Runs = append(h.Runs, journey.HistoryRun{ID: r.ID, Start: start, End: end, State: runState(r.Outcome), Rows: r.Rows, Reason: r.Reason})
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
