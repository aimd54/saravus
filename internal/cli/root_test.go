// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestVersionPrintsTheBuild(t *testing.T) {
	var out, errOut bytes.Buffer
	code := Execute(context.Background(), []string{"version"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if got := out.String(); !strings.HasPrefix(got, "saravus dev (commit none, built unknown)") {
		t.Fatalf("version printed %q", got)
	}
}

func TestUnknownCommandFails(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Execute(context.Background(), []string{"nope"}, &out, &errOut); code == 0 {
		t.Fatal("an unknown command exited 0")
	}
	if !strings.Contains(errOut.String(), `unknown command "nope"`) {
		t.Fatalf("stderr %q does not name the command", errOut.String())
	}
}
