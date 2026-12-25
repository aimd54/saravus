// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/view"
)

// live streams the journey as Server-Sent Events: once on connect, then
// once per refresh and after each recorded event that changes it, with an
// alive event between, until the client leaves. It subscribes before the
// first build, so no refresh falls between the two. It asks who the viewer
// is before each event, so it ends with their session.
func (s *server) live(w http.ResponseWriter, r *http.Request, v view.Viewer) {
	q, err := parse(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	refreshes, events, stop := s.src.Subscribe()
	defer stop()
	j, same, status, msg := s.follow(r.Context(), v, q)
	defer s.saw(r.Context(), q.root, pageJourney, status)()
	if status != http.StatusOK {
		writeError(w, status, msg)
		return
	}
	defer s.stream()()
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
	every := int(math.Ceil(s.alive.Seconds()))
	alive := func() error {
		b, err := json.Marshal(journey.Alive{At: s.now().UTC(), EverySeconds: every})
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "event: alive\ndata: %s\n\n", b); err != nil {
			return err
		}
		return rc.Flush()
	}
	beat := time.NewTicker(s.alive)
	defer beat.Stop()
	if _, err := fmt.Fprint(w, "retry: 3000\n\n"); err != nil {
		return
	}
	if send(j) != nil {
		return
	}
	// known asks who the viewer is at this moment, and reports whether the
	// stream goes on.
	known := func() bool {
		now, err := s.viewer(r.Context())
		if err != nil {
			status, msg := refusal(err)
			sendError(w, rc, status, msg)
			return false
		}
		v = now
		return true
	}
	// again sends v the journey as it stands, and reports whether the
	// stream goes on.
	again := func() bool {
		j, same, status, msg = s.follow(r.Context(), v, q)
		defer s.saw(r.Context(), q.root, pageJourney, status)()
		if status != http.StatusOK {
			// The hop went away or the source failed. A stream cannot
			// change its status, so say why in an event and close; the
			// client falls back to a plain request for the answer.
			sendError(w, rc, status, msg)
			return false
		}
		return send(j) == nil
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			if !known() || alive() != nil {
				return
			}
		case _, ok := <-refreshes:
			if !ok || !known() || !again() {
				return
			}
		case _, ok := <-events:
			if !ok || !known() {
				return
			}
			// What cannot be compared is built, which says what is wrong.
			if unchanged, err := same(r.Context(), v); err == nil && unchanged {
				continue
			}
			if !again() {
				return
			}
		}
	}
}

// follow builds the journey a stream sends.
func (s *server) follow(ctx context.Context, v view.Viewer, q query) (journey.Journey, Same, int, string) {
	j, same, err := s.src.Follow(ctx, v, q.root, q.dir, q.depth, q.through...)
	status, msg := s.answer(q, j, err)
	return j, same, status, msg
}

// sendError writes the event that ends a stream, carrying what a plain
// request would have been answered with.
func sendError(w http.ResponseWriter, rc *http.ResponseController, status int, msg string) {
	b, err := json.Marshal(struct {
		Error  string `json:"error"`
		Status int    `json:"status"`
	}{msg, status})
	if err != nil {
		return
	}
	if _, err := fmt.Fprintf(w, "event: failed\ndata: %s\n\n", b); err != nil {
		return
	}
	_ = rc.Flush()
}
