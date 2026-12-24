// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"cmp"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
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
}

const (
	maxRelayEventBytes = 256 << 20
	maxRelayQueue      = 1_000_000
)

func (r *Relay) defaults() {
	r.MaxEventBytes = cmp.Or(r.MaxEventBytes, 32<<20)
	r.Queue = cmp.Or(r.Queue, 10_000)
	r.Drain = cmp.Or(r.Drain, 20*time.Second)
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
	return errs
}
