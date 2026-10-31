// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package demo

import (
	"time"

	"github.com/aimd54/saravus/internal/journey"
)

func hop(id string, role journey.Role, kind journey.Kind, label, name, team string) journey.Hop {
	return journey.Hop{ID: id, Role: role, Kind: kind, KindLabel: label, Name: name, Team: team}
}

func table(id, name, team string) journey.Hop {
	return hop(id, journey.RoleDataset, journey.KindTable, "ICEBERG TABLE", name, team)
}

func topic(id, name, team string) journey.Hop {
	return hop(id, journey.RoleDataset, journey.KindTopic, "KAFKA TOPIC", name, team)
}

func stream(id, name, team string) journey.Hop {
	return hop(id, journey.RoleJob, journey.KindStream, "FLINK", name, team)
}

func batch(id, name, team, label string) journey.Hop {
	return hop(id, journey.RoleJob, journey.KindBatch, label, name, team)
}

func dashboard(id, name, team string) journey.Hop {
	return hop(id, journey.RoleDashboard, journey.KindDashboard, "DASHBOARD", name, team)
}

// other is another team's part: one box naming the team, nothing more.
func other(team string) journey.Hop {
	return hop(team, journey.RoleCollapsed, journey.KindTeam, "OTHER TEAM", team, team)
}

// with sets a hop's state, figure, detail and evidence.
func with(h journey.Hop, s journey.State, f *journey.Figure, d *journey.Detail, ev ...journey.Evidence) journey.Hop {
	h.State, h.Figure, h.Detail, h.Evidence = s, f, d, ev
	return h
}

func risk(h journey.Hop, cause string) journey.Hop {
	h.AtRisk = &journey.AtRisk{Cause: cause}
	return h
}

func fig(text string) *journey.Figure { return &journey.Figure{Text: text} }

func since(text string, now time.Time, ago time.Duration) *journey.Figure {
	t := now.Add(-ago)
	return &journey.Figure{Text: text, Since: &t}
}

func seen(source string, at time.Time, summary string) journey.Evidence {
	return journey.Evidence{Source: source, ObservedAt: at, Summary: summary}
}

func edge(from, to string, f journey.Flow) journey.Edge {
	return journey.Edge{ID: from + ">" + to, From: from, To: to, Flow: f}
}

func brief(status string, inputs, outputs []string, numbers ...journey.Number) *journey.Detail {
	return &journey.Detail{Status: status, Inputs: inputs, Outputs: outputs, Numbers: numbers}
}

func num(label, value string) journey.Number { return journey.Number{Label: label, Value: value} }

// runs14 is the last 14 runs, oldest first, ending in last.
func runs14(last journey.State) []journey.Run {
	runs := make([]journey.Run, 14)
	for i := range runs {
		runs[i] = journey.Run{State: journey.StateOK, DurationSeconds: 360 + (i*37)%90}
	}
	runs[5] = journey.Run{State: journey.StateLate, DurationSeconds: 528}
	runs[13] = journey.Run{State: last, DurationSeconds: 372}
	return runs
}
