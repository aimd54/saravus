// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package oidc talks to OpenID Connect issuers. Issuer verifies the tokens
// one of them signs, whoever presents them: senders at intake, or people
// logging in to web.
package oidc

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	goidc "github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"

	"github.com/aimd54/saravus/internal/token"
)

var (
	// ErrToken reports a missing or invalid token.
	ErrToken = errors.New("the token is not valid")
	// ErrKeys reports an issuer whose keys cannot be fetched.
	ErrKeys = errors.New("the issuer's keys cannot be fetched")
)

const (
	timeout = 5 * time.Second
	// refetch and retry are a keySet's.
	refetch = 30 * time.Second
	retry   = time.Second
)

// IssuerOptions says whose tokens to accept, for which audience, and where
// the keys are when discovery does not say.
type IssuerOptions struct {
	Issuer, Audience          string
	JWKSURL, JWKSFile, CAFile string
	// JWKSTokenFile holds a bearer token to send to JWKSURL, which it
	// requires: no other address is ever sent it.
	JWKSTokenFile string
}

// Issuer verifies the tokens an issuer signs for one audience.
type Issuer struct {
	url      string
	keys     *keySet
	verifier *goidc.IDTokenVerifier
}

// NewIssuer reads the key, token and CA files now and fetches nothing until
// Hold or the first token. The token file is read again before each fetch.
func NewIssuer(o IssuerOptions) (*Issuer, error) {
	client := &http.Client{Timeout: timeout, CheckRedirect: secureRedirects}
	if o.CAFile != "" {
		pem, err := os.ReadFile(o.CAFile)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s: no certificate", o.CAFile)
		}
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	}
	ks := &keySet{client: client, token: token.None, refetch: refetch, retry: retry, jwksURL: func(ctx context.Context) (string, error) {
		if o.JWKSURL != "" {
			return o.JWKSURL, nil
		}
		var d struct {
			JWKSURI string `json:"jwks_uri"`
		}
		if err := get(ctx, client, discoveryURL(o.Issuer), "", &d); err != nil {
			return "", err
		}
		if d.JWKSURI == "" {
			return "", fmt.Errorf("%s: discovery names no jwks_uri", o.Issuer)
		}
		return d.JWKSURI, nil
	}}
	if o.JWKSTokenFile != "" {
		if o.JWKSURL == "" {
			return nil, fmt.Errorf("%s: a token for the keys requires their address", o.Issuer)
		}
		ks.token = token.File(o.JWKSTokenFile)
		if _, err := ks.token(context.Background()); err != nil {
			return nil, fmt.Errorf("%s: the keys' address: %w", o.Issuer, err)
		}
	}
	if o.JWKSFile != "" {
		b, err := os.ReadFile(o.JWKSFile)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &ks.keys); err != nil {
			return nil, fmt.Errorf("%s: %w", o.JWKSFile, err)
		}
		ks.static = true
	}
	return newIssuer(o.Issuer, o.Audience, ks, time.Now), nil
}

func newIssuer(issuer, audience string, ks *keySet, now func() time.Time) *Issuer {
	return &Issuer{url: issuer, keys: ks, verifier: goidc.NewVerifier(issuer, ks, &goidc.Config{
		ClientID:             audience,
		SupportedSigningAlgs: []string{string(jose.RS256), string(jose.ES256)},
		Now:                  now,
	})}
}

func discoveryURL(issuer string) string {
	return strings.TrimSuffix(issuer, "/") + "/.well-known/openid-configuration"
}

// Verify checks a token's signature, issuer, audience and times. Errors
// wrap ErrToken or ErrKeys.
func (i *Issuer) Verify(ctx context.Context, raw string) (*goidc.IDToken, error) {
	failed := &fetchFailed{}
	tok, err := i.verifier.Verify(context.WithValue(ctx, failureKey{}, failed), raw)
	if failed.err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrKeys, i.url, failed.err)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrToken, err)
	}
	return tok, nil
}

// Hold fetches the issuer's keys until it has them once or ctx ends, so that
// the first token need not. failed is told of each failure, which wraps
// ErrKeys. Keys read from a file are held already.
func (i *Issuer) Hold(ctx context.Context, failed func(error)) {
	i.keys.hold(ctx, func(err error) { failed(fmt.Errorf("%w: %s: %w", ErrKeys, i.url, err)) })
}

// Held says whether the issuer's keys were fetched once or read from a file.
func (i *Issuer) Held() bool { return i.keys.static || i.keys.held.Load() }

// Groups reads a claim holding a list of strings; a token without it names
// no group.
func Groups(tok *goidc.IDToken, claim string) ([]string, error) {
	var claims map[string]json.RawMessage
	if err := tok.Claims(&claims); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrToken, err)
	}
	raw, ok := claims[claim]
	if !ok {
		return nil, nil
	}
	var groups []string
	if err := json.Unmarshal(raw, &groups); err != nil {
		return nil, fmt.Errorf("%w: claim %q is not a list of strings", ErrToken, claim)
	}
	return groups, nil
}
