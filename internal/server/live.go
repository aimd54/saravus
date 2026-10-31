// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/aimd54/saravus/internal/journey"
)

// live streams the journey as Server-Sent Events: once on connect, then
// once per refresh, until the client leaves. It subscribes before the
// first build, so no refresh falls between the two.
func (s *server) live(w http.ResponseWriter, r *http.Request) {
	q, err := parse(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ticks, stop := s.src.Subscribe()
	defer stop()
	j, status, msg := s.build(q)
	if status != http.StatusOK {
		writeError(w, status, msg)
		return
	}
	rc := http.NewResponseController(w)
	// A stream outlives any server-wide write timeout.
	_ = rc.SetWriteDeadline(time.Time{})
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	send := func(j journey.Journey) error {
		b, err := json.Marshal(j)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "event: journey\ndata: %s\n\n", b); err != nil {
			return err
		}
		return rc.Flush()
	}
	if _, err := fmt.Fprint(w, "retry: 3000\n\n"); err != nil {
		return
	}
	if send(j) != nil {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case _, ok := <-ticks:
			if !ok {
				return
			}
			j, status, _ := s.build(q)
			if status != http.StatusOK {
				// The hop went away or the source failed; the client's
				// reconnection will get the answer as a status.
				return
			}
			if send(j) != nil {
				return
			}
		}
	}
}
