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
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

const (
	// every is how often the store's list of changes is read.
	every = time.Second
	// refusals is how often in a row the list may fail from the last cursor,
	// while it answers from none, before everything is loaded again.
	refusals = 3
	// A load begins no sooner after the last one ended than restLeast, and
	// restTimes as long as that one took: whatever asks for loads, they are
	// under way a quarter of the time at most.
	restLeast = time.Minute
	restTimes = 3
	// Every ownersEvery the owners of all hops are read. A hop that cannot be
	// read is hidden once its owner could not be read either for unsureFor.
	ownersEvery = time.Minute
	unsureFor   = 5 * time.Minute
	// Reads that fail hold back the first load for patience, and then the
	// hops not read yet are read without runs, for outlineWithin at most.
	patience      = 40 * time.Second
	outlineWithin = 15 * time.Second
)

// drawn is a graph to draw from, with a time at which it held everything
// recorded until then.
type drawn struct {
	graph *graph.Graph
	level time.Time
}

// current is the graph to draw from. One answer takes it once, so that it
// never draws from two.
func (s *Source) current() (*drawn, error) {
	if d := s.drawn.Load(); d != nil {
		return d, nil
	}
	return nil, journey.ErrUnavailable
}

// Ready is nil once a whole graph is held.
func (s *Source) Ready(context.Context) error {
	_, err := s.current()
	return err
}

// Kept says how the graph drawn from stands beside the store.
type Kept struct {
	// Level is a time until when everything recorded is drawn, but for the
	// hops in Unread. It is zero until the first load is over.
	Level time.Time
	// Loads counts the loads that ended level with the store, Behind those
	// that ended without the list of changes, and Took is how long the last
	// of them all took.
	Loads, Behind int
	Took          time.Duration
	// Unread is how many hops cannot be read, or were not in time for the
	// first load. They are drawn as they were last read, as not read yet, or
	// not at all.
	Unread int
}

// Kept gives the figures Keep left last. It waits for nothing, and Keep never
// waits for it.
func (s *Source) Kept() Kept {
	if k := s.kept.Load(); k != nil {
		return *k
	}
	return Kept{}
}

// Keep loads the graph, then holds it level with the store until ctx is
// done. Nothing is drawn without it. It is to be called once.
func (s *Source) Keep(ctx context.Context, log *slog.Logger) {
	k := newKeeper(s, log)
	t := time.NewTicker(every)
	defer t.Stop()
	for due := true; ctx.Err() == nil; {
		if ok := k.turn(ctx, due); ok && !k.queue.idle() {
			select {
			case <-t.C:
				due = true
			default:
				due = false
			}
			continue
		}
		select {
		case <-ctx.Done():
		case <-t.C:
			due = true
		}
	}
}

// keeper brings a source's graph level with the store. One goroutine uses
// it.
type keeper struct {
	s     *Source
	log   *slog.Logger
	queue *queue
	// graph is the one being changed. During a load it is not drawn yet.
	graph *graph.Graph
	load  *load // nil when none is under way
	// at is where to read the list of changes from, and listed when the read
	// that gave it began.
	at      store.Cursor
	listed  time.Time
	refused int
	// ended is when the last load did, which took that long, and rest how long
	// to wait after it. overdue is set while a load waits for that: the list
	// is not followed then, and level stands still.
	ended   time.Time
	took    time.Duration
	rest    func(took time.Duration) time.Duration
	overdue bool
	// loads and behind count the loads that ended, as Kept does.
	loads, behind int
	// asked is when the owners of all hops were last asked for, and sure when
	// they were last known.
	asked, sure time.Time
	// failing is set from a read that fails until a turn without one.
	failing bool
	checks  checks
}

// load is a load under way. It reads every hop named, then every hop noted
// meanwhile, once each: two sets that do not grow, ahead of whatever is
// noted later.
//
// When the list asks for a load during one, that one starts over, once. Asked
// again it goes on blind: it notes no more, and what it gives is as old as the
// last read of the list. The next read either says what changed since, or asks
// for another load.
type load struct {
	start         time.Time
	named, second bool
	blind, over   bool
	// lost is how long reads that failed have held it back.
	lost time.Duration
	// stuck are the hops that could not be read before it.
	stuck []store.HopRef
	// left holds the hops of the pass still to be read, which all wait.
	left map[store.HopRef]struct{}
}

