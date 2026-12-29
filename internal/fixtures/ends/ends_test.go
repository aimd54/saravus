// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package ends_test checks what Flink was recorded sending when a job is
// cancelled, fails or finishes (hack/characterize/tokens/ends.sh).
package ends_test

import (
	"os"
	"reflect"
	"testing"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
)

func TestTheRecordingMatchesItsManifestAndThePins(t *testing.T) {
	f, err := os.Open("../../../hack/characterize/pins.env")
	if err != nil {
		t.Fatal(err)
	}
	all, err := recorded.ReadPins(f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	pins := map[string]string{}
	for _, k := range []string{"FLINK_IMAGE", "OPENLINEAGE_FLINK_JAR", "OPENLINEAGE_FLINK_SHA256"} {
		pins[k] = all[k]
	}
	for _, err := range recorded.Verify(os.DirFS("."), pins) {
		t.Error(err)
	}
}

func TestEachJobStartsAndEndsOnce(t *testing.T) {
	evs, err := recorded.Events(os.DirFS("."))
	if err != nil {
		t.Fatal(err)
	}
	states, runs := map[string][]string{}, map[string]map[string]bool{}
	for _, e := range evs {
		job := e.Run.Job.Name
		states[job] = append(states[job], e.Run.EventType)
		if runs[job] == nil {
			runs[job] = map[string]bool{}
		}
		runs[job][e.Run.Run.RunID] = true
	}
	if want := map[string][]string{
		"stream-cancelled": {"START", "ABORT"},
		"stream-failed":    {"START", "FAIL"},
		"stream-finished":  {"START", "COMPLETE"},
	}; !reflect.DeepEqual(states, want) {
		t.Errorf("states %v, want %v", states, want)
	}
	for job, ids := range runs {
		if len(ids) != 1 {
			t.Errorf("%s: %d runs, want 1", job, len(ids))
		}
	}
}
