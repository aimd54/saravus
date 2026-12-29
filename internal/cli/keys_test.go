// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/sender"
	"github.com/aimd54/saravus/internal/sender/sendertest"
)

func TestReadyWithTheKeysOrAfterTheLimit(t *testing.T) {
	for name, tc := range map[string]struct {
		away  bool
		limit time.Duration
		warns bool
	}{
		"every issuer answers": {false, time.Hour, false},
		"one is away":          {true, 300 * time.Millisecond, true},
	} {
		t.Run(name, func(t *testing.T) {
			up, other := sendertest.NewIssuer(t), sendertest.NewIssuer(t)
			other.Down(tc.away)
			v, err := sender.New([]config.Sender{
				{Issuer: up.URL, Audience: "saravus", Kind: "workload"},
				{Issuer: other.URL, Audience: "saravus", Kind: "workload"},
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var out bytes.Buffer
			ready, done := make(chan time.Time, 2), make(chan struct{})
			began := time.Now()
			go func() {
				defer close(done)
				holdKeys(ctx, v, tc.limit, func() { ready <- time.Now() }, slog.New(slog.NewJSONHandler(&out, nil)))
			}()
			select {
			case at := <-ready:
				if tc.away && at.Sub(began) < tc.limit {
					t.Errorf("ready after %v, before the limit", at.Sub(began))
				}
			case <-time.After(10 * time.Second):
				t.Fatal("not ready after 10 s")
			}
			if _, err := v.Verify(ctx, up.Workload(t, "team-sales", "saravus")); err != nil {
				t.Errorf("a sender of the issuer that answers: %v", err)
			}
			cancel()
			<-done
			_, warned, _ := strings.Cut(out.String(), "ready without the keys of every issuer")
			if (warned != "") != tc.warns || tc.warns && (!strings.Contains(warned, other.URL) || strings.Contains(warned, up.URL)) {
				t.Errorf("log %s", out.String())
			}
		})
	}
}

// The cause can differ each time, as a port in it does.
func TestAnIssuerThatIsAwayIsLoggedOnce(t *testing.T) {
	i := sendertest.NewIssuer(t)
	i.DiscoverKeysAt("http://one.internal/keys")
	v, err := sender.New([]config.Sender{{Issuer: i.URL, Audience: "saravus", Kind: "workload"}})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		holdKeys(context.Background(), v, time.Hour, func() {}, slog.New(slog.NewJSONHandler(&out, nil)))
	}()
	until := func(hits int) {
		for deadline := time.Now().Add(10 * time.Second); i.Hits() < hits && time.Now().Before(deadline); {
			time.Sleep(5 * time.Millisecond)
		}
	}
	until(1)
	time.Sleep(100 * time.Millisecond)
	i.DiscoverKeysAt("http://two.internal/keys")
	until(2)
	time.Sleep(100 * time.Millisecond)
	i.DiscoverKeysAt("")
	<-done
	if n := strings.Count(out.String(), "issuer keys unavailable"); n != 1 || !strings.Contains(out.String(), i.URL) {
		t.Errorf("%d warnings, want 1 naming the issuer: %s", n, out.String())
	}
}
