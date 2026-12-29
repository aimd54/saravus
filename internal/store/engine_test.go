// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store_test

import (
	"testing"

	"github.com/aimd54/saravus/internal/store"
)

func TestEngineID(t *testing.T) {
	const hex = "e3e2fec7cd98b33e3d5e1cf2e9445709"
	for _, tc := range []struct{ integration, id, kept string }{
		{"FLINK", hex, hex},
		{"SPARK", "app-20261016021402-0007", "SPARK/app-20261016021402-0007"},
		{"AIRFLOW", "manual/by hand", "AIRFLOW/manual/by hand"},
		// A DAG run may be given any ID, one that reads as Flink's included.
		{"AIRFLOW", hex, "AIRFLOW/" + hex},
		{"TRINO", "", ""},
	} {
		kept := store.EngineID(tc.integration, tc.id)
		if kept != tc.kept {
			t.Errorf("%s %q is kept as %q, want %q", tc.integration, tc.id, kept, tc.kept)
		}
		for _, by := range []string{"FLINK", "SPARK", "AIRFLOW", "TRINO", ""} {
			want := ""
			if by == tc.integration {
				want = tc.id
			}
			if got := store.EngineRun(kept, by); got != want {
				t.Errorf("%q read for %q is %q, want %q", kept, by, got, want)
			}
		}
		if got, want := store.IsFlinkJob(kept), tc.integration == "FLINK"; got != want {
			t.Errorf("%q is a Flink job's: %v, want %v", kept, got, want)
		}
	}
}
