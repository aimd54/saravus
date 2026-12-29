// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/postgres"
)

// serveBeside runs listen, which serves until its context ends, beside work,
// which lasts as long. An error of work ends both and is returned.
func serveBeside(ctx context.Context, work, listen func(context.Context) error) error {
	ctx, stop := context.WithCancelCause(ctx)
	var worked sync.WaitGroup
	worked.Go(func() { stop(work(ctx)) })
	err := listen(ctx)
	stop(nil)
	worked.Wait()
	if cause := context.Cause(ctx); err == nil && !errors.Is(cause, context.Canceled) {
		err = cause
	}
	return err
}

// bringUp brings the database to this binary's schema, waiting for it to
// answer, and for the tables a migration changes. It returns nil too once ctx is done.
func bringUp(ctx context.Context, st *postgres.Store, log *slog.Logger) error {
	wait := time.Second
	for {
		err := st.Migrate(ctx)
		if err == nil || ctx.Err() != nil {
			return nil
		}
		if !errors.Is(err, store.ErrUnavailable) && !errors.Is(err, store.ErrLocked) {
			return fmt.Errorf("migrating the database: %w", err)
		}
		if wait == time.Second {
			log.Warn("the store is not up to date yet", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		wait = min(2*wait, 10*time.Second)
	}
}
