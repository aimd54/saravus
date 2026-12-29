// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build postgres

package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/sender/sendertest"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/postgres"
	"github.com/aimd54/saravus/internal/store/postgres/pgtest"
	"github.com/aimd54/saravus/internal/store/storetest"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// start runs a command until the test ends and returns its URL.
func start(t *testing.T, args ...string) string {
	t.Helper()
	url, _ := startMeasured(t, args...)
	return url
}

// startMeasured is start for a command with --metrics-addr. It returns the
// address of the metrics too.
func startMeasured(t *testing.T, args ...string) (url, metrics string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var errb syncBuf
	done := make(chan int, 1)
	go func() { done <- Execute(ctx, args, &bytes.Buffer{}, &errb) }()
	t.Cleanup(func() {
		cancel()
		if code := <-done; code != 0 {
			t.Errorf("%v exited %d: %s", args, code, errb.String())
		}
	})
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if log := errb.String(); toldAddr(roleLine, log) != "" {
			return "http://" + toldAddr(roleLine, log), toldAddr(metricsLine, log)
		}
		select {
		case code := <-done:
			done <- code // for the cleanup
			t.Fatalf("%v exited %d: %s", args, code, errb.String())
		case <-time.After(50 * time.Millisecond):
		}
	}
	t.Fatalf("%v did not start: %s", args, errb.String())
	return "", ""
}

// openStore opens db and brings its schema up to date.
func openStore(ctx context.Context, db string) (*postgres.Store, error) {
	st, err := postgres.Open(ctx, db)
	if err != nil {
		return nil, err
	}
	if err := st.Migrate(ctx); err != nil {
		st.Close()
		return nil, err
	}
	return st, nil
}

func TestIntakeMigratesAndRecords(t *testing.T) {
	db := pgtest.NewDB(t)
	t.Setenv("SARAVUS_DATABASE_URL", db)
	iss := sendertest.NewIssuer(t)
	cfg := filepath.Join(t.TempDir(), "saravus.yaml")
	if err := os.WriteFile(cfg, []byte(fmt.Sprintf(`senders:
  - {issuer: %q, audience: saravus, kind: workload}
ownership:
  workloads:
    - {match: '^team-(.+)$', team: 'team-$1'}
`, iss.URL)), 0o600); err != nil {
		t.Fatal(err)
	}
	url := start(t, "intake", "--config", cfg, "--addr", "127.0.0.1:0")
	ready(t, url)
	ev, err := recorded.Body(os.DirFS("../fixtures/recorded"), "0007-spark")
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, url+"/api/v1/lineage", bytes.NewReader(ev))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+iss.Workload(t, "team-sales", "saravus"))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("POST: %d", res.StatusCode)
	}
	s, err := postgres.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	g, err := s.Graph(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Jobs) != 1 || g.Jobs[0].Team != "team-sales" || g.Jobs[0].Name != "daily_revenue" {
		t.Fatalf("jobs in Postgres: %+v", g.Jobs)
	}
}

// Two jobs whose events give one run ID and one time each have their run.
func TestIntakeRecordsOneRunIDUnderTwoJobs(t *testing.T) {
	db := pgtest.NewDB(t)
	t.Setenv("SARAVUS_DATABASE_URL", db)
	iss := sendertest.NewIssuer(t)
	cfg := filepath.Join(t.TempDir(), "saravus.yaml")
	if err := os.WriteFile(cfg, fmt.Appendf(nil, `senders:
  - {issuer: %q, audience: saravus, kind: workload}
ownership:
  workloads:
    - {match: '^team-(.+)$', team: 'team-$1'}
`, iss.URL), 0o600); err != nil {
		t.Fatal(err)
	}
	url := start(t, "intake", "--config", cfg, "--addr", "127.0.0.1:0")
	ready(t, url)
	ev, err := recorded.Body(os.DirFS("../fixtures/recorded"), "0007-spark")
	if err != nil {
		t.Fatal(err)
	}
	other := regexp.MustCompile(`("job":\s*\{[^{}]*"name":\s*)"daily_revenue"`).ReplaceAll(ev, []byte(`$1"hourly_revenue"`))
	for i, b := range [][]byte{ev, other} {
		req, _ := http.NewRequest(http.MethodPost, url+"/api/v1/lineage", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+iss.Workload(t, "team-sales", "saravus"))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("POST %d: %d", i, res.StatusCode)
		}
	}
	s, err := postgres.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	runs, err := s.AllJobRuns(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for job, rs := range runs {
		for _, r := range rs {
			ids[job.Name] = r.ID
		}
	}
	if len(ids) != 2 || ids["daily_revenue"] == "" || ids["daily_revenue"] != ids["hourly_revenue"] {
		t.Fatalf("runs in Postgres: %v", ids)
	}
}

