// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package intake_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/fixtures"
	"github.com/aimd54/saravus/internal/fixtures/recorded"
	"github.com/aimd54/saravus/internal/intake"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/sender"
	"github.com/aimd54/saravus/internal/sender/sendertest"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
)

type logs struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logs) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

type rig struct {
	iss, people *sendertest.Issuer
	st          store.Store
	url         string
	logs        *logs
}

func newRig(t *testing.T, change ...func(*intake.Options)) *rig {
	t.Helper()
	r := &rig{iss: sendertest.NewIssuer(t), people: sendertest.NewIssuer(t), st: memory.New(), logs: &logs{}}
	c, err := config.Load("../../docs/saravus.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := owner.Compile(c.Ownership)
	if err != nil {
		t.Fatal(err)
	}
	v, err := sender.New([]config.Sender{
		{Issuer: r.iss.URL, Audience: "saravus", Kind: "workload"},
		{Issuer: r.people.URL, Audience: "saravus", Kind: "person", GroupsClaim: "groups"},
	})
	if err != nil {
		t.Fatal(err)
	}
	o := intake.Options{Verifier: v, Owners: rules, Store: r.st, Log: slog.New(slog.NewJSONHandler(r.logs, nil)),
		MaxBytes: 1 << 20, Rate: rate.Inf, Burst: 1, Now: func() time.Time { return storetest.At(10, 0, 0, 0) }}
	for _, f := range change {
		f(&o)
	}
	srv := httptest.NewServer(intake.New(o))
	t.Cleanup(srv.Close)
	r.url = srv.URL
	return r
}

func (r *rig) token(t *testing.T, team string) string { return r.iss.Workload(t, team, "saravus") }

func (r *rig) get(t *testing.T, path string) (int, http.Header, string) {
	t.Helper()
	res, err := http.Get(r.url + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, res.Header, string(b)
}

func (r *rig) post(t *testing.T, token string, body []byte) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, r.url+"/api/v1/lineage", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	var said struct{ Error string }
	if err := json.Unmarshal(b, &said); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	// Every refusal is one a sender can tell from a proxy's.
	if res.StatusCode != http.StatusOK && intake.Reason(said.Error) == "" {
		t.Errorf("intake does not know its own refusal %q", said.Error)
	}
	return res.StatusCode, res.Header, string(b)
}

// body returns a recorded body, as in "0007-spark".
func body(t *testing.T, name string) []byte {
	t.Helper()
	b, err := recorded.Body(os.DirFS("../fixtures/recorded"), name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func file(t *testing.T, name string) []byte {
	t.Helper()
	b, err := fs.ReadFile(fixtures.FS, name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func graph(t *testing.T, s store.Store) store.Graph {
	t.Helper()
	g, err := s.Graph(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestAnotherTeamsJobIsRefused(t *testing.T) {
	r := newRig(t)
	if code, _, answer := r.post(t, r.token(t, "team-ingest"), body(t, "0001-flink")); code != http.StatusOK {
		t.Fatalf("%d %s", code, answer)
	}
	before := graph(t, r.st)
	code, _, answer := r.post(t, r.token(t, "team-sales"), body(t, "0002-flink"))
	if code != http.StatusForbidden || !strings.Contains(answer, "another team") {
		t.Fatalf("%d %s, want 403", code, answer)
	}
	if !reflect.DeepEqual(graph(t, r.st), before) {
		t.Fatal("a refused event changed the graph")
	}
	if l := r.logs.String(); !strings.Contains(l, `"msg":"event refused"`) || !strings.Contains(l, "system:serviceaccount:team-sales:sender") {
		t.Fatalf("log %s", l)
	}
}

func personEvent(t *testing.T, jobNamespace string) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(body(t, "0009-spark"), &doc); err != nil {
		t.Fatal(err)
	}
	doc["job"] = map[string]any{"namespace": jobNamespace, "name": "notebook"}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAPersonSendsForTheirTeamOnly(t *testing.T) {
	r := newRig(t)
	member := r.people.Person(t, "alice", []string{"/team-sales"}, "saravus")
	if code, _, answer := r.post(t, member, personEvent(t, "team-sales")); code != http.StatusOK {
		t.Fatalf("a member: %d %s", code, answer)
	}
	g := graph(t, r.st)
	if len(g.Jobs) != 1 || g.Jobs[0].Team != "team-sales" || g.Jobs[0].Name != "notebook" {
		t.Fatalf("jobs %+v", g.Jobs)
	}
	outsider := r.people.Person(t, "bob", []string{"/team-ingest"}, "saravus")
	if code, _, answer := r.post(t, outsider, personEvent(t, "team-sales")); code != http.StatusForbidden {
		t.Fatalf("not a member: %d %s", code, answer)
	}
}

func TestMalformedEventsAreRefusedAndLogged(t *testing.T) {
	r := newRig(t)
	entries, err := fs.ReadDir(fixtures.FS, "rejected")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		code, _, answer := r.post(t, r.token(t, "team-sales"), file(t, "rejected/"+e.Name()))
		if code != http.StatusBadRequest || !strings.Contains(answer, "not an OpenLineage event") {
			t.Errorf("%s: %d %s, want 400", e.Name(), code, answer)
		}
	}
	if n := strings.Count(r.logs.String(), `"level":"WARN","msg":"event refused"`); n != len(entries) {
		t.Fatalf("%d warnings logged, want %d:\n%s", n, len(entries), r.logs.String())
	}
	if len(graph(t, r.st).Jobs) != 0 {
		t.Fatal("a malformed event recorded a job")
	}
}

func TestRequestErrors(t *testing.T) {
	r := newRig(t, func(o *intake.Options) { o.MaxBytes = 200 })
	ev := body(t, "0007-spark")
	small := file(t, "rejected/not-an-object.json")
	code, h, _ := r.post(t, "", small)
	if code != http.StatusUnauthorized || !strings.HasPrefix(h.Get("WWW-Authenticate"), "Bearer") {
		t.Errorf("no token: %d %q", code, h.Get("WWW-Authenticate"))
	}
	if code, _, _ := r.post(t, r.iss.Workload(t, "team-sales", "catalog"), small); code != http.StatusUnauthorized {
		t.Errorf("another audience: %d", code)
	}
	if code, _, _ := r.post(t, r.token(t, "team-sales"), ev); code != http.StatusRequestEntityTooLarge {
		t.Errorf("above the limit: %d", code)
	}
	req, _ := http.NewRequest(http.MethodPost, r.url+"/api/v1/lineage", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("Authorization", "Bearer "+r.token(t, "team-sales"))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain: %d", res.StatusCode)
	}
	res, err = http.Get(r.url + "/api/v1/lineage")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", res.StatusCode)
	}
}

func TestUnreachableKeysAnswer503(t *testing.T) {
	r := newRig(t)
	r.iss.Down(true)
	code, h, _ := r.post(t, r.token(t, "team-sales"), body(t, "0007-spark"))
	if code != http.StatusServiceUnavailable || h.Get("Retry-After") != "5" {
		t.Fatalf("%d, Retry-After %q", code, h.Get("Retry-After"))
	}
}

type down struct{ store.Store }

func (down) Record(context.Context, store.Record) (bool, error) { return false, store.ErrUnavailable }
func (down) Ping(context.Context) error                         { return store.ErrUnavailable }

type failing struct {
	store.Store
	err error
}

func (f failing) Record(context.Context, store.Record) (bool, error) {
	return false, fmt.Errorf("%w: what Postgres said", f.err)
}

func TestAnEventTheStoreHadNoRoomOrTurnForMayBeSentAgain(t *testing.T) {
	for reason, err := range map[string]error{"store_busy": store.ErrBusy, "store_disk_full": store.ErrNoSpace} {
		var c counts
		r := newRig(t, func(o *intake.Options) { o.Store, o.Count = failing{memory.New(), err}, c.add })
		code, h, answer := r.post(t, r.token(t, "team-sales"), body(t, "0007-spark"))
		if code != http.StatusServiceUnavailable || h.Get("Retry-After") != "5" || !strings.Contains(answer, err.Error()) || strings.Contains(answer, "Postgres") {
			t.Errorf("%s: %d %q %s", reason, code, h.Get("Retry-After"), answer)
		}
		if got := c.taken(); !slices.Equal(got, []intake.Result{{Outcome: "failed", Reason: reason}}) {
			t.Errorf("%s: counted %+v", reason, got)
		}
	}
}

type full struct{ store.Store }

func (full) Record(context.Context, store.Record) (bool, error) { return false, store.ErrFull }

// Before intake has started, the queue is not asked.
func TestATooLongQueueAnswers503(t *testing.T) {
	var c counts
	started := false
	r := newRig(t, func(o *intake.Options) {
		o.Store, o.Count, o.Started = full{memory.New()}, c.add, func() bool { return started }
	})
	if code, _, answer := r.post(t, r.token(t, "team-sales"), body(t, "0007-spark")); code != http.StatusServiceUnavailable || !strings.Contains(answer, "still starting") {
		t.Fatalf("before the start: %d %s", code, answer)
	}
	started = true
	code, h, answer := r.post(t, r.token(t, "team-sales"), body(t, "0007-spark"))
	if code != http.StatusServiceUnavailable || h.Get("Retry-After") != "5" || !strings.Contains(answer, "too many events wait") {
		t.Fatalf("%d %q %s", code, h.Get("Retry-After"), answer)
	}
	if got := c.taken(); !slices.Equal(got, []intake.Result{{Outcome: "failed", Reason: "not_started"}, {Outcome: "failed", Reason: "queue_full"}}) {
		t.Errorf("counted %+v", got)
	}
}

func TestAStoreThatCannotBeReached(t *testing.T) {
	r := newRig(t, func(o *intake.Options) { o.Store = down{memory.New()} })
	code, h, answer := r.post(t, r.token(t, "team-sales"), body(t, "0007-spark"))
	if code != http.StatusServiceUnavailable || h.Get("Retry-After") != "5" || !strings.Contains(answer, "store") {
		t.Fatalf("record: %d %q %s", code, h.Get("Retry-After"), answer)
	}
	// Intake stays ready, so that senders go on getting this answer.
	if code, _, said := r.get(t, "/readyz"); code != http.StatusOK || said != "ok\n" {
		t.Fatalf("readyz: %d %q", code, said)
	}
}

// Until intake has started, an event that would be recorded is to be sent
// again, one that never will be is refused as usual, and nothing is
// recorded.
func TestBeforeIntakeHasStarted(t *testing.T) {
	var started atomic.Bool
	var c counts
	r := newRig(t, func(o *intake.Options) { o.Started, o.Count = started.Load, c.add })
	ev := body(t, "0007-spark")
	if code, _, _ := r.get(t, "/healthz"); code != http.StatusOK {
		t.Errorf("healthz: %d", code)
	}
	if code, _, said := r.get(t, "/readyz"); code != http.StatusServiceUnavailable || said != "intake is still starting\n" {
		t.Errorf("readyz: %d %q", code, said)
	}
	code, h, said := r.post(t, r.token(t, "team-sales"), ev)
	if code != http.StatusServiceUnavailable || h.Get("Retry-After") != "5" || !strings.Contains(said, "intake is still starting") {
		t.Errorf("event: %d, Retry-After %q, %s", code, h.Get("Retry-After"), said)
	}
	if got := c.taken(); !slices.Equal(got, []intake.Result{{Outcome: "failed", Reason: "not_started"}}) {
		t.Errorf("counted %+v", got)
	}
	if code, _, _ := r.post(t, "x", ev); code != http.StatusUnauthorized {
		t.Errorf("a bad token: %d", code)
	}
	if code, _, _ := r.post(t, r.token(t, "team-sales"), []byte("{}")); code != http.StatusBadRequest {
		t.Errorf("no event: %d", code)
	}
	if g, err := r.st.Graph(context.Background()); err != nil || len(g.Jobs) != 0 {
		t.Errorf("recorded %+v, %v", g.Jobs, err)
	}
	started.Store(true)
	if code, _, said := r.get(t, "/readyz"); code != http.StatusOK || said != "ok\n" {
		t.Errorf("readyz once started: %d %q", code, said)
	}
	if code, _, said := r.post(t, r.token(t, "team-sales"), ev); code != http.StatusOK || !strings.Contains(said, "stored") {
		t.Errorf("event once started: %d %s", code, said)
	}
}

func TestTheRateIsPerSender(t *testing.T) {
	r := newRig(t, func(o *intake.Options) { o.Rate, o.Burst = rate.Every(time.Hour), 2 })
	sales, ev := r.token(t, "team-sales"), [][]byte{body(t, "0007-spark"), body(t, "0008-spark"), body(t, "0009-spark")}
	for i := range 2 {
		if code, _, answer := r.post(t, sales, ev[i]); code != http.StatusOK {
			t.Fatalf("event %d: %d %s", i, code, answer)
		}
	}
	// Another token for the same sender shares its bucket.
	claims := r.iss.Claims("team-sales", "saravus")
	claims["jti"] = "another"
	again := r.iss.Sign(t, claims)
	if again == sales {
		t.Fatal("the second token is the first")
	}
	code, h, _ := r.post(t, again, ev[2])
	if code != http.StatusTooManyRequests || h.Get("Retry-After") == "" || h.Get("Retry-After") == "0" {
		t.Fatalf("third: %d, Retry-After %q", code, h.Get("Retry-After"))
	}
	if code, _, answer := r.post(t, r.token(t, "team-ingest"), body(t, "0001-flink")); code != http.StatusOK {
		t.Fatalf("another sender: %d %s", code, answer)
	}
}

// Each of two jobs records its run under one ID, whether or not their events
// also have one time.
func TestTwoJobsMaySendOneRunID(t *testing.T) {
	r := newRig(t)
	sales := r.token(t, "team-sales")
	first, err := lineage.Parse(body(t, "0007-spark"))
	if err != nil {
		t.Fatal(err)
	}
	send := func(job string, at time.Time) {
		t.Helper()
		var e map[string]any
		if err := json.Unmarshal(body(t, "0007-spark"), &e); err != nil {
			t.Fatal(err)
		}
		e["job"].(map[string]any)["name"] = job
		e["eventTime"] = at.Format(time.RFC3339Nano)
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		if code, _, answer := r.post(t, sales, b); code != http.StatusOK || strings.TrimSpace(answer) != `{"status":"stored"}` {
			t.Errorf("%s: %d %s, want 200 stored", job, code, answer)
		}
	}
	send(first.Job.Name, first.Time)
	send("same_time", first.Time)
	send("another_time", first.Time.Add(time.Minute))
	for _, job := range []string{first.Job.Name, "same_time", "another_time"} {
		rs, err := r.st.Runs(context.Background(), lineage.Ref{Namespace: first.Job.Namespace, Name: job}, 10)
		if err != nil || len(rs) != 1 || rs[0].ID != first.RunID {
			t.Errorf("%s: runs %+v, %v; want %s", job, rs, err, first.RunID)
		}
	}
	if evs, err := r.st.Events(context.Background(), 10); err != nil || len(evs) != 3 {
		t.Errorf("%d raw events, %v; want 3", len(evs), err)
	}
}

// A parent keeps its ID whatever its event says of its job, and its job only
// when that could be recorded.
func TestAParentWithoutAUsableJobKeepsItsID(t *testing.T) {
	const above = "01a27a71-0000-7000-8000-000000000001"
	long := strings.Repeat("x", lineage.MaxRef)
	run := map[string]any{"runId": strings.ToUpper(above)}
	for name, tc := range map[string]struct {
		facet  map[string]any
		parent string
		job    lineage.Ref
	}{
		"a job":           {map[string]any{"run": run, "job": map[string]any{"namespace": "ns", "name": "above"}}, above, lineage.Ref{Namespace: "ns", Name: "above"}},
		"no namespace":    {map[string]any{"run": run, "job": map[string]any{"name": "above"}}, above, lineage.Ref{Name: "above"}},
		"no job":          {map[string]any{"run": run}, above, lineage.Ref{}},
		"a null job":      {map[string]any{"run": run, "job": nil}, above, lineage.Ref{}},
		"no name":         {map[string]any{"run": run, "job": map[string]any{"namespace": "ns"}}, above, lineage.Ref{}},
		"a NUL":           {map[string]any{"run": run, "job": map[string]any{"namespace": "ns", "name": "a\x00b"}}, above, lineage.Ref{}},
		"a mangled name":  {map[string]any{"run": run, "job": map[string]any{"namespace": "ns", "name": "a\ufffdb"}}, above, lineage.Ref{}},
		"a long name":     {map[string]any{"run": run, "job": map[string]any{"namespace": "ns", "name": long}}, above, lineage.Ref{}},
		"a job as a text": {map[string]any{"run": run, "job": "ns/above"}, "", lineage.Ref{}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			var e map[string]any
			if err := json.Unmarshal(body(t, "0007-spark"), &e); err != nil {
				t.Fatal(err)
			}
			parent := e["run"].(map[string]any)["facets"].(map[string]any)["parent"].(map[string]any)
			delete(parent, "job")
			maps.Copy(parent, tc.facet)
			b, err := json.Marshal(e)
			if err != nil {
				t.Fatal(err)
			}
			if code, _, answer := r.post(t, r.token(t, "team-sales"), b); code != http.StatusOK {
				t.Fatalf("%d %s", code, answer)
			}
			ev, err := lineage.Parse(b)
			if err != nil {
				t.Fatal(err)
			}
			rs, err := r.st.Runs(context.Background(), ev.Job.Ref, 10)
			if err != nil || len(rs) != 1 || rs[0].Parent != tc.parent || rs[0].ParentJob != tc.job {
				t.Fatalf("%+v, %v; want the parent %q of %q", rs, err, tc.parent, tc.job)
			}
		})
	}
}

func TestTheBodyTimeoutIsThirtySecondsUnlessSet(t *testing.T) {
	if got := intake.WithDefaults(intake.Options{}).BodyTimeout; got != 30*time.Second {
		t.Errorf("default %v, want 30s", got)
	}
	if got := intake.WithDefaults(intake.Options{BodyTimeout: time.Second}).BodyTimeout; got != time.Second {
		t.Errorf("set to 1s, got %v", got)
	}
}

func TestASlowBodyIsCutOff(t *testing.T) {
	var c counts
	r := newRig(t, func(o *intake.Options) { o.BodyTimeout = 200 * time.Millisecond; o.Count = c.add })
	conn, err := net.Dial("tcp", strings.TrimPrefix(r.url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, err = fmt.Fprintf(conn, "POST /api/v1/lineage HTTP/1.1\r\nHost: intake\r\nContent-Type: application/json\r\n"+
		"Authorization: Bearer %s\r\nContent-Length: 1000\r\n\r\n{\"eventType\":", r.token(t, "team-sales"))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusRequestTimeout || time.Since(start) > 2*time.Second {
		t.Fatalf("status %d after %v, want 408 within 2s", res.StatusCode, time.Since(start))
	}
	if !strings.Contains(r.logs.String(), `"reason":"body read timeout"`) {
		t.Fatalf("not logged: %s", r.logs.String())
	}
	if got := c.taken(); !slices.Equal(got, []intake.Result{{Outcome: intake.Refused, Reason: "slow_body"}}) {
		t.Errorf("counted %+v", got)
	}
}

func TestTheSizeLimitIsExact(t *testing.T) {
	ev := body(t, "0007-spark")
	r := newRig(t, func(o *intake.Options) { o.MaxBytes = int64(len(ev)) })
	if code, _, answer := r.post(t, r.token(t, "team-sales"), ev); code != http.StatusOK {
		t.Fatalf("at the limit: %d %s", code, answer)
	}
	over := append(append([]byte{}, ev...), ' ')
	if code, _, answer := r.post(t, r.token(t, "team-sales"), over); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("one byte over: %d %s", code, answer)
	}
}

func TestTheTokenForTheKeysIsNeitherLoggedNorAnswered(t *testing.T) {
	iss := sendertest.NewIssuer(t)
	iss.RequireToken("another")
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("canary-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	v, err := sender.New([]config.Sender{{Issuer: iss.URL, Audience: "saravus", Kind: "workload", JWKSURL: iss.URL + "/keys", JWKSTokenFile: tokenFile}})
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t, func(o *intake.Options) { o.Verifier = v })
	code, h, answer := r.post(t, iss.Workload(t, "team-sales", "saravus"), body(t, "0007-spark"))
	if code != http.StatusServiceUnavailable || h.Get("Retry-After") != "5" {
		t.Fatalf("%d, Retry-After %q", code, h.Get("Retry-After"))
	}
	if got := iss.KeyRequests(); len(got) != 1 || got[0] != "Bearer canary-token" {
		t.Fatalf("the keys were asked for with %q", got)
	}
	if !strings.Contains(r.logs.String(), "answered 401") {
		t.Fatalf("the log does not say why: %s", r.logs)
	}
	if strings.Contains(r.logs.String()+answer+fmt.Sprint(h), "canary-token") {
		t.Fatalf("the token is in the log or the answer: %s %s %v", r.logs, answer, h)
	}
}

// Without the issuers' keys intake is not ready, and handles the events that
// reach it all the same.
func TestBeforeTheKeysAreFetched(t *testing.T) {
	var keyed atomic.Bool
	r := newRig(t, func(o *intake.Options) { o.Keyed = keyed.Load })
	if code, _, said := r.get(t, "/readyz"); code != http.StatusServiceUnavailable || said != "intake is still fetching its issuers' keys\n" {
		t.Errorf("readyz: %d %q", code, said)
	}
	if code, _, _ := r.get(t, "/healthz"); code != http.StatusOK {
		t.Errorf("healthz: %d", code)
	}
	if code, _, said := r.post(t, r.token(t, "team-sales"), body(t, "0007-spark")); code != http.StatusOK {
		t.Errorf("event: %d %s", code, said)
	}
	keyed.Store(true)
	if code, _, said := r.get(t, "/readyz"); code != http.StatusOK || said != "ok\n" {
		t.Errorf("readyz with the keys: %d %q", code, said)
	}
}
