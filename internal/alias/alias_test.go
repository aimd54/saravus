// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package alias_test

import (
	"os"
	"slices"
	"testing"

	"github.com/aimd54/saravus/internal/alias"
	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/fixtures/recorded"
	"github.com/aimd54/saravus/internal/lineage"
)

func compile(t *testing.T, aliases ...config.Alias) alias.Rules {
	t.Helper()
	r, err := alias.Compile(aliases)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestResolve(t *testing.T) {
	r := compile(t,
		config.Alias{Match: `s3://warehouse/lake/([^/]+)/([^/]+)`, Namespace: "iceberg://lakehouse", Name: "lake.$1.$2"},
		config.Alias{Match: `/lake\.(.+)`, Namespace: "iceberg://lakehouse", Name: "lake.$1"},
		config.Alias{Match: `s3://warehouse/.*`, Namespace: "late", Name: "late"},
		config.Alias{Match: `iceberg://lakehouse/.*`, Namespace: "twice", Name: "twice"},
	)
	one := lineage.Ref{Namespace: "iceberg://lakehouse", Name: "lake.ingest.orders"}
	for _, tc := range []struct{ in, want lineage.Ref }{
		{lineage.Ref{Namespace: "s3://warehouse", Name: "lake/ingest/orders"}, one},
		{lineage.Ref{Namespace: "", Name: "lake.ingest.orders"}, one},
		{lineage.Ref{Namespace: "s3://warehouse", Name: "elsewhere"}, lineage.Ref{Namespace: "late", Name: "late"}},
		// A rule matches whole: neither a prefix nor a suffix is enough.
		{lineage.Ref{Namespace: "trino://t", Name: "lake.ingest.orders"}, lineage.Ref{Namespace: "trino://t", Name: "lake.ingest.orders"}},
		{lineage.Ref{Namespace: "kafka://k:9092", Name: "orders"}, lineage.Ref{Namespace: "kafka://k:9092", Name: "orders"}},
	} {
		if got := r.Resolve(tc.in); got != tc.want {
			t.Errorf("%q: %q, want %q", tc.in, got, tc.want)
		}
	}
	if d := (lineage.Ref{Namespace: "a", Name: "b"}); (alias.Rules{}).Resolve(d) != d {
		t.Error("no rules renamed a dataset")
	}
}

// Every name the engines were recorded using for an Iceberg table
// resolves to one per table.
func TestTheRecordedNamesMerge(t *testing.T) {
	c, err := config.Load("../fixtures/recorded/testdata/saravus.yaml")
	if err != nil {
		t.Fatal(err)
	}
	r := compile(t, c.Datasets.Aliases...)
	evs, err := recorded.Events(os.DirFS("../fixtures/recorded"))
	if err != nil {
		t.Fatal(err)
	}
	from := map[string][]string{}
	for _, e := range evs {
		for _, d := range append(slices.Clone(e.Run.Inputs), e.Run.Outputs...) {
			ref := lineage.Ref{Namespace: d.Namespace, Name: d.Name}
			to := r.Resolve(ref).String()
			if !slices.Contains(from[to], ref.String()) {
				from[to] = append(from[to], ref.String())
			}
		}
	}
	want := map[string][]string{
		"kafka://kafka:9092/orders":                    {"kafka://kafka:9092/orders"},
		"iceberg://lakehouse/lake.ingest.orders":       {"/lake.ingest.orders", "s3://warehouse/lake/ingest/orders"},
		"iceberg://lakehouse/lake.gold.revenue":        {"s3://warehouse/lake/gold/revenue", "trino://trino:8080/lake.gold.revenue"},
		"iceberg://lakehouse/lake.gold.revenue_by_day": {"trino://trino:8080/lake.gold.revenue_by_day"},
	}
	if len(from) != len(want) {
		t.Errorf("%d datasets, want %d: %v", len(from), len(want), from)
	}
	for to, names := range want {
		if !slices.Equal(from[to], names) {
			t.Errorf("%s comes from %q, want %q", to, from[to], names)
		}
	}
}
