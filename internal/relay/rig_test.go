// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package relay_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/relay"
)

const recordings = "../fixtures/listener/http/"

// bodies are a case's events in the order they arrived.
func bodies(t testing.TB, name string) [][]byte {
	t.Helper()
	files, err := filepath.Glob(recordings + name + "/*-trino.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("%s: no recording (%v)", name, err)
	}
	var out [][]byte
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
	return out
}

// ended is the case's last event with change applied to it.
func ended(t testing.TB, name string, change func(e map[string]any)) []byte {
	t.Helper()
	all := bodies(t, name)
	var e map[string]any
	if err := json.Unmarshal(all[len(all)-1], &e); err != nil {
		t.Fatal(err)
	}
	if e["ioMetadata"] == nil {
		t.Fatalf("%s: its last event is not an end", name)
	}
	change(e)
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func at(e map[string]any, section string) map[string]any { return e[section].(map[string]any) }

// numbered is an insert by alice with a query ID of its own.
func numbered(t testing.TB, n int) []byte {
	return ended(t, "insert-one-team", func(e map[string]any) {
		at(e, "metadata")["queryId"] = fmt.Sprintf("query-%d", n)
		at(at(e, "ioMetadata"), "output")["table"] = fmt.Sprintf("t%d", n)
	})
}

// received is one event as intake got it.
type received struct {
	lineage.Event
	team  string // the header; "-" without one
	token string
	raw   string
}

// line is the event in words.
func (r received) line() string {
	names := func(ds []lineage.Dataset) string {
		var out []string
		for _, d := range ds {
			out = append(out, d.Name)
		}
		return strings.Join(out, ",")
	}
	s := fmt.Sprintf("%s %s for %s: %s -> %s", r.Type, r.Job.Name, r.team, names(r.Inputs), names(r.Outputs))
	if f := r.RunFacets.ErrorMessageRunFacet; f != nil {
		s += " " + f.Message
	}
	for _, o := range r.Outputs {
		if st := o.OutputFacets.OutputStatisticsOutputDatasetFacet; st != nil && st.RowCount != nil {
			s += fmt.Sprintf(" %d rows", *st.RowCount)
		}
	}
	return s
}

// fakeIntake keeps what it is sent, and answers as answer says or, when
// that is nil or writes nothing, as intake does.
type fakeIntake struct {
	url string
	t   testing.TB

	mu     sync.Mutex
	answer func(n int, w http.ResponseWriter) bool
	// failing gives the status an event is answered with, or 0.
	failing func(e lineage.Event) int
	tries   int
	got     []received
}

func newFakeIntake(t testing.TB) *fakeIntake {
	f := &fakeIntake{t: t}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

func (f *fakeIntake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(r.Body)
	if err != nil {
		f.t.Errorf("reading an event: %v", err)
	}
	e, err := lineage.Parse(b)
	if err != nil || len(e.Dropped) > 0 || r.URL.Path != "/api/v1/lineage" {
		f.t.Errorf("%s: %v, facets dropped %v: %s", r.URL.Path, err, e.Dropped, b)
	}
	f.mu.Lock()
	f.tries++
	n, answer, failing := f.tries, f.answer, f.failing
	f.mu.Unlock()
	if failing != nil {
		if status := failing(e); status != 0 {
			w.WriteHeader(status)
			return
		}
	}
	if answer != nil && answer(n, w) {
		return
	}
	team := "-"
	if v := r.Header.Values("Saravus-Team"); len(v) > 0 {
		team = strings.Join(v, "+")
	}
	f.mu.Lock()
	f.got = append(f.got, received{e, team, r.Header.Get("Authorization"), string(b)})
	f.mu.Unlock()
	fmt.Fprintln(w, `{"status":"stored"}`)
}

func (f *fakeIntake) setAnswer(a func(n int, w http.ResponseWriter) bool) {
	f.mu.Lock()
	f.answer = a
	f.mu.Unlock()
}

func (f *fakeIntake) setFailing(status func(e lineage.Event) int) {
	f.mu.Lock()
	f.failing = status
	f.mu.Unlock()
}

func (f *fakeIntake) tried() int { f.mu.Lock(); defer f.mu.Unlock(); return f.tries }

func (f *fakeIntake) all() []received { f.mu.Lock(); defer f.mu.Unlock(); return slices.Clone(f.got) }

func (f *fakeIntake) lines() []string {
	var out []string
	for _, r := range f.all() {
		out = append(out, r.line())
	}
	return out
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type rig struct {
	*relay.Relay
	intake    *fakeIntake
	url       string
	log       *syncBuf
	tokenFile string
	stop      func()
}

func writeToken(t testing.TB, file, token string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
}

const theToken = "a-token-nobody-may-read"

// newRig runs a relay in front of a fake intake, with short waits. change
// may be nil.
func newRig(t testing.TB, change func(c *config.Relay)) *rig {
	t.Helper()
	in := newFakeIntake(t)
	r := newRigTo(t, in.url, change)
	r.intake = in
	return r
}

func newRigTo(t testing.TB, target string, change func(c *config.Relay)) *rig {
	t.Helper()
	tok := filepath.Join(t.TempDir(), "token")
	writeToken(t, tok, theToken+"\n")
	cfg := config.Relay{Target: target, TokenFile: tok, JobNamespace: "trino", DatasetNamespace: "trino://trino.internal:8080",
		MaxEventBytes: 1 << 20, Queue: 1000, Drain: 10 * time.Second}
	if change != nil {
		change(&cfg)
	}
	rules, err := owner.Compile(config.Ownership{People: []config.Pattern{
		{Match: `team-([a-z-]+)`, Team: "team-$1"}, {Match: "spaced", Team: "team sales"}, {Match: "nobody", Team: "unowned"}}})
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{log: &syncBuf{}, tokenFile: tok}
	if r.Relay, err = relay.New(cfg, rules, slog.New(slog.NewJSONHandler(r.log, nil))); err != nil {
		t.Fatal(err)
	}
	r.SetWaits(5*time.Millisecond, 20*time.Millisecond)
	srv := httptest.NewServer(r.Handler())
	t.Cleanup(srv.Close)
	r.url = srv.URL
	r.stop = sync.OnceFunc(r.Start())
	t.Cleanup(r.stop)
	return r
}

// post sends Trino's bodies and expects each to be taken.
func (r *rig) post(t testing.TB, bodies ...[]byte) {
	t.Helper()
	for _, b := range bodies {
		if code := r.postAs(t, "application/json; charset=utf-8", b); code != http.StatusOK {
			t.Fatalf("Trino was answered %d", code)
		}
	}
}

func (r *rig) postAs(t testing.TB, contentType string, b []byte) int {
	t.Helper()
	res, err := http.Post(r.url+"/trino", contentType, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	return res.StatusCode
}

type status struct {
	Waiting int
	Counts  map[string]int
}

func (r *rig) status(t testing.TB) status {
	t.Helper()
	res, err := http.Get(r.url + "/status")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var s status
	if err := json.NewDecoder(res.Body).Decode(&s); err != nil {
		t.Fatal(err)
	}
	maps.DeleteFunc(s.Counts, func(_ string, n int) bool { return n == 0 })
	return s
}

func eventually(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("not reached: %s", what)
}

func same(t testing.TB, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}
