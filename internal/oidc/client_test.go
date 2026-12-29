// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package oidc_test

import (
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/oidc"
	"github.com/aimd54/saravus/internal/oidc/oidctest"
)

const public = "https://saravus.internal"

// code takes a browser through the provider and returns the code it comes
// back with.
func code(t *testing.T, c *oidc.Client, nonce, verifier string) string {
	t.Helper()
	to, err := c.LoginURL(ctx, "the-state", nonce, verifier)
	if err != nil {
		t.Fatal(err)
	}
	browser := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := browser.Get(to)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	back, err := res.Location()
	if err != nil {
		t.Fatalf("status %d: %v", res.StatusCode, err)
	}
	if got := back.Scheme + "://" + back.Host + back.Path; got != public+"/auth/callback" || back.Query().Get("state") != "the-state" {
		t.Fatalf("back at %s", back)
	}
	return back.Query().Get("code")
}

func TestALoginNamesAPersonAndARefreshTheirGroupsOfTheMoment(t *testing.T) {
	p := oidctest.New(t)
	c := oidc.NewClient(p.Login(t, public), time.Now)
	in, err := c.Redeem(ctx, code(t, c, "n", "v"), "v", "n")
	if err != nil {
		t.Fatal(err)
	}
	if in.Person.Name != "alice" || in.Person.Issuer != p.URL || in.Person.Subject == "" || !slices.Equal(in.Person.Groups, []string{"/team-sales"}) ||
		in.Lifetime != 5*time.Minute || in.Access == "" || in.Refresh == "" {
		t.Fatalf("tokens %+v, person %+v", in, in.Person)
	}
	p.Set(func(b *oidctest.Behaviour) { b.Groups = []string{"/team-ops"} })
	again, err := c.Refresh(ctx, in.Refresh, *in.Person)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(again.Person.Groups, []string{"/team-ops"}) || again.Access == in.Access || again.Refresh == in.Refresh {
		t.Fatalf("refreshed %+v, person %+v", again, again.Person)
	}
	p.Set(func(b *oidctest.Behaviour) { b.NoIDToken = true })
	if last, err := c.Refresh(ctx, again.Refresh, *in.Person); err != nil || last.Person != nil || last.Access == "" {
		t.Fatalf("without an ID token: %+v, %v", last, err)
	}
}

func TestRefusedIDTokens(t *testing.T) {
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	claim := func(name string, v any) func(*oidctest.Behaviour) {
		return func(b *oidctest.Behaviour) { b.Claims = func(c map[string]any) { c[name] = v } }
	}
	for name, change := range map[string]func(*oidctest.Behaviour){
		"signed by another key": func(b *oidctest.Behaviour) {
			b.Sign = func(c map[string]any) string { return oidctest.SignWith(other, c) }
		},
		"unsigned":                 func(b *oidctest.Behaviour) { b.Sign = oidctest.Unsigned },
		"not a token":              func(b *oidctest.Behaviour) { b.Sign = func(map[string]any) string { return "abc" } },
		"expired":                  claim("exp", time.Now().Add(-time.Minute).Unix()),
		"for another audience":     claim("aud", "metrics"),
		"from another issuer":      claim("iss", "https://elsewhere.internal"),
		"issued to another client": claim("azp", "other"),
		"another login's nonce":    claim("nonce", "another"),
		"no subject":               claim("sub", ""),
		"groups that are no list":  claim("groups", "/team-sales"),
		"two audiences and no azp": func(b *oidctest.Behaviour) {
			b.Claims = func(c map[string]any) { c["aud"] = []string{"saravus", "other"}; delete(c, "azp") }
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := oidctest.New(t)
			c := oidc.NewClient(p.Login(t, public), time.Now)
			p.Set(change)
			if _, err := c.Redeem(ctx, code(t, c, "n", "v"), "v", "n"); !errors.Is(err, oidc.ErrToken) {
				t.Errorf("at login: err %v, want ErrToken", err)
			}
			// The last login's refresh token is the one the provider knows.
			p.Set(func(b *oidctest.Behaviour) { b.Claims, b.Sign = nil, nil })
			good, err := c.Redeem(ctx, code(t, c, "n", "v"), "v", "n")
			if err != nil {
				t.Fatal(err)
			}
			p.Set(change)
			if got, err := c.Refresh(ctx, good.Refresh, *good.Person); !errors.Is(err, oidc.ErrToken) || got.Access != "" {
				t.Errorf("at a refresh: %+v, err %v, want ErrToken", got, err)
			}
		})
	}
}

func TestALoginNeedsAnIDToken(t *testing.T) {
	p := oidctest.New(t)
	p.Set(func(b *oidctest.Behaviour) { b.Sign = func(map[string]any) string { return "" } })
	c := oidc.NewClient(p.Login(t, public), time.Now)
	if _, err := c.Redeem(ctx, code(t, c, "n", "v"), "v", "n"); !errors.Is(err, oidc.ErrToken) {
		t.Fatalf("err %v, want ErrToken", err)
	}
}

