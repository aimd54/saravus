// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package relay

// Counts are a relay's figures since it started.
type Counts struct {
	// Waiting is how many queries the queue holds, of at most Limit.
	Waiting, Limit int
	// Events counts Trino's events by what became of them.
	Events map[string]int64
	// Queries counts the queued queries that left the queue, by how.
	Queries map[string]int64
}

// left are the counts of queries that left the queue.
var left = []string{"sent", "refused", "dropped"}

// Counts reads the figures. Their names come from a fixed list.
func (r *Relay) Counts() Counts {
	c := Counts{Limit: r.cfg.Queue, Events: r.snapshot(), Queries: map[string]int64{}}
	c.Waiting = r.queue.waiting()
	for _, name := range left {
		c.Queries[name] = c.Events[name]
		delete(c.Events, name)
	}
	// Inputs, not events.
	delete(c.Events, unstorableInputs)
	return c
}
