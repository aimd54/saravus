// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aimd54/saravus/internal/graph"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/view"
)

// who tells the drawings of open journeys apart. Two people have one when they
// have the same teams, or are both admins, and look at the same thing. It
// holds the teams themselves: two sets of them never make one key.
type who struct {
	admin   bool
	teams   string
	root    string
	dir     journey.Direction
	depth   int
	through string
}

// keyOf gives the key of q for v, and q as everybody with that key asks it.
func keyOf(v view.Viewer, q graph.Query) (who, graph.Query) {
	k := who{admin: v.Admin, root: q.Root, dir: q.Direction, depth: q.Depth}
	q.Viewer = view.Viewer{Admin: v.Admin}
	if !v.Admin {
		q.Viewer.Teams = slices.Compact(slices.Sorted(slices.Values(v.Teams)))
		k.teams = quoted(q.Viewer.Teams)
	}
	q.Through = slices.Clone(q.Through)
	slices.SortFunc(q.Through, func(a, b journey.Through) int {
		return cmp.Or(cmp.Compare(a.Side, b.Side), cmp.Compare(a.Team, b.Team))
	})
	q.Through = slices.Compact(q.Through)
	var boxes []string
	for _, t := range q.Through {
		boxes = append(boxes, string(t.Side), t.Team)
	}
	k.through = quoted(boxes)
	return k, q
}

// quoted writes a list so that no other list is written the same.
func quoted(list []string) string {
	var b strings.Builder
	for _, s := range list {
		b.WriteString(strconv.Quote(s))
	}
	return b.String()
}

// boards are the drawings of the open journeys.
type boards struct {
	mu   sync.Mutex
	open map[who]*board
	// workers has room for those that draw at one time, and draws counts what
	// they drew.
	workers chan struct{}
	draws   atomic.Int64
}

func newBoards() *boards {
	return &boards{open: map[who]*board{}, workers: make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2))}
}

// picture is the recorded part of a journey as judged at one instant. It holds
// no answer read live, and is never changed.
type picture struct {
	of    *graph.Graph
	at    graph.Query
	drawn *drawing
	shown journey.Journey
	// says stands for everything shown says.
	says [sha256.Size]byte
}

// board is the drawing that all who have one key share. Whoever is told first
// draws, and the others take what they drew.
type board struct {
	s   *Source
	key who
	q   graph.Query // without its instants

	// turn is held by who draws or takes last. version counts the times that
	// last has become another drawing for all who follow it.
	turn    chan struct{}
	last    *picture // nil when none could be drawn
	version uint64

	mu        sync.Mutex
	followers map[*follower]struct{}
	timer     *time.Timer
	// of and used are the graph last drawn from and what of it was consulted.
	of   *graph.Graph
	used graph.Consulted
	// drawing is set while used is not known, stale once something consulted
	// has changed since, and due once it is time to draw at another instant.
	drawing, stale, due bool
}

// changed tells the open journeys that consulted a hop which has changed in
// the graph drawn from, since it was last called.
func (s *Source) changed() {
	g := s.drawn.Load().graph
	c := g.TakeChanged()
	s.boards.mu.Lock()
	open := make([]*board, 0, len(s.boards.open))
	for _, b := range s.boards.open {
		open = append(open, b)
	}
	s.boards.mu.Unlock()
	for _, b := range open {
		b.mu.Lock()
		if b.drawing || b.of != g || c.Meets(b.used) {
			b.stale = true
			b.tell()
		}
		b.mu.Unlock()
	}
}

// tell wakes every follower. It is called with mu held.
func (b *board) tell() {
	for f := range b.followers {
		select {
		case f.told <- struct{}{}:
		default:
		}
	}
}

// tick asks for a drawing at another instant every refresh.
func (b *board) tick() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.followers) == 0 {
		return
	}
	b.due = true
	b.tell()
	b.timer.Reset(b.s.refresh)
}

// draw draws the journey as judged at now with the clock at clock, or at this
// moment when both are zero.
func (b *board) draw(now, clock time.Time) (p *picture, err error) {
	b.s.boards.workers <- struct{}{}
	defer func() { <-b.s.boards.workers }()
	b.s.boards.draws.Add(1)
	b.mu.Lock()
	b.drawing, b.stale = true, false
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.drawing, b.of = false, nil; err == nil {
			b.of, b.used = p.of, p.drawn.Consulted
		}
	}()
	held, err := b.s.current()
	if err != nil {
		return nil, err
	}
	if now.IsZero() {
		now, clock = held.level, b.s.now()
	}
	p = &picture{of: held.graph, at: b.q}
	p.at.Now, p.at.Clock = now, clock
	if p.drawn, err = b.s.around(held.graph, b.q.Viewer, p.at); err != nil {
		return nil, err
	}
	p.shown = b.s.journey(p.at, p.drawn)
	raw, err := json.Marshal(p.shown)
	if err != nil {
		return nil, err
	}
	p.says = sha256.Sum256(raw)
	return p, nil
}

