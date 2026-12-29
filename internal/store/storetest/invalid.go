// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storetest

import (
	"errors"
	"math/rand/v2"
	"testing"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

// noise is n letters that do not compress, the same for the same seed.
func noise(seed uint64, n int) string {
	r := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // G404: names for tests
	b := make([]byte, n)
	for i := range b {
		b[i] = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_"[r.IntN(64)]
	}
	return string(b)
}

// one is a run of a job that writes one dataset.
func one(job, dataset lineage.Ref) store.Record {
	at := At(5, 9, 0, 0)
	r := rec("one", at, "team-sales", store.JobClaim{Ref: job, Kind: store.Batch}, &store.RunUpdate{ID: RunID(1), Type: lineage.Fail}, nil, nil)
	r.Datasets = []store.Dataset{{Ref: dataset, Team: "team-sales"}}
	r.Edges = []store.EdgeClaim{{Dataset: dataset, Access: store.Writes}}
	return r
}

func anEventItCannotHoldIsRefused(t *testing.T, s store.Store) {
	long := noise(1, lineage.MaxRef)
	for name, change := range map[string]func(r *store.Record){
		"NUL in a dataset's name":      func(r *store.Record) { r.Datasets[0].Name = "a\x00b"; r.Edges[0].Dataset.Name = "a\x00b" },
		"NUL in a dataset's namespace": func(r *store.Record) { r.Datasets[0].Namespace = "\x00"; r.Edges[0].Dataset.Namespace = "\x00" },
		"NUL in a job's name":          func(r *store.Record) { r.Job.Name = "a\x00" },
		"NUL in an integration":        func(r *store.Record) { r.Job.Integration = "\x00" },
		"NUL in a parent":              func(r *store.Record) { r.Run.Parent = "\x00" },
		"NUL in a parent's job":        func(r *store.Record) { r.Run.ParentJob.Name = "\x00" },
		"NUL in a parent's namespace":  func(r *store.Record) { r.Run.ParentJob.Namespace = "\x00" },
		"NUL in an engine's ID":        func(r *store.Record) { r.Run.EngineID = "\x00" },
		"NUL in an error":              func(r *store.Record) { r.Run.Error = "\x00" },
		"NUL in a sender":              func(r *store.Record) { r.Sender = "\x00" },
		"invalid UTF-8":                func(r *store.Record) { r.Job.Name = "a\xffb" },
		"a mangled name":               func(r *store.Record) { r.Job.Name = "a\uFFFDb" },
		"a long dataset":               func(r *store.Record) { r.Datasets[0].Name = long; r.Edges[0].Dataset.Name = long },
		"a long job":                   func(r *store.Record) { r.Job.Name = long },
		"a long job namespace":         func(r *store.Record) { r.Job.Namespace = long },
	} {
		r := one(Spark, Gold)
		change(&r)
		if ok, err := s.Record(ctx, r); ok || !errors.Is(err, store.ErrInvalid) {
			t.Errorf("%s: %v, %v", name, ok, err)
		}
	}
	g, err := s.Graph(ctx)
	if err != nil || len(g.Jobs)+len(g.Datasets)+len(g.Edges) != 0 {
		t.Errorf("recorded %+v, %v", g, err)
	}
	if evs, err := s.Events(ctx, 10); err != nil || len(evs) != 0 {
		t.Errorf("events %v, %v", evs, err)
	}
}

func theLongestNamesAreHeld(t *testing.T, s store.Store) {
	half := lineage.MaxRef / 2
	job := lineage.Ref{Namespace: noise(2, half), Name: noise(3, lineage.MaxRef-half)}
	dataset := lineage.Ref{Namespace: noise(4, half), Name: noise(5, lineage.MaxRef-half)}
	if ok, err := s.Record(ctx, one(job, dataset)); !ok || err != nil {
		t.Fatalf("%v, %v", ok, err)
	}
	g, err := s.Graph(ctx)
	if err != nil || len(g.Edges) != 1 || g.Edges[0].Job != job || g.Edges[0].Dataset != dataset {
		t.Fatalf("recorded %d edges, %v", len(g.Edges), err)
	}
}
