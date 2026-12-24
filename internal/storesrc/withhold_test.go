// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package storesrc

import (
	"reflect"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/view"
)

// The facts of a hidden job keep neither run IDs nor errors, a visible
// job's keep no error of a hidden one, and the shared facts stay whole.
func TestFactsWithheld(t *testing.T) {
	mine, theirs := lineage.Ref{Namespace: "a", Name: "mine"}, lineage.Ref{Namespace: "b", Name: "theirs"}
	b := built{classes: map[string]view.Class{JobID(mine): view.Full, JobID(theirs): view.Hidden}}
	for _, tc := range []struct {
		name           string
		job, reasonJob lineage.Ref
		id, reason     string
	}{
		{"its own error", mine, mine, "run-1", "disk full"},
		{"the error of a hidden job", mine, theirs, "run-1", ""},
		{"a hidden job", theirs, theirs, "", ""},
		{"a hidden job with a visible one's error", theirs, mine, "", ""},
	} {
		run := health.RunFacts{ID: "run-1", Outcome: store.Failed, Reason: "disk full", ReasonJob: tc.reasonJob}
		shared := health.Facts{Runs: 1, Newest: run, Ended: run}
		before := shared
		got := b.withholdFacts(tc.job, &shared)
		for _, r := range []health.RunFacts{got.Newest, got.Ended} {
			if r.ID != tc.id || r.Reason != tc.reason || (r.ReasonJob == lineage.Ref{}) != (tc.reason == "") {
				t.Errorf("%s: %+v", tc.name, r)
			}
			if r.Outcome != store.Failed {
				t.Errorf("%s: the outcome is %q", tc.name, r.Outcome)
			}
		}
		if !reflect.DeepEqual(shared, before) {
			t.Errorf("%s: the shared facts became %+v", tc.name, shared)
		}
	}
}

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
