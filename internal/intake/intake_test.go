// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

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
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/fixtures"
	"github.com/aimd54/saravus/internal/intake"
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
	return res.StatusCode, res.Header, string(b)
}

func lines(t *testing.T, name string) [][]byte {
	t.Helper()
	ls, err := fixtures.Lines(name)
	if err != nil {
		t.Fatal(err)
	}
	return ls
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

// The events, sent as their teams, leave exactly what the hand-written
// records leave: intake's reading of the events is the store suite's.
func TestTheSyntheticEventsAreRecorded(t *testing.T) {
	r := newRig(t)
	send := func(team, name string, wantDuplicate int) {
		for i, b := range lines(t, name) {
			code, _, body := r.post(t, r.token(t, team), b)
			want := `{"status":"stored"}`
			if i == wantDuplicate {
				want = `{"status":"duplicate"}`
			}
			if code != http.StatusOK || strings.TrimSpace(body) != want {
				t.Fatalf("%s line %d: %d %s, want 200 %s", name, i+1, code, body, want)
			}
		}
	}
	send("team-ingest", "team-ingest.ndjson", -1)
	send("team-sales", "team-sales.ndjson", 6) // line 7 repeats line 4
	if got, want := graph(t, r.st), storetest.WantGraph(); !reflect.DeepEqual(got, want) {
		t.Fatalf("graph:\n got %+v\nwant %+v", got, want)
	}
	for job, want := range storetest.WantRuns() {
		for i := range want {
			want[i].NominalStart = nil // the daily job is Spark's, and only Airflow's nominal time is a schedule
		}
		got, err := r.st.Runs(context.Background(), job, 100)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s runs: %v\n got %+v\nwant %+v", job, err, got, want)
		}
	}
	evs, err := r.st.Events(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 10 {
		t.Fatalf("%d raw events, want 10", len(evs))
	}
	first := lines(t, "team-ingest.ndjson")[0]
	found := false
	for _, e := range evs {
		if bytes.Equal(e.Raw, first) {
			found = e.Team == "team-ingest" && e.Sender == r.iss.URL+" system:serviceaccount:team-ingest:sender" &&
				e.ReceivedAt.Equal(storetest.At(10, 0, 0, 0))
		}
	}
	if !found {
		t.Fatal("the first event is not kept byte for byte with its sender and receipt time")
	}
}

func TestAnotherTeamsJobIsRefused(t *testing.T) {
	r := newRig(t)
	if code, _, body := r.post(t, r.token(t, "team-ingest"), lines(t, "team-ingest.ndjson")[0]); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	before := graph(t, r.st)
	code, _, body := r.post(t, r.token(t, "team-sales"), file(t, "other-team.json"))
	if code != http.StatusForbidden || !strings.Contains(body, "another team") {
		t.Fatalf("%d %s, want 403", code, body)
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
	if err := json.Unmarshal(file(t, "other-team.json"), &doc); err != nil {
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
	if code, _, body := r.post(t, member, personEvent(t, "team-sales")); code != http.StatusOK {
		t.Fatalf("a member: %d %s", code, body)
	}
	g := graph(t, r.st)
	if len(g.Jobs) != 1 || g.Jobs[0].Team != "team-sales" || g.Jobs[0].Name != "notebook" {
		t.Fatalf("jobs %+v", g.Jobs)
	}
	outsider := r.people.Person(t, "bob", []string{"/team-ingest"}, "saravus")
	if code, _, body := r.post(t, outsider, personEvent(t, "team-sales")); code != http.StatusForbidden {
		t.Fatalf("not a member: %d %s", code, body)
	}
}

func TestMalformedEventsAreRefusedAndLogged(t *testing.T) {
	r := newRig(t)
	entries, err := fs.ReadDir(fixtures.FS, "rejected")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		code, _, body := r.post(t, r.token(t, "team-sales"), file(t, "rejected/"+e.Name()))
		if code != http.StatusBadRequest || !strings.Contains(body, "not an OpenLineage event") {
			t.Errorf("%s: %d %s, want 400", e.Name(), code, body)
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
	ev := lines(t, "team-sales.ndjson")[0]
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
	code, h, _ := r.post(t, r.token(t, "team-sales"), lines(t, "team-sales.ndjson")[0])
	if code != http.StatusServiceUnavailable || h.Get("Retry-After") != "5" {
		t.Fatalf("%d, Retry-After %q", code, h.Get("Retry-After"))
	}
}

type down struct{ store.Store }

func (down) Record(context.Context, store.Record) (bool, error) { return false, store.ErrUnavailable }
func (down) Ping(context.Context) error                         { return store.ErrUnavailable }

func TestAStoreThatCannotBeReached(t *testing.T) {
	r := newRig(t, func(o *intake.Options) { o.Store = down{memory.New()} })
	code, h, body := r.post(t, r.token(t, "team-sales"), lines(t, "team-sales.ndjson")[0])
	if code != http.StatusServiceUnavailable || h.Get("Retry-After") != "5" || !strings.Contains(body, "store") {
		t.Fatalf("record: %d %q %s", code, h.Get("Retry-After"), body)
	}
	res, err := http.Get(r.url + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("readyz: %d", res.StatusCode)
	}
	ok := newRig(t)
	res, err = http.Get(ok.url + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK || strings.TrimSpace(string(b)) != "ok" {
		t.Fatalf("readyz with a store: %d %q", res.StatusCode, b)
	}
}

func TestTheRateIsPerSender(t *testing.T) {
	r := newRig(t, func(o *intake.Options) { o.Rate, o.Burst = rate.Every(time.Hour), 2 })
	sales, ev := r.token(t, "team-sales"), lines(t, "team-sales.ndjson")
	for i := range 2 {
		if code, _, body := r.post(t, sales, ev[i]); code != http.StatusOK {
			t.Fatalf("event %d: %d %s", i, code, body)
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
	if code, _, body := r.post(t, r.token(t, "team-ingest"), lines(t, "team-ingest.ndjson")[0]); code != http.StatusOK {
		t.Fatalf("another sender: %d %s", code, body)
	}
}

func TestARunUnderAnotherJobIsAConflict(t *testing.T) {
	r := newRig(t)
	sales := r.token(t, "team-sales")
	ev := lines(t, "team-sales.ndjson")
	if code, _, _ := r.post(t, sales, ev[0]); code != http.StatusOK {
		t.Fatal(code)
	}
	moved := strings.Replace(string(ev[8]), "01970000-0000-7000-8000-000000000005", "01970000-0000-7000-8000-000000000002", 1)
	if code, _, body := r.post(t, sales, []byte(moved)); code != http.StatusConflict {
		t.Fatalf("%d %s, want 409", code, body)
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
	r := newRig(t, func(o *intake.Options) { o.BodyTimeout = 200 * time.Millisecond })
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
}

func TestTheSizeLimitIsExact(t *testing.T) {
	ev := lines(t, "team-sales.ndjson")[0]
	r := newRig(t, func(o *intake.Options) { o.MaxBytes = int64(len(ev)) })
	if code, _, body := r.post(t, r.token(t, "team-sales"), ev); code != http.StatusOK {
		t.Fatalf("at the limit: %d %s", code, body)
	}
	over := append(append([]byte{}, ev...), ' ')
	if code, _, body := r.post(t, r.token(t, "team-sales"), over); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("one byte over: %d %s", code, body)
	}
}
