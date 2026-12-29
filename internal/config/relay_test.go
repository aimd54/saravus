// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/config"
)

const relayYAML = "relay:\n  target: https://intake.internal\n  tokenFile: /token\n  jobNamespace: trino\n  datasetNamespace: trino://trino.internal:8080\n"

func TestRelayDefaults(t *testing.T) {
	c, err := config.Parse([]byte(relayYAML))
	if err != nil {
		t.Fatal(err)
	}
	if r := c.Relay; r.MaxEventBytes != 32<<20 || r.Queue != 10_000 || r.Drain != 20*time.Second || r.SkipAirflow {
		t.Errorf("%+v", r)
	}
	c, err = config.Parse([]byte(relayYAML + "  dashboards: {jobNamespace: bi, principals: [superset]}\n"))
	if err != nil || c.Relay.Dashboards.MaxOthers != 1000 {
		t.Errorf("%+v, %v", c.Relay.Dashboards, err)
	}
	if c, err := config.Parse(nil); err != nil || c.Relay != nil {
		t.Errorf("without the section: %+v, %v", c.Relay, err)
	}
}

func TestRelayRefuses(t *testing.T) {
	for name, tc := range map[string]struct{ old, now, want string }{
		"no target":                    {"https://intake.internal", "''", `relay.target "" is not a URL`},
		"a target over http":           {"https://intake", "http://intake", `relay.target "http://intake.internal" must use https`},
		"a target with a secret":       {"https://intake", "https://me:secret@intake", "relay.target: give the scheme, host, port and path alone"},
		"no token":                     {"/token", "''", "relay.tokenFile is required"},
		"no job namespace":             {"jobNamespace: trino", "jobNamespace: ' '", "relay.jobNamespace is required"},
		"a spaced namespace":           {"jobNamespace: trino", "jobNamespace: 'trino '", `relay.jobNamespace "trino " has spaces around it`},
		"no dataset namespace":         {"trino://trino.internal:8080", "''", "relay.datasetNamespace is required"},
		"a team for nobody":            {"relay:", "relay:\n  users: {'': team-a}", "relay.users: a user is empty"},
		"a user's team unowned":        {"relay:", "relay:\n  users: {etl: Unowned}", `relay.users: "Unowned" is not a team "etl" can have`},
		"a user without a team":        {"relay:", "relay:\n  users: {etl: }", `relay.users: "" is not a team "etl" can have`},
		"a user listed twice":          {"relay:", "relay:\n  users: {etl: team-a, etl: team-b}", "already defined"},
		"too large an event":           {"relay:", "relay:\n  maxEventBytes: 268435457", "relay.maxEventBytes 268435457"},
		"a negative queue":             {"relay:", "relay:\n  queue: -1", "relay.queue -1"},
		"a negative drain":             {"relay:", "relay:\n  drain: -1s", "relay.drain -1s"},
		"dashboards beside the writes": {"relay:", "relay:\n  dashboards: {jobNamespace: trino, principals: [superset]}", `relay.dashboards.jobNamespace "trino" is that of the writes`},
		"dashboards nowhere":           {"relay:", "relay:\n  dashboards: {principals: [superset]}", `relay.dashboards.jobNamespace "" is empty`},
		"dashboards by nobody":         {"relay:", "relay:\n  dashboards: {jobNamespace: bi}", "relay.dashboards.principals: name who"},
		"a dashboard listed twice":     {"relay:", "relay:\n  dashboards: {jobNamespace: bi, principals: [s], list: [{id: 1}, {id: 1}]}", "relay.dashboards.list[1]: dashboard 1 is listed twice"},
		"a dashboard without an ID":    {"relay:", "relay:\n  dashboards: {jobNamespace: bi, principals: [s], list: [{team: team-a}]}", "relay.dashboards.list[0]: id 0"},
		"an unowned dashboard":         {"relay:", "relay:\n  dashboards: {jobNamespace: bi, principals: [s], list: [{id: 1, team: unowned}]}", `"unowned" is not a team`},
		"a name of two lines":          {"relay:", "relay:\n  dashboards: {jobNamespace: bi, principals: [s], list: [{id: 1, name: \"a\\nb\"}]}", "the name is over 200 bytes, or has control characters"},
		"too many others":              {"relay:", "relay:\n  dashboards: {jobNamespace: bi, principals: [s], maxOthers: 100001}", "relay.dashboards.maxOthers 100001"},
		"an unknown key":               {"relay:", "relay:\n  tokens: x", "field tokens not found"},
	} {
		in := strings.Replace(relayYAML, tc.old, tc.now, 1)
		if _, err := config.Parse([]byte(in)); in == relayYAML || err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}