func TestTheCredentialFollowsNoRedirect(t *testing.T) {
	var led atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { led.Store(true) }))
	t.Cleanup(elsewhere.Close)
	endpoint := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusTemporaryRedirect))
	t.Cleanup(endpoint.Close)
	p := oidctest.New(t)
	p.Set(func(b *oidctest.Behaviour) {
		b.Discovery = func(d map[string]any) { d["token_endpoint"] = endpoint.URL }
	})
	_, err := oidc.NewClient(p.Login(t, public), time.Now).Redeem(ctx, "c", "v", "n")
	if !errors.Is(err, oidc.ErrUnreachable) || led.Load() {
		t.Fatalf("err %v, followed: %t", err, led.Load())
	}
}

func TestARefreshMustNameTheSamePerson(t *testing.T) {
	p := oidctest.New(t)
	c := oidc.NewClient(p.Login(t, public), time.Now)
	in, err := c.Redeem(ctx, code(t, c, "n", "v"), "v", "n")
	if err != nil {
		t.Fatal(err)
	}
	p.Set(func(b *oidctest.Behaviour) { b.Claims = func(c map[string]any) { c["sub"] = "bob" } })
	if _, err := c.Refresh(ctx, in.Refresh, *in.Person); !errors.Is(err, oidc.ErrToken) {
		t.Fatalf("err %v, want ErrToken", err)
	}
}

func TestACodeNeedsItsVerifierAndWorksOnce(t *testing.T) {
	p := oidctest.New(t)
	c := oidc.NewClient(p.Login(t, public), time.Now)
	if _, err := c.Redeem(ctx, code(t, c, "n", "v"), "another", "n"); !errors.Is(err, oidc.ErrRefused) {
		t.Fatalf("with another verifier: %v", err)
	}
	once := code(t, c, "n", "v")
	if _, err := c.Redeem(ctx, once, "v", "n"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Redeem(ctx, once, "v", "n"); !errors.Is(err, oidc.ErrRefused) || !strings.Contains(err.Error(), `400 "invalid_grant"`) {
		t.Fatalf("a second time: %v", err)
	}
}

func TestWhatCountsAsUnreachable(t *testing.T) {
	for status, want := range map[int]error{
		400: oidc.ErrRefused, 401: oidc.ErrRefused, 403: oidc.ErrRefused,
		302: oidc.ErrUnreachable, 408: oidc.ErrUnreachable, 429: oidc.ErrUnreachable, 500: oidc.ErrUnreachable, 503: oidc.ErrUnreachable,
	} {
		p := oidctest.New(t)
		c := oidc.NewClient(p.Login(t, public), time.Now)
		in, err := c.Redeem(ctx, code(t, c, "n", "v"), "v", "n")
		if err != nil {
			t.Fatal(err)
		}
		p.Set(func(b *oidctest.Behaviour) { b.Status = status })
		if _, err := c.Refresh(ctx, in.Refresh, *in.Person); !errors.Is(err, want) {
			t.Errorf("%d: err %v, want %v", status, err, want)
		}
	}
}

// The provider may take each refresh token once, so the new one is kept
// even when the ID token beside it cannot be checked yet.
func TestANewRefreshTokenSurvivesUnreachableKeys(t *testing.T) {
	p := oidctest.New(t)
	login := p.Login(t, public)
	c := oidc.NewClient(login, time.Now)
	in, err := c.Redeem(ctx, code(t, c, "n", "v"), "v", "n")
	if err != nil {
		t.Fatal(err)
	}
	// This client has read no key, and is told of an address that has none.
	p.Set(func(b *oidctest.Behaviour) {
		b.Discovery = func(d map[string]any) { d["jwks_uri"] = p.URL + "/nowhere" }
	})
	got, err := oidc.NewClient(login, time.Now).Refresh(ctx, in.Refresh, *in.Person)
	if !errors.Is(err, oidc.ErrUnreachable) || errors.Is(err, oidc.ErrToken) || got.Refresh == "" || got.Refresh == in.Refresh {
		t.Fatalf("%+v, err %v", got, err)
	}
}

func TestDiscoveryIsCheckedAndTriedAgainLater(t *testing.T) {
	for name, tc := range map[string]struct{ key, value, want string }{
		"another issuer":     {"issuer", "https://elsewhere.internal", "names the issuer"},
		"token over http":    {"token_endpoint", "http://sso.internal/token", "token_endpoint \"http://sso.internal/token\" must use https"},
		"login over http":    {"authorization_endpoint", "http://sso.internal/auth", "must use https"},
		"a script to log in": {"authorization_endpoint", "javascript:alert(1)", "is not a URL"},
		"logout over http":   {"end_session_endpoint", "http://sso.internal/logout", "must use https"},
		"no keys":            {"jwks_uri", "", "is not a URL"},
	} {
		p := oidctest.New(t)
		p.Set(func(b *oidctest.Behaviour) { b.Discovery = func(d map[string]any) { d[tc.key] = tc.value } })
		c := oidc.NewClient(p.Login(t, public), time.Now)
		if _, err := c.LoginURL(ctx, "s", "n", "v"); !errors.Is(err, oidc.ErrUnreachable) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want %q", name, err, tc.want)
		}
	}
	p := oidctest.New(t)
	p.Set(func(b *oidctest.Behaviour) { b.Status = 503 })
	c := oidc.NewClient(p.Login(t, public), time.Now)
	if _, err := c.LoginURL(ctx, "s", "n", "v"); !errors.Is(err, oidc.ErrUnreachable) {
		t.Fatalf("down: %v", err)
	}
	p.Set(func(b *oidctest.Behaviour) { b.Status = 0 })
	c.ForgetFailure()
	if _, err := c.LoginURL(ctx, "s", "n", "v"); err != nil {
		t.Fatalf("back: %v", err)
	}
}

