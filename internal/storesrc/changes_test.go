// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package storesrc_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
)

// counted counts the reads of the list of changes, and fails them while
// lost is set.
type counted struct {
	store.Store
	reads atomic.Int64
	lost  atomic.Bool
}

func (c *counted) Changed(ctx context.Context, since store.Cursor) ([]store.HopRef, store.Cursor, bool, error) {
	c.reads.Add(1)
	if c.lost.Load() {
		return nil, "", false, store.ErrUnavailable
	}
	return c.Store.Changed(ctx, since)
}

func signalled(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("not told of %s", what)
	}
}

func notSignalled(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
		t.Fatalf("told of %s", what)
	case <-time.After(2500 * time.Millisecond):
	}
}

func TestSubscribersShareOneReaderOfChanges(t *testing.T) {
	st := &counted{Store: memory.New()}
	s := storesrc.New(st, health.Defaults(), time.Hour, time.Now)
	_, a, stopA := s.Subscribe()
	signalled(t, "the first read", a)
	_, b, stopB := s.Subscribe()
	notSignalled(t, "nothing", a)
	rs := storetest.Sales()
	if _, err := st.Record(ctx, rs[0]); err != nil {
		t.Fatal(err)
	}
	signalled(t, "an event", a)
	signalled(t, "an event", b)
	notSignalled(t, "an event already told", a)
	// Seven seconds or so of two subscribers.
	if n := st.reads.Load(); n < 5 || n > 9 {
		t.Errorf("%d reads, want about one a second", n)
	}
	st.lost.Store(true)
	signalled(t, "a store that is lost", a)
	st.lost.Store(false)
	stopA()
	stopA()
	if _, err := st.Record(ctx, rs[2]); err != nil {
		t.Fatal(err)
	}
	signalled(t, "an event after another left", b)
	stopB()
	time.Sleep(100 * time.Millisecond) // a read may be under way
	n := st.reads.Load()
	time.Sleep(2500 * time.Millisecond)
	if got := st.reads.Load(); got != n {
		t.Errorf("%d reads with nobody subscribed", got-n)
	}
	_, c, stopC := s.Subscribe()
	defer stopC()
	signalled(t, "the first read of a later subscriber", c)
}
