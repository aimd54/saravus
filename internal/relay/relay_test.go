// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package relay_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/relay"
)

func TestLoopbackOnly(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:8082": true, "[::1]:8082": true, "127.0.0.9:0": true,
		":8082": false, "0.0.0.0:8082": false, "[::]:8082": false, "10.0.0.5:8082": false, "relay.internal:8082": false, "localhost:8082": false, "127.0.0.1": false,
	} {
		if err := relay.Loopback(addr); (err == nil) != ok {
			t.Errorf("%s: %v", addr, err)
		}
	}
}

func TestARunIsSentInOrderWithItsTimes(t *testing.T) {
	r := newRig(t, nil)
	r.post(t, bodies(t, "insert-one-team")...)
	r.stop()
	got := r.intake.all()
	if len(got) != 2 || got[0].Type != lineage.Start || got[1].Type != lineage.Complete || got[0].RunID != got[1].RunID {
		t.Fatalf("sent %q", r.intake.lines())
	}
	var e struct{ CreateTime, EndTime time.Time }
	if err := json.Unmarshal(bodies(t, "insert-one-team")[1], &e); err != nil {
		t.Fatal(err)
	}
	if !got[0].Time.Equal(e.CreateTime) || !got[1].Time.Equal(e.EndTime) {
		t.Errorf("from %v to %v, want %v to %v", got[0].Time, got[1].Time, e.CreateTime, e.EndTime)
	}
	if got[0].token != "Bearer "+theToken || got[0].Job.Namespace != "trino" {
		t.Errorf("token %q, namespace %q", got[0].token, got[0].Job.Namespace)
	}
	for _, g := range got {
		if strings.Contains(g.raw, "INSERT INTO") || strings.Contains(strings.ToLower(g.raw), "select ") {
			t.Errorf("the statement is sent: %s", g.raw)
		}
	}
}

func TestAQueryTrinoSendsAgainKeepsItsRun(t *testing.T) {
	r := newRig(t, nil)
	b := bodies(t, "insert-one-team")
	r.post(t, b[1], b[0], b[1], b[1])
	r.stop()
	if got := r.intake.all(); len(got) != 2 {
		t.Fatalf("sent %q", r.intake.lines())
	}
	if c := r.status(t).Counts; c["repeated"] != 2 || c["created"] != 1 || c["queued"] != 1 {
		t.Errorf("counts %v", c)
	}
}

// Another relay gives the same query another run, so its ID cannot be
// worked out from the query's.
func TestRunIDsAreRandom(t *testing.T) {
	seen := map[string]bool{}
	for range 3 {
		r := newRig(t, nil)
		r.post(t, bodies(t, "insert-one-team")...)
		r.stop()
		id := r.intake.all()[0].RunID
		if seen[id] || !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(id) {
			t.Errorf("run ID %s", id)
		}
		seen[id] = true
	}
}

// Whatever intake does, Trino is answered at once, and the events arrive
// afterwards, once each and in each job's order.
func TestTrinoDoesNotWaitForIntake(t *testing.T) {
	const queries = 5
	release := make(chan struct{})
	wait := func(status int, after string) func(int, http.ResponseWriter) bool {
		return func(n int, w http.ResponseWriter) bool {
			if n > 4 {
				return false
			}
			w.Header().Set("Retry-After", after)
			w.WriteHeader(status)
			return true
		}
	}
	for name, answer := range map[string]func(int, http.ResponseWriter) bool{
		"429":          wait(http.StatusTooManyRequests, "3600"),
		"503":          wait(http.StatusServiceUnavailable, "3600"),
		"503 no delay": wait(http.StatusServiceUnavailable, "soon"),
		"500":          wait(http.StatusInternalServerError, ""),
		"502":          wait(http.StatusBadGateway, ""),
		"cut off":      func(n int, w http.ResponseWriter) bool { return n <= 4 && hangUp(w) },
		"slow":         func(int, http.ResponseWriter) bool { <-release; return false },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, nil)
			r.intake.setAnswer(answer)
			var want []string
			began := time.Now()
			for n := range queries {
				r.post(t, numbered(t, n))
				want = append(want, fmt.Sprintf("START alice/lake.sales.t%d", n), fmt.Sprintf("COMPLETE alice/lake.sales.t%d", n))
			}
			if took := time.Since(began); took > 5*time.Second {
				t.Errorf("Trino waited %v", took)
			}
			if name == "slow" {
				if got := r.intake.all(); len(got) != 0 {
					t.Fatalf("recorded before the release: %d", len(got))
				}
				close(release)
			}
			eventually(t, "every event", func() bool { return len(r.intake.all()) == 2*queries })
			var got []string
			for _, line := range r.intake.lines() {
				got = append(got, strings.Join(strings.Fields(line)[:2], " "))
			}
			// A job being retried lets the others go before it.
			if name == "500" || name == "502" || name == "cut off" {
				for n := range queries {
					if slices.Index(got, want[2*n]) > slices.Index(got, want[2*n+1]) {
						t.Errorf("query %d ends before it starts: %q", n, got)
					}
				}
				slices.Sort(got)
				slices.Sort(want)
			}
			same(t, "sent", got, want)
			eventually(t, "the counts", func() bool { return r.status(t).Counts["sent"] == queries })
		})
	}
}

