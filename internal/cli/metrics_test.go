// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

// reservedAddr is a loopback address that refuses connections until the test
// listens on it. An accepted connection stays open on its port until the test
// ends, so the system gives the port to nobody who asks for any free one.
func reservedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	near, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = near.Close() })
	far, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = far.Close() })
	return ln.Addr().String()
}

var (
	roleLine    = regexp.MustCompile(`saravus \w+: http://(\S+)\n`)
	metricsLine = regexp.MustCompile(`saravus \w+ metrics: http://(\S+)/metrics\n`)
)

// toldAddr is the address that line finds in a log, empty without one.
func toldAddr(line *regexp.Regexp, log string) string {
	if m := line.FindStringSubmatch(log); m != nil {
		return m[1]
	}
	return ""
}

// relayUntil runs the relay with args, waits until its log tells its address,
// calls up with that and the one of its metrics, and stops it. It gives the
// exit code and the log.
func relayUntil(t *testing.T, up func(addr, own string), args ...string) (int, string) {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	var errb syncOut
	done := make(chan int, 1)
	go func() { done <- Execute(ctx, args, &bytes.Buffer{}, &errb) }()
	for {
		select {
		case code := <-done:
			return code, errb.String()
		case <-time.After(10 * time.Millisecond):
		}
		if log := errb.String(); toldAddr(roleLine, log) != "" {
			up(toldAddr(roleLine, log), toldAddr(metricsLine, log))
			stop()
			return <-done, errb.String()
		}
	}
}

// The page has an address of its own: none unless asked for, and never that
// of the role, where another handler answers.
func TestMetricsAreServedOnlyOnTheirOwnAddress(t *testing.T) {
	const anyPort = "127.0.0.1:0"
	cfg := relayConfig(t, "https://intake.internal")
	status := func(url string) int {
		res, err := http.Get(url)
		if err != nil {
			return 0
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	var page string
	code, log := relayUntil(t, func(addr, own string) {
		page = "http://" + own + "/metrics"
		if got := []int{status("http://" + addr + "/status"), status("http://" + addr + "/metrics"), status(page), status("http://" + own + "/status")}; got[0] != 200 || got[1] != 404 || got[2] != 200 || got[3] != 404 {
			t.Errorf("with metrics: %v, want 200, 404, 200, 404", got)
		}
	}, "relay", "--config", cfg, "--addr", anyPort, "--metrics-addr", anyPort)
	if code != 0 || page == "" {
		t.Errorf("exit %d: %s", code, log)
	}
	if got := status(page); got != 0 {
		t.Errorf("the page answers %d after the relay stopped", got)
	}
	served := false
	code, log = relayUntil(t, func(addr, _ string) {
		served = true
		if got := status("http://" + addr + "/metrics"); got != 404 {
			t.Errorf("without metrics: %d, want 404", got)
		}
	}, "relay", "--config", cfg, "--addr", anyPort)
	if code != 0 || !served || strings.Contains(log, "metrics") {
		t.Errorf("without metrics, exit %d: %s", code, log)
	}
	taken, err := net.Listen("tcp", anyPort)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	if code, log = relayUntil(t, func(_, _ string) {}, "relay", "--config", cfg, "--addr", anyPort, "--metrics-addr", taken.Addr().String()); code != 1 || !strings.Contains(log, "--metrics-addr: listen") {
		t.Errorf("a metrics address in use: exit %d: %s", code, log)
	}
	both := reservedAddr(t)
	if code, log = relayUntil(t, func(_, _ string) {}, "relay", "--config", cfg, "--addr", both, "--metrics-addr", both); code != 1 || toldAddr(metricsLine, log) != both || !strings.Contains(log, "address already in use") {
		t.Errorf("one address for both: exit %d: %s", code, log)
	}
}

// Whoever reaches the metrics address holds few connections, and none for
// long, whether they send half a request or nothing more.
func TestTheMetricsAddressIsNotHeldOpen(t *testing.T) {
	open := func(l metricsLimits) string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		srv := metricsServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "ok") }), l)
		go func() { _ = srv.Serve(ln) }()
		t.Cleanup(func() { _ = srv.Close() })
		return ln.Addr().String()
	}
	dial := func(addr, send string) net.Conn {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		if _, err := io.WriteString(c, send); err != nil {
			t.Fatal(err)
		}
		return c
	}
	// closed reports whether the server ends c within 3 seconds.
	closed := func(c net.Conn) bool {
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, err := io.Copy(io.Discard, c)
		ne, ok := err.(net.Error) //nolint:errorlint // io.Copy gives the connection's own error
		return !ok || !ne.Timeout()
	}
	const get = "GET /metrics HTTP/1.1\r\nHost: x\r\n"
	long, short := time.Minute, 200*time.Millisecond
	reads := open(metricsLimits{read: short, write: long, idle: long, connections: 9})
	for what, send := range map[string]string{"no request": "", "half a header": get, "a body that never comes": get + "Content-Length: 100\r\n\r\n"} {
		if !closed(dial(reads, send)) {
			t.Errorf("%s: still open", what)
		}
	}
	if !closed(dial(open(metricsLimits{read: long, write: long, idle: short, connections: 9}), get+"\r\n")) {
		t.Error("nothing after an answer: still open")
	}
	full := open(metricsLimits{read: long, write: long, idle: long, connections: 2})
	first := dial(full, get+"\r\n")
	if line, err := bufio.NewReader(first).ReadString('\n'); err != nil || line != "HTTP/1.1 200 OK\r\n" {
		t.Fatalf("answered %q, %v", line, err)
	}
	dial(full, "")
	if !closed(dial(full, "")) {
		t.Error("a third connection of two: still open")
	}
	_ = first.Close()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		c := dial(full, "")
		_, _ = io.WriteString(c, get+"\r\n")
		if line, _ := bufio.NewReader(c).ReadString('\n'); line == "HTTP/1.1 200 OK\r\n" {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("no connection is taken after one has ended")
		}
	}
	l := defaultMetricsLimits
	srv := metricsServer(nil, l)
	if l.read <= 0 || l.read > 10*time.Second || l.write <= l.read || l.write > time.Minute || l.idle <= 0 || l.idle > 5*time.Minute || l.connections <= 0 || l.connections > 32 || srv.WriteTimeout != l.write {
		t.Errorf("the limits are %+v, and an answer may take %v", l, srv.WriteTimeout)
	}
}

// The limits hold on the address the command opens.
func TestTheCommandBoundsItsMetricsAddress(t *testing.T) {
	code, log := relayUntil(t, func(_, own string) {
		var refused int
		for range defaultMetricsLimits.connections + 4 {
			c, err := net.Dial("tcp", own)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = c.Close() }()
			_ = c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			_, err = c.Read(make([]byte, 1))
			if ne, ok := err.(net.Error); !ok || !ne.Timeout() { //nolint:errorlint // the connection's own error
				refused++
			}
		}
		if refused != 4 {
			t.Errorf("%d connections refused, want 4", refused)
		}
	}, "relay", "--config", relayConfig(t, "https://intake.internal"), "--addr", "127.0.0.1:0", "--metrics-addr", "127.0.0.1:0")
	if code != 0 {
		t.Errorf("exit %d: %s", code, log)
	}
}
