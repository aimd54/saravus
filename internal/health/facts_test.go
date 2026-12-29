// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package health_test

import (
	"slices"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

func TestFactsKeepTheLastRuns(t *testing.T) {
	var runs []store.JobRun
	for i := range 20 {
		runs = append(runs, ran(at(11, 1+i, 2, 0), time.Duration(i)*time.Second))
	}
	running(&runs[19])
	failed(&runs[18])
	f := health.Defaults().NewJob("job", store.Batch, newestFirst(runs...)).Facts
	want := []health.RecentRun{{Outcome: store.Running}, {Outcome: store.Failed, Seconds: 18}}
	for i := 17; i > 5; i-- {
		want = append(want, health.RecentRun{Outcome: store.Completed, Seconds: i})
	}
	if f.Runs != 20 || !slices.Equal(f.Recent, want) {
		t.Errorf("%d runs, the last of them %v, want %v", f.Runs, f.Recent, want)
	}
	if f.Newest.ID != runs[19].ID || f.Ended.ID != runs[18].ID {
		t.Errorf("the newest is %s and the newest that ended %s", f.Newest.ID, f.Ended.ID)
	}
}

func TestFactsKeepAnExcerptOfAnError(t *testing.T) {
	above := lineage.Ref{Namespace: "airflow", Name: "dag"}
	for reason, want := range map[string]string{"": "", " \n": " ", "command\njava.io.IOException: gone\nmore": "java.io.IOException: gone"} {
		run := ran(at(11, 1, 2, 0), minute, failed, func(r *store.JobRun) { r.Reason, r.ReasonJob = reason, above })
		f := health.Defaults().NewJob("job", store.Batch, []store.JobRun{run}).Facts
		if f.Newest.Reason != want || f.Ended.Reason != want || f.Newest.ReasonJob != above {
			t.Errorf("%q gives %+v, want %q", reason, f.Newest, want)
		}
	}
}
