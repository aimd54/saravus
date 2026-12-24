// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package storesrc_test

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

// The list is read once a second for everyone, and each subscriber is told
// once the change can be drawn.
func TestSubscribersShareOneReaderOfChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &lab{Store: memory.New()}
		// A slow read leaves time between a change read and one drawn.
		st.hops = func([]storeHop) error { time.Sleep(300 * time.Millisecond); return nil }
		// A hop to load, so that the load ends after both subscribed.
		old := storetest.Sales()[0]
		old.Key, old.Datasets, old.Edges, old.Run = "old", nil, nil, nil
		old.Job = &store.JobClaim{Ref: storeRef{Namespace: "airflow", Name: "old"}, Kind: store.Batch, Integration: "AIRFLOW"}
		if _, err := st.Record(ctx, old); err != nil {
			t.Fatal(err)
		}
		s := keep(t, st, time.Hour)
		_, a, stopA := s.Subscribe()
		_, b, stopB := s.Subscribe()
		defer stopB()
		told := func(what string, ch <-chan struct{}, want bool) {
			t.Helper()
			select {
			case <-ch:
				if !want {
					t.Fatalf("told of %s", what)
				}
			case <-time.After(5 * time.Second):
				if want {
					t.Fatalf("not told of %s", what)
				}
			}
		}
		told("the first load", a, true)
		told("the first load", b, true)
		told("nothing", a, false)
		before := st.reads.Load()
		time.Sleep(10 * time.Second)
		if n := st.reads.Load() - before; n < 9 || n > 11 {
			t.Errorf("%d reads in 10 s, want one a second", n)
		}
		rs := storetest.Sales()
		for i, r := range []int{0, 2} {
			if _, err := st.Record(ctx, rs[r]); err != nil {
				t.Fatal(err)
			}
			told("an event", b, true)
			id := storesrc.JobID([]storeRef{storetest.Flink, storetest.Spark}[i])
			if _, err := s.Journey(ctx, view.Everything(), id, journey.Upstream, 1); err != nil {
				t.Errorf("told of a job that is not drawn: %v", err)
			}
			told("an event", a, i == 0)
			told("an event already told", b, false)
			stopA()
			stopA()
		}
	})
}