func hangUp(w http.ResponseWriter) bool {
	c, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		panic(err)
	}
	_ = c.Close()
	return true
}

func TestEventsArriveOnceIntakeIsUp(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	target := "http://" + srv.Listener.Addr().String()
	in := &fakeIntake{t: t}
	srv.Config.Handler = in
	r := newRigTo(t, target, func(c *config.Relay) { c.TokenFile += ".later" })
	r.post(t, numbered(t, 1))
	// No token: nothing is sent, and nothing is lost.
	eventually(t, "an attempt", func() bool { return strings.Contains(r.log.String(), "intake not reached") })
	srv.Start()
	t.Cleanup(srv.Close)
	time.Sleep(50 * time.Millisecond)
	if in.tried() != 0 {
		t.Fatal("an event was sent without a token")
	}
	if err := os.WriteFile(r.tokenFile+".later", []byte(theToken), 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "both events", func() bool { return len(in.all()) == 2 })
}

func TestTheTokenIsReadForEveryEvent(t *testing.T) {
	r := newRig(t, nil)
	r.intake.setAnswer(func(n int, _ http.ResponseWriter) bool {
		if err := os.WriteFile(r.tokenFile, fmt.Appendf(nil, "token-%d", n+1), 0o600); err != nil {
			t.Error(err)
		}
		return false
	})
	r.post(t, numbered(t, 1), numbered(t, 2))
	r.stop()
	var got []string
	for _, e := range r.intake.all() {
		got = append(got, e.token)
	}
	same(t, "tokens", got, []string{"Bearer " + theToken, "Bearer token-2", "Bearer token-3", "Bearer token-4"})
}

// held is an answer that never comes while the test wants it so.
func held(t *testing.T, r *rig) (release func()) {
	hold := make(chan struct{})
	r.intake.setAnswer(func(int, http.ResponseWriter) bool { <-hold; return false })
	r.post(t, numbered(t, 0))
	eventually(t, "the first event held", func() bool { return r.intake.tried() == 1 })
	return func() { close(hold) }
}

func TestAFullQueueDropsItsOldest(t *testing.T) {
	r := newRig(t, func(c *config.Relay) { c.Queue = 3 })
	release := held(t, r)
	for n := 1; n <= 7; n++ {
		r.post(t, numbered(t, n))
	}
	if s := r.status(t); s.Waiting != 3 || s.Counts["dropped"] != 4 || s.Counts["queued"] != 8 {
		t.Errorf("status %+v", s)
	}
	if n := strings.Count(r.log.String(), "the queue is full"); n != 1 {
		t.Errorf("the full queue is logged %d times", n)
	}
	release()
	r.stop()
	var got []string
	for _, e := range r.intake.all() {
		if e.Type == lineage.Complete {
			got = append(got, e.Job.Name)
		}
	}
	// The one being sent is finished: dropping it would leave a run
	// without an end.
	same(t, "sent", got, []string{"alice/lake.sales.t0", "alice/lake.sales.t5", "alice/lake.sales.t6", "alice/lake.sales.t7"})
	if s := r.status(t); s.Counts["sent"] != 4 || !strings.Contains(r.log.String(), `"dropped":4`) {
		t.Errorf("status %+v, log %s", s, r.log)
	}
}

func TestTheQueueIsBoundedInBytes(t *testing.T) {
	r := newRig(t, nil)
	r.SetQueueBytes(100_000)
	release := held(t, r)
	defer release()
	// Each names 10 tables of 1000 bytes in two events.
	for n := range 10 {
		r.post(t, ended(t, "ctas", func(e map[string]any) {
			at(e, "metadata")["queryId"] = fmt.Sprintf("big-%d", n)
			var in []any
			for i := range 10 {
				in = append(in, map[string]any{"catalogName": "lake", "schema": "s", "table": fmt.Sprint(i) + strings.Repeat("x", 990)})
			}
			at(e, "ioMetadata")["inputs"] = in
		}))
	}
	if s := r.status(t); s.Waiting != 4 || s.Counts["dropped"] != 6 {
		t.Errorf("status %+v", s)
	}
}