// look gives the drawing as it stands, with its version. For somebody new it
// is drawn again when it is over a second old.
//
// A change is looked for by drawing again at the instants of the last drawing:
// what differs then was recorded since. Neither the passing of time nor
// somebody new makes another version before the next refresh, since who
// follows the journey could take either for an event they may not see.
func (b *board) look(ctx context.Context, somebodyNew bool) (*picture, uint64, error) {
	select {
	case b.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
	defer func() { <-b.turn }()
	b.mu.Lock()
	stale, due := b.stale, b.due
	b.mu.Unlock()
	if b.last == nil || due {
		return b.renew()
	}
	old := somebodyNew && b.s.now().Sub(b.last.at.Clock).Abs() >= every
	if !stale && !old {
		return b.last, b.version, nil
	}
	for range tries {
		again, err := b.draw(b.last.at.Now, b.last.at.Clock)
		if err != nil || again.says != b.last.says {
			return b.renew()
		}
		// It says the same, but other jobs may be asked about for it.
		b.last = again
		if !old {
			break
		}
		fresh, err := b.draw(time.Time{}, time.Time{})
		if err != nil {
			return b.renew()
		}
		// Unless the graph changed between the two, they differ only by the
		// time.
		if fresh.of == again.of && fresh.drawn.Applied == again.drawn.Applied {
			b.last = fresh
			break
		}
		// What fresh shows beside last is not known to anybody, so it has to
		// be looked for again, here or by whoever is told.
		b.mu.Lock()
		b.stale = true
		b.tell()
		b.mu.Unlock()
	}
	return b.last, b.version, nil
}

// tries is how often look draws for somebody new, while the graph changes
// between two drawings, before it gives them the last one.
const tries = 3

// renew draws at this moment for everybody who follows the journey.
func (b *board) renew() (*picture, uint64, error) {
	b.mu.Lock()
	b.due = false
	b.mu.Unlock()
	p, err := b.draw(time.Time{}, time.Time{})
	b.last = p
	b.version++
	b.mu.Lock()
	b.tell()
	b.mu.Unlock()
	return p, b.version, err
}

// follower is one open journey of one person.
type follower struct {
	s    *Source
	q    graph.Query
	told chan struct{}
	on   *board
	// version is that of the drawing given last, 0 for none of on's.
	version uint64
}

// Follow gives a journey for as long as it is open. told has a value when next
// may have another to give. next gives it as v sees it, and false in place of
// one that nothing recorded has changed since the last, before the next
// refresh. next and stop are not to be called at once.
func (s *Source) Follow(root string, dir journey.Direction, depth int, through ...journey.Through) (told <-chan struct{}, next func(context.Context, view.Viewer) (journey.Journey, bool, error), stop func()) {
	f := &follower{s: s, q: graph.Query{Root: root, Direction: dir, Depth: depth, Through: through}, told: make(chan struct{}, 1)}
	return f.told, f.next, f.leave
}

func (f *follower) next(ctx context.Context, v view.Viewer) (journey.Journey, bool, error) {
	if k, q := keyOf(v, f.q); f.on == nil || f.on.key != k {
		f.leave()
		f.join(k, q)
	}
	p, version, err := f.on.look(ctx, f.version == 0)
	if err != nil || version == f.version {
		return journey.Journey{}, false, err
	}
	f.version = version
	if f.s.live == nil {
		return p.shown, true, nil
	}
	// Read as this person, and given to nobody else.
	return f.s.journey(p.at, f.s.read(ctx, v, p.at.Now, p.drawn)), true, nil
}

func (f *follower) join(k who, q graph.Query) {
	bs := f.s.boards
	bs.mu.Lock()
	defer bs.mu.Unlock()
	b := bs.open[k]
	if b == nil {
		b = &board{s: f.s, key: k, q: q, turn: make(chan struct{}, 1), followers: map[*follower]struct{}{}}
		bs.open[k] = b
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.followers[f] = struct{}{}
	if b.timer == nil {
		b.timer = time.AfterFunc(f.s.refresh, b.tick)
	}
	f.on, f.version = b, 0
}

// leave ends the board that nobody else follows.
func (f *follower) leave() {
	b := f.on
	if b == nil {
		return
	}
	f.on = nil
	bs := f.s.boards
	bs.mu.Lock()
	defer bs.mu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	if delete(b.followers, f); len(b.followers) == 0 {
		b.timer.Stop()
		delete(bs.open, b.key)
	}
}
