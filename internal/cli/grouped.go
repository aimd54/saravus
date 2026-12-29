// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"context"

	"github.com/aimd54/saravus/internal/recorder"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/postgres"
)

// grouped is a store whose Record saves the events that come together in
// groups.
type grouped struct {
	*postgres.Store
	r *recorder.Recorder
}

func (g grouped) Record(ctx context.Context, r store.Record) (bool, error) {
	return g.r.Record(ctx, r)
}
