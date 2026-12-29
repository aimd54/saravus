// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package store records lineage: datasets, jobs, the edges between them,
// runs, and recent raw events. Postgres holds it in production; an
// in-memory store with the same behaviour serves tests. Both are held to
// the contract suite in storetest.
//
// Recording follows event time, never arrival: a run's outcome is its
// latest FAIL or ABORT, or without one its latest COMPLETE, and every
// LastSeen is the latest event time seen, for a job or a dataset the minute
// of it. An older event arriving later changes nothing it would undo, and
// recording the same events again, in any order, gives the same rows.
//
// Events with the same time that disagree are settled by what they say, and
// so are events of the same minute on a dataset's team and topic. A
// FAIL counts over an ABORT, and either over a COMPLETE; a dataset's team
// over none; any value over an absent one; and otherwise the greatest
// value, text in byte order. Values that belong together come from one
// event: a dataset's team and topic, a job's kind and integration, a run's
// outcome, error and rows, a run's parent and that parent's job.
//
// A run is its job and its ID: two jobs may each have a run under one ID. A
// parent is found the same way, and one named without its job's name leads to
// no run.
//
// Two facts are fixed by the event recorded first, whatever its time: a
// job's team, and the sender that recorded it when that one is listed. Only a
// job whose team is unowned gains one, once, from the first event of its own
// sender, still listed, that names one.
//
// Prune removes what is older than a Retention, but never what a journey is
// drawn from: the KeptRuns newest runs of each job, a run that another one
// names as its parent, and a stream whose newest run has not ended, with its
// edges and datasets.
package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
)

var (
	// ErrClaimed reports an event for a job another team owns, or for an
	// unowned job another sender recorded.
	ErrClaimed = errors.New("the job belongs to another team or sender")
	// ErrInvalid reports an event with a value no store can hold.
	ErrInvalid = errors.New("the event cannot be recorded")
	// ErrUnavailable reports a store that cannot be reached.
	ErrUnavailable = errors.New("the store cannot be reached")
	// ErrFull reports an event that found too many others waiting.
	ErrFull = errors.New("too many events wait to be recorded")
	// ErrLocked reports a migration that let go of its wait for a table. Tried
	// again, it can be applied.
	ErrLocked = errors.New("another session holds a table that a migration changes")
	// ErrBusy reports an event that other transactions kept from being saved.
	// Sent again, it can be.
	ErrBusy = errors.New("other changes to the store kept the event from being recorded")
	// ErrNoSpace reports a store whose disk is full.
	ErrNoSpace = errors.New("the store's disk is full")
	// ErrPruning reports a store that another process prunes at the moment.
	ErrPruning = errors.New("another process is pruning the store")
)

// Retention is how long what is recorded is kept. The package comment says
// what stays for longer.
type Retention struct {
	// Events is for raw events, which go a day at a time, once all of it was
	// received longer ago. 0 keeps none.
	Events time.Duration
	// Runs is for runs, since they started and ended.
	Runs time.Duration
	// Hops is for jobs, datasets and edges, since an event last named them.
	Hops time.Duration
}

// Day is the day of t in UTC.
func Day(t time.Time) time.Time { return t.UTC().Truncate(24 * time.Hour) }

// EventsFrom is the first day whose raw events stay, or none.
func (r Retention) EventsFrom(now time.Time) (day time.Time, none bool) {
	return Day(now.Add(-r.Events)), r.Events == 0
}

const (
	// JudgedRuns is how many of a job's outermost runs its state is read
	// from: three times those a cadence is learned from.
	JudgedRuns = 42
	// ReadPerRun is how many runs AllJobRuns and Hops read for each one they
	// return, since some are parts of others.
	ReadPerRun = 2
	// KeptRuns is how many of a job's newest runs Prune leaves, whatever
	// their age: those its state is read from.
	KeptRuns = ReadPerRun * JudgedRuns
)

// JobKind is how a job is drawn.
type JobKind string

const (
	Batch     JobKind = "batch"
	Stream    JobKind = "stream"
	Dashboard JobKind = "dashboard"
)

