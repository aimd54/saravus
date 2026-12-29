// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/journey"
)

// A stream is told of while it shows its journey, and one asked for a hop
// that is hidden or does not exist never is.
func TestOnlyAStreamThatShowsItsJourneyIsToldOf(t *testing.T) {
	var began, ended atomic.Int32
	count := func() func() { began.Add(1); return func() { ended.Add(1) } }
	open := func(f *fake) string {
		srv := httptest.NewServer(New(f, ui, slog.New(slog.DiscardHandler), Options{Stream: count}))
		t.Cleanup(srv.Close)
		return srv.URL + "/api/v1/journeys/dash/live"
	}
	hidden := liveFake(oneHop())
	hidden.err = journey.ErrNotFound
	res, _ := get(t, open(hidden))
	if res.StatusCode != http.StatusNotFound || began.Load() != 0 {
		t.Fatalf("a hidden hop: %d, %d streams told of; want 404 and none", res.StatusCode, began.Load())
	}
	shown := openLive(t, open(liveFake(oneHop())))
	journeyBlock := lines(shown.Body)
	block(t, journeyBlock, "the retry hint")
	if began.Load() != 1 || ended.Load() != 0 {
		t.Errorf("an open stream: %d began and %d ended, want 1 and 0", began.Load(), ended.Load())
	}
	_ = shown.Body.Close()
	for deadline := time.Now().Add(5 * time.Second); ended.Load() != 1; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d streams ended, want 1", ended.Load())
		}
	}
}
