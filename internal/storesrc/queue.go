// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc

import (
	"slices"
	"time"

	"github.com/aimd54/saravus/internal/store"
)

const (
	// One read of the store names up to portionHops hops, of which up to
	// portionJobs are jobs. readers of them are made at once.
	portionJobs = 250
	portionHops = 2500
	readers     = 4
	// again is how many of these may be of hops whose last read failed, while
	// others wait.
	again = readers / 2
	// A hop that fails this often on its own is stuck. One of those is tried
	// every stuckEvery, until one is read.
	triesAlone = 3
	stuckEvery = time.Minute
	// A read of n hops of a portion that failed is given n times readEach, but
	// at least readLeast and at most readMost, which is what the store gives
	// any read. So finding the hops that cannot be read takes a time that
	// follows how many are searched.
	readEach  = 20 * time.Millisecond
	readLeast = 250 * time.Millisecond
	readMost  = 5 * time.Second
)

// waiting is a hop to read.
type waiting struct {
	hop store.HopRef
	// since is a time when nothing was known to have changed it.
	since time.Time
	// most is how many hops may be read with it, itself included; 0 is any
	// number.
	most int
	// cut is the size of the portion it was last read in, which failed.
	cut int
	// alone counts the times it failed on its own.
	alone int
	// apart is set once it is drawn as not read yet.
	apart bool
}

// queue is the hops to read, each once.
type queue struct {
	// fresh are those not read yet, in the order they were noted, tried those
	// whose last read failed, slow those that failed on their own, and stuck
	// those that are stuck.
	fresh, tried, slow, stuck []waiting
	in                        map[store.HopRef]struct{}
	// took is how many of each are in the portions of the last take, at the
	// front.
	took struct{ fresh, tried, slow, stuck int }
	// probe is when to try a stuck hop next.
	probe time.Time
}

func newQueue() *queue { return &queue{in: map[store.HopRef]struct{}{}} }

// add puts hop at the back. One that waits already keeps its place.
func (q *queue) add(hop store.HopRef, since time.Time) {
	if !q.holds(hop) {
		q.in[hop] = struct{}{}
		q.fresh = append(q.fresh, waiting{hop: hop, since: since})
	}
}

func (q *queue) holds(hop store.HopRef) bool {
	_, ok := q.in[hop]
	return ok
}

// idle reports whether only stuck hops wait.
func (q *queue) idle() bool { return len(q.fresh)+len(q.tried)+len(q.slow) == 0 }

// unread are the stuck hops and those set apart.
func (q *queue) unread() []store.HopRef {
	var refs []store.HopRef
	for _, w := range q.stuck {
		refs = append(refs, w.hop)
	}
	for _, some := range [][]waiting{q.fresh, q.tried, q.slow} {
		for _, w := range some {
			if w.apart {
				refs = append(refs, w.hop)
			}
		}
	}
	return refs
}

// setApart sets the hops of left apart. They wait as before.
func (q *queue) setApart(left map[store.HopRef]struct{}) {
	for _, some := range [][]waiting{q.fresh, q.tried, q.slow} {
		for i := range some {
			if _, ok := left[some[i].hop]; ok {
				some[i].apart = true
			}
		}
	}
}

// since is when the oldest change that waits could have been made, or now
// when none does. Those of stuck hops and of those set apart do not count.
func (q *queue) since(now time.Time) time.Time {
	if i := slices.IndexFunc(q.fresh, func(w waiting) bool { return !w.apart }); i >= 0 {
		now = q.fresh[i].since
	}
	for _, w := range slices.Concat(q.tried, q.slow) {
		if !w.apart && w.since.Before(now) {
			now = w.since
		}
	}
	return now
}

// take gives the hops to read next, in portions. They stay in the queue until
// done. Those that failed on their own wait until no portion is searched for
// such hops, so that however many they are the others are read first.
func (q *queue) take(now time.Time) [][]waiting {
	free := readers
	var stuck [][]waiting
	if len(q.stuck) > 0 && !now.Before(q.probe) {
		stuck = [][]waiting{q.stuck[:1]}
		free--
	}
	most := free
	if len(q.fresh) > 0 {
		most = again
	}
	tried, nt := cutUp(q.tried, most)
	slow, ns := [][]waiting(nil), 0
	if nt == 0 {
		slow, ns = cutUp(q.slow, most)
	}
	fresh, nf := cutUp(q.fresh, free-min(most, len(tried)+len(slow)))
	q.took.fresh, q.took.tried, q.took.slow, q.took.stuck = nf, nt, ns, len(stuck)
	return slices.Concat(tried, slow, fresh, stuck)
}

// given is how long a read of p may take, 0 when the store decides.
func given(p []waiting) time.Duration {
	if slices.ContainsFunc(p, func(w waiting) bool { return w.most == 0 || w.alone > 0 }) {
		return 0
	}
	return min(readMost, max(readLeast, time.Duration(len(p))*readEach))
}

// cutUp cuts the front of items into portions, which hold taken hops: n of
// them, and more while all may be read in the time of n whole ones.
func cutUp(items []waiting, n int) (portions [][]waiting, taken int) {
	left := time.Duration(n) * readMost
	for n > 0 && left > 0 && taken < len(items) {
		jobs, size, most := 0, 0, portionHops
		for _, w := range items[taken:] {
			if w.hop.Kind == store.JobHop {
				jobs++
			}
			if w.most > 0 {
				most = min(most, w.most)
			}
			if size > 0 && (size >= most || jobs > portionJobs) {
				break
			}
			size++
		}
		p := items[taken : taken+size]
		takes := given(p)
		if takes == 0 {
			takes = readMost
		}
		if takes > left {
			break
		}
		left -= takes
		portions = append(portions, p)
		taken += size
	}
	return portions, taken
}

// done removes the portions of the last take that were read. The hops of the
// others go behind those tried before.
func (q *queue) done(portions [][]waiting, failed []bool, now time.Time) {
	var kept, stuck []waiting
	for i, p := range portions {
		isStuck := i >= len(portions)-q.took.stuck
		if isStuck {
			q.probe = time.Time{}
		}
		for _, w := range p {
			switch {
			case !failed[i]: //nolint:gosec // G602: failed has one entry for each portion
				delete(q.in, w.hop)
			case isStuck:
				stuck, q.probe = append(stuck, w), now.Add(stuckEvery)
			default:
				w.cut = len(p)
				kept = append(kept, w)
			}
		}
	}
	clear(q.fresh[:q.took.fresh])
	q.fresh = q.fresh[q.took.fresh:]
	q.tried, q.slow = slices.Concat(q.tried[q.took.tried:], kept), q.slow[q.took.slow:]
	q.stuck = slices.Concat(q.stuck[q.took.stuck:], stuck)
}

// smaller makes each portion that failed four, after the store has shown it
// is there. It returns the hops that are stuck from now on.
func (q *queue) smaller() (stuck []store.HopRef) {
	kept := q.tried[:0]
	for _, w := range q.tried {
		if w.cut > 0 {
			w.most = (w.cut + 3) / 4
			if w.cut == 1 {
				w.alone++
			}
			w.cut = 0
		}
		switch {
		case w.alone >= triesAlone:
			q.stuck, stuck = append(q.stuck, w), append(stuck, w.hop)
		case w.alone > 0:
			q.slow = append(q.slow, w)
		default:
			kept = append(kept, w)
		}
	}
	clear(q.tried[len(kept):])
	q.tried = kept
	return stuck
}

// same forgets which portions failed: the store was not there.
func (q *queue) same() {
	for i := range q.tried {
		q.tried[i].cut = 0
	}
}
