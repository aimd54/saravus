// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package owner names the team behind a job or a dataset. A workload's
// jobs belong to the team of its namespace, whatever the event says; a
// person's job belongs to the team its session names, if the person is in
// that team; a dataset belongs to the team its namespace names.
package owner

import (
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/sender"
)

// Unowned is nobody's team: a dataset no pattern names, or a job whose
// sender acts for many teams and named none.
const Unowned = config.Unowned

var (
	// ErrNoTeam reports a sender or job no pattern names.
	ErrNoTeam = errors.New("no ownership pattern names a team")
	// ErrNotMember reports a person sending for a team they are not in.
	ErrNotMember = errors.New("the person is not in the job's team")
)

type rule struct {
	re   *regexp.Regexp
	team string
}

type rules []rule

func (rs rules) team(v string) (string, bool) {
	for _, r := range rs {
		m := r.re.FindStringSubmatchIndex(v)
		if m == nil {
			continue
		}
		if t := string(r.re.ExpandString(nil, r.team, v, m)); t != "" {
			return t, true
		}
		return "", false
	}
	return "", false
}

// Rules are the compiled patterns.
type Rules struct {
	workloads, people, personJobs, datasets rules
}

// Compile compiles the configured patterns. A workload's namespace, a
// person's group and a person's job namespace must match a pattern whole;
// a dataset pattern matches anywhere in namespace/name.
func Compile(c config.Ownership) (Rules, error) {
	var r Rules
	var errs []error
	for _, set := range []struct {
		name  string
		in    []config.Pattern
		out   *rules
		whole bool
	}{
		{"workloads", c.Workloads, &r.workloads, true}, {"people", c.People, &r.people, true},
		{"personJobs", c.PersonJobs, &r.personJobs, true}, {"datasets", c.Datasets, &r.datasets, false},
	} {
		for i, p := range set.in {
			expr := p.Match
			if set.whole {
				expr = `^(?:` + expr + `)$`
			}
			re, err := regexp.Compile(expr)
			if err != nil {
				errs = append(errs, fmt.Errorf("ownership.%s[%d]: %w", set.name, i, err))
				continue
			}
			*set.out = append(*set.out, rule{re: re, team: p.Team})
		}
	}
	return r, errors.Join(errs...)
}

// SenderTeam is a workload's team. A person's team depends on the job.
func (r Rules) SenderTeam(s sender.Sender) (string, error) {
	if s.Kind != sender.Workload {
		return "", fmt.Errorf("%w: a person's event must name a job", ErrNoTeam)
	}
	t, ok := r.workloads.team(s.Namespace)
	if !ok || t == Unowned {
		return "", fmt.Errorf("%w: namespace %q", ErrNoTeam, s.Namespace)
	}
	return t, nil
}

// JobTeam is the team a job sent by s belongs to.
func (r Rules) JobTeam(s sender.Sender, job lineage.Ref) (string, error) {
	if s.Kind == sender.Workload {
		return r.SenderTeam(s)
	}
	t, ok := r.personJobs.team(job.Namespace)
	if !ok || t == Unowned {
		return "", fmt.Errorf("%w: job namespace %q", ErrNoTeam, job.Namespace)
	}
	if !slices.Contains(r.PersonTeams(s.Groups), t) {
		return "", fmt.Errorf("%w: %s", ErrNotMember, t)
	}
	return t, nil
}

// PersonTeams lists the teams a person's groups name, each once, in order.
func (r Rules) PersonTeams(groups []string) []string {
	var teams []string
	for _, g := range groups {
		if t, ok := r.people.team(g); ok {
			teams = append(teams, t)
		}
	}
	slices.Sort(teams)
	return slices.Compact(teams)
}

// GroupsTeam is the one team a person's groups name, or Unowned when they
// name none or several.
func (r Rules) GroupsTeam(groups []string) string {
	teams := slices.DeleteFunc(r.PersonTeams(groups), func(t string) bool { return t == Unowned })
	if len(teams) != 1 || !config.StatableTeam(teams[0]) {
		return Unowned
	}
	return teams[0]
}

// DatasetTeam is the team a dataset's namespace names, or Unowned.
func (r Rules) DatasetTeam(d lineage.Ref) string {
	if t, ok := r.datasets.team(d.String()); ok {
		return t
	}
	return Unowned
}
