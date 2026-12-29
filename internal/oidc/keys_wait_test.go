// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package oidc_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aimd54/saravus/internal/oidc"
	"github.com/aimd54/saravus/internal/sender/sendertest"
)

// keyServer answers requests for keys without a network, so that a test's
// clock can be a false one, and notes when each arrived.
type keyServer struct {
	start time.Time
	jwks  []byte
	down  atomic.Bool
	at    []time.Duration
}

func (s *keyServer) RoundTrip(r *http.Request) (*http.Response, error) {
	s.at = append(s.at, time.Since(s.start))
	res := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(s.jwks)), Request: r}
	if s.down.Load() {
		res.StatusCode = http.StatusServiceUnavailable
	}
	return res, nil
}

// timed runs test on a false clock with an issuer whose keys s serves.
func timed(t *testing.T, test func(t *testing.T, i *sendertest.Issuer, v *oidc.Issuer, s *keyServer)) {
	i := sendertest.NewIssuer(t)
	synctest.Test(t, func(t *testing.T) {
		v, err := oidc.NewIssuer(oidc.IssuerOptions{Issuer: i.URL, Audience: "saravus", JWKSURL: "https://issuer.internal/keys"})
		if err != nil {
			t.Fatal(err)
		}
		s := &keyServer{start: time.Now(), jwks: i.JWKS()}
		v.SetTransport(s)
		test(t, i, v, s)
	})
}

func seconds(n ...int) []time.Duration {
	var d []time.Duration
	for _, s := range n {
		d = append(d, time.Duration(s)*time.Second)
	}
	return d
}

func TestKeysAreFetchedWithoutAToken(t *testing.T) {
	timed(t, func(t *testing.T, i *sendertest.Issuer, v *oidc.Issuer, s *keyServer) {
		if v.Held() {
			t.Error("held before any fetch")
		}
		v.Hold(ctx, func(err error) { t.Error(err) })
		if !v.Held() {
			t.Error("not held after a fetch")
		}
		s.down.Store(true)
		if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); err != nil {
			t.Error(err)
		}
		if !slices.Equal(s.at, seconds(0)) {
			t.Errorf("fetched at %v, want once", s.at)
		}
	})
}

func TestFailedFetchesAreTriedAgainSoonAndThenLessOften(t *testing.T) {
	timed(t, func(t *testing.T, i *sendertest.Issuer, v *oidc.Issuer, s *keyServer) {
		s.down.Store(true)
		var failures int
		done := make(chan struct{})
		go func() {
			defer close(done)
			v.Hold(ctx, func(err error) {
				failures++
				if !errors.Is(err, oidc.ErrKeys) || !strings.Contains(err.Error(), i.URL) {
					t.Errorf("failure %v, want ErrKeys naming the issuer", err)
				}
			})
		}()
		time.Sleep(20 * time.Second)
		s.down.Store(false)
		<-done
		if want := seconds(0, 1, 3, 7, 12, 17, 22); !slices.Equal(s.at, want) || failures != 6 {
			t.Errorf("fetched at %v with %d failures, want %v with 6", s.at, failures, want)
		}
	})
}

// An answer without a key is a failure: the keys held stay, and are not taken
// for held when there are none.
func TestAnEmptyKeySetIsAFailedFetch(t *testing.T) {
	for _, empty := range []string{`{}`, `null`, `{"keys":[]}`} {
		t.Run(empty, func(t *testing.T) {
			timed(t, func(t *testing.T, i *sendertest.Issuer, v *oidc.Issuer, s *keyServer) {
				s.jwks = []byte(empty)
				var failures int
				v.Hold(ctx, func(err error) {
					failures++
					if !errors.Is(err, oidc.ErrKeys) || v.Held() {
						t.Errorf("failure %v, held %v", err, v.Held())
					}
					s.jwks = i.JWKS()
				})
				if failures != 1 {
					t.Errorf("%d failures, want 1", failures)
				}
				known := i.Workload(t, "team-sales", "saravus")
				i.Rotate()
				s.jwks = []byte(empty)
				time.Sleep(30 * time.Second)
				if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); !errors.Is(err, oidc.ErrKeys) {
					t.Errorf("a new key: %v, want ErrKeys", err)
				}
				if _, err := v.Verify(ctx, known); err != nil {
					t.Errorf("a key held before the empty answer: %v", err)
				}
			})
		})
	}
}

func TestHoldEndsWithItsContext(t *testing.T) {
	timed(t, func(t *testing.T, _ *sendertest.Issuer, v *oidc.Issuer, s *keyServer) {
		s.down.Store(true)
		short, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		v.Hold(short, func(error) {})
		if got := time.Since(s.start); got != 2*time.Second || v.Held() {
			t.Errorf("ended after %v, held %v", got, v.Held())
		}
	})
}

// A success ends a row of failures, and one failure delays events by a
// second.
func TestOneFailedFetchDelaysEventsByASecond(t *testing.T) {
	timed(t, func(t *testing.T, i *sendertest.Issuer, v *oidc.Issuer, s *keyServer) {
		verify := func(raw string) error { _, err := v.Verify(ctx, raw); return err }
		for range 2 {
			i.Rotate()
			raw := i.Workload(t, "team-sales", "saravus")
			s.down.Store(true)
			if err := verify(raw); !errors.Is(err, oidc.ErrKeys) {
				t.Fatalf("while down: %v", err)
			}
			s.jwks = i.JWKS()
			s.down.Store(false)
			time.Sleep(999 * time.Millisecond)
			if err := verify(raw); !errors.Is(err, oidc.ErrKeys) {
				t.Fatalf("within the second: %v", err)
			}
			time.Sleep(time.Millisecond)
			if err := verify(raw); err != nil {
				t.Fatalf("a second later: %v", err)
			}
			time.Sleep(30 * time.Second)
		}
		if want := seconds(0, 1, 31, 32); !slices.Equal(s.at, want) {
			t.Errorf("fetched at %v, want %v", s.at, want)
		}
	})
}

// Naming a key takes no valid token, so it must not make an issuer pay.
func TestMadeUpKeyNamesDoNotHastenAFetch(t *testing.T) {
	for name, tc := range map[string]struct {
		down bool
		want []time.Duration
	}{
		"the issuer answers": {false, seconds(0, 30)},
		"the issuer is down": {true, seconds(0, 1, 3, 7, 12, 17, 22, 27, 32, 37, 42, 47, 52, 57)},
	} {
		t.Run(name, func(t *testing.T) {
			timed(t, func(t *testing.T, i *sendertest.Issuer, v *oidc.Issuer, s *keyServer) {
				s.down.Store(tc.down)
				_, rest, _ := strings.Cut(i.Workload(t, "team-sales", "saravus"), ".")
				for n := 0; time.Since(s.start) < time.Minute; n++ {
					head := base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, `{"alg":"RS256","kid":"made-up-%d"}`, n))
					if _, err := v.Verify(ctx, head+"."+rest); err == nil {
						t.Fatal("a token with a made-up key name is accepted")
					}
					time.Sleep(100 * time.Millisecond)
				}
				if !slices.Equal(s.at, tc.want) {
					t.Errorf("fetched at %v, want %v", s.at, tc.want)
				}
			})
		})
	}
}
