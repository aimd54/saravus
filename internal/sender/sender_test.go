// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package sender_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/sender"
	"github.com/aimd54/saravus/internal/sender/sendertest"
)

var ctx = context.Background()

func verifier(t *testing.T, cfgs ...config.Sender) *sender.Verifier {
	t.Helper()
	v, err := sender.New(cfgs)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func workload(i *sendertest.Issuer) config.Sender {
	return config.Sender{Issuer: i.URL, Audience: "saravus", Kind: "workload"}
}

func TestAWorkloadTokenNamesItsNamespace(t *testing.T) {
	i := sendertest.NewIssuer(t)
	s, err := verifier(t, workload(i)).Verify(ctx, i.Workload(t, "team-sales", "saravus"))
	if err != nil {
		t.Fatal(err)
	}
	want := sender.Sender{Issuer: i.URL, Subject: "system:serviceaccount:team-sales:sender", Kind: sender.Workload, Namespace: "team-sales"}
	if s.Issuer != want.Issuer || s.Subject != want.Subject || s.Kind != want.Kind || s.Namespace != want.Namespace || s.Groups != nil {
		t.Fatalf("sender %+v", s)
	}
	if s.String() != i.URL+" system:serviceaccount:team-sales:sender" {
		t.Fatalf("String %q", s.String())
	}
}

func TestAPersonTokenNamesItsGroups(t *testing.T) {
	i := sendertest.NewIssuer(t)
	v := verifier(t, config.Sender{Issuer: i.URL, Audience: "saravus", Kind: "person", GroupsClaim: "groups"})
	s, err := v.Verify(ctx, i.Person(t, "alice", []string{"/team-sales", "/staff"}, "saravus"))
	if err != nil {
		t.Fatal(err)
	}
	if s.Kind != sender.Person || s.Subject != "alice" || !slices.Equal(s.Groups, []string{"/team-sales", "/staff"}) || s.Namespace != "" {
		t.Fatalf("sender %+v", s)
	}
}

// The groups come from the configured claim, not from "groups".
func TestTheGroupsClaimIsConfigured(t *testing.T) {
	i := sendertest.NewIssuer(t)
	v := verifier(t, config.Sender{Issuer: i.URL, Audience: "saravus", Kind: "person", GroupsClaim: "roles"})
	c := i.Claims("unused", "saravus")
	delete(c, "kubernetes.io")
	c["sub"], c["groups"], c["roles"] = "alice", []string{"/team-ingest"}, []string{"/team-sales"}
	s, err := v.Verify(ctx, i.Sign(t, c))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.Groups, []string{"/team-sales"}) {
		t.Fatalf("groups %q, want those of the roles claim", s.Groups)
	}
}

func TestRefusedTokens(t *testing.T) {
	i := sendertest.NewIssuer(t)
	other := sendertest.NewIssuer(t)
	v := verifier(t, workload(i))
	expired := i.Claims("team-sales", "saravus")
	expired["exp"] = time.Now().Add(-time.Hour).Unix()
	noNamespace := i.Claims("team-sales", "saravus")
	delete(noNamespace, "kubernetes.io")
	mismatch := i.Claims("team-sales", "saravus")
	mismatch["sub"] = "system:serviceaccount:team-ingest:sender"
	// Another issuer's key, under our issuer's name.
	forged := other.Claims("team-sales", "saravus")
	forged["iss"] = i.URL
	for name, raw := range map[string]string{
		"another audience":      i.Workload(t, "team-sales", "catalog"),
		"another issuer":        other.Workload(t, "team-sales", "saravus"),
		"expired":               i.Sign(t, expired),
		"no namespace":          i.Sign(t, noNamespace),
		"subject in another ns": i.Sign(t, mismatch),
		"signed by another key": other.Sign(t, forged),
		"not a token":           "abc.def.ghi",
		"empty":                 "",
		"unsigned":              unsigned(i.Claims("team-sales", "saravus")),
	} {
		if _, err := v.Verify(ctx, raw); !errors.Is(err, sender.ErrToken) {
			t.Errorf("%s: err %v, want ErrToken", name, err)
		}
	}
}

// unsigned builds a token with "alg": "none".
func unsigned(claims map[string]any) string {
	h := b64(`{"alg":"none","typ":"JWT"}`)
	p, _ := jsonString(claims)
	return h + "." + b64(p) + "."
}

func TestUnreachableKeysAreNotABadToken(t *testing.T) {
	i := sendertest.NewIssuer(t)
	v := verifier(t, workload(i))
	v.SetRefetch(0)
	i.Down(true)
	if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); !errors.Is(err, sender.ErrKeys) || errors.Is(err, sender.ErrToken) {
		t.Fatalf("err %v, want ErrKeys only", err)
	}
	i.Down(false)
	if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); err != nil {
		t.Fatalf("after the issuer returned: %v", err)
	}
}

func TestAFailedFetchIsNotRetriedAtOnce(t *testing.T) {
	i := sendertest.NewIssuer(t)
	v := verifier(t, workload(i))
	i.Down(true)
	for n := range 3 {
		if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); !errors.Is(err, sender.ErrKeys) {
			t.Fatalf("token %d: err %v, want ErrKeys", n, err)
		}
	}
	if got := i.Hits(); got != 1 {
		t.Fatalf("%d requests to the issuer, want 1", got)
	}
}

func TestACancelledRequestDoesNotCountAsAFailedFetch(t *testing.T) {
	i := sendertest.NewIssuer(t)
	v := verifier(t, workload(i))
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
			v := verifier(t, workload(i))
			_, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus"))
			if !errors.Is(err, sender.ErrKeys) || !strings.Contains(err.Error(), "keys must be fetched over https") {
				t.Fatalf("err %v, want ErrKeys refusing plain http", err)
			}
		})
	}
}

func TestARotatedKeyIsFetched(t *testing.T) {
	i := sendertest.NewIssuer(t)
	v := verifier(t, workload(i))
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
	v := verifier(t, workload(i))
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
	v := verifier(t, workload(i))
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

func TestAStaticKeySetFetchesNothing(t *testing.T) {
	i := sendertest.NewIssuer(t)
	path := filepath.Join(t.TempDir(), "jwks.json")
	if err := os.WriteFile(path, i.JWKS(), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := workload(i)
	cfg.JWKSFile = path
	v := verifier(t, cfg)
	i.Down(true)
	if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); err != nil {
		t.Fatalf("with the issuer down: %v", err)
	}
	i.Rotate()
	i.Down(false)
	if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); !errors.Is(err, sender.ErrToken) {
		t.Fatalf("a key not in the file: err %v, want ErrToken", err)
	}
}

func TestAnUnreadableKeyFileIsRefusedAtStart(t *testing.T) {
	cfg := config.Sender{Issuer: "https://a.internal", Audience: "saravus", Kind: "workload", JWKSFile: "/nonexistent/jwks.json"}
	if _, err := sender.New([]config.Sender{cfg}); err == nil || !strings.Contains(err.Error(), "jwks.json") {
		t.Fatalf("err %v", err)
	}
}

func b64(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func jsonString(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}
