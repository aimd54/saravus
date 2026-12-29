// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package oidc_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/oidc"
	"github.com/aimd54/saravus/internal/sender/sendertest"
)

var ctx = context.Background()

func issuer(t *testing.T, i *sendertest.Issuer) *oidc.Issuer {
	t.Helper()
	v, err := oidc.NewIssuer(oidc.IssuerOptions{Issuer: i.URL, Audience: "saravus"})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestUnreachableKeysAreNotABadToken(t *testing.T) {
	i := sendertest.NewIssuer(t)
	v := issuer(t, i)
	v.SetRetry(0)
	i.Down(true)
	if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); !errors.Is(err, oidc.ErrKeys) || errors.Is(err, oidc.ErrToken) {
		t.Fatalf("err %v, want ErrKeys only", err)
	}
	i.Down(false)
	if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); err != nil {
		t.Fatalf("after the issuer returned: %v", err)
	}
}

func TestAFailedFetchIsNotRetriedAtOnce(t *testing.T) {
	i := sendertest.NewIssuer(t)
	v := issuer(t, i)
	i.Down(true)
	for n := range 3 {
		if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); !errors.Is(err, oidc.ErrKeys) {
			t.Fatalf("token %d: err %v, want ErrKeys", n, err)
		}
	}
	if got := i.Hits(); got != 1 {
		t.Fatalf("%d requests to the issuer, want 1", got)
	}
}

func TestACancelledRequestDoesNotCountAsAFailedFetch(t *testing.T) {
	i := sendertest.NewIssuer(t)
	v := issuer(t, i)
	gone, cancel := context.WithCancel(ctx)
	cancel()
	_, _ = v.Verify(gone, i.Workload(t, "team-sales", "saravus"))
	if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); err != nil {
		t.Fatalf("after a cancelled request: %v", err)
	}
}

func TestKeysAreNotFetchedOverPlainHTTP(t *testing.T) {
	for name, move := range map[string]func(*sendertest.Issuer){
		"discovered": func(i *sendertest.Issuer) { i.DiscoverKeysAt("http://keys.internal/keys") },
		"redirected": func(i *sendertest.Issuer) { i.RedirectKeys("http://keys.internal/keys") },
	} {
		t.Run(name, func(t *testing.T) {
			i := sendertest.NewIssuer(t)
			move(i)
			v := issuer(t, i)
			_, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus"))
			if !errors.Is(err, oidc.ErrKeys) || !strings.Contains(err.Error(), "must be fetched over https") {
				t.Fatalf("err %v, want ErrKeys refusing plain http", err)
			}
		})
	}
}

func TestARotatedKeyIsFetched(t *testing.T) {
	i := sendertest.NewIssuer(t)
	v := issuer(t, i)
	v.SetRefetch(0)
	if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); err != nil {
		t.Fatal(err)
	}
	i.Rotate()
	if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); err != nil {
		t.Fatalf("after rotation: %v", err)
	}
}

// Naming an unknown key takes no valid token, so it must not delay the
// senders whose keys are known.
func TestACachedKeyVerifiesWhileTheIssuerDoesNotAnswer(t *testing.T) {
	i := sendertest.NewIssuer(t)
	v := issuer(t, i)
	v.SetRefetch(0)
	cached := i.Workload(t, "team-sales", "saravus")
	if _, err := v.Verify(ctx, cached); err != nil {
		t.Fatal(err)
	}
	i.Rotate()
	unknown := i.Workload(t, "team-sales", "saravus")
	asked, release := i.Hang(t)
	fetched := make(chan error, 1)
	go func() { _, err := v.Verify(ctx, unknown); fetched <- err }()
	<-asked

	verified := make(chan error, 1)
	go func() { _, err := v.Verify(ctx, cached); verified <- err }()
	select {
	case err := <-verified:
		if err != nil {
			t.Fatalf("a token whose key is cached: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a token whose key is cached waits for the fetch")
	}
	release()
	if err := <-fetched; err != nil {
		t.Fatalf("the token that waited for its key: %v", err)
	}
}

func TestTokensThatArriveTogetherShareOneFetch(t *testing.T) {
	i := sendertest.NewIssuer(t)
	v := issuer(t, i)
	raw := i.Workload(t, "team-sales", "saravus")
	asked, release := i.Hang(t)
	const tokens = 8
	verified := make(chan error, tokens)
	for range tokens {
		go func() { _, err := v.Verify(ctx, raw); verified <- err }()
	}
	<-asked
	// Let the other tokens reach the fetch in progress.
	time.Sleep(50 * time.Millisecond)
	release()
	for range tokens {
		if err := <-verified; err != nil {
			t.Error(err)
		}
	}
	if got := i.Hits(); got != 2 {
		t.Fatalf("%d requests to the issuer, want 2: discovery and keys", got)
	}
}

// The wait counts from the end of a fetch: one shorter than the fetch itself
// does not have each waiting token fetch in turn.
func TestTokensThatWaitedForAFailedFetchShareIt(t *testing.T) {
	i := sendertest.NewIssuer(t)
	v := issuer(t, i)
	v.SetRetry(500 * time.Millisecond)
	raw := i.Workload(t, "team-sales", "saravus")
	i.Down(true)
	asked, release := i.Hang(t)
	const tokens = 8
	verified := make(chan error, tokens)
	for range tokens {
		go func() { _, err := v.Verify(ctx, raw); verified <- err }()
	}
	<-asked
	time.Sleep(700 * time.Millisecond)
	release()
	for range tokens {
		if err := <-verified; !errors.Is(err, oidc.ErrKeys) {
			t.Errorf("err %v, want ErrKeys", err)
		}
	}
	if got := i.Hits(); got != 1 {
		t.Fatalf("%d requests to the issuer, want 1", got)
	}
}

func TestAStaticKeySetFetchesNothing(t *testing.T) {
	i := sendertest.NewIssuer(t)
	path := filepath.Join(t.TempDir(), "jwks.json")
	if err := os.WriteFile(path, i.JWKS(), 0o600); err != nil {
		t.Fatal(err)
	}
	v, err := oidc.NewIssuer(oidc.IssuerOptions{Issuer: i.URL, Audience: "saravus", JWKSFile: path})
	if err != nil {
		t.Fatal(err)
	}
	i.Down(true)
	if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); err != nil {
		t.Fatalf("with the issuer down: %v", err)
	}
	i.Rotate()
	i.Down(false)
	if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); !errors.Is(err, oidc.ErrToken) {
		t.Fatalf("a key not in the file: err %v, want ErrToken", err)
	}
}