func TestLogoutURL(t *testing.T) {
	p := oidctest.New(t)
	u, err := url.Parse(oidc.NewClient(p.Login(t, public), time.Now).LogoutURL(ctx, public+"/auth/logged-out"))
	if err != nil || !strings.HasPrefix(u.String(), p.URL+"/logout?") || u.Query().Get("client_id") != "saravus" ||
		u.Query().Get("post_logout_redirect_uri") != public+"/auth/logged-out" {
		t.Fatalf("%v, %v", u, err)
	}
	p.Set(func(b *oidctest.Behaviour) { b.NoEndSession = true })
	if u := oidc.NewClient(p.Login(t, public), time.Now).LogoutURL(ctx, public); u != "" {
		t.Fatalf("without the endpoint: %q", u)
	}
}

func TestAClientSecretIsSentAsTheProviderTakesIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("s3cret+&\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		methods []string
		basic   bool
	}{"unsaid": {nil, true}, "basic": {[]string{"client_secret_post", "client_secret_basic"}, true}, "post": {[]string{"client_secret_post"}, false}} {
		p := oidctest.New(t)
		var header string
		p.Set(func(b *oidctest.Behaviour) {
			b.Header = func(h http.Header) { header = h.Get("Authorization") }
			b.Discovery = func(d map[string]any) {
				if tc.methods != nil {
					d["token_endpoint_auth_methods_supported"] = tc.methods
				}
			}
		})
		l := p.Login(t, public)
		l.AssertionFile, l.ClientSecretFile = "", path
		_, _ = oidc.NewClient(l, time.Now).Redeem(ctx, "c", "v", "n")
		f := p.Asked()
		if tc.basic {
			r := http.Request{Header: http.Header{"Authorization": {header}}}
			if id, secret, _ := r.BasicAuth(); id != "saravus" || secret != url.QueryEscape("s3cret+&") || f.Has("client_secret") {
				t.Errorf("%s: header %q, form %v", name, header, f)
			}
		} else if header != "" || f.Get("client_id") != "saravus" || f.Get("client_secret") != "s3cret+&" {
			t.Errorf("%s: header %q, form %v", name, header, f)
		}
		if f.Has("client_assertion") {
			t.Errorf("%s: an assertion is sent beside the secret", name)
		}
	}
}

// The form is the one Keycloak was recorded answering; a refusal names
// the status and the error, never the provider's description.
func TestAnExchangeNamesTheAudienceThroughItsScope(t *testing.T) {
	p := oidctest.New(t)
	c := oidc.NewClient(p.Login(t, public), time.Now)
	in, err := c.Redeem(ctx, code(t, c, "n", "v"), "v", "n")
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Exchange(ctx, in.Access, "metrics", "metrics")
	if err != nil || !strings.HasPrefix(got.Access, "secret-exchanged-metrics-") || got.Lifetime != 5*time.Minute || got.Refresh != "" || got.Person != nil {
		t.Fatalf("%+v, %v", got, err)
	}
	asked := p.Asked()
	for k, want := range map[string]string{
		"grant_type": "urn:ietf:params:oauth:grant-type:token-exchange", "subject_token": in.Access,
		"subject_token_type": "urn:ietf:params:oauth:token-type:access_token", "audience": "metrics", "scope": "metrics",
		"client_id": "saravus", "client_assertion": oidctest.Credential,
	} {
		if asked.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, asked.Get(k), want)
		}
	}
	for _, tc := range []struct{ audience, scope, want string }{
		{"reports", "reports", `the provider refused with 400 "invalid_scope"`},
		{"reports", "", `the provider refused with 400 "invalid_request"`},
		{"metrics", "", `the provider refused with 400 "invalid_request"`},
	} {
		if _, err := c.Exchange(ctx, in.Access, tc.audience, tc.scope); !errors.Is(err, oidc.ErrRefused) || err.Error() != tc.want {
			t.Errorf("%s through %q: %v, want %q", tc.audience, tc.scope, err, tc.want)
		}
	}
	p.Set(func(b *oidctest.Behaviour) { b.Ended = true })
	if _, err := c.Exchange(ctx, in.Access, "metrics", "metrics"); !errors.Is(err, oidc.ErrRefused) {
		t.Errorf("after a logout there: %v", err)
	}
	p.Set(func(b *oidctest.Behaviour) { b.Ended, b.Status = false, http.StatusServiceUnavailable })
	if _, err := c.Exchange(ctx, in.Access, "metrics", "metrics"); !errors.Is(err, oidc.ErrUnreachable) {
		t.Errorf("with the provider down: %v", err)
	}
}
