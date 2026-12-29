// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package token_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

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

// A projected token is a link to a link.
func TestALinkIsFollowed(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "v1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "v1", "token"), []byte("tok"), 0o600); err != nil {
		t.Fatal(err)
	}
	for link, to := range map[string]string{"..data": "v1", "token": "..data/token"} {
		if err := os.Symlink(to, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := token.File(filepath.Join(dir, "token"))(context.Background()); err != nil || got != "tok" {
		t.Fatalf("File() = %q, %v; want tok", got, err)
	}
}

func TestAPipeIsRefusedWithoutWaiting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := token.File(path)(context.Background()); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), path+" is not a regular file") {
			t.Fatalf("err %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reading a pipe waits for a writer")
	}
}

func TestTheFileHasASizeLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	for size, ok := range map[int]bool{64 << 10: true, 64<<10 + 1: false} {
		if err := os.WriteFile(path, []byte(strings.Repeat("a", size)), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := token.File(path)(context.Background())
		if (err == nil) != ok || ok && len(got) != size {
			t.Errorf("%d bytes: %d read, err %v", size, len(got), err)
		}
		if !ok && (!strings.Contains(err.Error(), path+" is over 65536 bytes") || strings.Contains(err.Error(), "aaa")) {
			t.Errorf("err %.200v", err)
		}
	}
}
