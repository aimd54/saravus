// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package intake

import (
	"strings"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
)

const (
	notJSON    = "send the event as application/json"
	lateBody   = "the body did not arrive in time"
	badBody    = "the body could not be read"
	noToken    = "a bearer token is required"
	badToken   = "the token is not valid"
	overRate   = "too many events from this sender"
	noIssuer   = "the sender's issuer cannot be reached"
	notStored  = "the event could not be stored"
	notStarted = "intake is still starting"
	tooLarge   = "an event may hold at most"
)

// reasons are how intake's refusals begin.
var reasons = []string{notJSON, lateBody, badBody, noToken, badToken, overRate, noIssuer, notStored, notStarted, tooLarge,
	errNotListed.Error(), errBadTeam.Error(), errOutside.Error(), errKept.Error(),
	owner.ErrNoTeam.Error(), owner.ErrNotMember.Error(), lineage.ErrInvalid.Error(),
	store.ErrClaimed.Error(), store.ErrInvalid.Error(), store.ErrUnavailable.Error(), store.ErrFull.Error(), store.ErrBusy.Error(), store.ErrNoSpace.Error()}

// Reason gives the refusal of intake's own that msg begins with, or
// nothing. A sender may log it: whatever follows, or anything else, can be
// a proxy's words, which may quote the request.
func Reason(msg string) string {
	for _, r := range reasons {
		if strings.HasPrefix(msg, r) {
			return r
		}
	}
	return ""
}
