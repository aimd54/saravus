// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package version

import "testing"

func TestTheSourceIsThatOfTheCommitWhenItIsKnown(t *testing.T) {
	defer func(c string) { commit = c }(commit)
	for c, want := range map[string]string{
		"e4c1ea6": repository + "/tree/e4c1ea6",
		"e4c1ea6f0f8b7c1d2e3f405162738495a6b7c8d9": repository + "/tree/e4c1ea6f0f8b7c1d2e3f405162738495a6b7c8d9",
		"none":          repository,
		"":              repository,
		"e4c1ea6-dirty": repository,
		"../../other":   repository,
	} {
		commit = c
		if got := Source(); got != want {
			t.Errorf("built from %q, the source is %s, want %s", c, got, want)
		}
	}
}
