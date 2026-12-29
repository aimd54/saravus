// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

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
	i.Down(true)
	if _, err := verifier(t, workload(i)).Verify(ctx, i.Workload(t, "team-sales", "saravus")); !errors.Is(err, sender.ErrKeys) || errors.Is(err, sender.ErrToken) {
		t.Fatalf("err %v, want ErrKeys only", err)
	}
}

func TestAnUnreadableKeyFileIsRefusedAtStart(t *testing.T) {
	cfg := config.Sender{Issuer: "https://a.internal", Audience: "saravus", Kind: "workload", JWKSFile: "/nonexistent/jwks.json"}
	if _, err := sender.New([]config.Sender{cfg}); err == nil || !strings.Contains(err.Error(), "jwks.json") {
		t.Fatalf("err %v", err)
	}
}

func TestTheKeysAreAskedForWithTheConfiguredToken(t *testing.T) {
	i := sendertest.NewIssuer(t)
	i.RequireToken("reader")
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("reader\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := workload(i)
	cfg.JWKSURL, cfg.JWKSTokenFile = i.URL+"/keys", file
	s, err := verifier(t, cfg).Verify(ctx, i.Workload(t, "team-sales", "saravus"))
	if err != nil || s.Namespace != "team-sales" {
		t.Fatalf("sender %+v, err %v", s, err)
	}
}

func b64(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func jsonString(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

// One issuer that is away does not keep the keys of another from being
// fetched, and keys read from a file are never missing.
func TestKeysAreHeldIssuerByIssuer(t *testing.T) {
	up, away, file := sendertest.NewIssuer(t), sendertest.NewIssuer(t), sendertest.NewIssuer(t)
	away.Down(true)
	path := filepath.Join(t.TempDir(), "jwks.json")
	if err := os.WriteFile(path, file.JWKS(), 0o600); err != nil {
		t.Fatal(err)
	}
	fromFile := workload(file)
	fromFile.JWKSFile = path
	v := verifier(t, workload(up), workload(away), fromFile)
	want := []string{up.URL, away.URL}
	slices.Sort(want)
	if got := v.Missing(); !slices.Equal(got, want) {
		t.Errorf("missing at first %v, want %v", got, want)
	}
	failed := make(chan error, 100)
	done := make(chan struct{})
	go func() { v.Hold(ctx, func(_ string, err error) { failed <- err }); close(done) }()
	if err := <-failed; !errors.Is(err, sender.ErrKeys) || !strings.Contains(err.Error(), away.URL) {
		t.Errorf("failure %v, want ErrKeys naming %s", err, away.URL)
	}
	for deadline := time.Now().Add(5 * time.Second); len(v.Missing()) > 1 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if got := v.Missing(); !slices.Equal(got, []string{away.URL}) {
		t.Errorf("missing with one away %v, want %s", got, away.URL)
	}
	away.Down(false)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("still fetching 10 s after the issuer returned")
	}
	if got := v.Missing(); len(got) != 0 {
		t.Errorf("missing at last %v", got)
	}
	if file.Hits() != 0 {
		t.Error("the issuer whose keys are in a file was asked for them")
	}
}
