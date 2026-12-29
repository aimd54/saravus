// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package live reads what metrics and the catalog say about hops, as
// answers the health rules judge.
package live

import (
	"context"
	"strconv"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/prom"
	"github.com/aimd54/saravus/internal/view"
)

// Metrics asks a Prometheus API the configured questions about a job.
type Metrics struct {
	query func(ctx context.Context, as view.Credential, q string) ([]prom.Sample, error)
	cfg   config.Metrics
}

// NewMetrics asks client; a nil client asks nothing.
func NewMetrics(client *prom.Client, cfg config.Metrics) *Metrics {
	m := &Metrics{cfg: cfg}
	if client != nil {
		m.query = func(ctx context.Context, _ view.Credential, q string) ([]prom.Sample, error) {
			return client.Query(ctx, q)
		}
	}
	return m
}

// ask expands t for a job and asks it. An empty template, or no client,
// is not asked.
func (m *Metrics) ask(ctx context.Context, as view.Credential, t config.Template, job, team string) health.Answer {
	if m.query == nil || t == "" {
		return health.Answer{}
	}
	samples, err := m.query(ctx, as, t.Expand(job, team))
	if err != nil {
		return health.Answer{Asked: true, Err: err, Miss: miss(err)}
	}
	a := health.Answer{Asked: true, Series: make([]health.Series, 0, len(samples))}
	for _, s := range samples {
		// A pending alert has not fired yet.
		if state, ok := s.Labels["alertstate"]; ok && state != "firing" {
			continue
		}
		a.Series = append(a.Series, health.Series{Name: s.Labels["alertname"], Value: s.Value})
	}
	return a
}

// Stream asks about a stream: its checkpoint age, its alerts, and the
// numbers its unfolded card shows.
func (m *Metrics) Stream(ctx context.Context, as view.Credential, job, team string) (health.StreamAnswers, []journey.Number) {
	a := health.StreamAnswers{
		CheckpointAge: m.ask(ctx, as, m.cfg.Streams.CheckpointAge, job, team),
		Alerts:        m.ask(ctx, as, m.cfg.Streams.Alerts, job, team),
	}
	if m.query == nil {
		return a, nil
	}
	var numbers []journey.Number
	for _, q := range m.cfg.Streams.Numbers {
		n := m.ask(ctx, as, q.Query, job, team)
		numbers = append(numbers, journey.Number{Label: q.Label, Value: number(n), Refused: n.Miss == health.Refused, Failed: n.Miss == health.Failed})
	}
	return a, numbers
}

// Lag asks for the lag of a stream reading a topic.
func (m *Metrics) Lag(ctx context.Context, as view.Credential, job, team string) health.Answer {
	return m.ask(ctx, as, m.cfg.Topics.Lag, job, team)
}

// number writes an answer's sum for a card.
func number(a health.Answer) string {
	switch {
	case a.Err != nil:
		return "unavailable: " + a.Err.Error()
	case len(a.Series) == 0:
		return "no series"
	}
	var sum float64
	for _, s := range a.Series {
		sum += s.Value
	}
	return strconv.FormatFloat(sum, 'g', 4, 64)
}