func newKeeper(s *Source, log *slog.Logger) *keeper {
	return &keeper{s: s, log: log, queue: newQueue(), rest: rest}
}

// turn reads the list of changes when due, then the front of the queue. It
// reports whether every read succeeded.
func (k *keeper) turn(ctx context.Context, due bool) bool {
	if due {
		there := k.list(ctx)
		k.confirm(ctx, there)
		if !there {
			return false
		}
	}
	ok := k.name(ctx) && k.read(ctx) && k.check(ctx)
	if ok && k.failing {
		k.failing = false
		k.log.Info("the store is read again")
	}
	return ok
}

// fail logs the first of a row of failures.
func (k *keeper) fail(ctx context.Context, err error) {
	if !k.failing && ctx.Err() == nil {
		k.failing = true
		k.log.Warn("the store cannot be read, and what was read before stays shown", "err", err)
	}
}

// list reads the list of changes and queues the hops it names.
func (k *keeper) list(ctx context.Context) bool {
	start, at := k.s.now(), k.at
	if k.load != nil && k.load.blind || k.overdue {
		at = "" // which only tells whether the store is there
	}
	hops, next, whole, err := k.s.st.Changed(ctx, at)
	switch {
	case at == "":
	case err == nil:
		k.refused = 0
	default:
		if k.refused++; k.refused < refusals {
			break
		}
		start = k.s.now()
		if hops, next, whole, err = k.s.st.Changed(ctx, ""); err == nil {
			k.log.Warn("the list of changes cannot be read, so every hop is read instead")
			if k.load != nil {
				k.load.blind = true
			}
		}
	}
	if err != nil {
		k.queue.same()
		k.fail(ctx, err)
		return false
	}
	if whole {
		since := start.Sub(k.ended)
		switch old := k.load; {
		case old == nil:
			if k.overdue = since >= 0 && since < k.rest(k.took); !k.overdue {
				k.begin(&load{start: start}, start, next)
				return true
			}
		case !old.blind && !old.over:
			k.begin(&load{start: old.start, over: true, stuck: old.stuck, lost: old.lost}, start, next)
			return true
		default:
			old.blind = true
		}
	}
	for _, h := range k.queue.smaller() {
		k.log.Error("a hop cannot be read, and its changes are not shown", "hop", graph.ID(h))
		if k.load != nil {
			delete(k.load.left, h)
		}
	}
	if k.load != nil && k.load.blind || k.overdue {
		return true
	}
	// A change noted now may be as old as the read before.
	for _, h := range hops {
		k.queue.add(h, k.listed)
	}
	k.at, k.listed = next, start
	return true
}

// begin starts l, from the read of the list made at listed.
func (k *keeper) begin(l *load, listed time.Time, at store.Cursor) {
	k.log.Info("reading every hop of the store")
	l.left, l.stuck = map[store.HopRef]struct{}{}, append(l.stuck, k.queue.unread()...)
	k.at, k.listed = at, listed
	k.queue, k.graph, k.load = newQueue(), graph.New(k.s.rules), l
}

// rest is how long to wait after a load that took this long.
func rest(took time.Duration) time.Duration { return max(restLeast, restTimes*took) }

// confirm hides the hops drawn that have another owner by now, whatever keeps
// them from being read: a load under way, many changes that wait, or a read
// that fails. there says whether the list of changes was read just now.
func (k *keeper) confirm(ctx context.Context, there bool) {
	now, drawn := k.s.now(), k.s.drawn.Load()
	if drawn == nil {
		return
	}
	if since := now.Sub(k.asked); since < 0 || since >= ownersEvery {
		k.asked = now
		owners, err := k.s.st.Owners(ctx)
		if err == nil {
			k.sure = now
			k.withhold(ctx, there, drawn.graph.NotOf(owners))
			return
		}
		k.fail(ctx, err)
	}
	if now.Sub(k.sure) < unsureFor {
		return
	}
	stuck := k.queue.unread()
	if k.load != nil {
		stuck = append(stuck, k.load.stuck...)
	}
	if drawn.graph.Remove(stuck) {
		k.s.changed()
	}
}

