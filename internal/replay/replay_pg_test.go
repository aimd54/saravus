// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build postgres

package replay_test

import (
	"testing"

	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/postgres"
	"github.com/aimd54/saravus/internal/store/postgres/pgtest"
)

func TestReplayingTwiceChangesNothingInPostgres(t *testing.T) { replayTwice(t, openPostgres(t)) }

func TestReplayingAListedSendersEventsKeepsTheJobsTeamInPostgres(t *testing.T) {
	replaysAListedSender(t, openPostgres(t))
}

func openPostgres(t *testing.T) store.Store {
	t.Helper()
	st, err := postgres.Open(ctx, pgtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return st
}
