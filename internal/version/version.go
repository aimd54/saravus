// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

// Package version reports the build, set by the linker.
package version

import "fmt"

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// String names the version, the commit and the build date.
func String() string {
	return fmt.Sprintf("saravus %s (commit %s, built %s)", version, commit, date)
}

// Number is the version alone, and Commit the commit it was built from.
func Number() string { return version }
func Commit() string { return commit }
