// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The binary links Go's copy of the time zone database. The linked packages
// are listed rather than a zone loaded, because loading one succeeds without
// the copy wherever the system or the Go toolchain has its own.
func TestTheBinaryEmbedsTimeZones(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	linked := strings.Fields(string(out))
	if !slices.Contains(linked, "github.com/aimd54/saravus/internal/config") {
		t.Fatalf("go list named %d packages, without internal/config; want everything the binary links", len(linked))
	}
	if !slices.Contains(linked, "time/tzdata") {
		t.Fatal("the binary does not link time/tzdata: health.timeZone fails where the system has no time zone data")
	}
}
