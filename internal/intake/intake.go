// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

// Package intake receives OpenLineage events: it authenticates the
// sender, limits its rate, checks the event, names its teams and records
// it, answering with success only once the event is stored.
package intake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/aimd54/saravus/internal/alias"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/sender"
	"github.com/aimd54/saravus/internal/store"
)

// Verifier checks a bearer token.
type Verifier interface {
	Verify(ctx context.Context, raw string) (sender.Sender, error)
}

// Options configures the handler.
type Options struct {
	Verifier Verifier
	Owners   owner.Rules
	// Listed are the workloads that may state a job's team.
	Listed   owner.Listed
	Aliases  alias.Rules
	Store    store.Store
	Log      *slog.Logger
	MaxBytes int64
	// Rate and Burst limit each sender that is not listed.
	Rate  rate.Limit
	Burst int
	// BodyTimeout bounds reading an event's body; 30 s when zero.
	BodyTimeout time.Duration
	// Now stamps receipt times; time.Now when nil.
	Now func() time.Time
}

type handler struct {
	o      Options
	limits *limits
}

// New returns intake's routes.
func New(o Options) http.Handler {
	o = o.withDefaults()
	h := &handler{o: o, limits: newLimits()}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/lineage", h.lineage)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { text(w, http.StatusOK, "ok") })
	mux.HandleFunc("GET /readyz", h.ready)
	return mux
}

func (o Options) withDefaults() Options {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.BodyTimeout == 0 {
		o.BodyTimeout = 30 * time.Second
	}
	return o
}

const retryAfter = "5"

func text(w http.ResponseWriter, status int, s string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintln(w, s)
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func refuse(w http.ResponseWriter, status int, msg string) {
	answer(w, status, map[string]string{"error": msg})
}

func (h *handler) ready(w http.ResponseWriter, r *http.Request) {
	if err := h.o.Store.Ping(r.Context()); err != nil {
		text(w, http.StatusServiceUnavailable, "the store cannot be reached")
		return
	}
	text(w, http.StatusOK, "ok")
}

func (h *handler) lineage(w http.ResponseWriter, r *http.Request) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		refuse(w, http.StatusUnsupportedMediaType, "send the event as application/json")
		return
	}
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || raw == "" {
		w.Header().Set("WWW-Authenticate", `Bearer realm="saravus"`)
		refuse(w, http.StatusUnauthorized, "a bearer token is required")
		return
	}
	s, err := h.o.Verifier.Verify(r.Context(), raw)
	switch {
	case errors.Is(err, sender.ErrKeys):
		h.o.Log.Warn("issuer keys unavailable", "err", err)
		w.Header().Set("Retry-After", retryAfter)
		refuse(w, http.StatusServiceUnavailable, "the sender's issuer cannot be reached")
		return
	case err != nil:
		h.o.Log.Info("token refused", "err", err)
		w.Header().Set("WWW-Authenticate", `Bearer realm="saravus", error="invalid_token"`)
		refuse(w, http.StatusUnauthorized, "the token is not valid")
		return
	}
	log := h.o.Log.With("sender", s.String())
	account, listed := h.o.Listed.Find(s)
	per, burst := h.o.Rate, h.o.Burst
	if listed {
		per, burst = rate.Limit(account.Rate.PerSecond), account.Rate.Burst
	}
	if wait, ok := h.limits.allow(s.String(), per, burst); !ok {
		log.Warn("event refused", "reason", "rate")
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		refuse(w, http.StatusTooManyRequests, "too many events from this sender")
		return
	}
	stated, err := statedTeam(r.Header, listed)
	if err != nil {
		log.Warn("event refused", "reason", err.Error())
		status := http.StatusBadRequest
		if errors.Is(err, errNotListed) {
			status = http.StatusForbidden
		}
		refuse(w, status, err.Error())
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(h.o.BodyTimeout))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.o.MaxBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			log.Warn("event refused", "reason", "body read timeout")
			refuse(w, http.StatusRequestTimeout, "the body did not arrive in time")
			return
		}
		if errors.As(err, &tooBig) {
			log.Warn("event refused", "reason", "size")
			refuse(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("an event may hold at most %d bytes", h.o.MaxBytes))
			return
		}
		refuse(w, http.StatusBadRequest, "the body could not be read")
		return
	}
	e, err := lineage.Parse(body)
	if err != nil {
		log.Warn("event refused", "reason", err.Error())
		refuse(w, http.StatusBadRequest, err.Error())
		return
	}
	rec, err := h.record(s, stated, e, body)
	if err != nil {
		log.Warn("event refused", "reason", err.Error(), "job", e.Job.String())
		refuse(w, http.StatusForbidden, err.Error())
		return
	}
	if err := rec.Check(); err != nil {
		log.Warn("event refused", "reason", err.Error())
		refuse(w, http.StatusBadRequest, err.Error())
		return
	}
	log = log.With("team", rec.Team)
	stored, err := h.o.Store.Record(r.Context(), rec)
	switch {
	case errors.Is(err, store.ErrClaimed):
		log.Warn("event refused", "reason", err.Error(), "job", e.Job.String())
		refuse(w, http.StatusForbidden, err.Error())
		return
	case errors.Is(err, store.ErrRunMoved):
		log.Warn("event refused", "reason", err.Error(), "run", e.RunID)
		refuse(w, http.StatusConflict, err.Error())
		return
	case errors.Is(err, store.ErrInvalid):
		log.Warn("event refused", "reason", err.Error())
		refuse(w, http.StatusBadRequest, store.ErrInvalid.Error())
		return
	case errors.Is(err, store.ErrUnavailable):
		log.Error("event not stored", "err", err)
		w.Header().Set("Retry-After", retryAfter)
		refuse(w, http.StatusServiceUnavailable, "the store cannot be reached")
		return
	case err != nil:
		log.Error("event not stored", "err", err)
		refuse(w, http.StatusInternalServerError, "the event could not be stored")
		return
	}
	if len(e.Dropped) > 0 {
		log.Info("facets dropped", "facets", e.Dropped)
	}
	status := "stored"
	if !stored {
		status = "duplicate"
	}
	answer(w, http.StatusOK, map[string]string{"status": status})
}
