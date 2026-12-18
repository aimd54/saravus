// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package token_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/aimd54/saravus/internal/token"
)

func TestNoneGivesNoToken(t *testing.T) {
	tok, err := token.None(context.Background())
	if tok != "" || err != nil {
		t.Fatalf("None() = %q, %v; want no token", tok, err)
	}
}

func TestAFileIsReadOnEveryCallAndTrimmed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	src := token.File(path)
	for _, want := range []string{"first", "second"} {
		if err := os.WriteFile(path, []byte("  "+want+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := src(context.Background())
		if err != nil || got != want {
			t.Fatalf("File() = %q, %v; want %q", got, err, want)
		}
	}
}

func TestAMissingOrEmptyFileIsAnError(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "missing"), empty} {
		if tok, err := token.File(path)(context.Background()); err == nil {
			t.Errorf("File(%s) = %q, nil; want an error", filepath.Base(path), tok)
		}
	}
}
