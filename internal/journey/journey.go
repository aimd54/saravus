// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package journey defines what a person sees: the hops on one path through
// a lakehouse, their states and the edges between them. These types are the
// wire format the web interface reads; their JSON is pinned by golden files
// in internal/demo/testdata, which the interface's contract test also reads.
package journey

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ErrNotFound reports a hop that does not exist.
var ErrNotFound = errors.New("no such hop")

// ErrUnavailable reports a source that cannot reach its store.
var ErrUnavailable = errors.New("the store cannot be reached")

// Direction says which way a journey walks from its root hop.
type Direction string

const (
	Upstream   Direction = "upstream"
	Downstream Direction = "downstream"
	Both       Direction = "both"
)

// directions, states and flows list every value of their type: validation
// reads them, and so does the interface's contract, through wire.json.
var directions = []Direction{Upstream, Downstream, Both}

func (d Direction) valid() bool { return slices.Contains(directions, d) }

// ParseDirection reads a direction from a query parameter. Empty means
// upstream: the default view, from a dashboard back to its sources.
func ParseDirection(s string) (Direction, error) {
	if s == "" {
		return Upstream, nil
	}
	if d := Direction(s); d.valid() {
		return d, nil
	}
	return "", fmt.Errorf("unknown direction %q", s)
}

// sides are the directions a box can lie in.
var sides = []Direction{Upstream, Downstream}

// Through names a box to look behind: the side of the root it is drawn on,
// and its team.
type Through struct {
	Side Direction
	Team string
}

// ParseThrough reads "<side>:<team>", and reports whether it is one.
func ParseThrough(s string) (Through, bool) {
	side, team, ok := strings.Cut(s, ":")
	t := Through{Direction(side), team}
	return t, ok && team != "" && slices.Contains(sides, t.Side)
}

// Role is what a hop does on the path, drawn as its silhouette.
type Role string

const (
	RoleDataset   Role = "dataset"
	RoleJob       Role = "job"
	RoleDashboard Role = "dashboard"
	// RoleCollapsed is another team's part, shown as one box naming the team.
	RoleCollapsed Role = "collapsed"
)

// Kind tells hops of one role apart, drawn as its icon.
type Kind string

const (
	KindTable     Kind = "table"
	KindTopic     Kind = "topic"
	KindBatch     Kind = "batch"
	KindStream    Kind = "stream"
	KindDashboard Kind = "dashboard"
	KindTeam      Kind = "team"
)

// State is a hop's health. A hop is ok only on evidence; without evidence
// it is unknown, with the reason in its figure or its detail.
type State string

const (
	StateOK      State = "ok"
	StateLate    State = "late"
	StateFailed  State = "failed"
	StateUnknown State = "unknown"
)

var states = []State{StateOK, StateLate, StateFailed, StateUnknown}

func (s State) valid() bool { return slices.Contains(states, s) }

// Severity orders states from the worst: failed, late, unknown, ok.
func Severity(s State) int {
	switch s {
	case StateFailed:
		return 0
	case StateLate:
		return 1
	case StateUnknown:
		return 2
	case StateOK:
		return 3
	}
	return 4
}

// Flow is what an edge shows: idle, data flowing within the last refresh,
// or a write that did not happen.
type Flow string

const (
	FlowIdle    Flow = "idle"
	FlowFlowing Flow = "flowing"
	FlowMissing Flow = "missing"
)

var flows = []Flow{FlowIdle, FlowFlowing, FlowMissing}

func (f Flow) valid() bool { return slices.Contains(flows, f) }

// Figure is the one number a card shows. With Since set, the interface
// appends the time elapsed since then, measured at the journey's
// observation time: {"written", 9 s before} reads "written 9 s ago", and
// with no text "9 s ago".
type Figure struct {
	Text  string     `json:"text"`
	Since *time.Time `json:"since,omitempty"`
}

// Evidence is one observation behind a hop's state: where it came from,
// when it was observed and what it said. A known failure stays as a dated
// observation when current evidence is unavailable.
type Evidence struct {
	Source     string    `json:"source"`
	ObservedAt time.Time `json:"observedAt"`
	Summary    string    `json:"summary"`
}

// AtRisk marks a hop downstream of a late or failed one. Cause names that
// hop, or is empty when the cause lies outside the walk.
type AtRisk struct {
	Cause string `json:"cause"`
}

// Beyond counts the neighbours left out of the journey that a greater depth
// would show.
type Beyond struct {
	Upstream   int `json:"upstream"`
	Downstream int `json:"downstream"`
}

// Run is one bar of the unfolded card's recent runs.
type Run struct {
	State           State `json:"state"`
	DurationSeconds int   `json:"durationSeconds"`
}

// Number is one of the unfolded card's key numbers. Machine marks text a
// machine wrote, such as a run ID, set in the monospaced face. Refused is
// true when Value says that its read was refused, and Failed when it says
// that the read failed otherwise.
type Number struct {
	Label   string `json:"label"`
	Value   string `json:"value"`
	Machine bool   `json:"machine,omitempty"`
	Refused bool   `json:"refused,omitempty"`
	Failed  bool   `json:"failed,omitempty"`
}

// NoAnswer names a live read of a hop that has no answer. Refused is true
// when the read was refused, and false when it failed otherwise.
type NoAnswer struct {
	From    string `json:"from"`
	Refused bool   `json:"refused"`
}

