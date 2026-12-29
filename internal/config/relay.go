// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Unowned is nobody's team.
const Unowned = "unowned"

var teamName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// StatableTeam reports whether a listed sender may state team: one name of
// at most 63 letters, digits, dots, dashes and underscores, and not
// unowned.
func StatableTeam(team string) bool {
	return teamName.MatchString(team) && !strings.EqualFold(team, Unowned)
}

// Relay is what saravus relay sends of Trino's queries, and where.
type Relay struct {
	// Target is intake's base URL, and CAFile the authority of its
	// certificate; the system's when empty.
	Target string `yaml:"target"`
	CAFile string `yaml:"caFile"`
	// TokenFile holds the bearer token, read again for every event.
	TokenFile string `yaml:"tokenFile"`
	// JobNamespace holds the jobs of writes. DatasetNamespace is Trino's
	// address as its OpenLineage listener writes it.
	JobNamespace     string `yaml:"jobNamespace"`
	DatasetNamespace string `yaml:"datasetNamespace"`
	// Users gives Trino users a team, before their groups do.
	Users map[string]string `yaml:"users"`
	// SkipAirflow leaves out the writes whose client info names an Airflow
	// task.
	SkipAirflow bool `yaml:"skipAirflow"`
	// MaxEventBytes bounds one of Trino's events, and Queue how many
	// queries wait to be sent.
	MaxEventBytes int64 `yaml:"maxEventBytes"`
	Queue         int   `yaml:"queue"`
	// Drain is how long to go on sending once asked to stop.
	Drain time.Duration `yaml:"drain"`
	// Dashboards is nil when tagged reads are not recorded.
	Dashboards *Dashboards `yaml:"dashboards"`
}

// Dashboards says which reads are recorded as views of a Superset
// dashboard, and what is known of the dashboards.
type Dashboards struct {
	JobNamespace string `yaml:"jobNamespace"`
	// Principals are who Superset authenticates to Trino as. Anyone
	// else's tag is ignored.
	Principals []string    `yaml:"principals"`
	List       []Dashboard `yaml:"list"`
	// MaxOthers bounds the dashboards recorded that List does not hold.
	MaxOthers int `yaml:"maxOthers"`
}

// Dashboard gives a dashboard, by its ID in Superset, a team and a name to
// show. Either may be left out.
type Dashboard struct {
	ID   int    `yaml:"id"`
	Team string `yaml:"team"`
	Name string `yaml:"name"`
}

const (
	maxRelayEventBytes = 256 << 20
	maxRelayQueue      = 1_000_000
	maxOtherDashboards = 100_000
	maxDashboardName   = 200
)

func (r *Relay) defaults() {
	r.MaxEventBytes = cmp.Or(r.MaxEventBytes, 32<<20)
	r.Queue = cmp.Or(r.Queue, 10_000)
	r.Drain = cmp.Or(r.Drain, 20*time.Second)
	if r.Dashboards != nil {
		r.Dashboards.MaxOthers = cmp.Or(r.Dashboards.MaxOthers, 1000)
	}
}

func (r *Relay) validate() []error {
	if r == nil {
		return nil
	}
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	u, err := url.Parse(r.Target)
	switch {
	case err != nil || u.Host == "":
		add("relay.target %q is not a URL", r.Target)
	case !Secure(u):
		add("relay.target %q must use https", r.Target)
	case u.User != nil || u.RawQuery != "" || u.Fragment != "":
		add("relay.target: give the scheme, host, port and path alone")
	}
	for _, f := range []struct{ name, value string }{
		{"tokenFile", r.TokenFile}, {"jobNamespace", r.JobNamespace}, {"datasetNamespace", r.DatasetNamespace},
	} {
		if strings.TrimSpace(f.value) == "" {
			add("relay.%s is required", f.name)
		} else if strings.TrimSpace(f.value) != f.value {
			add("relay.%s %q has spaces around it", f.name, f.value)
		}
	}
	for _, user := range slices.Sorted(maps.Keys(r.Users)) {
		if user == "" {
			add("relay.users: a user is empty")
		}
		if !StatableTeam(r.Users[user]) {
			add("relay.users: %q is not a team %q can have", r.Users[user], user)
		}
	}
	if r.MaxEventBytes < 1 || r.MaxEventBytes > maxRelayEventBytes {
		add("relay.maxEventBytes %d: from 1 to %d", r.MaxEventBytes, maxRelayEventBytes)
	}
	if r.Queue < 1 || r.Queue > maxRelayQueue {
		add("relay.queue %d: from 1 to %d", r.Queue, maxRelayQueue)
	}
	if r.Drain < 0 {
		add("relay.drain %v: must be positive", r.Drain)
	}
	return append(errs, r.Dashboards.validate(r.JobNamespace)...)
}

func (d *Dashboards) validate(writes string) []error {
	if d == nil {
		return nil
	}
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	switch {
	case strings.TrimSpace(d.JobNamespace) == "" || strings.TrimSpace(d.JobNamespace) != d.JobNamespace:
		add("relay.dashboards.jobNamespace %q is empty or has spaces around it", d.JobNamespace)
	case d.JobNamespace == writes:
		add("relay.dashboards.jobNamespace %q is that of the writes", d.JobNamespace)
	}
	if len(d.Principals) == 0 || slices.Contains(d.Principals, "") {
		add("relay.dashboards.principals: name who Superset authenticates to Trino as")
	}
	seen := map[int]bool{}
	for i, one := range d.List {
		at := fmt.Sprintf("relay.dashboards.list[%d]", i)
		switch {
		case one.ID < 1 || one.ID > math.MaxInt32:
			add("%s: id %d is not a dashboard's", at, one.ID)
		case seen[one.ID]:
			add("%s: dashboard %d is listed twice", at, one.ID)
		}
		seen[one.ID] = true
		if one.Team != "" && !StatableTeam(one.Team) {
			add("%s: %q is not a team a dashboard can have", at, one.Team)
		}
		if one.Name != strings.TrimSpace(one.Name) || len(one.Name) > maxDashboardName || strings.ContainsFunc(one.Name, unicode.IsControl) {
			add("%s: the name is over %d bytes, or has control characters or spaces around it", at, maxDashboardName)
		}
	}
	if d.MaxOthers < 0 || d.MaxOthers > maxOtherDashboards {
		add("relay.dashboards.maxOthers %d: from 1 to %d", d.MaxOthers, maxOtherDashboards)
	}
	return errs
}
