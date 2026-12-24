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
	"encoding/hex"
	"encoding/json"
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
	"github.com/aimd54/saravus/internal/owner"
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

// errNoLag stands for what the metrics API said about a hidden job.
var errNoLag = errors.New("the metrics API gave no answer")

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

// idBytes is how many bytes of its hash a hop ID holds.
const idBytes = 16

// id is prefix, a dash and the first idBytes of the SHA-256 of the
// namespace, a zero byte and the name, in hexadecimal.
func id(prefix string, r lineage.Ref) string {
	sum := sha256.Sum256([]byte(r.Namespace + "\x00" + r.Name))
	return prefix + "-" + hex.EncodeToString(sum[:idBytes])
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

// built is the graph as one viewer sees it.
type built struct {
	graph journey.Graph
	// viewer and classes say what is withheld. Each hidden job is called
	// by its team in judged, the only place its name is read from.
	viewer  view.Viewer
	classes map[string]view.Class
	key     []byte
	jobs    map[string]store.Job     // by hop ID
	sets    map[string]store.Dataset // by hop ID
	// writers lists every job that wrote each dataset, faded or not, by the dataset's hop ID.
	writers map[string][]lineage.Ref
	// read marks datasets some job reads.
	read map[string]bool
	now  time.Time
	// What the live answers are judged with, by hop ID: each job,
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

func runEvidence(r health.RunFacts) []journey.Evidence {
	at := r.End
	if at == nil {
		at = r.Start
	}
	if at == nil {
		return nil
	}
	what := map[store.Outcome]string{store.Running: "started", store.Completed: "completed", store.Aborted: "aborted", store.Failed: "failed"}[r.Outcome]
	if r.Outcome == store.Failed && r.Reason != "" {
		what += ": " + strings.TrimSpace(r.Reason)
	}
	return []journey.Evidence{{Source: source, ObservedAt: *at, Summary: "run " + r.ID + " " + what}}
}

// job is how much of a job the viewer sees. A job that is not in the graph
// is hidden from all but an admin.
func (b *built) job(r lineage.Ref) view.Class {
	if b.viewer.Admin {
		return view.Full
	}
	return b.classes[JobID(r)]
}

// counts reports whether job may say anything about the dataset with hop
// ID d: every job about the viewer's own dataset, and only the viewer's
// jobs about another team's.
func (b *built) counts(d string, job lineage.Ref) bool {
	return b.classes[d] == view.Full || b.classes[d] == view.Neighbour && b.job(job) == view.Full
}

// withhold removes from a run what the viewer may not read: the ID and the
// error of a hidden job's run, and the reason a run takes from one.
func (b *built) withhold(r store.JobRun) store.JobRun {
	if b.job(r.Job) != view.Full {
		r.ID, r.Parent, r.Error, r.Reason = view.Pseudonym(b.key, "r", r.ID), "", "", ""
	}
	if b.job(r.ReasonJob) != view.Full {
		r.Reason = ""
	}
	return r
}

// withholdFacts is withhold for what is known of the runs of job. f is
// shared, so it is copied before anything is removed.
func (b *built) withholdFacts(job lineage.Ref, f *health.Facts) *health.Facts {
	known := *f
	for _, r := range []*health.RunFacts{&known.Newest, &known.Ended} {
		if b.job(job) != view.Full {
			r.ID, r.Reason, r.ReasonJob = "", "", lineage.Ref{}
		}
		if b.job(r.ReasonJob) != view.Full {
			r.Reason, r.ReasonJob = "", lineage.Ref{}
		}
	}
	return &known
}

// find gives a visible hop. A box is not one: it cannot be opened.
func (b *built) find(id string) (journey.Hop, error) {
	for _, h := range b.graph.Hops {
		if h.ID == id && h.Role != journey.RoleCollapsed {
			return h, nil
		}
	}
	return journey.Hop{}, fmt.Errorf("%w: %s", journey.ErrNotFound, id)
}

// judge puts a verdict on a hop.
func judge(h *journey.Hop, v health.Verdict) {
	h.State, h.Figure = v.State, nil
	if v.Figure != (journey.Figure{}) {
		h.Figure = &v.Figure
	}
	h.Detail.Status, h.Detail.Reason = v.Status, v.Reason
}

// build draws the whole graph for v as judged at now. Hops are classed
// before anything is written about them, and hidden ones are reduced to
// their team before risk is marked, so no text, state or count comes from
// what v may not see.
func (s *Source) build(ctx context.Context, v view.Viewer, now time.Time) (built, error) {
	g, err := s.st.Graph(ctx)
	if err != nil {
		return built{}, wrap(err)
	}
	b := built{viewer: v, key: s.key, jobs: map[string]store.Job{}, sets: map[string]store.Dataset{}, writers: map[string][]lineage.Ref{}, read: map[string]bool{},
		now: now, judged: map[string]health.Job{}, consumers: map[string][]store.Job{}, at: map[string]int{}}
	runs, err := s.st.AllJobRuns(ctx, judgedRuns)
	if err != nil {
		return built{}, wrap(err)
	}
	jobs := map[lineage.Ref]health.Job{}
	byRef := map[lineage.Ref]store.Job{}
	for _, j := range g.Jobs {
		byRef[j.Ref] = j
		jobs[j.Ref] = s.rules.NewJob(j.Name, j.Kind, runs[j.Ref])
	}
	var drawn []store.Edge
	var links []view.Link
	for _, e := range g.Edges {
		if !s.rules.Faded(jobs[e.Job], e.LastSeen, now) {
			drawn = append(drawn, e)
			links = append(links, view.Link{Job: JobID(e.Job), Dataset: DatasetID(e.Dataset)})
		}
		if e.Access == store.Writes {
			b.writers[DatasetID(e.Dataset)] = append(b.writers[DatasetID(e.Dataset)], e.Job)
		}
	}
	hops := make([]view.Node, 0, len(g.Datasets)+len(g.Jobs))
	for _, d := range g.Datasets {
		hops = append(hops, view.Node{ID: DatasetID(d.Ref), Team: d.Team, Dataset: true})
	}
	for _, j := range g.Jobs {
		hops = append(hops, view.Node{ID: JobID(j.Ref), Team: j.Team})
	}
	b.classes = view.Classify(hops, links, v)
	for _, j := range g.Jobs {
		job := jobs[j.Ref]
		if b.job(j.Ref) != view.Full {
			job.Name = "a job of " + j.Team
			if j.Team == owner.Unowned {
				job.Name = "a job no team owns"
			}
		}
		job.Facts = b.withholdFacts(j.Ref, job.Facts)
		jobs[j.Ref] = job
	}
	inputs, outputs := map[string][]string{}, map[string][]string{}
	writing := map[string][]health.Job{} // by the dataset's hop ID
	latest := map[string]store.Edge{}    // the newest edge naming each dataset, writes first
	first := map[string]time.Time{}      // when an edge first named each dataset
	for _, e := range drawn {
		d, j, job := DatasetID(e.Dataset), JobID(e.Job), jobs[e.Job]
		flow := job.Flow(e.Access, now, s.refresh)
		if e.Access == store.Reads {
			b.read[d] = true
			inputs[j] = append(inputs[j], e.Dataset.Name)
			b.graph.Edges = append(b.graph.Edges, journey.Edge{ID: d + ">" + j, From: d, To: j, Flow: flow})
		} else {
			outputs[j] = append(outputs[j], e.Dataset.Name)
			b.graph.Edges = append(b.graph.Edges, journey.Edge{ID: j + ">" + d, From: j, To: d, Flow: flow})
		}
		if !b.counts(d, e.Job) {
			continue
		}
		if at, ok := first[d]; !ok || e.FirstSeen.Before(at) {
			first[d] = e.FirstSeen
		}
		// Several hidden jobs of one team share a name, listed once.
		hidden := b.job(e.Job) != view.Full
		if e.Access == store.Reads {
			if byRef[e.Job].Kind == store.Stream {
				b.consumers[d] = append(b.consumers[d], byRef[e.Job])
			}
			if !hidden || !slices.Contains(outputs[d], job.Name) {
				outputs[d] = append(outputs[d], job.Name)
			}
		} else {
			writing[d] = append(writing[d], job)
			if !hidden || !slices.Contains(inputs[d], job.Name) {
				inputs[d] = append(inputs[d], job.Name)
			}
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
		if b.classes[hid] == view.Hidden {
			nodes = append(nodes, node{d.FirstSeen, d.Ref, journey.Hop{ID: hid, Role: journey.RoleDataset, Kind: kind, Team: d.Team}})
			continue
		}
		h := journey.Hop{ID: hid, Role: journey.RoleDataset, Kind: kind, KindLabel: label, Name: d.Name, Team: d.Team,
			Detail: &journey.Detail{Inputs: inputs[hid], Outputs: outputs[hid]}}
		switch {
		case d.Topic:
			judge(&h, health.Topic())
		case b.classes[hid] == view.Neighbour:
			judge(&h, s.rules.Neighbour(health.Snapshots{}, writing[hid], now))
		default:
			judge(&h, s.rules.Table(writing[hid], now))
		}
		if e, ok := latest[hid]; ok {
			verb := "read by "
			if e.Access == store.Writes {
				verb = "written by "
			}
			h.Evidence = []journey.Evidence{{Source: source, ObservedAt: e.LastSeen, Summary: verb + jobs[e.Job].Name}}
		}
		seen := d.FirstSeen
		if b.classes[hid] == view.Neighbour {
			// The order must not say when another team first named it.
			seen = first[hid]
		}
		nodes = append(nodes, node{seen, d.Ref, h})
	}
	for _, j := range g.Jobs {
		hid, job := JobID(j.Ref), jobs[j.Ref]
		b.jobs[hid], b.judged[hid] = j, job
		role, kind, label := jobLabel(j)
		if b.job(j.Ref) != view.Full {
			nodes = append(nodes, node{j.FirstSeen, j.Ref, journey.Hop{ID: hid, Role: role, Kind: kind, Team: j.Team}})
			continue
		}
		d := &journey.Detail{Inputs: inputs[hid], Outputs: outputs[hid]}
		if j.Kind == store.Batch {
			d.Cadence = job.Cadence.Text()
		}
		for _, r := range slices.Backward(job.Facts.Recent) {
			d.Runs = append(d.Runs, journey.Run{State: runState(r.Outcome), DurationSeconds: r.Seconds})
		}
		h := journey.Hop{ID: hid, Role: role, Kind: kind, KindLabel: label, Name: j.Name, Team: j.Team, Detail: d}
		judge(&h, s.rules.Job(job, now))
		if job.Facts.Runs > 0 {
			last := job.Facts.Newest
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
	for _, n := range nodes {
		b.graph.Hops = append(b.graph.Hops, n.hop)
	}
	b.graph = view.Hide(b.graph, b.classes, s.key)
	for i, h := range b.graph.Hops {
		b.at[h.ID] = i
	}
	b.writing = writing
	health.MarkRisk(&b.graph)
	return b, nil
}

func (s *Source) Journey(ctx context.Context, v view.Viewer, root string, dir journey.Direction, depth int, through ...journey.Through) (journey.Journey, error) {
	j, _, err := s.Follow(ctx, v, root, dir, depth, through...)
	return j, err
}

// Follow is Journey, with what tells whether the recorded events still draw
// it the same.
func (s *Source) Follow(ctx context.Context, v view.Viewer, root string, dir journey.Direction, depth int, through ...journey.Through) (journey.Journey, func(context.Context, view.Viewer) (bool, error), error) {
	now := s.now()
	b, j, err := s.walk(ctx, v, root, dir, depth, now, through)
	if err != nil {
		return journey.Journey{}, nil, err
	}
	drawn, err := digest(j)
	if err != nil {
		return journey.Journey{}, nil, err
	}
	// Judged at the same instant, two drawings differ only by what was
	// recorded between them.
	same := func(ctx context.Context, v view.Viewer) (bool, error) {
		_, j, err := s.walk(ctx, v, root, dir, depth, now, through)
		if err != nil {
			return false, err
		}
		d, err := digest(j)
		return d == drawn, err
	}
	if s.live == nil {
		return j, same, nil
	}
	s.read(ctx, &b, j.Hops)
	j, err = b.graph.Walk(root, dir, depth, now.UTC(), through...)
	return j, same, err
}

// digest stands for everything a journey says.
func digest(j journey.Journey) ([sha256.Size]byte, error) {
	b, err := json.Marshal(j)
	return sha256.Sum256(b), err
}

// walk draws the journey the recorded events alone give, judged at now.
func (s *Source) walk(ctx context.Context, v view.Viewer, root string, dir journey.Direction, depth int, now time.Time, through []journey.Through) (built, journey.Journey, error) {
	b, err := s.build(ctx, v, now)
	if err != nil {
		return built{}, journey.Journey{}, err
	}
	if _, err := b.find(root); err != nil {
		return built{}, journey.Journey{}, err
	}
	j, err := b.graph.Walk(root, dir, depth, now.UTC(), through...)
	return b, j, err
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
				a, numbers := s.live.Stream(ctx, b.viewer.As, j.Name, j.Team)
				got[i] = reading{true, s.rules.Stream(runs, a, b.now), numbers}
			})
		case journey.KindTopic:
			consumers := b.consumers[h.ID]
			wg.Go(func() {
				names, lags := make([]string, len(consumers)), make([]health.Answer, len(consumers))
				for k, c := range consumers {
					names[k], lags[k] = b.judged[JobID(c.Ref)].Name, s.live.Lag(ctx, b.viewer.As, c.Name, c.Team)
					if lags[k].Err != nil && b.job(c.Ref) != view.Full {
						// The API's own message can quote the question, and
						// the job's name with it.
						lags[k].Err = errNoLag
					}
				}
				got[i] = reading{asked: true, verdict: health.Lag(names, lags)}
			})
		case journey.KindTable:
			d, writers, rule := b.sets[h.ID], b.writing[h.ID], s.rules.Snapshot
			if b.classes[h.ID] == view.Neighbour {
				rule = s.rules.Neighbour
			}
			wg.Go(func() {
				got[i] = reading{asked: true, verdict: rule(s.live.Table(ctx, b.viewer.As, d.Ref), writers, b.now)}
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

func (s *Source) Summaries(ctx context.Context, v view.Viewer) (journey.Summaries, error) {
	b, err := s.build(ctx, v, s.now())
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

func (s *Source) History(ctx context.Context, v view.Viewer, hopID string) (journey.History, error) {
	b, err := s.build(ctx, v, s.now())
	if err != nil {
		return journey.History{}, err
	}
	hop, err := b.find(hopID)
	if err != nil {
		return journey.History{}, err
	}
	var jobs []lineage.Ref
	if j, ok := b.jobs[hopID]; ok {
		jobs = []lineage.Ref{j.Ref}
	} else {
		for _, w := range b.writers[hopID] {
			if b.counts(hopID, w) {
				jobs = append(jobs, w)
			}
		}
	}
	var runs []store.JobRun
	for _, j := range jobs {
		rs, err := s.st.JobRuns(ctx, j, historyRuns)
		if err != nil {
			return journey.History{}, wrap(err)
		}
		for _, r := range rs {
			r = b.withhold(r)
			if b.job(j) != view.Full {
				// The count covers every table the run wrote.
				r.Rows = nil
			}
			runs = append(runs, r)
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
