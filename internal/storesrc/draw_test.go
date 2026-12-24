// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package storesrc

import (
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/graph"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
)

func TestEvidenceOfAFailure(t *testing.T) {
	end := time.Date(2026, 11, 1, 2, 0, 0, 0, time.UTC)
	for reason, want := range map[string]string{"": "run r failed", " \n": "run r failed: ", "disk full\n": "run r failed: disk full"} {
		run := store.JobRun{Run: store.Run{ID: "r", End: &end, Outcome: store.Failed}, Reason: reason}
		got := runEvidence(health.Defaults().NewJob("job", store.Batch, []store.JobRun{run}).Facts.Newest)
		if len(got) != 1 || got[0].Summary != want {
			t.Errorf("an error of %q gives %+v, want %q", reason, got, want)
		}
	}
}

// A hidden job is called by its team alone, wherever a link is named.
func TestCalled(t *testing.T) {
	job := lineage.Ref{Namespace: "a", Name: "load"}
	for _, tc := range []struct {
		link graph.Link
		want string
	}{
		{graph.Link{Edge: store.Edge{Job: job}, Team: "team-a", Full: true}, "load"},
		{graph.Link{Edge: store.Edge{Job: job}, Team: "team-b"}, "a job of team-b"},
		{graph.Link{Edge: store.Edge{Job: job}, Team: owner.Unowned}, "a job no team owns"},
		{graph.Link{Edge: store.Edge{Job: job}, Team: owner.Unowned, Full: true}, "load"},
	} {
		if got := called(tc.link); got != tc.want {
			t.Errorf("%+v is called %q, want %q", tc.link, got, tc.want)
		}
	}
}