// The command applies the configuration's aliases, before ownership.
func TestIntakeAppliesAliases(t *testing.T) {
	db := pgtest.NewDB(t)
	t.Setenv("SARAVUS_DATABASE_URL", db)
	iss := sendertest.NewIssuer(t)
	rules, err := os.ReadFile("../fixtures/recorded/testdata/saravus.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "saravus.yaml")
	senders := fmt.Appendf(nil, "\nsenders:\n  - {issuer: %q, audience: saravus, kind: workload}\n", iss.URL)
	if err := os.WriteFile(cfg, append(rules, senders...), 0o600); err != nil {
		t.Fatal(err)
	}
	url := start(t, "intake", "--config", cfg, "--addr", "127.0.0.1:0")
	ready(t, url)
	ev, err := os.ReadFile("../fixtures/recorded/http/0001-flink.json")
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, url+"/api/v1/lineage", bytes.NewReader(ev))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+iss.Workload(t, "team-ingest", "saravus"))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("POST: %d", res.StatusCode)
	}
	s, err := postgres.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	g, err := s.Graph(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	teams := map[string]string{}
	for _, d := range g.Datasets {
		teams[d.String()] = d.Team
	}
	if len(teams) != 2 || teams["iceberg://lakehouse/lake.ingest.orders"] != "team-ingest" || teams["kafka://kafka:9092/orders"] != "team-ingest" {
		t.Fatalf("datasets in Postgres: %v", teams)
	}
}

// The command reads actsFor: a listed workload states a team and has its
// own rate, and nobody else writes to its job namespaces.
func TestIntakeListsTheWorkloadsThatStateATeam(t *testing.T) {
	db := pgtest.NewDB(t)
	t.Setenv("SARAVUS_DATABASE_URL", db)
	iss := sendertest.NewIssuer(t)
	cfg := filepath.Join(t.TempDir(), "saravus.yaml")
	if err := os.WriteFile(cfg, []byte(fmt.Sprintf(`senders:
  - issuer: %q
    audience: saravus
    kind: workload
    actsFor:
      - {namespace: trino, name: sender, jobNamespaces: [team-sales], rate: {perSecond: 0.001, burst: 2}}
ownership:
  workloads:
    - {match: '^team-(.+)$', team: 'team-$1'}
`, iss.URL)), 0o600); err != nil {
		t.Fatal(err)
	}
	url := start(t, "intake", "--config", cfg, "--addr", "127.0.0.1:0")
	ready(t, url)
	ev, err := recorded.Body(os.DirFS("../fixtures/recorded"), "0007-spark")
	if err != nil {
		t.Fatal(err)
	}
	ev = regexp.MustCompile(`("job":\s*\{[^{}]*"namespace":\s*)"[^"]*"`).ReplaceAll(ev, []byte(`$1"team-sales"`))
	for _, step := range []struct {
		what, namespace, team string
		want                  int
	}{
		{"another workload", "team-sales", "", http.StatusForbidden},
		{"another workload stating a team", "team-sales", "team-sales", http.StatusForbidden},
		{"the listed one", "trino", "team-ingest", http.StatusOK},
		{"the listed one again", "trino", "", http.StatusOK},
		{"the listed one past its rate", "trino", "", http.StatusTooManyRequests},
	} {
		req, _ := http.NewRequest(http.MethodPost, url+"/api/v1/lineage", bytes.NewReader(ev))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+iss.Workload(t, step.namespace, "saravus"))
		if step.team != "" {
			req.Header.Set("Saravus-Team", step.team)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != step.want {
			t.Errorf("%s: %d, want %d", step.what, res.StatusCode, step.want)
		}
	}
	s, err := postgres.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	g, err := s.Graph(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Jobs) != 1 || g.Jobs[0].Team != "team-ingest" || g.Jobs[0].Namespace != "team-sales" {
		t.Fatalf("jobs in Postgres: %+v", g.Jobs)
	}
}

