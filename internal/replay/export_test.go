// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package replay

// WithDefaults returns o as Run completes it.
func WithDefaults(o Options) Options { return o.withDefaults() }