func TestWhatIntakeRefusesIsLoggedAndLeft(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 409, 413, 415, 302} {
		r := newRig(t, nil)
		elsewhere := newFakeIntake(t)
		r.intake.setAnswer(func(n int, w http.ResponseWriter) bool {
			if n > 1 {
				return false
			}
			w.Header().Set("Location", elsewhere.url+"/api/v1/lineage")
			w.WriteHeader(status)
			fmt.Fprintf(w, `{"error":"this sender may not write to the job namespace: Bearer %s"}`, theToken)
			return true
		})
		r.post(t, numbered(t, 1), numbered(t, 2))
		r.stop()
		got := r.intake.lines()
		if len(got) != 2 || !strings.HasPrefix(got[0], "START alice/lake.sales.t2 ") || r.intake.tried() != 3 {
			t.Errorf("%d: sent %q in %d requests", status, got, r.intake.tried())
		}
		if elsewhere.tried() != 0 {
			t.Errorf("%d: the redirect was followed", status)
		}
		log := r.log.String()
		if !strings.Contains(log, `"reason":"this sender may not write to the job namespace"`) || strings.Contains(log, theToken) || !strings.Contains(log, `"level":"ERROR"`) || !strings.Contains(log, "alice/lake.sales.t1") {
			t.Errorf("%d: log %s", status, log)
		}
		if status == 409 && !strings.Contains(log, "another sender may use this run's ID") {
			t.Errorf("a conflict is logged as %s", log)
		}
		if c := r.status(t).Counts; c["refused"] != 1 || c["sent"] != 1 {
			t.Errorf("%d: counts %v", status, c)
		}
	}
}

// failFor answers a job's events with a status.
func failFor(job string, status int) func(lineage.Event) int {
	return func(e lineage.Event) int {
		if e.Job.Name == job {
			return status
		}
		return 0
	}
}

// An event intake always fails on does not hold the others for ever.
func TestAnEventIntakeFailsOnIsLeft(t *testing.T) {
	r := newRig(t, nil)
	r.intake.setFailing(failFor("alice/lake.sales.t1", http.StatusInternalServerError))
	r.post(t, numbered(t, 1), numbered(t, 2))
	r.stop()
	if got := r.intake.lines(); len(got) != 2 || !strings.HasPrefix(got[0], "START alice/lake.sales.t2 ") || r.intake.tried() != 12 {
		t.Errorf("sent %q in %d requests", got, r.intake.tried())
	}
	if c := r.status(t).Counts; c["refused"] != 1 || c["sent"] != 1 {
		t.Errorf("counts %v", c)
	}
}

func TestADuplicate(t *testing.T) {
	const alarm = "intake already had a run"
	duplicate := func(w http.ResponseWriter) { fmt.Fprintln(w, `{"status":"duplicate"}`) }
	r := newRig(t, nil)
	r.intake.setAnswer(func(n int, w http.ResponseWriter) bool {
		if n == 1 {
			duplicate(w)
		}
		return n == 1
	})
	r.post(t, numbered(t, 1))
	r.stop()
	if !strings.Contains(r.log.String(), alarm) || r.status(t).Counts["refused"] != 1 {
		t.Errorf("a first send answered duplicate: %s", r.log)
	}
	// The answer to the first attempt was lost, not the event.
	r = newRig(t, nil)
	r.intake.setAnswer(func(n int, w http.ResponseWriter) bool {
		switch n {
		case 1:
			return hangUp(w)
		case 2:
			duplicate(w)
			return true
		}
		return false
	})
	r.post(t, numbered(t, 1))
	r.stop()
	if strings.Contains(r.log.String(), alarm) || r.status(t).Counts["sent"] != 1 {
		t.Errorf("a second attempt answered duplicate: %s", r.log)
	}
}

func TestStoppingSendsWhatWaits(t *testing.T) {
	r := newRig(t, nil)
	release := held(t, r)
	r.post(t, numbered(t, 1), numbered(t, 2))
	go func() { time.Sleep(50 * time.Millisecond); release() }()
	r.stop()
	if got := r.intake.all(); len(got) != 6 {
		t.Errorf("sent %q", r.intake.lines())
	}
}

func TestStoppingIsBounded(t *testing.T) {
	r := newRig(t, func(c *config.Relay) { c.Drain = 100 * time.Millisecond })
	r.intake.setAnswer(func(_ int, w http.ResponseWriter) bool { w.WriteHeader(http.StatusServiceUnavailable); return true })
	r.post(t, numbered(t, 1), numbered(t, 2), numbered(t, 3))
	began := time.Now()
	r.stop()
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("stopping took %v", took)
	}
	if s := r.status(t); s.Counts["dropped"] != 3 || !strings.Contains(r.log.String(), `"lost":3`) {
		t.Errorf("status %+v, log %s", s, r.log)
	}
}

