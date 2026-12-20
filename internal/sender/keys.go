// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package sender

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/aimd54/saravus/internal/config"
)

var algs = []jose.SignatureAlgorithm{jose.RS256, jose.ES256}

// keySet verifies signatures with an issuer's published keys, fetched
// once and again only when a token names a key it does not hold, at most
// once per refetch interval whether the fetch succeeds or fails. It is
// go-oidc's KeySet, so go-oidc checks the claims.
type keySet struct {
	client  *http.Client
	issuer  string
	jwksURL string // empty: read it from discovery
	static  bool
	refetch time.Duration

	// fetching is held for a whole fetch, mu only to read or replace
	// keys, so a key already held is found while a fetch is running.
	fetching sync.Mutex
	tried    time.Time // guarded by fetching
	err      error     // the last fetch's, answered until the next; guarded by fetching

	mu   sync.RWMutex
	keys jose.JSONWebKeySet
}

type fetchFailed struct{ err error }

type failureKey struct{}

// VerifySignature is called by go-oidc. A failure to fetch keys is noted
// in ctx, since go-oidc reports every key set error alike.
func (k *keySet) VerifySignature(ctx context.Context, raw string) ([]byte, error) {
	jws, err := jose.ParseSignedCompact(raw, algs)
	if err != nil {
		return nil, err
	}
	if len(jws.Signatures) != 1 {
		return nil, errors.New("want exactly one signature")
	}
	kid := jws.Signatures[0].Header.KeyID
	keys, err := k.lookup(ctx, kid)
	if err != nil {
		if f, ok := ctx.Value(failureKey{}).(*fetchFailed); ok {
			f.err = err
		}
		return nil, err
	}
	for _, key := range keys {
		if payload, err := jws.Verify(key); err == nil {
			return payload, nil
		}
	}
	return nil, errors.New("no published key verifies the signature")
}

func (k *keySet) lookup(ctx context.Context, kid string) ([]jose.JSONWebKey, error) {
	if found := k.find(kid); len(found) > 0 || k.static {
		return found, nil
	}
	k.fetching.Lock()
	defer k.fetching.Unlock()
	// Another token may have fetched the key during the wait.
	if found := k.find(kid); len(found) > 0 {
		return found, nil
	}
	if !k.tried.IsZero() && time.Since(k.tried) < k.refetch {
		return nil, k.err
	}
	// A request that goes away does not make the issuer's keys unreachable.
	k.tried, k.err = time.Now(), k.fetch(context.WithoutCancel(ctx))
	if k.err != nil {
		return nil, k.err
	}
	return k.find(kid), nil
}

func (k *keySet) find(kid string) []jose.JSONWebKey {
	k.mu.RLock()
	defer k.mu.RUnlock()
	if kid == "" {
		return k.keys.Keys
	}
	return k.keys.Key(kid)
}

func (k *keySet) fetch(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	u := k.jwksURL
	if u == "" {
		var d struct {
			JWKSURI string `json:"jwks_uri"`
		}
		if err := k.get(ctx, k.issuer+"/.well-known/openid-configuration", &d); err != nil {
			return err
		}
		if d.JWKSURI == "" {
			return fmt.Errorf("%s: discovery names no jwks_uri", k.issuer)
		}
		u = d.JWKSURI
	}
	var set jose.JSONWebKeySet
	if err := k.get(ctx, u, &set); err != nil {
		return err
	}
	k.mu.Lock()
	k.keys = set
	k.mu.Unlock()
	return nil
}

// secureRedirects refuses a redirect to a URL keys may not come from.
func secureRedirects(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if !config.Secure(req.URL) {
		return fmt.Errorf("%s: keys must be fetched over https", req.URL)
	}
	return nil
}

func (k *keySet) get(ctx context.Context, url string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if !config.Secure(req.URL) {
		return fmt.Errorf("%s: keys must be fetched over https", url)
	}
	res, err := k.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", url, res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(v)
}
