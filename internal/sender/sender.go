// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package sender verifies the tokens senders present. Each token is
// checked offline against its issuer's published keys: signature,
// issuer, audience and times. A workload's token names its Kubernetes
// namespace; a person's names their groups.
package sender

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/oidc"
)

var (
	// ErrToken reports a missing or invalid token.
	ErrToken = oidc.ErrToken
	// ErrKeys reports an issuer whose keys cannot be fetched.
	ErrKeys = oidc.ErrKeys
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
	cfg config.Sender
	*oidc.Issuer
}

// Verifier checks tokens against the configured issuers.
type Verifier struct {
	issuers map[string]*issuer
}

// New prepares a verifier. It reads key, token and CA files now and
// fetches nothing until Hold or the first token.
func New(cfgs []config.Sender) (*Verifier, error) {
	v := &Verifier{issuers: map[string]*issuer{}}
	for _, c := range cfgs {
		i, err := oidc.NewIssuer(oidc.IssuerOptions{Issuer: c.Issuer, Audience: c.Audience,
			JWKSURL: c.JWKSURL, JWKSFile: c.JWKSFile, JWKSTokenFile: c.JWKSTokenFile, CAFile: c.CAFile})
		if err != nil {
			return nil, err
		}
		v.issuers[c.Issuer] = &issuer{cfg: c, Issuer: i}
	}
	return v, nil
}

// Hold fetches the keys of all issuers at once, until it has those of each or
// ctx ends. failed is told of each failure and its issuer, from several
// goroutines.
func (v *Verifier) Hold(ctx context.Context, failed func(issuer string, err error)) {
	var all sync.WaitGroup
	for url, i := range v.issuers {
		all.Go(func() { i.Hold(ctx, func(err error) { failed(url, err) }) })
	}
	all.Wait()
}

// Missing lists the issuers whose keys were never fetched, in order.
func (v *Verifier) Missing() []string {
	var missing []string
	for url, i := range v.issuers {
		if !i.Held() {
			missing = append(missing, url)
		}
	}
	slices.Sort(missing)
	return missing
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
	tok, err := i.Verify(ctx, raw)
	if err != nil {
		return Sender{}, err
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
		if s.Groups, err = oidc.Groups(tok, i.cfg.GroupsClaim); err != nil {
			return Sender{}, err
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
