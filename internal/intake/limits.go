// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package intake

import (
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// limits holds one token bucket per sender, in this process, on the wall
// clock. With two intake replicas a sender may send at up to twice the
// rate in all.
type limits struct {
	mu    sync.Mutex
	m     map[string]*bucket
	swept time.Time
}

type bucket struct {
	l    *rate.Limiter
	seen time.Time
}

func newLimits() *limits { return &limits{m: map[string]*bucket{}} }

// allow takes one event from key's bucket, or says how long to wait. The
// bucket is made with the rate its first event gives.
func (l *limits) allow(key string, per rate.Limit, burst int) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if now.Sub(l.swept) > time.Minute {
		for k, b := range l.m {
			if now.Sub(b.seen) > 10*time.Minute {
				delete(l.m, k)
			}
		}
		l.swept = now
	}
	b, ok := l.m[key]
	if !ok {
		b = &bucket{l: rate.NewLimiter(per, burst)}
		l.m[key] = b
	}
	b.seen = now
	r := b.l.ReserveN(now, 1)
	if !r.OK() {
		return time.Minute, false
	}
	if d := r.DelayFrom(now); d > 0 {
		r.CancelAt(now)
		return d, false
	}
	return 0, true
}
