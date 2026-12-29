// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package journey

import (
	"errors"
	"fmt"
	"slices"
)

var kindsByRole = map[Role][]Kind{
	RoleDataset:   {KindTable, KindTopic},
	RoleJob:       {KindBatch, KindStream},
	RoleDashboard: {KindDashboard},
	RoleCollapsed: {KindTeam},
}

// summaryRoles are the roles the home view lists: dashboards and end tables.
var summaryRoles = []Role{RoleDataset, RoleDashboard}

// Validate checks that a journey is fit to serve. The server runs it on
// every journey before serializing it, so a source that builds a bad one
// fails loudly instead of drawing something misleading.
func Validate(j Journey) error {
	var errs []error
	if !j.Direction.valid() {
		errs = append(errs, fmt.Errorf("direction %q is not one of upstream, downstream, both", j.Direction))
	}
	if j.Depth < 1 {
		errs = append(errs, fmt.Errorf("depth %d is below 1", j.Depth))
	}
	// A nil list is sent as null, which the interface refuses.
	if j.Hops == nil || j.Edges == nil {
		errs = append(errs, errors.New("hops and edges must be lists, not null"))
	}
	ids := make(map[string]bool, len(j.Hops))
	for _, h := range j.Hops {
		if h.ID == "" {
			errs = append(errs, errors.New("a hop without an id"))
			continue
		}
		if ids[h.ID] {
			errs = append(errs, fmt.Errorf("hop %s appears twice", h.ID))
		}
		ids[h.ID] = true
		errs = append(errs, validateHop(h)...)
	}
	if !ids[j.Root] {
		errs = append(errs, fmt.Errorf("root %q is not among the hops", j.Root))
	}
	for _, h := range j.Hops {
		if h.AtRisk != nil && h.AtRisk.Cause != "" && !ids[h.AtRisk.Cause] {
			errs = append(errs, fmt.Errorf("hop %s: at-risk cause %q is not a hop of the journey", h.ID, h.AtRisk.Cause))
		}
	}
	edges := make(map[string]bool, len(j.Edges))
	for _, e := range j.Edges {
		if e.ID == "" || edges[e.ID] {
			errs = append(errs, fmt.Errorf("edge %q is empty or appears twice", e.ID))
		}
		edges[e.ID] = true
		if !ids[e.From] || !ids[e.To] {
			errs = append(errs, fmt.Errorf("edge %s joins a hop outside the journey", e.ID))
		}
		if !e.Flow.valid() {
			errs = append(errs, fmt.Errorf("edge %s: flow %q is not one of idle, flowing, missing", e.ID, e.Flow))
		}
	}
	return errors.Join(errs...)
}

// ValidateSummaries checks that a home view is fit to serve. Each summary
// needs an id of its own, a role the home view lists, and must pass the
// rules of a hop with the same fields. Its at-risk cause need not be
// another summary, since the cause is usually a job the view does not list.
func ValidateSummaries(s Summaries) error {
	var errs []error
	if s.Journeys == nil {
		errs = append(errs, errors.New("journeys must be a list, not null"))
	}
	ids := make(map[string]bool, len(s.Journeys))
	for _, sm := range s.Journeys {
		if sm.ID == "" {
			errs = append(errs, errors.New("a summary without an id"))
			continue
		}
		if ids[sm.ID] {
			errs = append(errs, fmt.Errorf("summary %s appears twice", sm.ID))
		}
		ids[sm.ID] = true
		if !slices.Contains(summaryRoles, sm.Role) {
			errs = append(errs, fmt.Errorf("summary %s: role %q is not listed on the home view", sm.ID, sm.Role))
		}
		errs = append(errs, validateHop(Hop{ID: sm.ID, Role: sm.Role, Kind: sm.Kind, KindLabel: sm.KindLabel,
			Name: sm.Name, Team: sm.Team, State: sm.State, Figure: sm.Figure, AtRisk: sm.AtRisk})...)
	}
	return errors.Join(errs...)
}

// ValidateHistory checks that a history page is fit to serve: its hop needs
// an id and must pass the rules of any hop in a journey.
func ValidateHistory(h History) error {
	var errs []error
	if h.Hop.ID == "" {
		errs = append(errs, errors.New("a history without a hop id"))
	}
	if h.Runs == nil {
		errs = append(errs, errors.New("runs must be a list, not null"))
	}
	for i, r := range h.Runs {
		if r.ID == "" {
			errs = append(errs, fmt.Errorf("run %d has no id", i))
		}
		if !r.State.valid() {
			errs = append(errs, fmt.Errorf("run %s: state %q is not one of ok, late, failed, unknown", r.ID, r.State))
		}
	}
	errs = append(errs, validateHop(h.Hop)...)
	return errors.Join(errs...)
}

// validateHop holds the rules a hop must pass wherever it is served: in a
// journey, as a summary on the home view, and on its history page.
func validateHop(h Hop) []error {
	var errs []error
	if h.AtRisk != nil && h.AtRisk.Cause != "" && h.AtRisk.Cause == h.ID {
		errs = append(errs, fmt.Errorf("hop %s: at-risk cause is the hop itself", h.ID))
	}
	if !slices.Contains(kindsByRole[h.Role], h.Kind) {
		errs = append(errs, fmt.Errorf("hop %s: kind %q does not fit role %q", h.ID, h.Kind, h.Role))
	}
	if h.Team == "" {
		errs = append(errs, fmt.Errorf("hop %s has no team", h.ID))
	}
	if h.Role == RoleCollapsed {
		// A collapsed box names only the owning team: no state and no count
		// of the hops it hides, so nothing hidden can reach the browser.
		if h.Name != h.Team {
			errs = append(errs, fmt.Errorf("hop %s: a collapsed box names only its team", h.ID))
		}
		if h.Box == nil || !slices.Contains(sides, h.Box.Side) {
			errs = append(errs, fmt.Errorf("hop %s: a collapsed box is upstream or downstream", h.ID))
		}
		if h.State != "" || h.Figure != nil || h.Evidence != nil || h.AtRisk != nil || h.Beyond != nil || h.Detail != nil {
			errs = append(errs, fmt.Errorf("hop %s: a collapsed box carries only its team and side", h.ID))
		}
		return errs
	}
	if h.Box != nil {
		errs = append(errs, fmt.Errorf("hop %s: only a collapsed box has a side", h.ID))
	}
	if !h.State.valid() {
		errs = append(errs, fmt.Errorf("hop %s: state %q is not one of ok, late, failed, unknown", h.ID, h.State))
	}
	if h.Name == "" {
		errs = append(errs, fmt.Errorf("hop %s has no name", h.ID))
	}
	if h.Detail != nil {
		for i, r := range h.Detail.Runs {
			if !r.State.valid() {
				errs = append(errs, fmt.Errorf("hop %s: run %d: state %q is not one of ok, late, failed, unknown", h.ID, i, r.State))
			}
		}
	}
	return errs
}
