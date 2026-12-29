// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build postgres

package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
	"github.com/aimd54/saravus/internal/sender/sendertest"
	"github.com/aimd54/saravus/internal/store/postgres/pgtest"
)

// cable carries connections to a Postgres server. Cut, it refuses them, as a
// server that is down does.
type cable struct {
	addr, server string

	mu    sync.Mutex
	ln    net.Listener
	conns map[net.Conn]bool
}

// throughCable gives the URL of db through a cable that is cut.
func throughCable(t *testing.T, db string) (*cable, string) {
	t.Helper()
	u, err := url.Parse(db)
	if err != nil {
		t.Fatal(err)
	}
	c := &cable{addr: reservedAddr(t), server: u.Host, conns: map[net.Conn]bool{}}
	t.Cleanup(c.cut)
	u.Host = c.addr
	return c, u.String()
}

func (c *cable) join(t *testing.T) {
	t.Helper()
	ln, err := net.Listen("tcp", c.addr)
	if err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.ln = ln
	c.mu.Unlock()
	go func() {
		for {
			near, err := ln.Accept()
			if err != nil {
				return
			}
			far, err := net.Dial("tcp", c.server)
			if err != nil {
				_ = near.Close()
				continue
			}
			c.mu.Lock()
			if c.ln != ln {
				_, _ = near.Close(), far.Close()
			}
			c.conns[near], c.conns[far] = true, true
			c.mu.Unlock()
			for _, way := range [][2]net.Conn{{near, far}, {far, near}} {
				go func() {
					_, _ = io.Copy(way[0], way[1])
					_, _ = near.Close(), far.Close()
				}()
			}
		}
	}()
}

func (c *cable) cut() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ln != nil {
		_ = c.ln.Close()
		c.ln = nil
	}
	for conn := range c.conns {
		_ = conn.Close()
	}
	clear(c.conns)
}

// sparkEvent gives a function that sends one recorded event as its team and
// returns the answer.
func sparkEvent(t *testing.T, iss *sendertest.Issuer, url string) func() (status int, retryAfter, body string) {
	t.Helper()
	ev, err := recorded.Body(os.DirFS("../fixtures/recorded"), "0007-spark")
	if err != nil {
		t.Fatal(err)
	}
	return func() (int, string, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, url+"/api/v1/lineage", bytes.NewReader(ev))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+iss.Workload(t, "team-sales", "saravus"))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header.Get("Retry-After"), string(b)
	}
}

func salesConfig(t *testing.T, iss *sendertest.Issuer) string {
	t.Helper()
	return writeConfig(t, fmt.Sprintf(`senders:
  - {issuer: %q, audience: saravus, kind: workload}
ownership:
  workloads:
    - {match: '^team-(.+)$', team: 'team-$1'}
`, iss.URL))
}

