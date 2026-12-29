// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// startDemo runs the demo command on a free port and returns its base URL,
// a function that stops it, and the channel its exit code arrives on.
func startDemo(t *testing.T) (string, context.CancelFunc, <-chan int, *lockedBuffer) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var out, errOut lockedBuffer
	done := make(chan int, 1)
	go func() { done <- Execute(ctx, []string{"demo", "--addr", "127.0.0.1:0", "--step", "1"}, &out, &errOut) }()
	re := regexp.MustCompile(`http://127\.0\.0\.1:\d+`)
	var base string
	for i := 0; i < 100 && base == ""; i++ {
		base = re.FindString(errOut.String())
		time.Sleep(20 * time.Millisecond)
	}
	if base == "" {
		t.Fatalf("no address printed: %q", errOut.String())
	}
	return base, cancel, done, &errOut
}

// The demo has no login, so its default address must stay on the loopback.
func TestDemoDefaults(t *testing.T) {
	f := newDemoCmd().Flags()
	for name, want := range map[string]string{
		"addr":          "127.0.0.1:8080",
		"step":          "0",
		"advance":       "true",
		"advance-every": "4",
		"refresh":       "15s",
		"alive-every":   "10s",
	} {
		got := f.Lookup(name)
		if got == nil {
			t.Fatalf("no flag --%s", name)
		}
		if got.DefValue != want {
			t.Errorf("--%s defaults to %q, want %q", name, got.DefValue, want)
		}
	}
}

func TestDemoRefusesASilentStream(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Execute(context.Background(), []string{"demo", "--alive-every", "0s"}, &out, &errOut); code == 0 {
		t.Fatal("--alive-every 0s accepted")
	}
	if !strings.Contains(errOut.String(), "--alive-every must be positive") {
		t.Fatalf("stderr %q", errOut.String())
	}
}

func TestDemoServesAndStops(t *testing.T) {
	base, cancel, done, errOut := startDemo(t)
	res, err := http.Get(base + "/api/v1/journeys/daily-revenue-dashboard?depth=5")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(body), `"flow":"missing"`) {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errOut.String())
		}
	case <-time.After(6 * time.Second):
		t.Fatal("the demo did not stop")
	}
}

func TestDemoStopsWithAnOpenStream(t *testing.T) {
	base, cancel, done, errOut := startDemo(t)
	res, err := http.Get(base + "/api/v1/journeys/daily-revenue-dashboard/live")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	event := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "data: ") {
				event <- sc.Text()
				return
			}
		}
	}()
	select {
	case e := <-event:
		if !strings.Contains(e, `"root":"daily-revenue-dashboard"`) {
			t.Fatalf("first event %q", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event on connect")
	}
	start := time.Now()
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d after %v: %s", code, time.Since(start), errOut.String())
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Fatalf("the demo took %v to stop with a stream open", took)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("the demo did not stop with a stream open")
	}
}

func TestDemoRefusesBadStep(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Execute(context.Background(), []string{"demo", "--step", "7"}, &out, &errOut); code == 0 {
		t.Fatal("step 7 accepted")
	}
	if !strings.Contains(errOut.String(), "step 7") {
		t.Fatalf("stderr %q", errOut.String())
	}
}
