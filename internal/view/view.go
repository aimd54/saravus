// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

// Package view holds the rule for what a person sees of a graph that
// several teams share. It reads nothing itself: callers pass the hops, the
// edges and the viewer.
package view

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"slices"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/owner"
)

// Viewer is who is looking. The zero Viewer sees nothing.
type Viewer struct {
	Teams []string
	// Admin sees every hop in full.
	Admin bool
	// As reads live state with the viewer's own rights. Nil reads it as
	// web itself, with answers shared between viewers.
	As Credential
}

// Credential is a person logged in, as the services live state comes
// from see them.
type Credential interface {
	// Key tells people apart: their issuer and subject.
	Key() string
	// Token gives the person's token for audience, which the provider
	// grants through scope.
	Token(ctx context.Context, audience, scope string) (string, error)
}

// Everything is the viewer of a server without a login.
func Everything() Viewer { return Viewer{Admin: true} }

// owns reports whether team is one of the viewer's. Nobody is in the team
// of the datasets no pattern names, whatever their groups say.
func (v Viewer) owns(team string) bool {
	return team != owner.Unowned && slices.Contains(v.Teams, team)
}

// Class is how much of a hop a viewer sees. The zero Class is Hidden, so a
// hop nobody classed is not shown.
type Class int

const (
	// Hidden hops are drawn inside a box naming their team.
	Hidden Class = iota
	// Neighbour is another team's dataset that a job of the viewer's teams
	// reads or writes: its name and team are shown.
	Neighbour
	// Full hops are shown as they are.
	Full
)

// Node is a hop before anything is written about it.
type Node struct {
	ID, Team string
	Dataset  bool
}

// Link joins the IDs of a job and of a dataset it reads or writes.
type Link struct{ Job, Dataset string }

// Classify says how much of each node v sees, by ID.
func Classify(nodes []Node, links []Link, v Viewer) map[string]Class {
	classes := make(map[string]Class, len(nodes))
	dataset := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		dataset[n.ID] = n.Dataset
		class := Hidden
		if v.Admin || v.owns(n.Team) {
			class = Full
		}
		// Should two hops share an ID, the lower class holds for both.
		if other, ok := classes[n.ID]; ok {
			class = min(class, other)
		}
		classes[n.ID] = class
	}
	for _, l := range links {
		if classes[l.Job] == Full && dataset[l.Dataset] && classes[l.Dataset] == Hidden {
			classes[l.Dataset] = Neighbour
		}
	}
	return classes
}

// Pseudonym is an ID standing for id that cannot be computed, or guessed
// from a list of names, without key.
func Pseudonym(key []byte, prefix, id string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id))
	return prefix + "-" + hex.EncodeToString(mac.Sum(nil)[:16])
}

// Box stands for hidden hops: it names their team and nothing more.
func Box(id, team string) journey.Hop {
	label := "OTHER TEAM"
	if team == owner.Unowned {
		label = "NO OWNER"
	}
	return journey.Hop{ID: id, Role: journey.RoleCollapsed, Kind: journey.KindTeam, KindLabel: label, Name: team, Team: team}
}

// Collapse replaces the hidden hops of g by boxes naming only their team:
// one for each set of one team's hidden hops that edges join. An edge that
// touches a box is idle, and edges between the same two ends are one.
// Boxes and their edges come after everything visible, so the order says
// nothing about what they hide.
func Collapse(g journey.Graph, classes map[string]Class, key []byte) journey.Graph {
	team := map[string]string{}
	parent := map[string]string{}
	for _, h := range g.Hops {
		if classes[h.ID] == Hidden {
			team[h.ID], parent[h.ID] = h.Team, h.ID
		}
	}
	if len(parent) == 0 {
		return g
	}
	// The root of each set is its smallest ID.
	root := func(id string) string {
		for parent[id] != id {
			parent[id] = parent[parent[id]]
			id = parent[id]
		}
		return id
	}
	hidden := func(id string) bool { _, ok := parent[id]; return ok }
	for _, e := range g.Edges {
		if hidden(e.From) && hidden(e.To) && team[e.From] == team[e.To] {
			a, b := root(e.From), root(e.To)
			parent[max(a, b)] = min(a, b)
		}
	}
	out := journey.Graph{Hops: make([]journey.Hop, 0, len(g.Hops)), Edges: make([]journey.Edge, 0, len(g.Edges))}
	box := map[string]string{} // a set's root to its box's ID
	var boxes []journey.Hop
	for _, h := range g.Hops {
		if !hidden(h.ID) {
			out.Hops = append(out.Hops, h)
			continue
		}
		r := root(h.ID)
		if _, ok := box[r]; ok {
			continue
		}
		box[r] = Pseudonym(key, "b", r)
		boxes = append(boxes, Box(box[r], h.Team))
	}
	slices.SortFunc(boxes, func(a, b journey.Hop) int { return cmp.Or(cmp.Compare(a.Team, b.Team), cmp.Compare(a.ID, b.ID)) })
	out.Hops = append(out.Hops, boxes...)
	end := func(id string) string {
		if hidden(id) {
			return box[root(id)]
		}
		return id
	}
	var crossing []journey.Edge
	for _, e := range g.Edges {
		if !hidden(e.From) && !hidden(e.To) {
			out.Edges = append(out.Edges, e)
			continue
		}
		if from, to := end(e.From), end(e.To); from != to {
			crossing = append(crossing, journey.Edge{ID: from + ">" + to, From: from, To: to, Flow: journey.FlowIdle})
		}
	}
	slices.SortFunc(crossing, func(a, b journey.Edge) int { return cmp.Compare(a.ID, b.ID) })
	out.Edges = append(out.Edges, slices.Compact(crossing)...)
	return out
}
