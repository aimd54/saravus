// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/view"
)

// live streams the journey as Server-Sent Events: whole on connect, then once
// per refresh and after each recorded event that changes it, whole or, for a
// client that asks, only what differs. An alive event goes between, until the
// client leaves. A journey equal to the last one sent is not sent again. It
// asks who the viewer is before each event, so it ends with their session.
func (s *server) live(w http.ResponseWriter, r *http.Request, v view.Viewer) {
	q, err := parse(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	told, next, stop := s.src.Follow(q.root, q.dir, q.depth, q.through...)
	defer stop()
	j, _, err := next(r.Context(), v)
	status, msg := s.answer(q, j, err)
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
	h.Set("Cache-Control", cacheControl)
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	// Only a page that asks for changes knows how to read them.
	changes := r.URL.Query().Get("changes") == "1"
	var sent journey.Sent
	send := func(j journey.Journey) error {
		if !q.marks {
			j = j.Unmarked()
		}
		c, whole, err := sent.Next(j)
		if err != nil || (c == nil && !whole) {
			return err
		}
		event, what := "journey", any(j)
		if c != nil && changes {
			event, what = "change", c
		}
		b, err := json.Marshal(what)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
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
	// again sends v the journey as it stands, when there is one to send, and
	// reports whether the stream goes on.
	again := func() bool {
		j, ok, err := next(r.Context(), v)
		if err == nil && !ok {
			return true
		}
		status, msg := s.answer(q, j, err)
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
		case <-told:
			if !known() || !again() {
				return
			}
		}
	}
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