func TestWhatIsNotTrinosEventIsRefused(t *testing.T) {
	r := newRig(t, nil)
	whole := bodies(t, "insert-one-team")[1]
	const js = "application/json"
	for _, tc := range []struct {
		name, contentType string
		body              []byte
		want              int
	}{
		{"a form", "text/plain", whole, http.StatusUnsupportedMediaType},
		{"cut short", js, whole[:1000], http.StatusBadRequest},
		{"not JSON", js, []byte("INSERT INTO secret"), http.StatusBadRequest},
		{"no time", js, ended(t, "insert-one-team", func(e map[string]any) { e["createTime"] = "secret" }), http.StatusBadRequest},
		{"no query", js, []byte("{}"), http.StatusBadRequest},
		{"too large", js, append(bytes.Repeat([]byte(" "), 1<<20), whole...), http.StatusRequestEntityTooLarge},
		{"another state", js, ended(t, "insert-one-team", func(e map[string]any) { at(e, "metadata")["queryState"] = "RUNNING" }), http.StatusBadRequest},
		{"no end", js, ended(t, "insert-one-team", func(e map[string]any) { delete(e, "endTime") }), http.StatusBadRequest},
	} {
		if got := r.postAs(t, tc.contentType, tc.body); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
	r.stop()
	if r.intake.tried() != 0 || r.status(t).Counts["unreadable"] != 7 {
		t.Errorf("sent %q, counts %v", r.intake.lines(), r.status(t).Counts)
	}
	if strings.Contains(r.log.String(), "secret") {
		t.Errorf("the log quotes the body: %s", r.log)
	}
}

// The log names queries, jobs and errors, and no token, statement or other
// client info.
func TestWhatTheLogHolds(t *testing.T) {
	r := newRig(t, nil)
	r.intake.setAnswer(func(n int, w http.ResponseWriter) bool {
		w.WriteHeader([]int{503, 500, 403}[n%3])
		return true
	})
	for _, name := range []string{"insert-fails-then-succeeds", "airflow", "missing-source", "syntax-error", "refused-impersonation"} {
		r.post(t, bodies(t, name)...)
	}
	r.stop()
	log := r.log.String()
	for _, want := range []string{"load_daily", "TABLE_NOT_FOUND", "SYNTAX_ERROR"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log does not hold %q", want)
		}
	}
	for _, not := range []string{theToken, "SELECT", "SELEC", "INSERT INTO", "does not exist", "dag_run_id", "manual__", "bruno"} {
		if strings.Contains(log, not) {
			t.Errorf("the log holds %q", not)
		}
	}
}

// While one job's event is tried again and again, the others' arrive, and
// that job's own keep their order.
func TestAJobBeingRetriedHoldsUpNoOther(t *testing.T) {
	const slow = "alice/lake.sales.slow"
	for _, status := range []int{http.StatusInternalServerError, http.StatusBadGateway} {
		for _, stuck := range []lineage.Type{lineage.Start, lineage.Complete} {
			t.Run(fmt.Sprint(status, " ", stuck), func(t *testing.T) {
				r := newRig(t, nil)
				// Ten 500s in a row end the retries, so they are spread over
				// longer than the others take on a busy machine.
				r.SetWaits(time.Second, time.Second)
				var over atomic.Bool
				r.intake.setFailing(func(e lineage.Event) int {
					if e.Job.Name == slow && e.Type == stuck && !over.Load() {
						return status
					}
					return 0
				})
				toSlow := func(n int) []byte {
					return ended(t, "insert-one-team", func(e map[string]any) {
						at(e, "metadata")["queryId"] = fmt.Sprintf("slow-%d", n)
						at(at(e, "ioMetadata"), "output")["table"] = "slow"
						at(e, "statistics")["writtenRows"] = n
					})
				}
				r.post(t, toSlow(1), toSlow(2))
				for n := range 20 {
					r.post(t, numbered(t, n))
				}
				r.post(t, toSlow(3))
				eventually(t, "the others' events", func() bool { return r.status(t).Counts["sent"] == 20 })
				if n := r.status(t).Waiting; n != 3 {
					t.Errorf("%d wait, want the slow job's 3", n)
				}
				over.Store(true)
				r.stop()
				var got []string
				for _, e := range r.intake.all() {
					if e.Job.Name == slow {
						got = append(got, strings.Join(strings.Fields(e.line())[len(strings.Fields(e.line()))-2:], " "))
						if e.Type == lineage.Start {
							got[len(got)-1] = "start"
						}
					}
				}
				same(t, "the slow job's events", got, []string{"start", "1 rows", "start", "2 rows", "start", "3 rows"})
			})
		}
	}
}

