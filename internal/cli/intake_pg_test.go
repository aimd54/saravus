// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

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
	"sync"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
	"github.com/aimd54/saravus/internal/sender/sendertest"
	"github.com/aimd54/saravus/internal/store/postgres"
	"github.com/aimd54/saravus/internal/store/postgres/pgtest"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// start runs a command until the test ends and returns its address.
func start(t *testing.T, args ...string) string {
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
	re := regexp.MustCompile(`saravus \w+: (http://\S+)`)
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if m := re.FindStringSubmatch(errb.String()); m != nil {
			return m[1]
		}
		select {
		case code := <-done:
			t.Fatalf("%v exited %d: %s", args, code, errb.String())
		case <-time.After(50 * time.Millisecond):
		}
	}
	t.Fatalf("%v did not start: %s", args, errb.String())
	return ""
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
	res, err = http.Get(url + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("readyz: %d", res.StatusCode)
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
