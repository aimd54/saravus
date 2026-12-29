// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package replay_test

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/aimd54/saravus/internal/alias"
	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/fixtures"
	"github.com/aimd54/saravus/internal/fixtures/recorded"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/intake"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/replay"
	"github.com/aimd54/saravus/internal/sender"
	"github.com/aimd54/saravus/internal/sender/sendertest"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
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
	c, err := config.Load("../fixtures/recorded/testdata/saravus.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := owner.Compile(c.Ownership)
	if err != nil {
		t.Fatal(err)
	}
	aliases, err := alias.Compile(c.Datasets.Aliases)
	if err != nil {
		t.Fatal(err)
	}
	// The workload of the namespace relay is listed.
	senders := []config.Sender{{Issuer: r.iss.URL, Audience: "saravus", Kind: "workload", ActsFor: []config.ActsFor{
		{Namespace: "relay", Name: "sender", JobNamespaces: []string{"queries"}, Rate: config.Rate{PerSecond: 1e6, Burst: 1e6}}}}}
	v, err := sender.New(senders)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(intake.New(intake.Options{Verifier: v, Owners: rules, Listed: owner.List(senders), Aliases: aliases, Store: r.st,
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

// input is a recorded body as a file to replay.
func input(t *testing.T, name string) replay.Input {
	t.Helper()
	b, err := recorded.Body(os.DirFS("../fixtures/recorded"), name)
	if err != nil {
		t.Fatal(err)
	}
	return replay.Input{Name: name + ".json", R: bytes.NewReader(b)}
}

// send replays one input as team.
func (r *rig) send(t *testing.T, team string, in replay.Input) replay.Result {
	t.Helper()
	res, err := replay.Run(ctx, replay.Options{Target: r.url, TokenFile: r.tokenFile(t, team)}, []replay.Input{in})
	if err != nil {
		t.Fatalf("%s: %v", in.Name, err)
	}
	return res
}

// sendAll replays the recording, each event as its engine's team, then
// the dashboard's event, and returns the sum.
func (r *rig) sendAll(t *testing.T) replay.Result {
	t.Helper()
	evs, err := recorded.Events(os.DirFS("../fixtures/recorded"))
	if err != nil {
		t.Fatal(err)
	}
	var sum replay.Result
	add := func(res replay.Result) {
		sum.Sent += res.Sent
		sum.Stored += res.Stored
		sum.Duplicates += res.Duplicates
	}
	for _, e := range evs {
		add(r.send(t, recorded.Teams[e.Engine], replay.Input{Name: e.File, R: bytes.NewReader(e.Body)}))
	}
	dash, err := fs.ReadFile(fixtures.FS, fixtures.Dashboard)
	if err != nil {
		t.Fatal(err)
	}
	add(r.send(t, "team-sales", replay.Input{Name: fixtures.Dashboard, R: bytes.NewReader(dash)}))
	return sum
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

var update = flag.Bool("update", false, "rewrite the golden file")

// The whole pipeline: the recording replayed through intake into a store,
// then drawn by the store source, gives the journey the golden file pins;
// replaying it again changes nothing.
func TestReplayingTwiceChangesNothing(t *testing.T) { replayTwice(t, memory.New()) }

func replayTwice(t *testing.T, st store.Store) {
	t.Helper()
	r := newRigOn(t, st)
	if got := r.sendAll(t); got != (replay.Result{Sent: 73, Stored: 73}) {
		t.Fatalf("first pass: %+v", got)
	}
	first := state(t, r.st)
	if len(first.Events) != 73 {
		t.Fatalf("after the first pass: %d events", len(first.Events))
	}
	if got := r.sendAll(t); got != (replay.Result{Sent: 73, Duplicates: 73}) {
		t.Fatalf("second pass: %+v", got)
	}
	if !reflect.DeepEqual(state(t, r.st), first) {
		t.Fatal("the second pass changed what the store holds")
	}

	// From Kafka to the dashboard and to Trino's table, across four engines.
	src := storesrc.New(r.st, health.Defaults(), time.Hour, func() time.Time { return time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC) })
	loaded(t, src)
	gold := lineage.Ref{Namespace: "iceberg://lakehouse", Name: "lake.gold.revenue"}
	j, err := src.Journey(ctx, view.Everything(), storesrc.DatasetID(gold), journey.Both, 4)
	if err != nil {
		t.Fatal(err)
	}
	if err := journey.Validate(j); err != nil {
		t.Fatal(err)
	}
	name := map[string]string{}
	for _, h := range j.Hops {
		name[h.ID] = h.KindLabel + " " + h.Name
	}
	var edges []string
	for _, e := range j.Edges {
		edges = append(edges, name[e.From]+" > "+name[e.To])
	}
	slices.Sort(edges)
	want := []string{
		"FLINK ingest-orders > ICEBERG TABLE lake.ingest.orders",
		"FLINK ingest-orders-failing > ICEBERG TABLE lake.ingest.orders",
		"ICEBERG TABLE lake.gold.revenue > DASHBOARD revenue",
		"ICEBERG TABLE lake.gold.revenue > TRINO 20261215_160357_00004_izzmi",
		"ICEBERG TABLE lake.gold.revenue > TRINO 20261215_160359_00005_izzmi",
		"ICEBERG TABLE lake.ingest.orders > SPARK daily_revenue.append_data.lake_gold_revenue",
		"KAFKA TOPIC orders > FLINK ingest-orders",
		"KAFKA TOPIC orders > FLINK ingest-orders-failing",
		"SPARK daily_revenue.append_data.lake_gold_revenue > ICEBERG TABLE lake.gold.revenue",
		"SPARK daily_revenue.create_table.gold_revenue > ICEBERG TABLE lake.gold.revenue",
		"TRINO 20261215_160357_00004_izzmi > ICEBERG TABLE lake.gold.revenue_by_day",
		"TRINO 20261215_160359_00005_izzmi > ICEBERG TABLE lake.gold.revenue_by_day",
	}
	if !slices.Equal(edges, want) {
		t.Fatalf("edges:\n got %s\nwant %s", strings.Join(edges, "\n     "), strings.Join(want, "\n     "))
	}
	// The failed append is red though Spark's application completed, and
	// its reason is Spark's own exception.
	for _, h := range j.Hops {
		state, reason := journey.StateUnknown, ""
		switch h.KindLabel + " " + h.Name {
		case "FLINK ingest-orders", "FLINK ingest-orders-failing":
			state = journey.StateFailed
		case "SPARK daily_revenue.append_data.lake_gold_revenue":
			state, reason = journey.StateFailed, "org.apache.spark.SparkRuntimeException: [USER_RAISED_EXCEPTION] deliberate failure"
		case "TRINO 20261215_160359_00005_izzmi":
			state, reason = journey.StateFailed, "Division by zero"
		case "DASHBOARD revenue":
			continue // its event is dated by hand
		}
		if h.State != state || !strings.Contains(h.Detail.Reason, reason) {
			t.Errorf("%s: %s, %q", h.Name, h.State, h.Detail.Reason)
		}
	}
	dag, err := src.History(ctx, view.Everything(), storesrc.JobID(lineage.Ref{Namespace: "team-sales", Name: "daily_revenue"}))
	if err != nil || len(dag.Runs) != 5 || dag.Runs[0].State != journey.StateFailed || dag.Hop.State != journey.StateFailed {
		t.Errorf("the DAG: %v, state %s, %d runs", err, dag.Hop.State, len(dag.Runs))
	}
	got, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	golden := filepath.Join("testdata", "journey-recorded.json")
	if *update {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pinned, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/replay -update)", err)
	}
	if !bytes.Equal(got, pinned) {
		t.Fatal("the journey differs from testdata/journey-recorded.json; if the change is intended, run go test ./internal/replay -update and review the diff")
	}
}

func TestReplayStopsAtTheFirstRefusal(t *testing.T) {
	r := newRig(t)
	r.send(t, "team-ingest", input(t, "0001-flink"))
	res, err := replay.Run(ctx, replay.Options{Target: r.url, TokenFile: r.tokenFile(t, "team-sales")},
		[]replay.Input{input(t, "0002-flink"), input(t, "0007-spark")})
	if err == nil || !strings.Contains(err.Error(), "0002-flink.json:1: 403") || !strings.Contains(err.Error(), "another team") {
		t.Fatalf("err %v", err)
	}
	if res != (replay.Result{Sent: 1}) {
		t.Fatalf("result %+v: nothing after the refusal is sent", res)
	}
}

// flinkLog is the recorded log with lines around its events, as in a
// JobManager's whole log.
func flinkLog(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../fixtures/recorded/log/flink.log")
	if err != nil {
		t.Fatal(err)
	}
	return "2026-12-15 16:02:00,000 INFO  org.example.Started [] - options {parallelism=1}\n\n" + string(b) +
		"2026-12-15 16:02:18,000 INFO  org.example.Stopped [] - done\n"
}

// A log replayed after the events that started its runs leaves the store
// as the recorded requests do: the log holds only the events that end a
// run.
func TestReplayReadsALog(t *testing.T) {
	outcome := func(ends ...replay.Input) (store.Graph, map[string][]store.Run) {
		r := newRig(t)
		r.send(t, "team-ingest", input(t, "0001-flink"))
		r.send(t, "team-ingest", input(t, "0003-flink"))
		var sum replay.Result
		for _, in := range ends {
			res := r.send(t, "team-ingest", in)
			sum.Stored += res.Stored
			sum.Skipped += res.Skipped
		}
		if sum.Stored != 2 || (len(ends) == 1 && sum.Skipped != 2) {
			t.Fatalf("stored and skipped: %+v", sum)
		}
		s := state(t, r.st)
		return s.Graph, s.Runs
	}
	graph, runs := outcome(input(t, "0002-flink"), input(t, "0004-flink"))
	logGraph, logRuns := outcome(replay.Input{Name: "flink.log", R: strings.NewReader(flinkLog(t))})
	if !reflect.DeepEqual(logGraph, graph) {
		t.Errorf("graph:\n got %+v\nwant %+v", logGraph, graph)
	}
	if !reflect.DeepEqual(logRuns, runs) {
		t.Errorf("runs:\n got %+v\nwant %+v", logRuns, runs)
	}
	if got := runs["team-ingest/ingest-orders"]; len(got) != 1 || got[0].Outcome != store.Aborted {
		t.Errorf("ingest-orders: %+v", got)
	}
}

func TestReplayRefusesALogItCannotRead(t *testing.T) {
	r := newRig(t)
	whole := flinkLog(t)
	for name, tc := range map[string]struct{ log, want string }{
		"cut short": {whole[:strings.LastIndex(whole, "}")], "flink.log: line 4: an event is cut short"},
		"no event":  {"a line\nanother {}\n", "flink.log: no line holds an event"},
	} {
		res, err := replay.Run(ctx, replay.Options{Target: r.url, TokenFile: r.tokenFile(t, "team-ingest")},
			[]replay.Input{{Name: "flink.log", R: strings.NewReader(tc.log)}})
		if err == nil || err.Error() != tc.want || res != (replay.Result{}) {
			t.Errorf("%s: %+v, %v; want %q and nothing sent", name, res, err, tc.want)
		}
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

// Replay names no team, so a listed sender's job is recorded unowned, and
// one that has gained a team keeps it.
func TestReplayingAListedSendersEventsKeepsTheJobsTeam(t *testing.T) {
	replaysAListedSender(t, memory.New())
}

func replaysAListedSender(t *testing.T, st store.Store) {
	r := newRigOn(t, st)
	job := lineage.Ref{Namespace: "queries", Name: "q"}
	events := func() replay.Input {
		var b strings.Builder
		for n, typ := range []string{"START", "COMPLETE"} {
			fmt.Fprintf(&b, `{"eventTime":"2026-11-05T09:0%d:00Z","eventType":%q,"producer":"https://producer.internal",`+
				`"schemaURL":"https://openlineage.io/spec/2-0-2/OpenLineage.json#/$defs/RunEvent",`+
				`"run":{"runId":%q},"job":{"namespace":"queries","name":"q"}}`+"\n", n, typ, storetest.RunID(1))
		}
		return replay.Input{Name: "events.ndjson", R: strings.NewReader(b.String())}
	}
	wantJob := func(what, team string) {
		t.Helper()
		g, err := st.Graph(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(g.Jobs) != 1 || g.Jobs[0].Ref != job || g.Jobs[0].Team != team {
			t.Fatalf("%s: jobs %+v, want one of %s", what, g.Jobs, team)
		}
	}
	if res := r.send(t, "relay", events()); res.Stored != 2 {
		t.Fatalf("%+v, want both stored", res)
	}
	wantJob("replayed once", owner.Unowned)
	at := storetest.At(5, 10, 0, 0)
	if _, err := st.Record(ctx, store.Record{Key: "live", ReceivedAt: at, Time: at, Sender: r.iss.URL + " system:serviceaccount:relay:sender",
		Listed: true, Team: "team-sales", Raw: []byte("{}"), Job: &store.JobClaim{Ref: job}}); err != nil {
		t.Fatal(err)
	}
	if res := r.send(t, "relay", events()); res.Duplicates != 2 {
		t.Fatalf("%+v, want both repeats", res)
	}
	wantJob("replayed again", "team-sales")
}

// loaded makes src hold what its store holds now.
func loaded(t *testing.T, src *storesrc.Source) {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		src.Keep(ctx, slog.New(slog.DiscardHandler))
	}()
	for src.Ready(ctx) != nil && ctx.Err() == nil {
		time.Sleep(5 * time.Millisecond)
	}
	stop()
	<-done
	if err := src.Ready(ctx); err != nil {
		t.Fatal(err)
	}
}