// What cannot be sent gives way to what can.
func TestAFullQueueDropsWhatIsRetriedFirst(t *testing.T) {
	r := newRig(t, func(c *config.Relay) { c.Queue = 3; c.Drain = time.Second })
	r.SetWaits(time.Hour, time.Hour)
	r.intake.setFailing(failFor("alice/lake.sales.t0", http.StatusInternalServerError))
	r.post(t, numbered(t, 0))
	eventually(t, "the failure", func() bool { return strings.Contains(r.log.String(), "intake failed") && r.status(t).Waiting == 1 })
	hold := make(chan struct{})
	r.intake.setAnswer(func(int, http.ResponseWriter) bool { <-hold; return false })
	r.post(t, numbered(t, 1))
	eventually(t, "the next one held", func() bool { return r.intake.tried() == 2 })
	r.post(t, numbered(t, 2), numbered(t, 3), numbered(t, 4))
	if s := r.status(t); s.Waiting != 3 || s.Counts["dropped"] != 1 {
		t.Errorf("status %+v", s)
	}
	close(hold)
	r.stop()
	if c := r.status(t).Counts; c["sent"] != 4 || c["dropped"] != 1 {
		t.Errorf("counts %v", c)
	}
}

// Whatever a proxy puts in its answer, the log holds only intake's words.
func TestAProxysAnswerIsNotLogged(t *testing.T) {
	r := newRig(t, nil)
	r.intake.setAnswer(func(n int, w http.ResponseWriter) bool {
		w.WriteHeader([]int{400, 500, 409, 503, 502}[n%5])
		fmt.Fprintf(w, `{"status":"Bearer %s","error":"Bearer %s"}`, theToken, theToken)
		return true
	})
	for n := range 8 {
		r.post(t, numbered(t, n))
	}
	r.stop()
	// An answer that is no HTTP is quoted by Go's client.
	r.intake.setAnswer(nil)
	raw := newRig(t, nil)
	raw.intake.setAnswer(func(n int, w http.ResponseWriter) bool {
		c, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			panic(err)
		}
		fmt.Fprintf(c, "Bearer %s\r\n\r\n", theToken)
		_ = c.Close()
		return true
	})
	raw.post(t, numbered(t, 1))
	eventually(t, "an attempt", func() bool { return strings.Contains(raw.log.String(), "trying again") })
	raw.intake.setAnswer(nil)
	raw.stop()
	for _, log := range []string{r.log.String(), raw.log.String()} {
		if strings.Contains(log, theToken) || !strings.Contains(log, "alice/lake.sales.t") {
			t.Errorf("log %s", log)
		}
	}
}

func TestOnlyALoopbackHostIsAnswered(t *testing.T) {
	r := newRig(t, nil)
	for host, ok := range map[string]bool{
		"localhost:8082": true, "localhost": true, "127.0.0.1": true, "127.0.0.1:8082": true, "[::1]:8082": true, "[::1]": true,
		"relay.internal:8082": false, "relay.internal": false, "10.0.0.5:8082": false, "127.0.0.1.relay.internal": false, "localhost.relay.internal:8082": false,
	} {
		for _, req := range []*http.Request{
			httptest.NewRequest(http.MethodPost, "/trino", bytes.NewReader(bodies(t, "insert-one-team")[1])),
			httptest.NewRequest(http.MethodGet, "/status", nil),
		} {
			req.Host = host
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.Handler().ServeHTTP(w, req)
			if want := map[bool]int{true: http.StatusOK, false: http.StatusMisdirectedRequest}[ok]; w.Code != want {
				t.Errorf("%s %s: %d, want %d", host, req.URL.Path, w.Code, want)
			}
		}
	}
}

// Each event has its own tries: what the START went through does not count
// for the end.
func TestTheEndStartsItsTriesAfresh(t *testing.T) {
	r := newRig(t, nil)
	tries := map[lineage.Type]int{}
	r.intake.setFailing(func(e lineage.Event) int {
		if tries[e.Type]++; tries[e.Type] < 8 {
			return http.StatusInternalServerError
		}
		return 0
	})
	r.post(t, numbered(t, 1))
	r.stop()
	if c := r.status(t).Counts; c["sent"] != 1 || c["refused"] != 0 {
		t.Errorf("counts %v", c)
	}
}
