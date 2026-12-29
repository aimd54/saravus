// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package recorded_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
)

func harnessPins(t *testing.T) map[string]string {
	t.Helper()
	f, err := os.Open(filepath.Join(harness, "pins.env"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	pins, err := recorded.ReadPins(f)
	if err != nil {
		t.Fatal(err)
	}
	return pins
}

func TestTheRecordingMatchesItsManifestAndThePins(t *testing.T) {
	fsys := os.DirFS(".")
	files, err := recorded.Hashes(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 20 {
		t.Fatalf("the recording holds %d files; a complete one holds far more", len(files))
	}
	for _, err := range recorded.Verify(fsys, harnessPins(t)) {
		t.Error(err)
	}
}

func TestTheRecordingIsComplete(t *testing.T) {
	events, err := recorded.Events(os.DirFS("."))
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range recorded.Complete(events) {
		t.Error(err)
	}
}

func TestTheDocumentDescribesTheRecording(t *testing.T) {
	want, err := recorded.Render(os.DirFS("."))
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../../../docs/characterization.md")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("docs/characterization.md differs from the recording; regenerate it with go run ./hack/characterize/tables")
	}
}
