// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package intake

// WithDefaults returns o as New completes it.
func WithDefaults(o Options) Options { return o.withDefaults() }

// Reasons are how intake's refusals begin, and ResultOf what each counts as.
var (
	Reasons  = reasons
	ResultOf = results
)

// ResultFor is what an answer with an error counts as.
func ResultFor(status int, msg string) Result { return result(status, map[string]string{"error": msg}) }