// Link points out to another tool.
type Link struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// Detail is what an unfolded card shows. Inputs and Outputs are what a job
// reads and writes, or what writes and reads a dataset.
type Detail struct {
	Status  string   `json:"status"`
	Reason  string   `json:"reason,omitempty"`
	Runs    []Run    `json:"runs,omitempty"`
	Cadence string   `json:"cadence,omitempty"`
	Numbers []Number `json:"numbers,omitempty"`
	Inputs  []string `json:"inputs,omitempty"`
	Outputs []string `json:"outputs,omitempty"`
	Links   []Link   `json:"links,omitempty"`
	// NoAnswer is sent only to a client that asks for it.
	NoAnswer []NoAnswer `json:"noAnswer,omitempty"`
}

// Box is what a collapsed box says of its place: the side of the root it is
// drawn on, and whether hops the viewer sees, and the journey does not draw,
// can be reached through it. Continues is also true when the search for one
// stopped at its limit.
type Box struct {
	Side      Direction `json:"side"`
	Continues bool      `json:"continues"`
}

// Hop is one node of a journey. A collapsed box carries only its ID, role,
// kind, label, team and Box, with Name equal to Team.
type Hop struct {
	ID        string     `json:"id"`
	Role      Role       `json:"role"`
	Kind      Kind       `json:"kind"`
	KindLabel string     `json:"kindLabel"`
	Name      string     `json:"name"`
	Team      string     `json:"team"`
	State     State      `json:"state,omitempty"`
	Figure    *Figure    `json:"figure,omitempty"`
	Evidence  []Evidence `json:"evidence,omitempty"`
	AtRisk    *AtRisk    `json:"atRisk,omitempty"`
	Beyond    *Beyond    `json:"beyond,omitempty"`
	Detail    *Detail    `json:"detail,omitempty"`
	Box       *Box       `json:"box,omitempty"`
}

// Edge records that a job reads a dataset or writes one.
type Edge struct {
	ID   string `json:"id"`
	From string `json:"from"`
	To   string `json:"to"`
	Flow Flow   `json:"flow"`
}

// Journey is the part of the graph a person views, as observed at
// ObservedAt.
type Journey struct {
	Root       string    `json:"root"`
	Direction  Direction `json:"direction"`
	Depth      int       `json:"depth"`
	ObservedAt time.Time `json:"observedAt"`
	Hops       []Hop     `json:"hops"`
	Edges      []Edge    `json:"edges"`
}

// Unmarked is j without NoAnswer, Refused and Failed, for a client that does
// not know them. The hops of j, which other viewers may share, stay as they are.
func (j Journey) Unmarked() Journey {
	marked := func(n Number) bool { return n.Refused || n.Failed }
	j.Hops = slices.Clone(j.Hops)
	for i, h := range j.Hops {
		if h.Detail == nil || h.Detail.NoAnswer == nil && !slices.ContainsFunc(h.Detail.Numbers, marked) {
			continue
		}
		d := *h.Detail
		d.NoAnswer, d.Numbers = nil, slices.Clone(d.Numbers)
		for k := range d.Numbers {
			d.Numbers[k].Refused, d.Numbers[k].Failed = false, false
		}
		j.Hops[i].Detail = &d
	}
	return j
}

// Graph is every hop and edge a source knows, in a stable order. A hop
// hidden from the viewer has the role RoleCollapsed; a walk returns none of
// them, only the boxes Box makes.
type Graph struct {
	Hops  []Hop
	Edges []Edge
	// Box makes the box for a team's hidden hops on one side of root. A graph
	// that hides nothing needs none.
	Box func(root string, side Direction, team string) Hop
}

// Summary is one line of the home view.
type Summary struct {
	ID        string  `json:"id"`
	Role      Role    `json:"role"`
	Kind      Kind    `json:"kind"`
	KindLabel string  `json:"kindLabel"`
	Name      string  `json:"name"`
	Team      string  `json:"team"`
	State     State   `json:"state"`
	Figure    *Figure `json:"figure,omitempty"`
	AtRisk    *AtRisk `json:"atRisk,omitempty"`
}

// Rank orders summaries from the worst: failed, late, at risk, unknown,
// ok. One whose own state is ok or unknown but which sits downstream of a
// late or failed hop ranks just after the late ones.
func (s Summary) Rank() int {
	switch {
	case s.State == StateFailed || s.State == StateLate:
		return Severity(s.State)
	case s.AtRisk != nil:
		return 2
	}
	return Severity(s.State) + 1
}

// Summaries is the home view: dashboards and end tables, worst first.
type Summaries struct {
	ObservedAt time.Time `json:"observedAt"`
	Journeys   []Summary `json:"journeys"`
}

// HistoryRun is one run on a hop's full-history page.
type HistoryRun struct {
	ID     string    `json:"id"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	State  State     `json:"state"`
	Rows   *int64    `json:"rows,omitempty"`
	Reason string    `json:"reason,omitempty"`
}

// History is a hop's full-history page, newest run first.
type History struct {
	Hop        Hop          `json:"hop"`
	ObservedAt time.Time    `json:"observedAt"`
	Runs       []HistoryRun `json:"runs"`
}

// Alive is what the live stream sends every EverySeconds, so the
// interface can tell a quiet stream from one that has stopped.
type Alive struct {
	At           time.Time `json:"at"`
	EverySeconds int       `json:"everySeconds"`
}