// The event being saved when the command is asked to stop, and those that
// wait behind it, are saved and answered.
func TestIntakeSavesWhatWaitsBeforeItStops(t *testing.T) {
	ctx, db := context.Background(), pgtest.NewDB(t)
	t.Setenv("SARAVUS_DATABASE_URL", db)
	iss := sendertest.NewIssuer(t)
	cfg := filepath.Join(t.TempDir(), "saravus.yaml")
	if err := os.WriteFile(cfg, fmt.Appendf(nil, `senders:
  - {issuer: %q, audience: saravus, kind: workload}
ownership:
  workloads:
    - {match: '^team-(.+)$', team: 'team-$1'}
`, iss.URL), 0o600); err != nil {
		t.Fatal(err)
	}
	run, stop := context.WithCancel(ctx)
	defer stop()
	var errb syncBuf
	exited := make(chan int, 1)
	go func() {
		exited <- Execute(run, []string{"intake", "--config", cfg, "--addr", "127.0.0.1:0"}, &bytes.Buffer{}, &errb)
	}()
	re := regexp.MustCompile(`saravus intake: (http://\S+)`)
	var url string
	for deadline := time.Now().Add(20 * time.Second); url == ""; time.Sleep(20 * time.Millisecond) {
		if m := re.FindStringSubmatch(errb.String()); m != nil {
			url = m[1]
		} else if time.Now().After(deadline) {
			t.Fatalf("intake did not start: %s", errb.String())
		}
	}
	ready(t, url)
	c, err := pgx.Connect(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	lock, err := c.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback(ctx) }()
	if _, err := lock.Exec(ctx, "LOCK TABLE jobs IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	ev, err := recorded.Body(os.DirFS("../fixtures/recorded"), "0007-spark")
	if err != nil {
		t.Fatal(err)
	}
	const behind = 20
	token, answered := iss.Workload(t, "team-sales", "saravus"), make(chan string, 1+behind)
	runID := regexp.MustCompile(`("runId":\s*"[^"]*)[0-9a-f]{4}"`)
	send := func(n int) {
		req, _ := http.NewRequest(http.MethodPost, url+"/api/v1/lineage", bytes.NewReader(runID.ReplaceAll(ev, fmt.Appendf(nil, `${1}%04x"`, n))))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			answered <- err.Error()
			return
		}
		_ = res.Body.Close()
		answered <- res.Status
	}
	go send(0)
	for deadline := time.Now().Add(4 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var waiting int
		if err := lock.QueryRow(ctx, "SELECT count(*) FROM pg_locks WHERE NOT granted AND relation = 'jobs'::regclass").Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no event waits for the table")
		}
	}
	for n := range behind {
		go send(n + 1)
	}
	time.Sleep(300 * time.Millisecond)
	stop()
	select {
	case got := <-answered:
		t.Fatalf("answered %q before the event could be saved", got)
	case <-time.After(300 * time.Millisecond):
	}
	if err := lock.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	for range 1 + behind {
		if got := <-answered; got != "200 OK" {
			t.Errorf("answered %q, want 200 OK", got)
		}
	}
	if code := <-exited; code != 0 {
		t.Fatalf("exited %d: %s", code, errb.String())
	}
	var events int
	if err := c.QueryRow(ctx, "SELECT count(*) FROM raw_events").Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != 1+behind {
		t.Fatalf("%d events saved, want %d", events, 1+behind)
	}
}

// The command closes a part of the list of changes that is old.
func TestIntakeRotatesTheListOfChanges(t *testing.T) {
	ctx, db := context.Background(), pgtest.NewDB(t)
	t.Setenv("SARAVUS_DATABASE_URL", db)
	st, err := openStore(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.Record(ctx, storetest.Sales()[0]); err != nil {
		t.Fatal(err)
	}
	c, err := pgx.Connect(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	if _, err := c.Exec(ctx, "UPDATE change_parts SET opened_at = now() - interval '1 hour'"); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "saravus.yaml")
	if err := os.WriteFile(cfg, fmt.Appendf(nil, "senders:\n  - {issuer: %q, audience: saravus, kind: workload}\n", sendertest.NewIssuer(t).URL), 0o600); err != nil {
		t.Fatal(err)
	}
	start(t, "intake", "--config", cfg, "--addr", "127.0.0.1:0")
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var parts int
		if err := c.QueryRow(ctx, "SELECT count(*) FROM pg_inherits WHERE inhparent = 'changes'::regclass").Scan(&parts); err != nil {
			t.Fatal(err)
		}
		if parts == 2 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d parts, want 2", parts)
		}
	}
}

