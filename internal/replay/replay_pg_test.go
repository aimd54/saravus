// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

//go:build postgres

package replay_test

import (
	"testing"

	"github.com/aimd54/saravus/internal/store/postgres"
	"github.com/aimd54/saravus/internal/store/postgres/pgtest"
)

func TestReplayingTwiceChangesNothingInPostgres(t *testing.T) {
	st, err := postgres.Open(ctx, pgtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	replayTwice(t, st)
}
