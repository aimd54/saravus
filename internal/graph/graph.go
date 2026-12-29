// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package graph holds the recorded hops and edges in an index, and draws
// from it the part a viewer sees around one hop. What a viewer sees is
// decided here: a hidden hop leaves it only as a box that names its team,
// or as a link of a dataset the viewer sees. It writes no text and reads no
// store, no service and no clock.
package graph

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

// Graph is the recorded hops and edges. It is safe for use by many at once.
type Graph struct {
	rules health.Rules

	mu sync.RWMutex
	// slots holds the hops. An edge names its ends by their place in it.
	slots []slot
	free  []int32 // slots without a hop
	refs  map[store.HopRef]int32
	ids   map[hopID]int32
	// applied counts the calls of Apply.
	applied uint64
	// changed is what changed since the last TakeChanged.
	changed Changed

	work sync.Pool // of *scratch
}

// slot is one hop with its edges, those feeding it and those it feeds, each
// in the store's order.
type slot struct {
	*node
	in, out []end
	// named is the last Apply that named the hop, and held the last one that
	// gave its row.
	named, held uint64
	// moreIn and moreOut count the edges about to be added.
	moreIn, moreOut int
}

// node is what is recorded of a hop but its edges. It is never changed once
// made: Apply puts another in its place.
type node struct {
	id      hopID
	ref     store.HopRef
	team    string
	first   time.Time
	dataset *store.Dataset // one of the two is set
	job     *store.Job
	judged  // of job
	// schedulers are the other jobs whose runs gave those of job a schedule,
	// each with the team it had when they were read.
	// alone is what the runs of job say without it, nil when there are none.
	schedulers []scheduler
	alone      *judged
	// bare is set while only the hop's name and team are known.
	bare bool
}

type scheduler struct {
	job  lineage.Ref
	team string
}

// judged is what is known of a job, and what its state and those of the
// tables it writes follow from: it is late after late, its tables are after
// due, and both are never when they never are.
type judged struct {
	facts        health.Job // without a name
	failed, rows bool
	late, due    int64
}

// end is an edge as seen from one of its two hops.
type end struct {
	to int32
	// fades is the instant after which the edge is not drawn.
	fades       int64
	first, last time.Time
	// unread is set while the runs of its job are not known. They can make
	// it fade later than fades, never sooner.
	unread bool
}

// New returns an empty graph whose hops are judged by rules.
func New(rules health.Rules) *Graph {
	g := &Graph{rules: rules, refs: map[store.HopRef]int32{}, ids: map[hopID]int32{}}
	g.work.New = func() any { return new(scratch) }
	return g
}

// idBytes is how many bytes of its hash a hop ID holds.
const idBytes = 16

// hopID is a hop ID before it is written: d or j, and the hash.
type hopID struct {
	kind byte
	hash [idBytes]byte
}

func idOf(r store.HopRef) hopID {
	id := hopID{kind: 'd'}
	if r.Kind == store.JobHop {
		id.kind = 'j'
	}
	sum := sha256.Sum256([]byte(r.Namespace + "\x00" + r.Name))
	copy(id.hash[:], sum[:])
	return id
}

func (id hopID) String() string {
	return string(id.kind) + "-" + hex.EncodeToString(id.hash[:])
}

// parseID reads what String writes, and nothing else.
func parseID(s string) (hopID, bool) {
	var id hopID
	if len(s) != 2+2*idBytes || s[0] != 'd' && s[0] != 'j' {
		return id, false
	}
	id.kind = s[0]
	if _, err := hex.Decode(id.hash[:], []byte(s[2:])); err != nil {
		return id, false
	}
	return id, id.String() == s
}

// ID is a hop's ID: d for a dataset or j for a job, a dash, and the first
// 128 bits of the SHA-256 of the namespace, a zero byte and the name, in
// hexadecimal.
func ID(r store.HopRef) string { return idOf(r).String() }

func jobRef(r lineage.Ref) store.HopRef     { return store.HopRef{Kind: store.JobHop, Ref: r} }
func datasetRef(r lineage.Ref) store.HopRef { return store.HopRef{Kind: store.DatasetHop, Ref: r} }

// never is an instant that does not come.
const never = math.MaxInt64

var earliest, latest = time.Unix(0, math.MinInt64), time.Unix(0, math.MaxInt64)

// instant is t in nanoseconds since 1970. One too far away to be written so
// is the first or the last that can.
func instant(t time.Time) int64 {
	switch {
	case t.Before(earliest):
		return math.MinInt64
	case t.After(latest):
		return math.MaxInt64
	}
	return t.UnixNano()
}

// after is the instant at, or never when ok is false.
func after(at time.Time, ok bool) int64 {
	if !ok {
		return never
	}
	return instant(at)
}
