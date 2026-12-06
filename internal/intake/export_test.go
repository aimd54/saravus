// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package intake

// WithDefaults returns o as New completes it.
func WithDefaults(o Options) Options { return o.withDefaults() }
