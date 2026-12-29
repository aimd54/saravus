// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

// A client can open a connection it never sends a request on. The server
// still stops without an error.
func TestServeStopsWithAnUnusedConnection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var errb lockedBuffer
	cmd := &cobra.Command{}
	cmd.SetErr(&errb)
	accepted := make(chan struct{})
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { close(accepted) })
	done := make(chan error, 1)
	go func() { done <- serve(ctx, ctx, cmd, "test", "127.0.0.1:0", h) }()
	var url string
	for deadline := time.Now().Add(5 * time.Second); url == ""; time.Sleep(10 * time.Millisecond) {
		if _, after, ok := strings.Cut(errb.String(), "saravus test: "); ok && strings.HasSuffix(after, "\n") {
			url = strings.TrimSpace(after)
		} else if time.Now().After(deadline) {
			t.Fatal("the server did not start")
		}
	}
	unused, err := net.Dial("tcp", strings.TrimPrefix(url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unused.Close() }()
	// Connections are accepted in order, so an answer to a later one means
	// that the server holds the unused one.
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	<-accepted
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serve: %v", err)
	}
}
