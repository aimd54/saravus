// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package live

// Questions counts the questions the reader keeps an answer to.
func (r *Reader) Questions() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.asked)
}
