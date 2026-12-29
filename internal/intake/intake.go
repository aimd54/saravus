// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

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
	Listed  owner.Listed
	Aliases alias.Rules
	Store   store.Store
	// Started reports whether Store can be used; nil means that it always
	// can. Until then /readyz and an event that would be recorded get a 503.
	Started func() bool
	// Keyed reports whether the issuers' keys were fetched, or waited for long
	// enough; nil means that they were. Only /readyz asks.
	Keyed    func() bool
	Log      *slog.Logger
	MaxBytes int64
	// Rate and Burst limit each sender that is not listed.
	Rate  rate.Limit
	Burst int
	// BodyTimeout bounds reading an event's body; 30 s when zero.
	BodyTimeout time.Duration
	// Now stamps receipt times; time.Now when nil.
	Now func() time.Time
	// Count, when set, is told how each event was answered.
	Count func(Result)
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
	mux.HandleFunc("POST /api/v1/lineage", h.counted(h.lineage))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { text(w, http.StatusOK, "ok") })
	mux.HandleFunc("GET /readyz", h.ready)
	return mux
}

func (o Options) withDefaults() Options {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Started == nil {
		o.Started = func() bool { return true }
	}
	if o.Keyed == nil {
		o.Keyed = func() bool { return true }
	}
	if o.BodyTimeout == 0 {
		o.BodyTimeout = 30 * time.Second
	}
	return o
}

const retryAfter = "5"

// notKeyed is what /readyz alone says: an event is handled meanwhile.
const notKeyed = "intake is still fetching its issuers' keys"

func text(w http.ResponseWriter, status int, s string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintln(w, s)
}

func answer(w http.ResponseWriter, status int, v map[string]string) {
	note(w, status, v)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func refuse(w http.ResponseWriter, status int, msg string) {
	answer(w, status, map[string]string{"error": msg})
}

// ready follows neither the store nor the issuers once it has said ok:
// senders get intake's own 503 during an outage, and send again after
// Retry-After.
func (h *handler) ready(w http.ResponseWriter, _ *http.Request) {
	if !h.o.Started() {
		text(w, http.StatusServiceUnavailable, notStarted)
		return
	}
	if !h.o.Keyed() {
		text(w, http.StatusServiceUnavailable, notKeyed)
		return
	}
	text(w, http.StatusOK, "ok")
}

func (h *handler) lineage(w http.ResponseWriter, r *http.Request) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		refuse(w, http.StatusUnsupportedMediaType, notJSON)
		return
	}
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || raw == "" {
		w.Header().Set("WWW-Authenticate", `Bearer realm="saravus"`)
		refuse(w, http.StatusUnauthorized, noToken)
		return
	}
	s, err := h.o.Verifier.Verify(r.Context(), raw)
	switch {
	case errors.Is(err, sender.ErrKeys):
		h.o.Log.Warn("issuer keys unavailable", "err", err)
		w.Header().Set("Retry-After", retryAfter)
		refuse(w, http.StatusServiceUnavailable, noIssuer)
		return
	case err != nil:
		h.o.Log.Info("token refused", "err", err)
		w.Header().Set("WWW-Authenticate", `Bearer realm="saravus", error="invalid_token"`)
		refuse(w, http.StatusUnauthorized, badToken)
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
		refuse(w, http.StatusTooManyRequests, overRate)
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
	body, err := io.ReadAll(http.MaxBytesReader(bare(w), r.Body, h.o.MaxBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			log.Warn("event refused", "reason", "body read timeout")
			refuse(w, http.StatusRequestTimeout, lateBody)
			return
		}
		if errors.As(err, &tooBig) {
			log.Warn("event refused", "reason", "size")
			refuse(w, http.StatusRequestEntityTooLarge, fmt.Sprintf(tooLarge+" %d bytes", h.o.MaxBytes))
			return
		}
		refuse(w, http.StatusBadRequest, badBody)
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
	if !h.o.Started() {
		log.Warn("event not stored", "reason", notStarted)
		w.Header().Set("Retry-After", retryAfter)
		refuse(w, http.StatusServiceUnavailable, notStarted)
		return
	}
	stored, err := h.o.Store.Record(r.Context(), rec)
	switch {
	case errors.Is(err, store.ErrClaimed):
		log.Warn("event refused", "reason", err.Error(), "job", e.Job.String())
		refuse(w, http.StatusForbidden, err.Error())
		return
	case errors.Is(err, store.ErrInvalid):
		log.Warn("event refused", "reason", err.Error())
		refuse(w, http.StatusBadRequest, store.ErrInvalid.Error())
		return
	case errors.Is(err, store.ErrFull):
		log.Error("event not stored", "err", err)
		w.Header().Set("Retry-After", retryAfter)
		refuse(w, http.StatusServiceUnavailable, store.ErrFull.Error())
		return
	case errors.Is(err, store.ErrBusy):
		log.Error("event not stored", "err", err)
		w.Header().Set("Retry-After", retryAfter)
		refuse(w, http.StatusServiceUnavailable, store.ErrBusy.Error())
		return
	case errors.Is(err, store.ErrNoSpace):
		log.Error("event not stored", "err", err)
		w.Header().Set("Retry-After", retryAfter)
		refuse(w, http.StatusServiceUnavailable, store.ErrNoSpace.Error())
		return
	case errors.Is(err, store.ErrUnavailable):
		log.Error("event not stored", "err", err)
		w.Header().Set("Retry-After", retryAfter)
		refuse(w, http.StatusServiceUnavailable, "the store cannot be reached")
		return
	case err != nil:
		log.Error("event not stored", "err", err)
		refuse(w, http.StatusInternalServerError, notStored)
		return
	}
	if len(e.Dropped) > 0 {
		log.Info("facets dropped", "facets", e.Dropped)
	}
	status := Stored
	if !stored {
		status = Duplicate
	}
	answer(w, http.StatusOK, map[string]string{"status": status})
}
