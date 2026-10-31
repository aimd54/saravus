// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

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
		if h.AtRisk != nil && h.AtRisk.Cause != "" && (h.AtRisk.Cause == h.ID || !ids[h.AtRisk.Cause]) {
			errs = append(errs, fmt.Errorf("hop %s: at-risk cause %q is not another hop of the journey", h.ID, h.AtRisk.Cause))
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

func validateHop(h Hop) []error {
	var errs []error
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
		if h.State != "" || h.Figure != nil || h.Evidence != nil || h.AtRisk != nil || h.Beyond != nil || h.Detail != nil {
			errs = append(errs, fmt.Errorf("hop %s: a collapsed box carries only its team", h.ID))
		}
		return errs
	}
	if !h.State.valid() {
		errs = append(errs, fmt.Errorf("hop %s: state %q is not one of ok, late, failed, unknown", h.ID, h.State))
	}
	if h.Name == "" {
		errs = append(errs, fmt.Errorf("hop %s has no name", h.ID))
	}
	return errs
}
