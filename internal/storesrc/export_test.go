// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/graph"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/view"
)

// Level is a Source whose graph is brought level with the store before each
// drawing, with no Keep running.
type Level struct {
	*Source
	mu sync.Mutex
	k  *keeper
}

// NewLevel is New for a Level.
func NewLevel(st store.Store, rules health.Rules, refresh time.Duration, now func() time.Time) *Level {
	s := New(st, rules, refresh, now)
	k := newKeeper(s, slog.New(slog.DiscardHandler))
	k.rest = func(time.Duration) time.Duration { return 0 }
	return &Level{Source: s, k: k}
}

// Resting makes l leave the time between two loads that Keep does.
func (l *Level) Resting() *Level {
	l.k.rest = rest
	return l
}

// LogTo makes l log to log.
func (l *Level) LogTo(log *slog.Logger) *Level {
	l.k.log = log
	return l
}

// WithKey names boxes with key, so two sources can be compared.
func (l *Level) WithKey(key []byte) *Level {
	l.key = key
	return l
}

func (l *Level) Reading(live Live, within time.Duration) *Level {
	l.Source.Reading(live, within)
	return l
}

// Turn makes one turn of the keeper, which reads the list of changes.
func (l *Level) Turn(ctx context.Context) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.k.turn(ctx, true)
}

// Level makes turns until nothing waits, or one fails.
func (l *Level) Level(ctx context.Context) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for due := true; l.k.turn(ctx, due) && !l.k.queue.idle(); due = false {
	}
}

// Compare compares one part of the hops with the store.
func (l *Level) Compare(ctx context.Context, part uint32) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.k.compare(ctx, part)
}

func (l *Level) Journey(ctx context.Context, v view.Viewer, root string, dir journey.Direction, depth int, through ...journey.Through) (journey.Journey, error) {
	l.Level(ctx)
	return l.Source.Journey(ctx, v, root, dir, depth, through...)
}

func (l *Level) Follow(root string, dir journey.Direction, depth int, through ...journey.Through) (<-chan struct{}, func(context.Context, view.Viewer) (journey.Journey, bool, error), func()) {
	told, next, stop := l.Source.Follow(root, dir, depth, through...)
	return told, func(ctx context.Context, v view.Viewer) (journey.Journey, bool, error) {
		l.Level(ctx)
		return next(ctx, v)
	}, stop
}

// Refresh has every open journey drawn at this moment, as each refresh does.
func (s *Source) Refresh() {
	s.boards.mu.Lock()
	defer s.boards.mu.Unlock()
	for _, b := range s.boards.open {
		b.tick()
	}
}

// Open is how many drawings the open journeys share.
func (s *Source) Open() int {
	s.boards.mu.Lock()
	defer s.boards.mu.Unlock()
	return len(s.boards.open)
}

// Draws is how often the drawings of open journeys were drawn.
func (s *Source) Draws() int64 { return s.boards.draws.Load() }

// Busy takes every worker that draws open journeys, until release.
func (s *Source) Busy() (release func()) {
	for range cap(s.boards.workers) {
		s.boards.workers <- struct{}{}
	}
	return func() {
		for range cap(s.boards.workers) {
			<-s.boards.workers
		}
	}
}

// Drop has everything loaded again at the next turn.
func (l *Level) Drop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.k.at = ""
}

// Drawing runs f, which may draw one journey at a time, and calls after once
// each drawing is made, before the next can begin.
func (s *Source) Drawing(f, after func()) {
	workers := s.boards.workers
	defer func() { s.boards.workers = workers }()
	gate, done := make(chan struct{}), make(chan struct{})
	s.boards.workers = gate
	go func() { defer close(done); f() }()
	for {
		select {
		case <-gate: // one begins
			gate <- struct{}{} // and ends
			after()
		case <-done:
			return
		}
	}
}

// Shared reports whether two people who look at the same thing have one
// drawing.
func Shared(a, b view.Viewer) bool {
	x, _ := keyOf(a, graph.Query{})
	y, _ := keyOf(b, graph.Query{})
	return x == y
}

func (l *Level) Summaries(ctx context.Context, v view.Viewer) (journey.Summaries, error) {
	l.Level(ctx)
	return l.Source.Summaries(ctx, v)
}

func (l *Level) History(ctx context.Context, v view.Viewer, id string) (journey.History, error) {
	l.Level(ctx)
	return l.Source.History(ctx, v, id)
}

// Differing is the hops held otherwise than the store records them, found by
// reading them all.
func (l *Level) Differing(ctx context.Context) ([]store.HopRef, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	owners, err := l.st.Owners(ctx)
	if err != nil {
		return nil, err
	}
	refs := slices.AppendSeq(l.k.graph.Refs(), maps.Keys(owners))
	h, err := l.st.Hops(ctx, refs, judgedRuns)
	return l.k.graph.Differing(refs, h, l.k.queue.holds), err
}

// Parts is how many parts the hops are compared in.
const Parts = checkParts

// PartOf is the part r is compared in.
func PartOf(r store.HopRef) uint32 { return partOf(r) }

// NextPart gives the parts in turn.
func (l *Level) NextPart() uint32 {
	p := l.k.checks.part
	l.k.checks.part = (p + 1) % checkParts
	return p
}
