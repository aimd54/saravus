// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

//go:build postgres

package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/oidc/oidctest"
	"github.com/aimd54/saravus/internal/sender/sendertest"
	"github.com/aimd54/saravus/internal/store/postgres/pgtest"
	"github.com/aimd54/saravus/internal/storesrc"
)

// A metrics page can be read by people who may not see the hops behind it.
// Events are recorded, refused and relayed, and journeys drawn, under names
// that appear nowhere else; no role's page may hold one.
func TestMetricsNameNobody(t *testing.T) {
	t.Setenv("SARAVUS_DATABASE_URL", pgtest.NewDB(t))
	const runID, orphan = "01a27a71-1313-7b01-87bb-ca9a47000001", "01a27a71-1313-7b01-87bb-ca9a47000002"
	iss, people, provider := sendertest.NewIssuer(t), sendertest.NewIssuer(t), oidctest.New(t)
	provider.Set(func(b *oidctest.Behaviour) { b.Groups = []string{"/team-canary"} })
	inMetrics, webMetrics, relayMetrics, webAddr := freeAddr(t), freeAddr(t), freeAddr(t), freeAddr(t)
	login := provider.Login(t, "http://"+webAddr)
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(iss.Workload(t, "canary-trino", "saravus")), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := func(target string) string {
		return writeConfig(t, fmt.Sprintf(`senders:
  - issuer: %q
    audience: saravus
    kind: workload
    actsFor: [{namespace: canary-trino, name: sender, jobNamespaces: [canary-queries]}]
  - {issuer: %q, audience: saravus, kind: person, groupsClaim: groups}
ownership:
  workloads: [{match: '^team-(.+)$', team: 'team-$1'}]
  people: [{match: '^/?team-(.+)$', team: 'team-$1'}]
  personJobs: [{match: '^team-(.+)$', team: 'team-$1'}]
health: {fadeAfter: 876000h}
login: {issuer: %q, clientID: saravus, publicURL: %q, assertionFile: %q}
relay: {target: %q, tokenFile: %q, jobNamespace: canary-queries, datasetNamespace: 'trino://canary.internal:8080'}
`, iss.URL, people.URL, login.Issuer, login.PublicURL, login.AssertionFile, target, token))
	}
	in := start(t, "intake", "--config", cfg("https://intake.internal"), "--addr", "127.0.0.1:0", "--metrics-addr", inMetrics)

	job := lineage.Ref{Namespace: "team-canary", Name: "canary_job"}
	event := func(job lineage.Ref, run string) []byte {
		b, err := recorded.Body(os.DirFS("../fixtures/recorded"), "0007-spark")
		if err != nil {
			t.Fatal(err)
		}
		var e map[string]any
		if err := json.Unmarshal(b, &e); err != nil {
			t.Fatal(err)
		}
		e["job"].(map[string]any)["namespace"], e["job"].(map[string]any)["name"] = job.Namespace, job.Name
		e["run"].(map[string]any)["runId"] = run
		e["outputs"] = []any{map[string]any{"namespace": "iceberg://canary.internal", "name": "canary.table"}}
		if b, err = json.Marshal(e); err != nil {
			t.Fatal(err)
		}
		return b
	}
	workload, person := iss.Workload(t, "team-canary", "saravus"), people.Person(t, "canary-person", []string{"/team-canary"}, "saravus")
	notebook := lineage.Ref{Namespace: "team-canary", Name: "canary_notebook"}
	for _, step := range []struct {
		what, token string
		body        []byte
		status      int
	}{
		{"a workload's event", workload, event(job, runID), 200},
		{"the same again", workload, event(job, runID), 200},
		{"a person's", person, event(notebook, orphan), 200},
		{"another team's job", iss.Workload(t, "team-canary2", "saravus"), event(job, orphan), 403},
		{"a sender without a team", iss.Workload(t, "canary-nobody", "saravus"), event(job, orphan), 403},
		{"a listed sender outside its namespaces", iss.Workload(t, "canary-trino", "saravus"), event(job, orphan), 403},
		{"no event", workload, []byte(`{"canary": "canary"}`), 400},
		{"no token", "canary", event(job, runID), 401},
	} {
		req, _ := http.NewRequest(http.MethodPost, in+"/api/v1/lineage", bytes.NewReader(step.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+step.token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != step.status {
			t.Fatalf("%s: %d %s, want %d", step.what, res.StatusCode, b, step.status)
		}
	}

	rel := start(t, "relay", "--config", cfg(in), "--addr", "127.0.0.1:0", "--metrics-addr", relayMetrics)
	query, err := os.ReadFile("../fixtures/listener/http/insert-one-team/0012-trino.json")
	if err != nil {
		t.Fatal(err)
	}
	query = []byte(strings.NewReplacer("alice", "canary-user", "20261223_232009_00011_4j5wg", "canary_query").Replace(string(query)))
	for _, b := range [][]byte{query, query, []byte(`{"canary": 1`)} {
		res, err := http.Post(rel+"/trino", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
	}

	web := start(t, "web", "--config", cfg("https://intake.internal"), "--addr", webAddr, "--metrics-addr", webMetrics)
	ready(t, web)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	alice := &http.Client{Jar: jar}
	get := func(path string, status int, holds string) {
		t.Helper()
		res, err := alice.Get(web + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		if b, _ := io.ReadAll(res.Body); status != 0 && res.StatusCode != status || !strings.Contains(string(b), holds) {
			t.Fatalf("%s: %d %s, want %d and %q", path, res.StatusCode, b, status, holds)
		}
	}
	hop := storesrc.JobID(job)
	get("/auth/login?return=/", 0, "")
	get("/api/v1/me", 200, "team-canary")
	get("/api/v1/journeys", 200, "canary.table")
	get("/api/v1/journeys/"+hop+"?direction=both", 200, "canary_job")
	get("/api/v1/hops/"+hop+"/history", 200, runID)
	get("/api/v1/journeys/canary-hop", 404, "no such hop")
	ctx, leave := context.WithTimeout(context.Background(), 30*time.Second)
	defer leave()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, web+"/api/v1/journeys/"+hop+"/live?direction=both", nil)
	live, err := alice.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Body.Close() }()
	if line, err := bufio.NewReader(live.Body).ReadString('\n'); err != nil || line != "retry: 3000\n" {
		t.Fatalf("the stream begins with %q, %v", line, err)
	}

	pages := map[string]string{}
	for role, page := range map[string]struct {
		addr string
		has  []string
	}{
		"intake": {inMetrics, []string{
			`saravus_build_info{commit="none",role="intake",version="dev"} 1`, "saravus_store_reachable 1",
			// The two events above and the relay's START and COMPLETE.
			`saravus_intake_events_total{outcome="stored",reason=""} 4`, `saravus_intake_events_total{outcome="duplicate",reason=""} 1`,
			`saravus_intake_events_total{outcome="refused",reason="job_claimed"} 1`, `saravus_intake_events_total{outcome="refused",reason="no_team"} 1`,
			`saravus_intake_events_total{outcome="refused",reason="job_namespace"} 1`, `saravus_intake_events_total{outcome="refused",reason="schema"} 1`,
			`saravus_intake_events_total{outcome="refused",reason="bad_token"} 1`, `saravus_store_task_runs_total{result="ok",task="prune"} 1`,
			// The five that reached the store, and the one refused there.
			"saravus_store_record_duration_seconds_count 6"}},
		"relay": {relayMetrics, []string{`saravus_relay_queries_total{outcome="sent"} 1`, `saravus_relay_events_total{verdict="repeated"} 1`,
			`saravus_relay_events_total{verdict="unreadable"} 1`, "saravus_relay_queue_max_queries 10000"}},
		"web": {webMetrics, []string{`saravus_web_draw_duration_seconds_count{view="journey"} 2`, `saravus_web_draw_duration_seconds_count{view="history"} 1`,
			`saravus_web_draw_duration_seconds_count{view="list"} 1`, "saravus_web_streams 1", "saravus_store_reachable 1",
			`saravus_web_graph_loads_total{result="level"} 1`, "saravus_web_graph_unread_hops 0"}},
	} {
		missing := page.has
		for deadline := time.Now().Add(10 * time.Second); len(missing) > 0 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			_, pages[role] = fetch(t, "http://"+page.addr+"/metrics")
			missing = nil
			for _, line := range page.has {
				if !strings.Contains(pages[role], line+"\n") {
					missing = append(missing, line)
				}
			}
		}
		if len(missing) > 0 {
			t.Errorf("%s lacks %q:\n%s", role, missing, pages[role])
		}
	}
	for addr, name := range map[string]string{inMetrics: `saravus_store_task_runs_total{result="ok",task="rotate"}`, webMetrics: "saravus_web_graph_level_timestamp_seconds"} {
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if _, page := fetch(t, "http://"+addr+"/metrics"); value(t, page, name) > 0 {
				break
			} else if time.Now().After(deadline) {
				t.Errorf("%s stays at 0", name)
				break
			}
		}
	}
	for role, page := range pages {
		if v := value(t, page, "saravus_started"); v != 1 {
			t.Errorf("%s has started: %v, want 1", role, v)
		}
	}
	host := func(url string) string { return strings.TrimPrefix(url, "http://") }
	for role, page := range pages {
		for _, name := range []string{"canary", "serviceaccount", "alice", "lake.sales", "ca9a47", hop, storesrc.JobID(notebook), "/api/", "openlineage",
			host(iss.URL), host(people.URL), host(provider.URL), host(in), host(web), host(rel)} {
			if strings.Contains(strings.ToLower(page), name) {
				t.Errorf("the page of %s holds %q:\n%s", role, name, page)
			}
		}
	}
	for _, url := range []string{in, web, rel} {
		if _, body := fetch(t, url+"/metrics"); strings.Contains(body, "saravus_build_info") {
			t.Errorf("%s serves the page", url)
		}
	}
}

