// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package relay

import "time"

// SetWaits replaces the waits between two attempts.
func (r *Relay) SetWaits(first, most time.Duration) {
	r.client.firstWait, r.client.maxWait = first, most
}

// SetQueueBytes replaces how many bytes the queue holds. It is called
// before the relay is given anything.
func (r *Relay) SetQueueBytes(n int) { r.queue.maxBytes = n }

// Escape writes one part of a job's name.
var Escape = escape
