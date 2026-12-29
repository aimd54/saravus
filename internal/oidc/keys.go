// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package oidc

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/token"
)

var algs = []jose.SignatureAlgorithm{jose.RS256, jose.ES256}

// keySet verifies signatures with an issuer's published keys, fetched
// once and again only when a token names a key it does not hold. The next
// fetch waits for refetch after one that succeeded, and for less after one
// that failed, whoever asks. It is go-oidc's KeySet, so go-oidc checks the
// claims.
type keySet struct {
	client  *http.Client
	jwksURL func(ctx context.Context) (string, error)
	token   token.Source // sent to jwksURL
	static  bool
	refetch time.Duration
	retry   time.Duration // the wait after a first failure

	// fetching is held for a whole fetch, mu only to read or replace
	// keys, so a key already held is found while a fetch is running.
	fetching sync.Mutex
	ended    time.Time // when the last fetch did; guarded by fetching
	failures int       // in a row; guarded by fetching
	err      error     // the last fetch's, answered until the next; guarded by fetching

	held atomic.Bool // whether a fetch has succeeded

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
	if k.wait() <= 0 {
		// A request that goes away does not make the issuer's keys unreachable.
		k.try(context.WithoutCancel(ctx))
	}
	if k.err != nil {
		return nil, k.err
	}
	return k.find(kid), nil
}

// wait is how long the next fetch has to wait: refetch after a success, and
// 1, 2, 4, then 5 times retry after failures in a row. It counts from the end
// of the last fetch, so those who waited for that one share its result.
// The caller holds fetching.
func (k *keySet) wait() time.Duration {
	if k.ended.IsZero() {
		return 0
	}
	wait := k.refetch
	if k.failures > 0 {
		wait = min(k.retry<<min(k.failures-1, 3), 5*k.retry)
	}
	return wait - time.Since(k.ended)
}

// try fetches the keys and notes how that ended. The caller holds fetching.
func (k *keySet) try(ctx context.Context) {
	k.err = k.fetch(ctx)
	k.ended = time.Now()
	if k.err != nil {
		k.failures++
		return
	}
	k.failures = 0
	k.held.Store(true)
}

// hold fetches the keys until a fetch has succeeded, its own or a token's, or
// ctx ends. failed is told of each of its own that failed.
func (k *keySet) hold(ctx context.Context, failed func(error)) {
	for !k.static && !k.held.Load() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(k.first(ctx, failed)):
		}
	}
}

// first fetches the keys if none has succeeded yet and one may run, and
// says how long to wait before the next.
func (k *keySet) first(ctx context.Context, failed func(error)) time.Duration {
	k.fetching.Lock()
	defer k.fetching.Unlock()
	if k.held.Load() {
		return 0
	}
	if k.wait() <= 0 {
		if k.try(ctx); k.err == nil {
			return 0
		}
		if ctx.Err() == nil {
			failed(k.err)
		}
	}
	return k.wait()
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
	u, err := k.jwksURL(ctx)
	if err != nil {
		return err
	}
	bearer, err := k.token(ctx)
	if err != nil {
		return err
	}
	var set jose.JSONWebKeySet
	if err := get(ctx, k.client, u, bearer, &set); err != nil {
		return err
	}
	if len(set.Keys) == 0 {
		return errors.New("the issuer publishes no key")
	}
	k.mu.Lock()
	k.keys = set
	k.mu.Unlock()
	return nil
}

// secureRedirects refuses a redirect to a URL that is not secure.
func secureRedirects(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if !config.Secure(req.URL) {
		return fmt.Errorf("%s must be fetched over https", req.URL)
	}
	return nil
}

// get reads the JSON document at url, which must be secure. A bearer token,
// when there is one, goes to url alone: no redirect is followed with it.
// The error then holds nothing the server sent, which may be the token.
func get(ctx context.Context, client *http.Client, url, bearer string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if !config.Secure(req.URL) {
		return fmt.Errorf("%s must be fetched over https", url)
	}
	if bearer == "" {
		return read(client, req, v)
	}
	if strings.ContainsFunc(bearer, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return errors.New("the token for the keys holds a character that cannot be sent")
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	// net/http logs what a server sends on a connection kept for reuse.
	req.Close = true
	direct := *client
	direct.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	err = read(&direct, req, v)
	if err == nil {
		return nil
	}
	if status := (*statusError)(nil); errors.As(err, &status) {
		return status
	}
	return fmt.Errorf("%s: %w", req.URL.Redacted(), cause(err))
}

// statusError is an answer other than 200.
type statusError struct {
	url  string
	code int
}

func (e *statusError) Error() string { return fmt.Sprintf("%s answered %d", e.url, e.code) }

func read(client *http.Client, req *http.Request, v any) error {
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return &statusError{url: req.URL.Redacted(), code: res.StatusCode}
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(v)
}

// cause names why a request failed in fixed words. It neither quotes nor
// wraps err, whose text can repeat what the server sent.
func cause(err error) error {
	var timeout net.Error
	var name *net.DNSError
	var cert *tls.CertificateVerificationError
	var op *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return errors.New("no answer in time")
	case errors.As(err, &name):
		return errors.New("the host name cannot be resolved")
	case errors.Is(err, syscall.ECONNREFUSED):
		return errors.New("the connection was refused")
	case errors.As(err, &cert):
		return errors.New("the server's certificate is not trusted")
	case errors.As(err, &op) && op.Op == "dial":
		return errors.New("no connection could be made")
	}
	return errors.New("the answer could not be read")
}
