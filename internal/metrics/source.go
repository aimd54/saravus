// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package metrics

import (
	"context"
	"errors"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/server"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/view"
)

// What web draws, and why it could not.
const (
	drawJourney = "journey"
	drawList    = "list"
	drawHistory = "history"

	unreachable = "store_unreachable"
	notLoaded   = "not_loaded"
	broken      = "other"
)

// Source measures what web draws from src.
func (m *Metrics) Source(src server.Source) server.Source {
	if m == nil {
		return src
	}
	s := &source{
		Source: src,
		drawn: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "saravus_web_draw_duration_seconds", Help: "Time to draw a journey, for a request or an open stream, the list of journeys or a history.",
			Buckets: []float64{.0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
		}, []string{"view"}),
		failures: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "saravus_web_draw_failures_total", Help: "What could not be drawn, by why. A hop that does not exist, or is hidden from who asks, is not counted.",
		}, []string{"view", "reason"}),
	}
	for _, what := range []string{drawJourney, drawList, drawHistory} {
		s.drawn.WithLabelValues(what)
		for _, why := range []string{unreachable, notLoaded, broken} {
			s.failures.WithLabelValues(what, why)
		}
	}
	m.reg.MustRegister(s.drawn, s.failures)
	return s
}

// Streams gives what counts the live streams open. A stream is counted once
// its journey is shown, so one asked for a hidden hop never is.
func (m *Metrics) Streams() func() (end func()) {
	if m == nil {
		return nil
	}
	streams := prometheus.NewGauge(prometheus.GaugeOpts{Name: "saravus_web_streams", Help: "Live streams open."})
	m.reg.MustRegister(streams)
	return func() func() {
		streams.Inc()
		return streams.Dec
	}
}

type source struct {
	server.Source
	drawn    *prometheus.HistogramVec
	failures *prometheus.CounterVec
}

// done measures a drawing that took d. One that is not fit to serve, which
// invalid says, failed: the server refuses it too. One that found no hop leaves no
// trace: its time could tell a hidden hop from one that does not exist.
func (s *source) done(ctx context.Context, what string, d time.Duration, err error, invalid func() error) {
	switch {
	case err == nil && invalid() == nil:
		s.drawn.WithLabelValues(what).Observe(d.Seconds())
	case ctx.Err() != nil || errors.Is(err, journey.ErrNotFound):
	case errors.Is(err, store.ErrUnavailable):
		s.failures.WithLabelValues(what, unreachable).Inc()
	case errors.Is(err, journey.ErrUnavailable):
		s.failures.WithLabelValues(what, notLoaded).Inc()
	default:
		s.failures.WithLabelValues(what, broken).Inc()
	}
}

func (s *source) Journey(ctx context.Context, v view.Viewer, root string, dir journey.Direction, depth int, through ...journey.Through) (journey.Journey, error) {
	start := time.Now()
	j, err := s.Source.Journey(ctx, v, root, dir, depth, through...)
	s.done(ctx, drawJourney, time.Since(start), err, func() error { return journey.Validate(j) })
	return j, err
}

func (s *source) Follow(root string, dir journey.Direction, depth int, through ...journey.Through) (<-chan struct{}, server.Next, func()) {
	told, next, stop := s.Source.Follow(root, dir, depth, through...)
	return told, func(ctx context.Context, v view.Viewer) (journey.Journey, bool, error) {
		start := time.Now()
		j, ok, err := next(ctx, v)
		// A drawing with nothing to send tells of an event that this person
		// may not see, so it leaves no trace.
		if ok || err != nil {
			s.done(ctx, drawJourney, time.Since(start), err, func() error { return journey.Validate(j) })
		}
		return j, ok, err
	}, stop
}

func (s *source) Summaries(ctx context.Context, v view.Viewer) (journey.Summaries, error) {
	start := time.Now()
	l, err := s.Source.Summaries(ctx, v)
	s.done(ctx, drawList, time.Since(start), err, func() error { return journey.ValidateSummaries(l) })
	return l, err
}

func (s *source) History(ctx context.Context, v view.Viewer, id string) (journey.History, error) {
	start := time.Now()
	h, err := s.Source.History(ctx, v, id)
	s.done(ctx, drawHistory, time.Since(start), err, func() error { return journey.ValidateHistory(h) })
	return h, err
}