func countEvents(t *testing.T, db string) (n int) {
	t.Helper()
	c, err := pgx.Connect(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	if err := c.QueryRow(context.Background(), "SELECT count(*) FROM raw_events").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Intake answers for itself through an outage at its start and through a
// later one, and records again after each.
func TestIntakeAnswersThroughOutages(t *testing.T) {
	db := pgtest.NewDB(t)
	c, through := throughCable(t, db)
	t.Setenv("SARAVUS_DATABASE_URL", through)
	iss := sendertest.NewIssuer(t)
	url, own := startMeasured(t, "intake", "--config", salesConfig(t, iss), "--addr", "127.0.0.1:0", "--metrics-addr", "127.0.0.1:0")
	send := sparkEvent(t, iss, url)
	probe := func(when, path string, status int) {
		t.Helper()
		if code, body := fetch(t, url+path); code != status {
			t.Errorf("%s: %s answers %d %q, want %d", when, path, code, body, status)
		}
	}
	reachable := func(when string, want float64) {
		t.Helper()
		var got float64 = -1
		for deadline := time.Now().Add(15 * time.Second); got != want && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			_, page := fetch(t, "http://"+own+"/metrics")
			got = value(t, page, "saravus_store_reachable")
		}
		if got != want {
			t.Errorf("%s: saravus_store_reachable is %v, want %v", when, got, want)
		}
	}

	probe("before the store", "/healthz", http.StatusOK)
	probe("before the store", "/readyz", http.StatusServiceUnavailable)
	if code, again, body := send(); code != http.StatusServiceUnavailable || again != "5" || !strings.Contains(body, "still starting") {
		t.Errorf("before the store: %d, Retry-After %q, %s", code, again, body)
	}
	c.join(t)
	ready(t, url)
	if code, _, body := send(); code != http.StatusOK || !strings.Contains(body, `"stored"`) {
		t.Fatalf("with the store: %d %s", code, body)
	}
	reachable("with the store", 1)

	c.cut()
	if code, again, body := send(); code != http.StatusServiceUnavailable || again != "5" || !strings.Contains(body, "the store cannot be reached") {
		t.Errorf("with the store away: %d, Retry-After %q, %s", code, again, body)
	}
	probe("with the store away", "/healthz", http.StatusOK)
	probe("with the store away", "/readyz", http.StatusOK)
	reachable("with the store away", 0)

	c.join(t)
	if code, _, body := send(); code != http.StatusOK || !strings.Contains(body, `"duplicate"`) {
		t.Errorf("with the store back: %d %s", code, body)
	}
	if n := countEvents(t, db); n != 1 {
		t.Errorf("%d events recorded, want 1", n)
	}
}

// Told to keep no raw event, intake records what an event says and not the
// event, so a repeat is stored like the first.
func TestIntakeKeepsNoRawEvent(t *testing.T) {
	db := pgtest.NewDB(t)
	t.Setenv("SARAVUS_DATABASE_URL", db)
	iss := sendertest.NewIssuer(t)
	for _, tc := range []struct {
		days   int
		second string
		events int
	}{{0, `"stored"`, 0}, {1, `"duplicate"`, 1}} {
		cfg := salesConfig(t, iss)
		b, err := os.ReadFile(cfg)
		if err != nil {
			t.Fatal(err)
		}
		url := start(t, "intake", "--config", writeConfig(t, fmt.Sprintf("%sretention: {rawEventsDays: %d}\n", b, tc.days)), "--addr", "127.0.0.1:0")
		ready(t, url)
		send := sparkEvent(t, iss, url)
		for i, want := range []string{`"stored"`, tc.second} {
			if code, _, body := send(); code != http.StatusOK || !strings.Contains(body, want) {
				t.Errorf("kept for %d days, event %d: %d %s, want %s", tc.days, i+1, code, body, want)
			}
		}
		if n := countEvents(t, db); n != tc.events {
			t.Errorf("kept for %d days: %d raw events, want %d", tc.days, n, tc.events)
		}
		st, err := openStore(context.Background(), db)
		if err != nil {
			t.Fatal(err)
		}
		g, err := st.Graph(context.Background())
		st.Close()
		if err != nil || len(g.Jobs) != 1 {
			t.Errorf("kept for %d days: %d jobs, %v", tc.days, len(g.Jobs), err)
		}
	}
}

// While another process migrates, intake asks for events to be sent again.
func TestIntakeAnswersWhileItWaitsToMigrate(t *testing.T) {
	ctx, db := context.Background(), pgtest.NewDB(t)
	t.Setenv("SARAVUS_DATABASE_URL", db)
	c, err := pgx.Connect(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	if _, err := c.Exec(ctx, "SELECT pg_advisory_lock($1)", int64(0x7361726176757300)); err != nil {
		t.Fatal(err)
	}
	iss := sendertest.NewIssuer(t)
	url := start(t, "intake", "--config", salesConfig(t, iss), "--addr", "127.0.0.1:0")
	send := sparkEvent(t, iss, url)
	time.Sleep(500 * time.Millisecond)
	if code, _ := fetch(t, url+"/readyz"); code != http.StatusServiceUnavailable {
		t.Errorf("readyz: %d", code)
	}
	if code, again, body := send(); code != http.StatusServiceUnavailable || again != "5" {
		t.Errorf("event: %d, Retry-After %q, %s", code, again, body)
	}
	if err := c.Close(ctx); err != nil {
		t.Fatal(err)
	}
	ready(t, url)
	if code, _, body := send(); code != http.StatusOK {
		t.Errorf("event once migrated: %d %s", code, body)
	}
	if n := countEvents(t, db); n != 1 {
		t.Errorf("%d events recorded, want 1", n)
	}
}

// A role runs on a database that a later release migrated, when that release
// says that it can.
func TestRolesRunOnANewerDatabaseThatAllowsThem(t *testing.T) {
	db := pgtest.NewDB(t)
	st, err := openStore(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	c, err := pgx.Connect(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(context.Background(), "INSERT INTO schema_migrations (version, name, needs) VALUES (9999, 'later', 1)"); err != nil {
		t.Fatal(err)
	}
	_ = c.Close(context.Background())
	t.Setenv("SARAVUS_DATABASE_URL", db)
	iss := sendertest.NewIssuer(t)
	in := start(t, "intake", "--config", salesConfig(t, iss), "--addr", "127.0.0.1:0")
	ready(t, in)
	if code, _, body := sparkEvent(t, iss, in)(); code != http.StatusOK || !strings.Contains(body, `"stored"`) {
		t.Errorf("event: %d %s", code, body)
	}
	web := start(t, "web", "--addr", "127.0.0.1:0")
	ready(t, web)
	if code, body := fetch(t, web+"/api/v1/journeys"); code != http.StatusOK {
		t.Errorf("journeys: %d %s", code, body)
	}
}

// A database that no waiting makes usable ends either role, and so does a
// URL that cannot be read.
func TestWhatNoWaitingMendsEndsTheProcess(t *testing.T) {
	db := pgtest.NewDB(t)
	st, err := openStore(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	c, err := pgx.Connect(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(context.Background(), "INSERT INTO schema_migrations (version, name) VALUES (9999, 'later')"); err != nil {
		t.Fatal(err)
	}
	_ = c.Close(context.Background())
	u, err := url.Parse(db)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(u.User.Username(), "wrong")
	cfg := salesConfig(t, sendertest.NewIssuer(t))
	for _, tc := range []struct{ what, db, want string }{
		{"a newer database", db, "newer than this binary"},
		{"a wrong password", u.String(), "password authentication failed"},
		{"no URL", "postgres://db.internal:port/x", "cannot parse"},
	} {
		t.Setenv("SARAVUS_DATABASE_URL", tc.db)
		for _, args := range [][]string{{"intake", "--config", cfg}, {"web"}} {
			ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
			var errb syncBuf
			code := Execute(ctx, append(args, "--addr", "127.0.0.1:0"), io.Discard, &errb)
			if code != 1 || ctx.Err() != nil || !strings.Contains(errb.String(), tc.want) {
				t.Errorf("%s, %s: exited %d: %s", tc.what, args[0], code, errb.String())
			}
			stop()
		}
	}
}

// With its store up to date, intake is ready only once it holds the keys.
func TestIntakeWaitsForItsIssuersKeys(t *testing.T) {
	t.Setenv("SARAVUS_DATABASE_URL", pgtest.NewDB(t))
	iss := sendertest.NewIssuer(t)
	iss.Down(true)
	url := start(t, "intake", "--config", salesConfig(t, iss), "--addr", "127.0.0.1:0")
	var code int
	var said string
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(said, "issuers' keys") && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		code, said = fetch(t, url+"/readyz")
	}
	if code != http.StatusServiceUnavailable || !strings.Contains(said, "issuers' keys") {
		t.Fatalf("readyz without the keys: %d %q", code, said)
	}
	iss.Down(false)
	ready(t, url)
	asked := iss.Hits()
	if code, _, body := sparkEvent(t, iss, url)(); code != http.StatusOK || iss.Hits() != asked {
		t.Errorf("the first event: %d %s, after %d more requests to the issuer", code, body, iss.Hits()-asked)
	}
}