// Intake says what its limits remove before it removes it, and removes it at
// start: here after the limits were a year.
func TestIntakePrunesByTheLimitsOfItsFile(t *testing.T) {
	ctx, db := context.Background(), pgtest.NewDB(t)
	t.Setenv("SARAVUS_DATABASE_URL", db)
	st, err := openStore(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC().Truncate(time.Minute)
	ref := lineage.Ref{Namespace: "shared", Name: "hourly"}
	var all []store.Record
	// Runs four hours apart for a hundred days: 600, of which 84 are the newest
	// 14 days.
	for i := range 600 {
		at := now.Add(-time.Duration(i) * 4 * time.Hour)
		all = append(all, store.Record{Key: fmt.Sprint(i), ReceivedAt: at, Time: at, Sender: "s", Team: "team-sales", Raw: []byte("{}"),
			Job: &store.JobClaim{Ref: ref, Kind: store.Batch}, Run: &store.RunUpdate{ID: storetest.RunID(i), Type: lineage.Complete}})
	}
	for _, o := range st.RecordAll(ctx, all) {
		if o.Err != nil || !o.Stored {
			t.Fatal(o)
		}
	}
	count := func() (events, runs int) {
		c, err := pgx.Connect(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close(ctx) }()
		if err := c.QueryRow(ctx, "SELECT (SELECT count(*) FROM raw_events), (SELECT count(*) FROM runs)").Scan(&events, &runs); err != nil {
			t.Fatal(err)
		}
		return events, runs
	}
	issuer := sendertest.NewIssuer(t).URL
	for _, tc := range []struct {
		file   string
		runs   int
		days   [3]int
		yearly bool
	}{
		// The bound falls a few seconds after a run's minute, so a run exactly at
		// the limit is gone.
		{"retention: {runsDays: 60}\n", 60 * 6, [3]int{14, 60, 400}, false},
		{"retention: {rawEventsDays: 2, runsDays: 7, hopsDays: 60}\n", store.KeptRuns, [3]int{2, 7, 60}, true},
		{"retention: {rawEventsDays: 0}\n", store.KeptRuns, [3]int{0, 90, 400}, false},
	} {
		cfg := writeConfig(t, fmt.Sprintf("senders:\n  - {issuer: %q, audience: saravus, kind: workload}\n", issuer)+tc.file)
		run, stop := context.WithCancel(ctx)
		var errb syncBuf
		done := make(chan int, 1)
		go func() {
			done <- Execute(run, []string{"intake", "--config", cfg, "--addr", "127.0.0.1:0"}, &bytes.Buffer{}, &errb)
		}()
		for deadline := time.Now().Add(20 * time.Second); !strings.Contains(errb.String(), `"msg":"pruned"`) && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
		}
		stop()
		<-done
		// A day of events stays until all of it is past the limit.
		from, left := store.Day(now.AddDate(0, 0, -tc.days[0])), 0
		for _, r := range all {
			if tc.days[0] > 0 && !r.ReceivedAt.Before(from) {
				left++
			}
		}
		if events, runs := count(); events != left || runs != tc.runs {
			t.Errorf("%s: %d events and %d runs are left, want %d and %d", tc.file, events, runs, left, tc.runs)
		}
		said, then, _ := strings.Cut(errb.String(), `"msg":"pruned"`)
		if then == "" {
			t.Errorf("%s: no word of what went:\n%s", tc.file, said)
		}
		for i, key := range []string{"events_before", "runs_before", "hops_unseen_since"} {
			m := regexp.MustCompile(`"` + key + `":"([^"]+)"`).FindStringSubmatch(said)
			if i == 0 && tc.days[0] == 0 {
				if m == nil || m[1] != "all, none is kept" {
					t.Errorf("%s: of raw events it says %q", tc.file, m)
				}
				continue
			}
			if m == nil {
				t.Fatalf("%s: %s is not said before:\n%s", tc.file, key, errb.String())
			}
			at, err := time.Parse(time.RFC3339, m[1])
			want := now.AddDate(0, 0, -tc.days[i])
			if i == 0 {
				want = from
			}
			if err != nil || at.Sub(want).Abs() > 2*time.Minute {
				t.Errorf("%s: %s is %s, %v", tc.file, key, m[1], err)
			}
		}
		if strings.Contains(said, "once a year") != tc.yearly {
			t.Errorf("%s: on yearly jobs it says\n%s", tc.file, said)
		}
	}
}
