// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build postgres

package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/storetest"
)

// written says which transaction last wrote or locked each job and dataset.
func written(t *testing.T, s *Store) (out map[string]string) {
	t.Helper()
	out = map[string]string{}
	rows, err := s.pool.Query(context.Background(),
		"SELECT 'job ' || name, xmin::text || ' ' || ctid::text FROM jobs UNION ALL SELECT 'dataset ' || name, xmin::text || ' ' || ctid::text FROM datasets")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, by string
		if err := rows.Scan(&name, &by); err != nil {
			t.Fatal(err)
		}
		out[name] = by
	}
	if rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	return out
}

func started(n int) *store.RunUpdate {
	return &store.RunUpdate{ID: storetest.RunID(n), Type: lineage.Start}
}

// The job and the datasets of an event are written when it changes them, and
// otherwise recorded without waiting for whoever holds their rows.
func TestOnlyWhatAnEventChangesIsWritten(t *testing.T) {
	s := roomy(t, "")
	at := storetest.At(1, 9, 0, 10)
	last := reading("0", "one", at.Add(45*time.Second), started(1))
	mustRecord(t, s, reading("1", "one", at, started(1), refs("a", "b")...), last)
	before := written(t, s)
	if len(before) != 3 {
		t.Fatalf("recorded %v, want a job and two datasets", before)
	}
	release := hold(t, s, "SELECT FROM jobs, datasets FOR NO KEY UPDATE")
	mustRecord(t, s, reading("2", "one", at.Add(40*time.Second), started(2), refs("b", "a")...))
	untyped := reading("2b", "one", at.Add(48*time.Second), started(2), refs("a")...)
	untyped.Job.Kind = ""
	mustRecord(t, s, untyped)
	release()
	for name, by := range written(t, s) {
		if by != before[name] {
			t.Errorf("%s was written by events that change neither its minute nor its kind", name)
		}
	}
	mustRecord(t, s, reading("3", "one", at.Add(50*time.Second), started(3), refs("b")...))
	after := written(t, s)
	if after["dataset b"] == before["dataset b"] || after["job one"] == before["job one"] || after["dataset a"] != before["dataset a"] {
		t.Errorf("an event of the next minute that names b: before %v, after %v", before, after)
	}
	mustRecord(t, s, reading("4", "one", at.Add(-time.Second), started(4), refs("a")...))
	g, err := s.Graph(context.Background())
	if err != nil || len(g.Jobs) != 1 || len(g.Datasets) != 2 {
		t.Fatalf("%+v, %v", g, err)
	}
	if !g.Jobs[0].FirstSeen.Equal(at.Add(-time.Second)) || !g.Datasets[0].FirstSeen.Equal(at.Add(-time.Second)) || g.Datasets[0].Name != "a" {
		t.Errorf("first seen %v and %v, want %v", g.Jobs[0].FirstSeen, g.Datasets[0].FirstSeen, at.Add(-time.Second))
	}
}

// A dataset the event found and did not lock is deleted before its edge is
// written. The event is recorded again from its start, and makes the dataset.
func TestADatasetPrunedUnderAnEventIsMadeAgain(t *testing.T) {
	s := roomy(t, "")
	at := storetest.At(1, 9, 0, 0)
	later := at.Add(time.Minute)
	mustRecord(t, s, reading("1", "one", at, nil), reading("2", "two", later, nil, refs("a")...))
	exec(t, s.pool, "DELETE FROM edges")
	release := hold(t, s, "SELECT FROM jobs WHERE name = 'one' FOR UPDATE")
	done := make(chan error, 1)
	go func() { done <- recording(s, reading("3", "one", later, nil, refs("a")...))() }()
	waiting(t, s, 1)
	exec(t, s.pool, "DELETE FROM datasets")
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	g, err := s.Graph(context.Background())
	if err != nil || len(g.Datasets) != 1 || len(g.Edges) != 1 {
		t.Fatalf("%+v, %v; want the dataset and its edge", g, err)
	}
}
