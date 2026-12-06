// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

// Package sender verifies the tokens senders present. Each token is
// checked offline against its issuer's published keys: signature,
// issuer, audience and times. A workload's token names its Kubernetes
// namespace; a person's names their groups.
package sender

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"

	"github.com/aimd54/saravus/internal/config"
)

var (
	// ErrToken reports a missing or invalid token.
	ErrToken = errors.New("the token is not valid")
	// ErrKeys reports an issuer whose keys cannot be fetched.
	ErrKeys = errors.New("the issuer's keys cannot be fetched")
)

// Kind says who sends.
type Kind string

const (
	Workload Kind = "workload"
	Person   Kind = "person"
)

// Sender is who presented a valid token.
type Sender struct {
	Issuer, Subject string
	Kind            Kind
	// Namespace is a workload's Kubernetes namespace.
	Namespace string
	// Groups are a person's groups.
	Groups []string
}

// String names the sender in logs and in the raw event's row.
func (s Sender) String() string { return s.Issuer + " " + s.Subject }

type issuer struct {
	cfg      config.Sender
	keys     *keySet
	verifier *oidc.IDTokenVerifier
}

// Verifier checks tokens against the configured issuers.
type Verifier struct {
	issuers map[string]*issuer
}

// New prepares a verifier. It reads key and CA files now and fetches
// nothing until the first token.
func New(cfgs []config.Sender) (*Verifier, error) {
	v := &Verifier{issuers: map[string]*issuer{}}
	for _, c := range cfgs {
		client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: secureRedirects}
		if c.CAFile != "" {
			pem, err := os.ReadFile(c.CAFile)
			if err != nil {
				return nil, err
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("%s: no certificate", c.CAFile)
			}
			client.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
		}
		ks := &keySet{client: client, issuer: strings.TrimSuffix(c.Issuer, "/"), jwksURL: c.JWKSURL, refetch: 30 * time.Second}
		if c.JWKSFile != "" {
			b, err := os.ReadFile(c.JWKSFile)
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(b, &ks.keys); err != nil {
				return nil, fmt.Errorf("%s: %w", c.JWKSFile, err)
			}
			ks.static = true
		}
		v.issuers[c.Issuer] = &issuer{cfg: c, keys: ks, verifier: oidc.NewVerifier(c.Issuer, ks, &oidc.Config{
			ClientID:             c.Audience,
			SupportedSigningAlgs: []string{string(jose.RS256), string(jose.ES256)},
		})}
	}
	return v, nil
}

// Verify checks raw and says who sent it. Errors wrap ErrToken or ErrKeys.
func (v *Verifier) Verify(ctx context.Context, raw string) (Sender, error) {
	iss, err := unverifiedIssuer(raw)
	if err != nil {
		return Sender{}, fmt.Errorf("%w: %w", ErrToken, err)
	}
	i, ok := v.issuers[iss]
	if !ok {
		return Sender{}, fmt.Errorf("%w: issuer %q is not trusted", ErrToken, iss)
	}
	failed := &fetchFailed{}
	tok, err := i.verifier.Verify(context.WithValue(ctx, failureKey{}, failed), raw)
	if failed.err != nil {
		return Sender{}, fmt.Errorf("%w: %s: %w", ErrKeys, iss, failed.err)
	}
	if err != nil {
		return Sender{}, fmt.Errorf("%w: %w", ErrToken, err)
	}
	s := Sender{Issuer: iss, Subject: tok.Subject, Kind: Kind(i.cfg.Kind)}
	switch s.Kind {
	case Workload:
		var c struct {
			K8s struct {
				Namespace string `json:"namespace"`
			} `json:"kubernetes.io"`
		}
		if err := tok.Claims(&c); err != nil || c.K8s.Namespace == "" {
			return Sender{}, fmt.Errorf("%w: no Kubernetes namespace", ErrToken)
		}
		if !strings.HasPrefix(s.Subject, "system:serviceaccount:"+c.K8s.Namespace+":") {
			return Sender{}, fmt.Errorf("%w: subject %q is not in namespace %q", ErrToken, s.Subject, c.K8s.Namespace)
		}
		s.Namespace = c.K8s.Namespace
	case Person:
		var claims map[string]json.RawMessage
		if err := tok.Claims(&claims); err != nil {
			return Sender{}, fmt.Errorf("%w: %w", ErrToken, err)
		}
		if g, ok := claims[i.cfg.GroupsClaim]; ok {
			if err := json.Unmarshal(g, &s.Groups); err != nil {
				return Sender{}, fmt.Errorf("%w: claim %q is not a list of strings", ErrToken, i.cfg.GroupsClaim)
			}
		}
	}
	return s, nil
}

// unverifiedIssuer reads iss from the payload, only to choose which
// issuer's keys to verify the token with.
func unverifiedIssuer(raw string) (string, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return "", errors.New("not a JWT")
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", err
	}
	var c struct {
		Iss string `json:"iss"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return "", err
	}
	return c.Iss, nil
}
