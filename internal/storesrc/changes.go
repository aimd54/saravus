// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package storesrc

import (
	"context"
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/store"
)

// every is how often the store's list of changes is read.
const every = time.Second

// watch reads the store's list of changes while anyone is subscribed, once
// for all of them.
type watch struct {
	st store.Store

	mu   sync.Mutex
	subs map[chan struct{}]struct{}
	stop context.CancelFunc
}

// subscribe returns a channel told when hops may have changed, and a
// function that ends it, to be called once. Signals coalesce: one pending
// at most.
func (w *watch) subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.subs) == 0 {
		w.subs = map[chan struct{}]struct{}{}
		ctx, cancel := context.WithCancel(context.Background())
		w.stop = cancel
		go w.read(ctx)
	}
	w.subs[ch] = struct{}{}
	return ch, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.subs, ch)
		if len(w.subs) == 0 {
			w.stop()
		}
	}
}

// read tells of an error too: a view then finds out what it can show. The
// first read is from the zero cursor, so it tells of anything recorded
// since the subscription.
func (w *watch) read(ctx context.Context) {
	t := time.NewTicker(every)
	defer t.Stop()
	var at store.Cursor
	for {
		hops, next, whole, err := w.st.Changed(ctx, at)
		if err == nil {
			at = next
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil || whole || len(hops) > 0 {
			w.tell()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (w *watch) tell() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for ch := range w.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
