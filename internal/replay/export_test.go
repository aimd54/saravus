// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package replay

// WithDefaults returns o as Run completes it.
func WithDefaults(o Options) Options { return o.withDefaults() }
