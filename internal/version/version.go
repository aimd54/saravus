// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package version reports the build, set by the linker.
package version

import (
	"fmt"
	"regexp"
)

// repository is where saravus's source is published.
const repository = "https://github.com/aimd54/saravus"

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

var hash = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// Source is where the source of this build is: its commit in the
// repository, or the repository alone when the build names no commit or had
// changes that were not committed.
func Source() string {
	if hash.MatchString(commit) {
		return repository + "/tree/" + commit
	}
	return repository
}
