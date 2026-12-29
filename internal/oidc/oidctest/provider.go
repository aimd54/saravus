// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package oidctest runs an identity provider in process for tests. Its
// answers are Keycloak's recorded ones (internal/fixtures/identity), with
// tokens signed here. Whoever reaches its login page is logged in at once
// as alice, as a browser with a session there is.
package oidctest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/fixtures/identity"
)

// Credential is the assertion the provider accepts from the client.
const Credential = "the-clients-assertion"

// Behaviour is what a test changes about the provider.
type Behaviour struct {
	// Status, when set, is what every request is answered with.
	Status int
	// Ended makes every refresh and every exchange refused, as after a
	// logout there.
	Ended bool
	// NoRefreshToken and NoIDToken leave those out: the first of every
	// answer, the second of a refresh's.
	NoRefreshToken, NoIDToken bool
	// NoEndSession leaves the logout endpoint out of discovery.
	NoEndSession bool
	// Groups are alice's.
	Groups []string
	// Claims changes an ID token's claims before it is signed.
	Claims func(map[string]any)
	// Sign signs an ID token in place of the provider's key.
	Sign func(claims map[string]any) string
	// Discovery changes the discovery document.
	Discovery func(map[string]any)
	// Header, when set, is given each token request's header.
	Header func(http.Header)
	// Wait, when set, is called before a refresh is answered.
	Wait func()
	// WaitExchange, when set, is called before an exchange is answered.
	WaitExchange func()
}

// Provider is an identity provider for tests.
type Provider struct {
	URL string
	// Now is the provider's clock.
	Now func() time.Time

	key *rsa.PrivateKey

	mu        sync.Mutex
	b         Behaviour
	codes     map[string]url.Values // by code: the login it answers
	refresh   string                // the one refresh token accepted
	n         int
	issued    []string
	refreshes int
	form      url.Values
	accesses  []string // every access token given out
	exchanges int
}

