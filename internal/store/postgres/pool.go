// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import "time"

// Pool is how a store's connections are used.
type Pool struct {
	InUse, Idle, Max int
	// Waited is the time spent, by all callers together, waiting for a
	// connection when none was idle.
	Waited time.Duration
}

// Pool reads how the connections are used at this moment.
func (s *Store) Pool() Pool {
	st := s.pool.Stat()
	return Pool{InUse: int(st.AcquiredConns()), Idle: int(st.IdleConns()), Max: int(st.MaxConns()), Waited: st.EmptyAcquireWaitTime()}
}