// withhold hides hops until they are read again.
func (k *keeper) withhold(ctx context.Context, there bool, hops []store.HopRef) {
	if !k.s.drawn.Load().graph.Remove(hops) {
		return
	}
	k.s.changed()
	if k.load != nil {
		return
	}
	// Read after the owners, the list names whatever changed before.
	told := there && k.list(ctx) && !k.overdue
	if k.load != nil {
		return
	}
	for _, r := range hops {
		if !k.queue.holds(r) {
			if told {
				k.log.Error(notAsRecorded, "hop", graph.ID(r))
			}
			k.queue.add(r, k.listed)
		}
	}
}

// name queues every hop at the start of a load, in one order for the same
// hops, datasets first: a job then finds its datasets held.
func (k *keeper) name(ctx context.Context) bool {
	if k.load == nil || k.load.named {
		return true
	}
	owners, err := k.s.st.Owners(ctx)
	if err != nil {
		k.fail(ctx, err)
		return false
	}
	for _, r := range slices.SortedFunc(maps.Keys(owners), store.CompareHops) {
		k.queue.add(r, k.listed)
		k.load.left[r] = struct{}{}
	}
	if k.first() {
		k.graph.Name(owners, k.s.topic)
	}
	k.load.named = true
	return true
}

// read reads what the queue gives, applies it as one change, and shows
// it.
func (k *keeper) read(ctx context.Context) bool {
	portions := k.queue.take(k.s.now())
	refs, limits := make([][]store.HopRef, len(portions)), make([]time.Duration, len(portions))
	for i, p := range portions {
		limits[i] = given(p)
		for _, w := range p {
			refs[i] = append(refs[i], w.hop)
		}
	}
	start, within := k.s.now(), ctx
	if k.first() {
		var cancel context.CancelFunc
		within, cancel = context.WithTimeout(ctx, max(patience-k.load.lost, time.Second))
		defer cancel()
	}
	answers, errs := k.hops(within, refs, judgedRuns, limits)
	if ctx.Err() != nil {
		return false
	}
	ok := true
	var read []store.HopRef
	var got []store.Hops
	failed := make([]bool, len(portions))
	for i, err := range errs {
		if err != nil {
			failed[i] = true
			if portions[i][0].alone < triesAlone {
				ok = false
				k.fail(ctx, err)
			}
			continue
		}
		read, got = append(read, refs[i]...), append(got, answers[i])
	}
	k.queue.done(portions, failed, k.s.now())
	if len(read) > 0 {
		k.graph.Apply(read, merge(got))
	}
	if k.load != nil && slices.Contains(failed, true) {
		// The turn after one that failed waits for the next tick.
		k.load.lost += max(0, k.s.now().Sub(start)) + every
	}
	k.show(ctx, read)
	k.tell()
	return ok
}

// tell leaves the figures that Kept gives.
func (k *keeper) tell() {
	n := Kept{Loads: k.loads, Behind: k.behind, Took: k.took, Unread: len(k.queue.unread())}
	if d := k.s.drawn.Load(); d != nil {
		n.Level = d.level
	}
	if k.load != nil && len(k.load.stuck) > 0 {
		refs := map[store.HopRef]struct{}{}
		for _, r := range append(k.queue.unread(), k.load.stuck...) {
			refs[r] = struct{}{}
		}
		n.Unread = len(refs)
	}
	k.s.kept.Store(&n)
}

// first reports whether the load under way is the first, before which nothing
// is drawn.
func (k *keeper) first() bool { return k.load != nil && k.s.drawn.Load() == nil }

// outline ends the first load without the hops it has not read: each is held
// by its row and its edges, or by its name and its team when those cannot be
// read either, and still waits in the queue. It reports whether the owners
// could be read, without which the load goes on.
func (k *keeper) outline(ctx context.Context) bool {
	k.queue.setApart(k.load.left)
	refs := k.queue.unread()
	if len(refs) == 0 {
		return true
	}
	within, cancel := context.WithTimeout(ctx, outlineWithin)
	defer cancel()
	now := k.s.now()
	owners, err := k.s.st.Owners(within)
	if err != nil {
		k.fail(ctx, err)
		return false
	}
	k.sure = now
	portions := split(refs)
	answers, errs := k.hops(within, portions, 0, nil)
	for i, p := range portions {
		if errs[i] == nil {
			k.graph.Outline(p, answers[i])
		}
	}
	// One named for another team since the load began stays hidden until read.
	k.graph.Remove(slices.DeleteFunc(k.graph.NotOf(owners), func(r store.HopRef) bool { return !k.queue.holds(r) }))
	k.log.Warn("some hops could not be read in time, and are shown as not read yet", "hops", len(refs))
	return true
}