// Access is what a job does to a dataset.
type Access string

const (
	Reads  Access = "reads"
	Writes Access = "writes"
)

// Outcome is how a run ended; Running until a terminal event arrives.
type Outcome string

const (
	Running   Outcome = ""
	Completed Outcome = "complete"
	Failed    Outcome = "fail"
	Aborted   Outcome = "abort"
)

// Record is one accepted event, ready to apply. Intake builds it from the
// event, the sender and the ownership rules.
type Record struct {
	// Key is the event's deduplication key.
	Key        string
	ReceivedAt time.Time
	// Time is the event's own time.
	Time time.Time
	// Sender names the token's issuer and subject.
	Sender string
	// Listed reports a sender the configuration lets act for many teams.
	Listed bool
	// Team is the team the event is sent for, which owns Job;
	// owner.Unowned when the sender names none.
	Team string
	Raw  []byte
	// Job is nil for a dataset event.
	Job *JobClaim
	// Datasets lists every dataset the event names, with Team and Topic
	// set; their times are ignored, Time is used.
	Datasets []Dataset
	// Edges join Job to some of Datasets.
	Edges []EdgeClaim
	// Run is set for a run event.
	Run *RunUpdate
}

// Recorded is what became of one event: what Record returns for it.
type Recorded struct {
	Stored bool
	Err    error
}

// Check refuses, with ErrInvalid, what Postgres cannot hold: a job or
// dataset whose name lineage.Ref.Check refuses, and text that has a NUL or
// is not UTF-8.
func (r Record) Check() error {
	text := []string{r.Sender}
	var refs []lineage.Ref
	if r.Job != nil {
		refs = append(refs, r.Job.Ref)
		text = append(text, r.Job.Integration)
	}
	for _, d := range r.Datasets {
		refs = append(refs, d.Ref)
	}
	if r.Run != nil {
		text = append(text, r.Run.Parent, r.Run.ParentJob.Namespace, r.Run.ParentJob.Name, r.Run.Error, r.Run.EngineID)
	}
	for _, ref := range refs {
		if err := ref.Check(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalid, err)
		}
	}
	for _, s := range text {
		if strings.ContainsRune(s, 0) || !utf8.ValidString(s) {
			return fmt.Errorf("%w: it holds a NUL character, or text that is not UTF-8", ErrInvalid)
		}
	}
	return nil
}

// JobSender is the sender a job first recorded by r keeps: r's when it is
// listed, and none otherwise.
func (r Record) JobSender() string {
	if r.Listed {
		return r.Sender
	}
	return ""
}

// MayWrite reports whether r may write to a job of team that keeps sender:
// r is for that team, or r comes from that sender, still listed, and one of
// the two teams is unowned. An unowned job is nobody's, so naming no team
// is not enough, and an empty sender matches none.
func (r Record) MayWrite(team, sender string) bool {
	if team == r.Team && team != owner.Unowned {
		return true
	}
	return sender != "" && sender == r.JobSender() && (team == owner.Unowned || r.Team == owner.Unowned)
}

// JobClaim is the job an event names, as described by that event. Kind
// and Integration are empty when the event gives no job type, and the job
// then keeps what it had: a batch job until an event says otherwise.
type JobClaim struct {
	lineage.Ref
	Kind        JobKind
	Integration string
}

// EdgeClaim is one dataset the event's job reads or writes.
type EdgeClaim struct {
	Dataset lineage.Ref
	Access  Access
}

// RunUpdate is what a run event says about its run.
type RunUpdate struct {
	ID   string
	Type lineage.Type
	// Parent is the ID of the run above, and ParentJob that run's job, zero
	// when the event names none. A run is found by both.
	Parent       string
	ParentJob    lineage.Ref
	Error        string
	NominalStart *time.Time
	Rows         *int64
	// EngineID is the engine's own ID for the run, written as the function
	// EngineID does; empty when the event gives none.
	EngineID string
}

// Minute is the start of the minute t falls in.
func Minute(t time.Time) time.Time { return t.UTC().Truncate(time.Minute) }

