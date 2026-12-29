// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package view holds the rule for what a person sees of a graph that
// several teams share. It reads nothing itself: callers pass the hops, the
// edges and the viewer.
package view

import (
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

// Owns reports whether team is one of the viewer's. Nobody is in the team
// unowned, whatever their groups say.
func (v Viewer) Owns(team string) bool {
	return team != owner.Unowned && slices.Contains(v.Teams, team)
}

// Class is how much of a hop a viewer sees. The zero Class is Hidden, so a
// hop nobody classed is not shown.
type Class int

const (
	// Hidden hops are drawn as a box naming their team.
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
		if v.Admin || v.Owns(n.Team) {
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

// TeamBox stands for a team's hidden hops on one side of root. Its ID is a
// pseudonym of the three.
func TeamBox(key []byte, root string, side journey.Direction, team string) journey.Hop {
	return Box(Pseudonym(key, "b", root+"\x00"+string(side)+"\x00"+team), team)
}

// Hide replaces each hidden hop of g by a box naming only its team, which
// keeps its place and its ID. A walk of g returns none of these: it draws one
// box for a team on each side of its root, whose ID is a pseudonym of the
// three.
func Hide(g journey.Graph, classes map[string]Class, key []byte) journey.Graph {
	hops := make([]journey.Hop, len(g.Hops))
	for i, h := range g.Hops {
		if classes[h.ID] == Hidden {
			h = Box(h.ID, h.Team)
		}
		hops[i] = h
	}
	return journey.Graph{Hops: hops, Edges: g.Edges, Box: func(root string, side journey.Direction, team string) journey.Hop {
		return TeamBox(key, root, side, team)
	}}
}
