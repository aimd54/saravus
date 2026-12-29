// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package relay

import "time"

// SetWaits replaces the waits between two attempts.
func (r *Relay) SetWaits(first, most time.Duration) {
	r.client.firstWait, r.client.maxWait = first, most
}

// SetQueueBytes replaces how many bytes the queue holds. It is called
// before the relay is given anything.
func (r *Relay) SetQueueBytes(n int) { r.queue.maxBytes = n }

// SetClock replaces the clock repeated views are told by. It is called
// before the relay is given anything.
func (r *Relay) SetClock(now func() time.Time) { r.class.dashboards.now = now }

// RememberedTables is how many tables are remembered for a dashboard.
func (r *Relay) RememberedTables(id int) int { return len(r.class.dashboards.loads[id].sent) }

// Escape writes one part of a job's name.
var Escape = escape