// Dataset is a recorded dataset. FirstSeen is exact, LastSeen a minute.
type Dataset struct {
	lineage.Ref
	Team string
	// Topic is whether the namespace is Kafka's. web goes by it for a dataset
	// that no kind in its configuration covers.
	Topic               bool
	FirstSeen, LastSeen time.Time
}

// TopicByName reports whether a dataset's namespace is Kafka's.
func TopicByName(r lineage.Ref) bool { return strings.HasPrefix(r.Namespace, "kafka://") }

// Job is a recorded job. Team is fixed by the first event, or when that one
// named none, by the first from its sender that did. FirstSeen is exact,
// LastSeen a minute.
type Job struct {
	lineage.Ref
	Team                string
	Kind                JobKind
	Integration         string
	FirstSeen, LastSeen time.Time
}

// Edge records that a job reads or writes a dataset.
type Edge struct {
	Job, Dataset        lineage.Ref
	Access              Access
	FirstSeen, LastSeen time.Time
}

// CompareEdges orders edges by when they were first seen, then by the text
// of their job and of their dataset, then by access, in byte order.
func CompareEdges(a, b Edge) int {
	return cmp.Or(a.FirstSeen.Compare(b.FirstSeen), CompareText(a.Job, b.Job), CompareText(a.Dataset, b.Dataset), cmp.Compare(a.Access, b.Access))
}

// CompareText orders names by their String, which is not the order of the
// namespaces and then the names when one of them holds a slash.
func CompareText(a, b lineage.Ref) int {
	if a.Namespace == b.Namespace {
		return cmp.Compare(a.Name, b.Name)
	}
	return cmp.Compare(a.String(), b.String())
}

// Run is a recorded run, known by its job and its ID. Outcome, End, Error and
// Rows come from the same terminal event: the latest FAIL or ABORT, or
// without one the latest COMPLETE. Parent and ParentJob come from the latest
// event giving a parent, and NominalStart and EngineID each from the latest
// giving one. The package comment says how events with the same time are
// settled.
type Run struct {
	ID           string
	Job          lineage.Ref
	Parent       string
	ParentJob    lineage.Ref
	Start, End   *time.Time
	Outcome      Outcome
	Error        string
	NominalStart *time.Time
	Rows         *int64
	EngineID     string
}

// MaxParents is how many runs JobRuns climbs above a run.
const MaxParents = 10

// JobRun is one run of a job, with what the runs above it say.
type JobRun struct {
	Run
	// Scheduled is the nominal start of the run, or of the nearest run
	// above it that has one.
	Scheduled *time.Time
	// ScheduledJob is the job whose run gave Scheduled, which another team
	// may own; zero without a schedule.
	ScheduledJob lineage.Ref
	// Reason is the error of a run that failed, or of the nearest run
	// above it that has one. It is empty for a run that did not fail.
	Reason string
	// ReasonJob is the job whose run gave Reason, which another team may
	// own; zero without a reason. ReasonTeam is the team that owned it when
	// the reason was read.
	ReasonJob  lineage.Ref
	ReasonTeam string
}

// Graph is every recorded dataset, job and edge.
type Graph struct {
	Datasets []Dataset
	Jobs     []Job
	Edges    []Edge
}

// HopKind tells a job from a dataset of the same name.
type HopKind string

const (
	JobHop     HopKind = "job"
	DatasetHop HopKind = "dataset"
)

// HopRef names one job or dataset.
type HopRef struct {
	Kind HopKind
	lineage.Ref
}

// CompareHops orders hops by kind, namespace and name, in byte order.
func CompareHops(a, b HopRef) int {
	return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
}

// Hops is the part of a graph around some hops, with the runs of the jobs
// among them.
type Hops struct {
	Graph
	Runs map[lineage.Ref][]JobRun
	// Teams are the owners of the hops at both ends of Edges, and of the jobs
	// that gave Runs a schedule.
	Teams map[HopRef]string
}

