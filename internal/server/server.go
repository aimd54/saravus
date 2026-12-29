// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package server serves the journey API and the embedded interface.
package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/session"
	"github.com/aimd54/saravus/internal/version"
	"github.com/aimd54/saravus/internal/view"
)

// Source is where journeys come from: the demo, or the store. It answers
// with what the viewer may see, and ErrNotFound for a hop hidden from them.
type Source interface {
	// through names the boxes to open; one that matches no box is ignored.
	Journey(ctx context.Context, v view.Viewer, root string, dir journey.Direction, depth int, through ...journey.Through) (journey.Journey, error)
	// Follow is Journey for a stream. told has a value once next may have a
	// journey to give, at every refresh and after recorded events, and stop
	// ends that.
	Follow(root string, dir journey.Direction, depth int, through ...journey.Through) (told <-chan struct{}, next Next, stop func())
	Summaries(ctx context.Context, v view.Viewer) (journey.Summaries, error)
	History(ctx context.Context, v view.Viewer, id string) (journey.History, error)
}

// Next gives a journey as v sees it: always the first time, once a refresh,
// and when an event changed it for them. It gives false otherwise. Neither the
// passing of time nor a figure read live counts as such a change: each would
// show v that an event came in which they may not see.
type Next = func(ctx context.Context, v view.Viewer) (j journey.Journey, ok bool, err error)

// Options tunes the handler.
type Options struct {
	// Ready answers /readyz; nil means always ready.
	Ready func(ctx context.Context) error
	// Alive is how often the live stream says it is still there; 10 s
	// when zero.
	Alive time.Duration
	// Viewer says who is asking, from a request's context, on a server
	// without a login. Nil means a viewer who sees nothing.
	Viewer func(ctx context.Context) view.Viewer
	// Login, when set, says who is asking in place of Viewer, and every page
	// and API request needs a session.
	Login *session.Manager
	// Source is where /source leads, the source code of what runs; that of
	// the binary's own commit when empty.
	Source string
	// Stream, when set, is told of each live stream that shows its journey,
	// and gives what to call when it ends.
	Stream func() (end func())
	// Now is the clock journeys are observed by. An alive event and the
	// answer with the list say its time, and the log tells one view from the
	// next by it. The real one when nil.
	Now func() time.Time
}

const (
	defaultDepth = 3
	maxDepth     = 10
	// maxThrough is how many boxes one request opens.
	maxThrough = 100

	unavailableMsg = "the store cannot be reached"
)

type server struct {
	src    Source
	ui     fs.FS
	log    *slog.Logger
	alive  time.Duration
	now    func() time.Time
	login  *session.Manager
	stream func() (end func())
	audit  *audit
	viewer func(ctx context.Context) (view.Viewer, error)
}

// New returns the handler for every route.
func New(src Source, ui fs.FS, log *slog.Logger, o Options) http.Handler {
	if o.Now == nil {
		o.Now = time.Now
	}
	s := &server{src: src, ui: ui, log: log, alive: o.Alive, now: o.Now, login: o.Login, stream: o.Stream, audit: newAudit(o.Now)}
	if s.stream == nil {
		s.stream = func() func() { return func() {} }
	}
	switch {
	case o.Login != nil:
		s.viewer = o.Login.Viewer
	case o.Viewer != nil:
		s.viewer = func(ctx context.Context) (view.Viewer, error) { return o.Viewer(ctx), nil }
	default:
		s.viewer = func(context.Context) (view.Viewer, error) { return view.Viewer{}, nil }
	}
	if s.alive == 0 {
		s.alive = 10 * time.Second
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if o.Ready != nil {
			if err := o.Ready(r.Context()); err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprintln(w, unavailableMsg)
				return
			}
		}
		fmt.Fprintln(w, "ok")
	})
	// Open to everybody, as the interface's files are.
	source := cmp.Or(o.Source, version.Source())
	mux.HandleFunc("GET /source", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, source, http.StatusFound)
	})
	mux.HandleFunc("GET /api/v1/journeys", s.known(s.summaries))
	mux.HandleFunc("GET /api/v1/journeys/{id}", s.known(s.journey))
	mux.HandleFunc("GET /api/v1/journeys/{id}/live", s.known(s.live))
	mux.HandleFunc("GET /api/v1/hops/{id}/history", s.known(s.history))
	mux.HandleFunc("GET /api/", s.known(func(w http.ResponseWriter, _ *http.Request, _ view.Viewer) {
		writeError(w, http.StatusNotFound, "no such endpoint")
	}))
	mux.HandleFunc("GET /", s.app)
	if s.login == nil {
		return secure(mux)
	}
	s.login.Register(mux)
	mux.HandleFunc("GET /api/v1/me", s.known(s.me))
	return secure(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { mux.ServeHTTP(w, s.login.Bind(r)) }))
}

// known answers a request under /api/ once it is known who asks.
func (s *server) known(h func(http.ResponseWriter, *http.Request, view.Viewer)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := s.viewer(r.Context())
		if err != nil {
			status, msg := refusal(err)
			if status == http.StatusUnauthorized && s.login.LoggedOut(r) {
				writeJSON(w, status, map[string]any{"error": msg, "loggedOut": true})
				return
			}
			writeError(w, status, msg)
			return
		}
		h(w, r, v)
	}
}

// refusal is the status and message for a viewer who cannot be told.
func refusal(err error) (int, string) {
	if errors.Is(err, session.ErrNone) {
		return http.StatusUnauthorized, err.Error()
	}
	return http.StatusServiceUnavailable, session.ErrUnconfirmed.Error()
}