// hops makes one read of the store for each of refs, a few at once, with up
// to runs of each job's. limits, when there are any, say how long each may
// take, 0 being as long as the store lets it.
func (k *keeper) hops(ctx context.Context, refs [][]store.HopRef, runs int, limits []time.Duration) ([]store.Hops, []error) {
	answers, errs := make([]store.Hops, len(refs)), make([]error, len(refs))
	free := make(chan struct{}, readers)
	var wg sync.WaitGroup
	for i := range refs {
		free <- struct{}{}
		wg.Go(func() {
			defer func() { <-free }()
			ctx := ctx
			if limits != nil && limits[i] > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, limits[i])
				defer cancel()
			}
			answers[i], errs[i] = k.s.st.Hops(ctx, refs[i], runs)
			k.s.sort(answers[i].Datasets)
		})
	}
	wg.Wait()
	return answers, errs
}

// merge joins answers. An edge between hops of two of them is in both.
func merge(answers []store.Hops) store.Hops {
	if len(answers) == 1 {
		return answers[0]
	}
	type key struct {
		job, dataset lineage.Ref
		access       store.Access
	}
	all := store.Hops{Runs: map[lineage.Ref][]store.JobRun{}, Teams: map[store.HopRef]string{}}
	at := map[key]int{}
	for _, h := range answers {
		all.Datasets, all.Jobs = append(all.Datasets, h.Datasets...), append(all.Jobs, h.Jobs...)
		maps.Copy(all.Runs, h.Runs)
		for r, team := range h.Teams {
			if old, ok := all.Teams[r]; ok && old != team {
				team = "" // nobody's, so that no edge counts for either
			}
			all.Teams[r] = team
		}
		for _, e := range h.Edges {
			k := key{e.Job, e.Dataset, e.Access}
			if i, ok := at[k]; !ok {
				at[k] = len(all.Edges)
				all.Edges = append(all.Edges, e)
			} else if e.LastSeen.After(all.Edges[i].LastSeen) {
				all.Edges[i] = e
			}
		}
	}
	return all
}

// show gives viewers the graph once no load is under way, with the hops
// read applied, and tells of it.
func (k *keeper) show(ctx context.Context, read []store.HopRef) {
	loaded := false
	if k.load != nil {
		over := k.pass(read)
		if k.first() && (over || k.load.lost >= patience) {
			over = k.outline(ctx)
		}
		if !over {
			return
		}
		loaded = true
		if old := k.s.drawn.Load(); old != nil {
			k.graph.Copy(old.graph, k.queue.unread())
		}
		k.ended = k.s.now()
		k.took = max(0, k.ended.Sub(k.load.start))
		if k.load.blind {
			k.behind++
		} else {
			k.loads++
		}
		k.load = nil
		// The new graph may have been read a while ago.
		k.asked = time.Time{}
		k.checks.start()
		k.log.Info("every hop of the store is read")
	}
	level := k.queue.since(k.listed)
	if old := k.s.drawn.Load(); old != nil && level.Before(old.level) {
		level = old.level // the clock went back
	}
	k.s.drawn.Store(&drawn{k.graph, level})
	if loaded || len(read) > 0 {
		k.s.changed()
	}
}

// pass counts read as read, and reports whether the load is over.
func (k *keeper) pass(read []store.HopRef) bool {
	for _, r := range read {
		delete(k.load.left, r)
	}
	if len(k.load.left) == 0 && !k.load.second {
		k.load.second = true
		for _, w := range slices.Concat(k.queue.fresh, k.queue.tried) {
			k.load.left[w.hop] = struct{}{}
		}
	}
	return len(k.load.left) == 0
}
