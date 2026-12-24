// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package intake_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/intake"
	"github.com/aimd54/saravus/internal/store"
)

// asked is a store that says whether it was asked to record, and what it
// answers when err is set.
type asked struct {
	store.Store
	err error
	n   int
}

func (s *asked) Record(ctx context.Context, r store.Record) (bool, error) {
	s.n++
	if s.err != nil {
		return false, s.err
	}
	return s.Store.Record(ctx, r)
}

func newAskedRig(t *testing.T) (*rig, *asked) {
	t.Helper()
	st := &asked{}
	r := newRig(t, func(o *intake.Options) { st.Store, o.Store = o.Store, st })
	return r, st
}

// A name no store can hold is the event's fault, so its sender is told not
// to send it again.
func TestANameThatCannotBeRecordedIsRefused(t *testing.T) {
	event := func(namespace, job, dataset string) []byte {
		return []byte(fmt.Sprintf(`{"eventTime": "2026-11-05T09:00:00Z", "producer": "https://producer.internal", "schemaURL": "%sRunEvent",
			"eventType": "COMPLETE", "run": {"runId": "01970000-0000-7000-8000-000000000001"},
			"job": {"namespace": "%s", "name": "%s"}, "outputs": [{"namespace": "iceberg://lakehouse", "name": "%s"}]}`, spec, namespace, job, dataset))
	}
	r, st := newAskedRig(t)
	tok := r.token(t, "team-sales")
	long := strings.Repeat("n", 1301)
	for name, b := range map[string][]byte{
		"NUL in a dataset":           event("ns", "job", `a\u0000b`),
		"NUL in a job":               event("ns", `a\u0000b`, "x"),
		"NUL in a job namespace":     event(`a\u0000b`, "job", "x"),
		"invalid UTF-8 in a dataset": event("ns", "job", "a\xffb"),
		"invalid UTF-8 in a job":     event("ns", "a\xffb", "x"),
		"half a surrogate pair":      event("ns", "job", `a\ud800b`),
		"a long dataset":             event("ns", "job", long),
		"a long job":                 event("ns", long, "x"),
		"a long job namespace":       event(long, "job", "x"),
	} {
		if code, _, answer := r.post(t, tok, b); code != http.StatusBadRequest || !strings.Contains(answer, "cannot be recorded") || len(answer) > 300 {
			t.Errorf("%s: %d %.300s", name, code, answer)
		}
	}
	if st.n != 0 {
		t.Errorf("the store was asked %d times", st.n)
	}
	if code, _, answer := r.post(t, tok, event("ns", "job", "x")); code != http.StatusOK {
		t.Errorf("a good name: %d %s", code, answer)
	}
}

func TestAnEventTheStoreCannotHoldIsRefused(t *testing.T) {
	r, st := newAskedRig(t)
	st.err = fmt.Errorf("%w: the store's own reason", store.ErrInvalid)
	code, _, answer := r.post(t, r.token(t, "team-sales"), body(t, "0007-spark"))
	if code != http.StatusBadRequest || strings.Contains(answer, "own reason") {
		t.Errorf("%d %s", code, answer)
	}
}

// A failure is worth more than the exact text of its message.
func TestAnErrorMessageWithANULIsKept(t *testing.T) {
	r := newRig(t)
	b := bytes.Replace(body(t, "0072-trino"), []byte(`"Division by zero"`), []byte(`"Division\u0000by zero"`), 1)
	if !bytes.Contains(b, []byte(`\u0000`)) {
		t.Fatal("the recording holds another failure")
	}
	if code, _, answer := r.post(t, r.token(t, "team-sales"), b); code != http.StatusOK {
		t.Fatalf("%d %s", code, answer)
	}
	runs, err := r.st.AllJobRuns(context.Background(), 1)
	if err != nil || len(runs) != 1 {
		t.Fatalf("%v, %v", runs, err)
	}
	for _, of := range runs {
		if want := "Division" + string(rune(0xfffd)) + "by zero"; of[0].Error != want {
			t.Errorf("recorded %q, want %q", of[0].Error, want)
		}
	}
}