// New starts a provider, stopped when the test ends.
func New(t *testing.T) *Provider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &Provider{Now: time.Now, key: key, codes: map[string]url.Values{}, b: Behaviour{Groups: []string{"/team-sales"}}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "key", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("GET /auth", p.auth)
	mux.HandleFunc("POST /token", p.token)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s := p.behaviour().Status; s != 0 {
			http.Error(w, "down", s)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	p.URL = srv.URL
	return p
}

// Login is the configuration of a client of p, at publicURL.
func (p *Provider) Login(t *testing.T, publicURL string) config.Login {
	t.Helper()
	path := filepath.Join(t.TempDir(), "assertion")
	if err := os.WriteFile(path, []byte(Credential+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return config.Login{Issuer: p.URL, ClientID: "saravus", PublicURL: publicURL, AssertionFile: path,
		Scopes: []string{"openid"}, GroupsClaim: "groups", Admins: []string{"/platform-admins"}, MaxAge: 12 * time.Hour}
}

// Set changes how the provider behaves from now on.
func (p *Provider) Set(change func(*Behaviour)) { p.mu.Lock(); change(&p.b); p.mu.Unlock() }

func (p *Provider) behaviour() Behaviour { p.mu.Lock(); defer p.mu.Unlock(); return p.b }

// Refreshes counts the refreshes asked for.
func (p *Provider) Refreshes() int { p.mu.Lock(); defer p.mu.Unlock(); return p.refreshes }

// Issued lists every token and code given out.
func (p *Provider) Issued() []string { p.mu.Lock(); defer p.mu.Unlock(); return slices.Clone(p.issued) }

// Asked is the last form posted to the token endpoint.
func (p *Provider) Asked() url.Values { p.mu.Lock(); defer p.mu.Unlock(); return p.form }

// Exchanges counts the exchanges asked for.
func (p *Provider) Exchanges() int { p.mu.Lock(); defer p.mu.Unlock(); return p.exchanges }

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	b := p.behaviour()
	d := map[string]any{"issuer": p.URL, "authorization_endpoint": p.URL + "/auth", "token_endpoint": p.URL + "/token",
		"jwks_uri": p.URL + "/keys", "end_session_endpoint": p.URL + "/logout"}
	if b.NoEndSession {
		delete(d, "end_session_endpoint")
	}
	if b.Discovery != nil {
		b.Discovery(d)
	}
	answer(w, http.StatusOK, d)
}

func (p *Provider) auth(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != "saravus" || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" {
		http.Error(w, "not a login", http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	code := p.next("code")
	p.codes[code] = q
	p.mu.Unlock()
	http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"code": {code}, "state": {q.Get("state")}, "iss": {p.URL}}.Encode(), http.StatusFound) //nolint:gosec // G710: a test's provider sends the browser back where it asks
}

// next makes up a secret and remembers it; p.mu is held.
func (p *Provider) next(kind string) string {
	p.n++
	s := "secret-" + kind + "-" + strconv.Itoa(p.n) + "-" + rand.Text()
	p.issued = append(p.issued, s)
	return s
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	p.mu.Lock()
	p.form = r.PostForm
	b := p.b
	p.mu.Unlock()
	if b.Header != nil {
		b.Header(r.Header)
	}
	f := r.PostForm
	if f.Get("client_assertion") != Credential {
		refuse(w, "no-assertion")
		return
	}
	switch f.Get("grant_type") {
	case "authorization_code":
		p.mu.Lock()
		login, ok := p.codes[f.Get("code")]
		delete(p.codes, f.Get("code"))
		p.mu.Unlock()
		sum := sha256.Sum256([]byte(f.Get("code_verifier")))
		if !ok || login.Get("redirect_uri") != f.Get("redirect_uri") ||
			login.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(sum[:]) {
			refuse(w, "refresh-after-logout")
			return
		}
		p.grant(w, "login", b, login.Get("nonce"))
	case "refresh_token":
		p.mu.Lock()
		p.refreshes++
		known := p.refresh != "" && f.Get("refresh_token") == p.refresh
		p.mu.Unlock()
		if b.Wait != nil {
			b.Wait()
		}
		if !known || b.Ended {
			refuse(w, "refresh-after-logout")
			return
		}
		p.grant(w, "refresh", b, "")
	case "urn:ietf:params:oauth:grant-type:token-exchange":
		p.mu.Lock()
		p.exchanges++
		known := slices.Contains(p.accesses, f.Get("subject_token"))
		p.mu.Unlock()
		if b.WaitExchange != nil {
			b.WaitExchange()
		}
		audience, scopes := f.Get("audience"), strings.Fields(f.Get("scope"))
		if audience == "" && len(scopes) == 1 {
			audience = scopes[0]
		}
		switch {
		case !known || b.Ended || f.Get("subject_token_type") != "urn:ietf:params:oauth:token-type:access_token":
			refuse(w, "exchange-after-logout")
		case audience == "reports" && slices.Contains(scopes, "reports"):
			refuse(w, "audience-and-scope-not-allowed")
		case audience == "reports":
			refuse(w, "audience-not-allowed")
		case audience != "metrics" && audience != "catalog":
			refuse(w, "audience-unknown")
		case !slices.Contains(scopes, audience):
			refuse(w, "audience-without-scope")
		default:
			p.exchanged(w, audience)
		}
	default:
		refuse(w, "exchange-after-logout")
	}
}

// grant answers as Keycloak did when recorded as name, with the times,
// issuer, nonce and groups of now.
func (p *Provider) grant(w http.ResponseWriter, name string, b Behaviour, nonce string) {
	a, err := identity.Read(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusTeapot)
		return
	}
	now := p.Now()
	c := maps.Clone(a.IDClaims)
	c["iss"], c["iat"], c["exp"], c["groups"] = p.URL, now.Unix(), now.Add(time.Duration(a.ExpiresIn)*time.Second).Unix(), b.Groups
	if nonce != "" {
		c["nonce"] = nonce
	}
	if b.Claims != nil {
		b.Claims(c)
	}
	sign := b.Sign
	if sign == nil {
		sign = p.Sign
	}
	p.mu.Lock()
	access := p.next("access")
	p.accesses = append(p.accesses, access)
	out := map[string]any{"access_token": access, "expires_in": a.ExpiresIn, "token_type": "Bearer"}
	if !b.NoRefreshToken {
		p.refresh = p.next("refresh")
		out["refresh_token"] = p.refresh
	}
	if name != "refresh" || !b.NoIDToken {
		id := sign(c)
		p.issued = append(p.issued, id)
		out["id_token"] = id
	}
	p.mu.Unlock()
	answer(w, http.StatusOK, out)
}

// exchanged answers as Keycloak did when recorded exchanging for
// audience: an access token and its lifetime, nothing else.
func (p *Provider) exchanged(w http.ResponseWriter, audience string) {
	a, err := identity.Read(audience)
	if err != nil {
		http.Error(w, err.Error(), http.StatusTeapot)
		return
	}
	p.mu.Lock()
	tok := p.next("exchanged-" + audience)
	p.mu.Unlock()
	answer(w, http.StatusOK, map[string]any{"access_token": tok, "expires_in": a.ExpiresIn, "token_type": "Bearer"})
}

// Sign signs claims with the provider's key.
func (p *Provider) Sign(claims map[string]any) string { return SignWith(p.key, claims) }

// SignWith signs claims with key, under the provider's key ID.
func SignWith(key *rsa.PrivateKey, claims map[string]any) string {
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "key"))
	if err != nil {
		panic(err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		panic(err)
	}
	obj, err := s.Sign(payload)
	if err != nil {
		panic(err)
	}
	out, err := obj.CompactSerialize()
	if err != nil {
		panic(err)
	}
	return out
}

// Unsigned is a token with "alg": "none".
func Unsigned(claims map[string]any) string {
	payload, err := json.Marshal(claims)
	if err != nil {
		panic(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	return strings.Join([]string{b64([]byte(`{"alg":"none","typ":"JWT"}`)), b64(payload), ""}, ".")
}

func refuse(w http.ResponseWriter, recorded string) {
	a, err := identity.Read(recorded)
	if err != nil {
		http.Error(w, err.Error(), http.StatusTeapot)
		return
	}
	answer(w, a.Status, map[string]string{"error": a.Error, "error_description": a.Description})
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