// value reads one series of a page.
func value(t *testing.T, page, series string) float64 {
	t.Helper()
	for line := range strings.Lines(page) {
		if v, ok := strings.CutPrefix(line, series+" "); ok {
			n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
	}
	t.Fatalf("no %s in %s", series, page)
	return 0
}

// While another process migrates, a role says on its page that it has not
// started.
func TestMetricsSayThatARoleWaitsForTheSchema(t *testing.T) {
	ctx, db := context.Background(), pgtest.NewDB(t)
	t.Setenv("SARAVUS_DATABASE_URL", db)
	cfg := writeConfig(t, fmt.Sprintf("senders:\n  - {issuer: %q, audience: saravus, kind: workload}\n", sendertest.NewIssuer(t).URL))
	for role, args := range map[string][]string{"intake": {"intake", "--config", cfg}, "web": {"web"}} {
		c, err := pgx.Connect(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Exec(ctx, "SELECT pg_advisory_lock($1)", int64(0x7361726176757300)); err != nil {
			t.Fatal(err)
		}
		own := freeAddr(t)
		run, stop := context.WithCancel(ctx)
		var errb syncBuf
		done := make(chan int, 1)
		go func() {
			done <- Execute(run, append(args, "--addr", "127.0.0.1:0", "--metrics-addr", own), &bytes.Buffer{}, &errb)
		}()
		started := func(want float64) {
			t.Helper()
			var got float64 = -1
			for deadline := time.Now().Add(10 * time.Second); got != want && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				if res, err := http.Get("http://" + own + "/metrics"); err == nil {
					b, _ := io.ReadAll(res.Body)
					_ = res.Body.Close()
					got = value(t, string(b), "saravus_started")
				}
			}
			if got != want {
				t.Errorf("%s has started: %v, want %v: %s", role, got, want, errb.String())
			}
		}
		started(0)
		time.Sleep(300 * time.Millisecond)
		started(0)
		if serves := strings.Contains(errb.String(), "saravus "+role+": "); serves != (role == "web") {
			t.Errorf("%s serves before the schema is there: %v", role, serves)
		}
		_ = c.Close(ctx)
		started(1)
		stop()
		if code := <-done; code != 0 {
			t.Errorf("%s exited %d: %s", role, code, errb.String())
		}
	}
}
