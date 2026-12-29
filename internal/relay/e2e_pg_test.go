// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build postgres

package relay_test

import (
	"context"
	"testing"

	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/postgres"
	"github.com/aimd54/saravus/internal/store/postgres/pgtest"
)

func openPostgres(t *testing.T) store.Store {
	t.Helper()
	st, err := postgres.Open(context.Background(), pgtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestATableIsNoLongerAtRiskOnceAFailedInsertSucceedsInPostgres(t *testing.T) {
	failedThenSucceeded(t, openPostgres(t))
}

func TestADashboardEndsAJourneyInPostgres(t *testing.T) { dashboardEndsAJourney(t, openPostgres(t)) }

func TestAWriteLeadsToItsQueryInPostgres(t *testing.T) { writeLeadsToItsQuery(t, openPostgres(t)) }