// Others are the hops that h.Teams gives the owners of, each once.
func (h Hops) Others() []HopRef {
	var refs []HopRef
	seen := make(map[HopRef]bool, len(h.Edges))
	add := func(r HopRef) {
		if !seen[r] {
			seen[r] = true
			refs = append(refs, r)
		}
	}
	for _, e := range h.Edges {
		add(HopRef{JobHop, e.Job})
		add(HopRef{DatasetHop, e.Dataset})
	}
	for _, runs := range h.Runs {
		for _, r := range runs {
			if r.Scheduled != nil {
				add(HopRef{JobHop, r.ScheduledJob})
			}
		}
	}
	return refs
}

// Cursor is a place in a store's list of changes. Only the store that gave
// it reads it; the zero one stands before everything.
type Cursor string

// Event is one raw event as received.
type Event struct {
	Key        string
	ReceivedAt time.Time
	Time       time.Time
	Sender     string
	Team       string
	Raw        []byte
}

// Pruned counts what Prune removed.
type Pruned struct {
	// EventDays counts days of raw events, which go whole.
	EventDays, Runs, Edges, Jobs, Datasets int64
}

// Reader reads parts of what is recorded.
type Reader interface {
	// JobRuns returns a job's outermost runs, newest first, at most limit:
	// a run below another run of the same job is a part of that run, and
	// is left out.
	JobRuns(ctx context.Context, job lineage.Ref, limit int) ([]JobRun, error)
	// Hops returns the named hops, the edges at either end of them, and
	// what AllJobRuns returns for the named jobs, in one read. A hop that
	// is not recorded is absent. With a limit of 0 no run is looked for.
	Hops(ctx context.Context, refs []HopRef, limit int) (Hops, error)
	// Teams returns the owners of the named hops. A hop that is not
	// recorded is absent.
	Teams(ctx context.Context, refs []HopRef) (map[HopRef]string, error)
}

// Store is where lineage is recorded.
type Store interface {
	Reader
	// Read calls f with a Reader whose reads all see the store at one
	// moment. The Reader is not used after f returns, and f does not use the
	// Store.
	Read(ctx context.Context, f func(ctx context.Context, r Reader) error) error
	// Record applies one accepted event. It reports false, changing
	// nothing, for an event whose Key is already recorded, ErrInvalid
	// for one Record.Check refuses, and ErrClaimed before anything else
	// for an event that may not write to its job.
	Record(ctx context.Context, r Record) (bool, error)
	// RecordAll applies events in the order given and says what became of
	// each. It leaves the rows and gives the answers that Record would for
	// one after the other, whatever the events around each. Events that
	// cannot be saved for no fault of their own may take others with them.
	RecordAll(ctx context.Context, rs []Record) []Recorded
	// Graph returns every dataset, job and edge, each list ordered by
	// FirstSeen, then namespace, then name.
	Graph(ctx context.Context) (Graph, error)
	// Runs returns a job's runs, newest first, at most limit.
	Runs(ctx context.Context, job lineage.Ref, limit int) ([]Run, error)
	// AllJobRuns returns what JobRuns returns for every job that has a
	// run, in one read. A job without runs is absent.
	AllJobRuns(ctx context.Context, limit int) (map[lineage.Ref][]JobRun, error)
	// Events returns the raw events, newest received first, at most limit.
	Events(ctx context.Context, limit int) ([]Event, error)
	// Changed returns the hops noted since the read that gave since, each
	// once, and the cursor to read from next. An event notes its job, its
	// datasets and the jobs of the runs below its run; Prune notes each hop
	// it deletes something of. A noted hop may read the same as before.
	//
	// With whole, the list cannot say what changed: since is zero or from
	// another store, or too much happened after it. The caller then loads
	// everything, after this call, and goes on from next.
	Changed(ctx context.Context, since Cursor) (hops []HopRef, next Cursor, whole bool, err error)
	// Owners returns every recorded hop with the team that owns it.
	Owners(ctx context.Context) (map[HopRef]string, error)
	// Prune removes what is past keep at now, or gives ErrPruning. When it
	// cannot remove one kind of data it goes on with the others, and returns
	// what it did remove with the error.
	Prune(ctx context.Context, now time.Time, keep Retention) (Pruned, error)
	Ping(ctx context.Context) error
	Close()
}
