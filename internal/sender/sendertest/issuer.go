// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package sendertest runs an OIDC issuer in process for tests: discovery,
// keys, and tokens signed with them.
package sendertest

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// Issuer is an OIDC issuer for tests.
type Issuer struct {
	URL string

	mu   sync.Mutex
	key  *rsa.PrivateKey
	kid  string
	n    int
	down bool
	hits int
	hang *hang

	jwksURI  string // named by discovery in place of URL/keys
	redirect string // where URL/keys redirects
	needs    string // the token URL/keys asks for
	auth     []string
}

type hang struct{ asked, release chan struct{} }

// NewIssuer starts an issuer, stopped when the test ends.
func NewIssuer(t *testing.T) *Issuer {
	t.Helper()
	i := &Issuer{}
	i.Rotate()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		if i.isDown(w) {
			return
		}
		i.mu.Lock()
		jwks := i.jwksURI
		i.mu.Unlock()
		if jwks == "" {
			jwks = i.URL + "/keys"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": i.URL, "jwks_uri": jwks})
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, r *http.Request) {
		if i.isDown(w) {
			return
		}
		auth := r.Header.Get("Authorization")
		i.mu.Lock()
		to, needs := i.redirect, i.needs
		i.auth = append(i.auth, auth)
		i.mu.Unlock()
		if needs != "" && auth != "Bearer "+needs {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if to != "" {
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		_, _ = w.Write(i.JWKS())
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	i.URL = srv.URL
	return i
}

func (i *Issuer) isDown(w http.ResponseWriter) bool {
	i.mu.Lock()
	i.hits++
	down, h := i.down, i.hang
	i.mu.Unlock()
	if h != nil {
		select {
		case h.asked <- struct{}{}:
		default:
		}
		<-h.release
	}
	if down {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}
	return down
}

// Hits counts the requests for discovery and keys.
func (i *Issuer) Hits() int { i.mu.Lock(); defer i.mu.Unlock(); return i.hits }

// Down makes discovery and keys answer 503, or answer again.
func (i *Issuer) Down(down bool) { i.mu.Lock(); i.down = down; i.mu.Unlock() }

// Hang leaves every request from now on unanswered until release is
// called or the test ends. asked receives once a request has arrived.
func (i *Issuer) Hang(t *testing.T) (asked <-chan struct{}, release func()) {
	t.Helper()
	h := &hang{asked: make(chan struct{}, 1), release: make(chan struct{})}
	release = sync.OnceFunc(func() { close(h.release) })
	t.Cleanup(release)
	i.mu.Lock()
	i.hang = h
	i.mu.Unlock()
	return h.asked, release
}

// DiscoverKeysAt makes discovery name uri as the key set's address.
func (i *Issuer) DiscoverKeysAt(uri string) { i.mu.Lock(); i.jwksURI = uri; i.mu.Unlock() }

// RedirectKeys makes the key set's address redirect to to.
func (i *Issuer) RedirectKeys(to string) { i.mu.Lock(); i.redirect = to; i.mu.Unlock() }

// RequireToken makes the key set's address answer 401 to any other bearer
// token, as a cluster that refuses anonymous requests does.
func (i *Issuer) RequireToken(token string) { i.mu.Lock(); i.needs = token; i.mu.Unlock() }

// KeyRequests lists the Authorization header of each request for the keys.
func (i *Issuer) KeyRequests() []string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return slices.Clone(i.auth)
}

// Rotate replaces the signing key with a new one under a new key ID.
func (i *Issuer) Rotate() {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.n++
	i.key, i.kid = key, fmt.Sprintf("key-%d", i.n)
}

// JWKS is the issuer's current public key set.
func (i *Issuer) JWKS() []byte {
	i.mu.Lock()
	defer i.mu.Unlock()
	b, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &i.key.PublicKey, KeyID: i.kid, Algorithm: "RS256", Use: "sig"}}})
	if err != nil {
		panic(err)
	}
	return b
}

// Sign signs claims as they are, with the current key.
func (i *Issuer) Sign(t *testing.T, claims map[string]any) string {
	t.Helper()
	i.mu.Lock()
	key, kid := i.key, i.kid
	i.mu.Unlock()
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", kid))
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := s.Sign(payload)
	if err != nil {
		t.Fatal(err)
	}
	out, err := obj.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (i *Issuer) base(sub, audience string) map[string]any {
	now := time.Now()
	return map[string]any{"iss": i.URL, "sub": sub, "aud": []string{audience},
		"iat": now.Unix(), "nbf": now.Add(-time.Minute).Unix(), "exp": now.Add(time.Hour).Unix()}
}

// Workload is a Kubernetes ServiceAccount token from namespace.
func (i *Issuer) Workload(t *testing.T, namespace, audience string) string {
	c := i.base("system:serviceaccount:"+namespace+":sender", audience)
	c["kubernetes.io"] = map[string]any{"namespace": namespace, "serviceaccount": map[string]any{"name": "sender"}}
	return i.Sign(t, c)
}

// Person is a person's token with groups.
func (i *Issuer) Person(t *testing.T, subject string, groups []string, audience string) string {
	c := i.base(subject, audience)
	c["groups"] = groups
	return i.Sign(t, c)
}

// Claims returns the claims Workload would sign, for tests that change
// one.
func (i *Issuer) Claims(namespace, audience string) map[string]any {
	c := i.base("system:serviceaccount:"+namespace+":sender", audience)
	c["kubernetes.io"] = map[string]any{"namespace": namespace}
	return c
}
