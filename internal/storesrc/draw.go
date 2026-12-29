// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/graph"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/view"
)

// errNoLag stands for what the metrics API said about a hidden job.
var errNoLag = errors.New("the metrics API gave no answer")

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

// sort makes topics and tables of the datasets the configured kinds cover.
func (s *Source) sort(datasets []store.Dataset) {
	for i, d := range datasets {
		if topic, _, ok := s.kinds.Of(d.String()); ok {
			datasets[i].Topic = topic
		}
	}
}

// topic tells by a dataset's name alone whether it is a topic.
func (s *Source) topic(d lineage.Ref) bool {
	if topic, _, ok := s.kinds.Of(d.String()); ok {
		return topic
	}
	return store.TopicByName(d)
}

// datasetLabel is the kind of a dataset, and what its card calls it. The
// configured kinds tell both by its name, which is all that is known of a bare
// one.
func (s *Source) datasetLabel(d store.Dataset, bare bool) (journey.Kind, string) {
	topic, label, covered := s.kinds.Of(d.String())
	switch {
	case covered:
		d.Topic = topic
	case bare:
		label = "DATASET"
	}
	kind, words := datasetLabel(d)
	return kind, cmp.Or(label, words)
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

// judge puts a verdict on a hop.
func judge(h *journey.Hop, v health.Verdict) {
	h.State, h.Figure = v.State, nil
	if v.Figure != (journey.Figure{}) {
		h.Figure = &v.Figure
	}
	h.Detail.Status, h.Detail.Reason, h.Detail.NoAnswer = v.Status, v.Reason, v.NoAnswer
}

// called is the name a viewer reads for the job of a dataset's link.
func called(l graph.Link) string {
	switch {
	case l.Full:
		return l.Edge.Job.Name
	case l.Team == owner.Unowned:
		return "a job no team owns"
	}
	return "a job of " + l.Team
}

// drawing is a part of the graph with its texts.
type drawing struct {
	*graph.Drawing
	hops  []journey.Hop // as in Drawing.Hops
	edges []journey.Edge
}

// draw writes what the recorded events say of each hop of d at now.
func (s *Source) draw(d *graph.Drawing, now time.Time) *drawing {
	out := &drawing{Drawing: d, hops: make([]journey.Hop, len(d.Hops)), edges: make([]journey.Edge, len(d.Edges))}
	for i, h := range d.Hops {
		if h.Job != nil {
			out.hops[i] = s.drawJob(h, now)
		} else {
			out.hops[i] = s.drawDataset(h, now)
		}
		if h.Beyond != (journey.Beyond{}) {
			out.hops[i].Beyond = &h.Beyond
		}
	}
	for i, e := range d.Edges {
		job := e.To
		if e.Access == store.Writes {
			job = e.From
		}
		from, to := d.Hops[e.From].ID, d.Hops[e.To].ID
		out.edges[i] = journey.Edge{ID: from + ">" + to, From: from, To: to, Flow: d.Hops[job].Facts.Flow(e.Access, now, s.refresh)}
	}
	out.markRisk()
	return out
}

func (s *Source) drawJob(h graph.Hop, now time.Time) journey.Hop {
	j, facts := h.Job, h.Facts.Facts
	d := &journey.Detail{}
	for _, l := range h.Links {
		if l.Edge.Access == store.Reads {
			d.Inputs = append(d.Inputs, l.Edge.Dataset.Name)
		} else {
			d.Outputs = append(d.Outputs, l.Edge.Dataset.Name)
		}
	}
	if j.Kind == store.Batch && !h.Facts.Unread {
		d.Cadence = h.Facts.Cadence.Text()
	}
	for _, r := range slices.Backward(facts.Recent) {
		d.Runs = append(d.Runs, journey.Run{State: runState(r.Outcome), DurationSeconds: r.Seconds})
	}
	role, kind, label := jobLabel(*j)
	if h.Bare {
		label = "JOB"
	}
	out := journey.Hop{ID: h.ID, Role: role, Kind: kind, KindLabel: label, Name: j.Name, Team: j.Team, Detail: d}
	judge(&out, s.rules.Job(h.Facts, now))
	if facts.Runs > 0 {
		last := facts.Newest
		out.Evidence = runEvidence(last)
		d.Numbers = append(d.Numbers, journey.Number{Label: "last run", Value: last.ID, Machine: true})
		if last.Rows != nil {
			d.Numbers = append(d.Numbers, journey.Number{Label: "rows written", Value: strconv.FormatInt(*last.Rows, 10)})
		}
	}
	return out
}

func (s *Source) drawDataset(h graph.Hop, now time.Time) journey.Hop {
	d := &journey.Detail{}
	var latest *graph.Link // the newest edge, writes first
	for i, l := range h.Links {
		if l.Faded {
			continue
		}
		names := &d.Outputs
		if l.Edge.Access == store.Writes {
			names = &d.Inputs
		}
		// Several hidden jobs of one team share a name, listed once.
		if name := called(l); l.Full || !slices.Contains(*names, name) {
			*names = append(*names, name)
		}
		if latest == nil || l.Edge.Access == store.Writes && latest.Edge.Access == store.Reads ||
			l.Edge.Access == latest.Edge.Access && l.Edge.LastSeen.After(latest.Edge.LastSeen) {
			latest = &h.Links[i]
		}
	}
	kind, label := s.datasetLabel(*h.Dataset, h.Bare)
	out := journey.Hop{ID: h.ID, Role: journey.RoleDataset, Kind: kind, KindLabel: label, Name: h.Dataset.Name, Team: h.Dataset.Team, Detail: d}
	switch {
	case h.Bare:
		judge(&out, health.Unread())
	case h.Dataset.Topic:
		judge(&out, health.Topic())
	case h.Class == view.Neighbour:
		judge(&out, s.rules.Neighbour(health.Snapshots{}, writers(h), now))
	default:
		judge(&out, s.rules.Table(writers(h), now))
	}
	if latest != nil {
		verb := "read by "
		if latest.Edge.Access == store.Writes {
			verb = "written by "
		}
		out.Evidence = []journey.Evidence{{Source: source, ObservedAt: latest.Edge.LastSeen, Summary: verb + called(*latest)}}
	}
	return out
}

// writers are the jobs a dataset is judged by.
func writers(h graph.Hop) []health.Job {
	var out []health.Job
	for _, l := range h.Links {
		if l.Edge.Access == store.Writes && !l.Faded {
			job := l.Facts
			job.Name = called(l)
			out = append(out, job)
		}
	}
	return out
}

// markRisk marks the hops at risk by their states. Marking again after live
// answers only adds: a mark is never taken away.
func (d *drawing) markRisk() {
	states := make([]journey.State, len(d.hops))
	for i, h := range d.hops {
		states[i] = h.State
	}
	for i, cause := range d.Risk(states) {
		if cause != "" {
			d.hops[i].AtRisk = &journey.AtRisk{Cause: cause}
		}
	}
}

// journey is d as the answer to q. The cause of a risk outside it is not
// named. Boxes and their edges, which are idle, come last.
func (s *Source) journey(q graph.Query, d *drawing) journey.Journey {
	j := journey.Journey{Root: q.Root, Direction: q.Direction, Depth: q.Depth, ObservedAt: q.Now.UTC(),
		Hops: append([]journey.Hop{}, d.hops...), Edges: append([]journey.Edge{}, d.edges...)}
	drawn := make(map[string]bool, len(d.hops))
	for _, h := range d.hops {
		drawn[h.ID] = true
	}
	for i, h := range j.Hops {
		if h.AtRisk != nil && !drawn[h.AtRisk.Cause] {
			j.Hops[i].AtRisk = &journey.AtRisk{}
		}
	}
	for _, b := range d.Boxes {
		h := view.TeamBox(s.key, q.Root, b.Side, b.Team)
		h.Box = &journey.Box{Side: b.Side, Continues: b.Continues}
		j.Hops = append(j.Hops, h)
		from, to := b.Near, b.Behind
		if b.Side == journey.Upstream {
			from, to = to, from
		}
		for _, i := range from {
			id := d.hops[i].ID
			j.Edges = append(j.Edges, journey.Edge{ID: id + ">" + h.ID, From: id, To: h.ID, Flow: journey.FlowIdle})
		}
		for _, i := range to {
			id := d.hops[i].ID
			j.Edges = append(j.Edges, journey.Edge{ID: h.ID + ">" + id, From: h.ID, To: id, Flow: journey.FlowIdle})
		}
	}
	return j
}

// read asks about the hops of d all at once, within one deadline, and gives
// d with those hops judged again by the answers and risk marked again. d
// stays as it was. It asks only about a hop that the store says has the team
// it is held with: the answers are of now, and so must be who may see them.
func (s *Source) read(ctx context.Context, v view.Viewer, now time.Time, d *drawing) *drawing {
	ctx, cancel := context.WithTimeout(ctx, s.within)
	defer cancel()
	owned := s.owned(ctx, d)
	type reading struct {
		asked   bool
		verdict health.Verdict
		numbers []journey.Number
	}
	got := make([]reading, len(d.Hops))
	var wg sync.WaitGroup
	for i, h := range d.Hops {
		if !owned[i] {
			continue
		}
		switch d.hops[i].Kind {
		case journey.KindStream:
			wg.Go(func() {
				a, numbers := s.live.Stream(ctx, v.As, h.Job.Name, h.Job.Team)
				got[i] = reading{true, s.rules.Stream(h.Facts, a, now), numbers}
			})
		case journey.KindTopic:
			wg.Go(func() {
				var names []string
				var lags []health.Answer
				for _, l := range h.Links {
					if !streams(l) {
						continue
					}
					lag := s.live.Lag(ctx, v.As, l.Ask().Name, l.Team)
					if lag.Err != nil && !l.Full {
						// The API's own message can quote the question, and
						// the job's name with it.
						lag.Err, lag.Miss = errNoLag, health.Unsaid
					}
					names, lags = append(names, called(l)), append(lags, lag)
				}
				got[i] = reading{asked: true, verdict: health.Lag(names, lags)}
			})
		case journey.KindTable:
			rule := s.rules.Snapshot
			if h.Class == view.Neighbour {
				rule = s.rules.Neighbour
			}
			wg.Go(func() {
				got[i] = reading{asked: true, verdict: rule(s.live.Table(ctx, v.As, h.Dataset.Ref), writers(h), now)}
			})
		}
	}
	wg.Wait()
	out := &drawing{Drawing: d.Drawing, hops: slices.Clone(d.hops), edges: d.edges}
	for i := range out.hops {
		if got[i].asked {
			h := &out.hops[i]
			detail := *h.Detail
			detail.Numbers = slices.Concat(detail.Numbers, got[i].numbers)
			h.Detail = &detail
			judge(h, got[i].verdict)
		}
	}
	out.markRisk()
	return out
}

// owned tells of each hop of d whether the store says now that it, and every
// job whose lag is asked for it, have the teams they are held with. None has
// when the store cannot say.
func (s *Source) owned(ctx context.Context, d *drawing) []bool {
	held := make([]map[store.HopRef]string, len(d.Hops))
	var refs []store.HopRef
	for i, h := range d.Hops {
		if h.Bare {
			continue
		}
		switch d.hops[i].Kind {
		case journey.KindStream:
			held[i] = map[store.HopRef]string{h.Ref(): h.Job.Team}
		case journey.KindTable, journey.KindTopic:
			held[i] = map[store.HopRef]string{h.Ref(): h.Dataset.Team}
			for _, l := range h.Links {
				if d.hops[i].Kind == journey.KindTopic && streams(l) {
					held[i][jobRef(l.Ask())] = l.Team
				}
			}
		}
		refs = slices.AppendSeq(refs, maps.Keys(held[i]))
	}
	out := make([]bool, len(held))
	if len(refs) == 0 {
		return out
	}
	teams, err := s.st.Teams(ctx, refs)
	if err != nil {
		return out
	}
	for i, h := range held {
		out[i] = h != nil
		for r, team := range h {
			if now, ok := teams[r]; !ok || now != team {
				out[i] = false
			}
		}
	}
	return out
}

// streams reports whether a topic's lag is asked for the job at l.
func streams(l graph.Link) bool { return l.Edge.Access == store.Reads && l.Kind == store.Stream }
