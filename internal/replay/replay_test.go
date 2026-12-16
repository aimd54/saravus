// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package replay_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/fixtures"
	"github.com/aimd54/saravus/internal/intake"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/replay"
	"github.com/aimd54/saravus/internal/sender"
	"github.com/aimd54/saravus/internal/sender/sendertest"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
)

var ctx = context.Background()

type rig struct {
	iss *sendertest.Issuer
	st  store.Store
	url string
	dir string
}

func newRig(t *testing.T) *rig { t.Helper(); return newRigOn(t, memory.New()) }

// newRigOn runs intake in front of st.
func newRigOn(t *testing.T, st store.Store) *rig {
	t.Helper()
	r := &rig{iss: sendertest.NewIssuer(t), st: st, dir: t.TempDir()}
	c, err := config.Load("../../docs/saravus.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := owner.Compile(c.Ownership)
	if err != nil {
		t.Fatal(err)
	}
	v, err := sender.New([]config.Sender{{Issuer: r.iss.URL, Audience: "saravus", Kind: "workload"}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(intake.New(intake.Options{Verifier: v, Owners: rules, Store: r.st,
		Log: slog.New(slog.DiscardHandler), MaxBytes: 1 << 20, Rate: rate.Inf, Burst: 1}))
	t.Cleanup(srv.Close)
	r.url = srv.URL
	return r
}

// tokenFile writes a workload token for team to a file and returns its path.
func (r *rig) tokenFile(t *testing.T, team string) string {
	t.Helper()
	p := filepath.Join(r.dir, team+".token")
	if err := os.WriteFile(p, []byte(r.iss.Workload(t, team, "saravus")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func input(t *testing.T, name string) replay.Input {
	t.Helper()
	b, err := fs.ReadFile(fixtures.FS, name)
	if err != nil {
		t.Fatal(err)
	}
	return replay.Input{Name: name, R: bytes.NewReader(b)}
}

func (r *rig) send(t *testing.T, team, name string) replay.Result {
	t.Helper()
	res, err := replay.Run(ctx, replay.Options{Target: r.url, TokenFile: r.tokenFile(t, team)}, []replay.Input{input(t, name)})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

// snapshot is everything the store holds: the graph, every event as
// stored and every job's runs.
type snapshot struct {
	Graph  store.Graph
	Events []store.Event
	Runs   map[string][]store.Run
}

func state(t *testing.T, s store.Store) snapshot {
	t.Helper()
	g, err := s.Graph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := s.Events(ctx, 1000)
	if err != nil {
		t.Fatal(err)
	}
	sn := snapshot{Graph: g, Events: evs, Runs: map[string][]store.Run{}}
	for _, j := range g.Jobs {
		runs, err := s.Runs(ctx, j.Ref, 1000)
		if err != nil {
			t.Fatal(err)
		}
		sn.Runs[j.String()] = runs
	}
	return sn
}

// The whole pipeline: the synthetic events replayed through intake into
// a store, then drawn by the store source, give the journey its golden
// file pins; replaying them again changes nothing.
func TestReplayingTwiceChangesNothing(t *testing.T) { replayTwice(t, memory.New()) }

func replayTwice(t *testing.T, st store.Store) {
	t.Helper()
	r := newRigOn(t, st)
	if got := r.send(t, "team-ingest", "team-ingest.ndjson"); got != (replay.Result{Sent: 2, Stored: 2}) {
		t.Fatalf("first pass, ingest: %+v", got)
	}
	if got := r.send(t, "team-sales", "team-sales.ndjson"); got != (replay.Result{Sent: 9, Stored: 8, Duplicates: 1}) {
		t.Fatalf("first pass, sales: %+v", got)
	}
	first := state(t, r.st)
	if !reflect.DeepEqual(first.Graph, storetest.WantGraph()) || len(first.Events) != 10 {
		t.Fatalf("after the first pass: %d events, graph %+v", len(first.Events), first.Graph)
	}
	for job, want := range storetest.WantRuns() {
		for i := range want {
			want[i].NominalStart = nil // the daily job is Spark's, and only Airflow's nominal time is a schedule
		}
		got, err := r.st.Runs(ctx, job, 100)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s runs: %v %+v", job, err, got)
		}
	}
	if got := r.send(t, "team-ingest", "team-ingest.ndjson"); got != (replay.Result{Sent: 2, Duplicates: 2}) {
		t.Fatalf("second pass, ingest: %+v", got)
	}
	if got := r.send(t, "team-sales", "team-sales.ndjson"); got != (replay.Result{Sent: 9, Duplicates: 9}) {
		t.Fatalf("second pass, sales: %+v", got)
	}
	second := state(t, r.st)
	if !reflect.DeepEqual(second.Graph, first.Graph) {
		t.Fatal("the second pass changed the graph")
	}
	if !reflect.DeepEqual(second.Events, first.Events) {
		t.Fatal("the second pass changed the events")
	}
	if !reflect.DeepEqual(second.Runs, first.Runs) {
		t.Fatal("the second pass changed the runs")
	}
	src := storesrc.New(r.st, time.Hour, func() time.Time { return storetest.At(5, 0, 0, 0) })
	j, err := src.Journey(ctx, storesrc.JobID(storetest.Dash), journey.Upstream, 5)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../storesrc/testdata/journey-dashboard.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(append(got, '\n'), want) {
		t.Fatal("the journey drawn from replayed events differs from the store source's golden file")
	}
}

func TestReplayStopsAtTheFirstRefusal(t *testing.T) {
	r := newRig(t)
	r.send(t, "team-ingest", "team-ingest.ndjson")
	res, err := replay.Run(ctx, replay.Options{Target: r.url, TokenFile: r.tokenFile(t, "team-sales")},
		[]replay.Input{input(t, "other-team.json"), input(t, "team-sales.ndjson")})
	if err == nil || !strings.Contains(err.Error(), "other-team.json:1: 403") || !strings.Contains(err.Error(), "another team") {
		t.Fatalf("err %v", err)
	}
	if res != (replay.Result{Sent: 1}) {
		t.Fatalf("result %+v: nothing after the refusal is sent", res)
	}
}

func stored(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"stored"}`))
}

func TestReplayWaitsWhenAskedTo(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		stored(w)
	}))
	defer srv.Close()
	tok := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tok, []byte("t"), 0o600); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	res, err := replay.Run(ctx, replay.Options{Target: srv.URL, TokenFile: tok}, []replay.Input{{Name: "a.json", R: strings.NewReader("{}")}})
	if err != nil || res != (replay.Result{Sent: 1, Stored: 1}) {
		t.Fatalf("%+v, %v", res, err)
	}
	if n.Load() != 2 || time.Since(began) < time.Second {
		t.Fatalf("%d requests in %v; want 2, a second apart", n.Load(), time.Since(began))
	}
}

func TestReplayRefusesAnAnswerThatIsNotStored(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<html>a proxy's page</html>`))
	}))
	defer srv.Close()
	tok := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tok, []byte("t"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := replay.Run(ctx, replay.Options{Target: srv.URL, TokenFile: tok}, []replay.Input{{Name: "a.json", R: strings.NewReader("{}")}})
	if err == nil || !strings.Contains(err.Error(), "a.json:1: 200 with no stored or duplicate status") || res.Stored != 0 {
		t.Fatalf("%+v, %v", res, err)
	}
}

func TestReplaysClientHasATimeout(t *testing.T) {
	if got := replay.WithDefaults(replay.Options{}).Client.Timeout; got != time.Minute {
		t.Errorf("timeout %v, want 1m", got)
	}
	own := &http.Client{}
	if got := replay.WithDefaults(replay.Options{Client: own}).Client; got != own {
		t.Error("a given client is replaced")
	}
}

func TestReplayGivesUp(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.Header().Set("Retry-After", "0")
		http.Error(w, `{"error":"the store cannot be reached"}`, http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	tok := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tok, []byte("t"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := replay.Run(ctx, replay.Options{Target: srv.URL, TokenFile: tok, Attempts: 3}, []replay.Input{{Name: "a.json", R: strings.NewReader("{}")}})
	if err == nil || !strings.Contains(err.Error(), "a.json:1: 503") || n.Load() != 3 {
		t.Fatalf("err %v after %d requests", err, n.Load())
	}
}

func TestReplayReadsTheTokenForEachEvent(t *testing.T) {
	tok := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tok, []byte("first\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		// A rotated token, as a projected ServiceAccount token is.
		_ = os.WriteFile(tok, []byte("second\n"), 0o600)
		stored(w)
	}))
	defer srv.Close()
	_, err := replay.Run(ctx, replay.Options{Target: srv.URL, TokenFile: tok}, []replay.Input{{Name: "-", R: strings.NewReader("{}\n\n{}\n")}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(seen, []string{"Bearer first", "Bearer second"}) {
		t.Fatalf("authorization %q", seen)
	}
}
