// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func relayConfig(t *testing.T, target string) string {
	t.Helper()
	dir := t.TempDir()
	cfg, tok := filepath.Join(dir, "saravus.yaml"), filepath.Join(dir, "token")
	for name, s := range map[string]string{tok: "a-token", cfg: fmt.Sprintf(
		"relay: {target: %q, tokenFile: %q, jobNamespace: trino, datasetNamespace: 'trino://trino.internal:8080'}\n"+
			"ownership: {people: [{match: 'team-(.+)', team: 'team-$1'}]}\n", target, tok)} {
		if err := os.WriteFile(name, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return cfg
}

func TestRelayRefusesToStart(t *testing.T) {
	cfg := relayConfig(t, "https://intake.internal")
	none := filepath.Join(t.TempDir(), "none.yaml")
	if err := os.WriteFile(none, []byte("relay:\nintake: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"relay"}, `"config" not set`},
		{[]string{"relay", "--config", none}, "no relay section"},
		{[]string{"relay", "--config", cfg, "--addr", ":0"}, "not a loopback address"},
		{[]string{"relay", "--config", cfg, "--addr", "0.0.0.0:0"}, "not a loopback address"},
	} {
		var out, errb bytes.Buffer
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if code := Execute(ctx, tc.args, &out, &errb); code != 1 || !strings.Contains(errb.String(), tc.want) {
			t.Errorf("%v: exit %d, stderr %q, want it to mention %q", tc.args, code, errb.String(), tc.want)
		}
		cancel()
	}
}

// The command takes a query while intake is slow, and once asked to stop
// it still sends it.
func TestRelaySendsWhatWaitsWhenStopped(t *testing.T) {
	asked, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var teams []string
	intake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		teams = append(teams, r.Header.Get("Saravus-Team"))
		first := len(teams) == 1
		mu.Unlock()
		if first {
			close(asked)
			<-release
		}
		fmt.Fprintln(w, `{"status":"stored"}`)
	}))
	defer intake.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var errb syncOut
	done := make(chan int, 1)
	go func() {
		done <- Execute(ctx, []string{"relay", "--config", relayConfig(t, intake.URL), "--addr", "127.0.0.1:0"}, io.Discard, &errb)
	}()
	var url string
	for deadline := time.Now().Add(10 * time.Second); url == "" && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if m := regexp.MustCompile(`saravus relay: (http://\S+)`).FindStringSubmatch(errb.String()); m != nil {
			url = m[1]
		}
	}
	if url == "" {
		t.Fatalf("the relay did not start: %s", errb.String())
	}
	b, err := os.ReadFile("../fixtures/listener/http/insert-one-team/0012-trino.json")
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.Post(url+"/trino", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("Trino was answered %d", res.StatusCode)
	}
	<-asked
	cancel()
	time.Sleep(50 * time.Millisecond)
	select {
	case code := <-done:
		t.Fatalf("exited %d with a query unsent", code)
	default:
	}
	close(release)
	if code := <-done; code != 0 {
		t.Errorf("exit %d: %s", code, errb.String())
	}
	if strings.Join(teams, ",") != "team-sales,team-sales" {
		t.Errorf("intake was sent events for %q", teams)
	}
}

type syncOut struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncOut) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncOut) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }
