// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/sender"
)

// keysWithin is how long intake is not ready for want of an issuer's keys.
const keysWithin = 30 * time.Second

// holdKeys fetches the keys of v's issuers until it has them all or ctx ends.
// It calls ready once it has them, or once limit has passed without: one
// issuer that is away does not keep out the senders of the others.
func holdKeys(ctx context.Context, v *sender.Verifier, limit time.Duration, ready func(), log *slog.Logger) {
	late := time.AfterFunc(limit, func() {
		if missing := v.Missing(); len(missing) > 0 {
			log.Warn("ready without the keys of every issuer; still trying to fetch them", "issuers", missing)
		}
		ready()
	})
	defer late.Stop()
	var mu sync.Mutex
	said := map[string]bool{}
	v.Hold(ctx, func(issuer string, err error) {
		mu.Lock()
		defer mu.Unlock()
		if !said[issuer] {
			said[issuer] = true
			log.Warn("issuer keys unavailable; trying again", "err", err)
		}
	})
	if ctx.Err() == nil {
		ready()
	}
}