// me says who is logged in.
func (s *server) me(w http.ResponseWriter, r *http.Request, _ view.Viewer) {
	p, err := s.login.Person(r.Context())
	if err != nil {
		status, msg := refusal(err)
		writeError(w, status, msg)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// secure sets the headers every answer carries. The interface loads
// nothing from another origin; React Flow positions nodes with inline
// styles, hence 'unsafe-inline' for styles only.
func secure(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Referrer-Policy", "no-referrer")
		h.ServeHTTP(w, r)
	})
}

type query struct {
	root    string
	dir     journey.Direction
	depth   int
	through []journey.Through
	// marks is true for a client that knows the marks of a read without an
	// answer; any other is sent the journey without them.
	marks bool
}

func parse(r *http.Request) (query, error) {
	q := query{root: r.PathValue("id"), depth: defaultDepth}
	dir, err := journey.ParseDirection(r.URL.Query().Get("direction"))
	if err != nil {
		return q, err
	}
	q.dir = dir
	q.marks = r.URL.Query().Get("marks") == "1"
	if v := r.URL.Query().Get("depth"); v != "" {
		d, err := strconv.Atoi(v)
		if err != nil || d < 1 || d > maxDepth {
			return q, fmt.Errorf("depth %q: a whole number from 1 to %d", v, maxDepth)
		}
		q.depth = d
	}
	// A value that names no box is ignored, so that an old link still opens,
	// and so is one past the limit.
	seen := map[journey.Through]bool{}
	for _, v := range r.URL.Query()["through"] {
		if len(q.through) == maxThrough {
			break
		}
		if t, ok := journey.ParseThrough(v); ok && !seen[t] {
			seen[t] = true
			q.through = append(q.through, t)
		}
	}
	return q, nil
}

// build asks the source for a journey and validates it. On failure it
// returns the status and message to answer with.
func (s *server) build(ctx context.Context, v view.Viewer, q query) (journey.Journey, int, string) {
	j, err := s.src.Journey(ctx, v, q.root, q.dir, q.depth, q.through...)
	status, msg := s.answer(q, j, err)
	return j, status, msg
}

// answer is the status and message for what the source built, checked.
func (s *server) answer(q query, j journey.Journey, err error) (int, string) {
	switch {
	case errors.Is(err, journey.ErrNotFound):
		return http.StatusNotFound, "no such hop"
	case errors.Is(err, journey.ErrUnavailable):
		s.log.Warn("the store cannot be reached", "root", q.root, "err", err)
		return http.StatusServiceUnavailable, unavailableMsg
	case err != nil:
		s.log.Error("building a journey", "root", q.root, "err", err)
		return http.StatusInternalServerError, "the journey could not be built"
	}
	if err := journey.Validate(j); err != nil {
		s.log.Error("the source built an invalid journey", "root", q.root, "err", err)
		return http.StatusInternalServerError, "the journey could not be built"
	}
	return http.StatusOK, ""
}

func (s *server) journey(w http.ResponseWriter, r *http.Request, v view.Viewer) {
	q, err := parse(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	j, status, msg := s.build(r.Context(), v, q)
	defer s.saw(r.Context(), q.root, pageJourney, status)()
	if status != http.StatusOK {
		writeError(w, status, msg)
		return
	}
	if !q.marks {
		j = j.Unmarked()
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *server) summaries(w http.ResponseWriter, r *http.Request, v view.Viewer) {
	sum, err := s.src.Summaries(r.Context(), v)
	switch {
	case errors.Is(err, journey.ErrUnavailable):
		s.log.Warn("the store cannot be reached", "err", err)
		writeError(w, http.StatusServiceUnavailable, unavailableMsg)
		return
	case err != nil:
		s.log.Error("listing the journeys", "err", err)
		writeError(w, http.StatusInternalServerError, "the journeys could not be listed")
		return
	}
	if err := journey.ValidateSummaries(sum); err != nil {
		s.log.Error("the source built invalid summaries", "err", err)
		writeError(w, http.StatusInternalServerError, "the journeys could not be listed")
		return
	}
	// The page with the list has no stream to tell it the server's time.
	w.Header().Set("Date", s.now().UTC().Format(http.TimeFormat))
	writeJSON(w, http.StatusOK, sum)
}

func (s *server) history(w http.ResponseWriter, r *http.Request, v view.Viewer) {
	h, err := s.src.History(r.Context(), v, r.PathValue("id"))
	switch {
	case errors.Is(err, journey.ErrNotFound):
		defer s.saw(r.Context(), r.PathValue("id"), pageHistory, http.StatusNotFound)()
		writeError(w, http.StatusNotFound, "no such hop")
	case errors.Is(err, journey.ErrUnavailable):
		s.log.Warn("the store cannot be reached", "hop", r.PathValue("id"), "err", err)
		writeError(w, http.StatusServiceUnavailable, unavailableMsg)
	case err != nil:
		s.log.Error("building a history", "hop", r.PathValue("id"), "err", err)
		writeError(w, http.StatusInternalServerError, "the history could not be built")
	default:
		if err := journey.ValidateHistory(h); err != nil {
			s.log.Error("the source built an invalid history", "hop", r.PathValue("id"), "err", err)
			writeError(w, http.StatusInternalServerError, "the history could not be built")
			return
		}
		defer s.saw(r.Context(), r.PathValue("id"), pageHistory, http.StatusOK)()
		writeJSON(w, http.StatusOK, h)
	}
}

// cacheControl keeps an answer of the API out of caches, and asks proxies not
// to compress it (ADR-0037).
const cacheControl = "no-store, no-transform"

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", cacheControl)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError answers with msg; a 503 asks the client to retry in five
// seconds.
func writeError(w http.ResponseWriter, status int, msg string) {
	if status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "5")
	}
	writeJSON(w, status, map[string]string{"error": msg})
}
