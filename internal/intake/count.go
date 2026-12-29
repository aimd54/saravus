// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package intake

import (
	"net/http"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
)

// The outcomes of an event sent to intake.
const (
	Stored    = "stored"
	Duplicate = "duplicate"
	// Refused is an event turned down for what it is or who sent it.
	Refused = "refused"
	// Failed is an event that could not be checked or stored for no fault
	// of its own.
	Failed = "failed"
)

// Result is how intake answered one event. Both fields come from fixed
// lists and never hold a word of the event or of its sender.
type Result struct {
	Outcome string
	// Reason says why an event was refused or failed; empty otherwise.
	Reason string
}

var (
	other   = Result{Refused, "other"}
	failure = Result{Failed, "other"}

	// results are what each of reasons counts as.
	results = map[string]Result{
		notJSON:                      {Refused, "not_json"},
		noToken:                      {Refused, "no_token"},
		badToken:                     {Refused, "bad_token"},
		overRate:                     {Refused, "rate"},
		errNotListed.Error():         {Refused, "team_not_allowed"},
		errBadTeam.Error():           {Refused, "bad_team"},
		lateBody:                     {Refused, "slow_body"},
		badBody:                      {Refused, "unread_body"},
		tooLarge:                     {Refused, "size"},
		lineage.ErrInvalid.Error():   {Refused, "schema"},
		errOutside.Error():           {Refused, "job_namespace"},
		errKept.Error():              {Refused, "job_namespace_kept"},
		owner.ErrNoTeam.Error():      {Refused, "no_team"},
		owner.ErrNotMember.Error():   {Refused, "not_member"},
		store.ErrInvalid.Error():     {Refused, "unstorable"},
		store.ErrClaimed.Error():     {Refused, "job_claimed"},
		noIssuer:                     {Failed, "issuer_unreachable"},
		store.ErrUnavailable.Error(): {Failed, "store_unreachable"},
		store.ErrFull.Error():        {Failed, "queue_full"},
		store.ErrBusy.Error():        {Failed, "store_busy"},
		store.ErrNoSpace.Error():     {Failed, "store_disk_full"},
		notStored:                    {Failed, "not_stored"},
		notStarted:                   {Failed, "not_started"},
	}
)

// Results lists every Result there can be.
func Results() []Result {
	all := []Result{{Outcome: Stored}, {Outcome: Duplicate}, other, failure}
	for _, r := range results {
		all = append(all, r)
	}
	return all
}

// result reads one of intake's own answers.
func result(status int, said map[string]string) Result {
	if status == http.StatusOK {
		if said["status"] == Duplicate {
			return Result{Outcome: Duplicate}
		}
		return Result{Outcome: Stored}
	}
	if r, ok := results[Reason(said["error"])]; ok {
		return r
	}
	if status >= 500 {
		return failure
	}
	return other
}

// noted is a response whose answer is counted.
type noted struct {
	http.ResponseWriter
	count func(Result)
}

// Unwrap lets http.ResponseController reach the connection.
func (n *noted) Unwrap() http.ResponseWriter { return n.ResponseWriter }

// note counts an answer about to be written to w.
func note(w http.ResponseWriter, status int, said map[string]string) {
	if n, ok := w.(*noted); ok {
		n.count(result(status, said))
	}
}

// bare is the server's own writer, which http.MaxBytesReader needs to close
// the connection after a body that is too large.
func bare(w http.ResponseWriter) http.ResponseWriter {
	if n, ok := w.(*noted); ok {
		return n.ResponseWriter
	}
	return w
}

// counted gives h's answers to Options.Count.
func (h *handler) counted(next http.HandlerFunc) http.HandlerFunc {
	if h.o.Count == nil {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) { next(&noted{w, h.o.Count}, r) }
}
