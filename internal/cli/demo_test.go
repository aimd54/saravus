// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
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

func TestDemoServesAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out, errOut lockedBuffer
	done := make(chan int)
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

func TestDemoRefusesBadStep(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Execute(context.Background(), []string{"demo", "--step", "7"}, &out, &errOut); code == 0 {
		t.Fatal("step 7 accepted")
	}
	if !strings.Contains(errOut.String(), "step 7") {
		t.Fatalf("stderr %q", errOut.String())
	}
}
