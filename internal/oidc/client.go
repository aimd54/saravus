// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package oidc

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/token"
)

var (
	// ErrRefused reports a provider that answered and said no.
	ErrRefused = errors.New("the provider refused")
	// ErrUnreachable reports a provider that gave no usable answer.
	ErrUnreachable = errors.New("the provider cannot be reached")
)

// Person is who an ID token names.
type Person struct {
	Issuer, Subject string
	// Name is what to call them.
	Name   string
	Groups []string
	Nonce  string
}

// Tokens is what a login or a refresh gave.
type Tokens struct {
	Access string
	// Refresh is empty when the provider issued none.
	Refresh string
	// Lifetime is how long the access token lasts.
	Lifetime time.Duration
	// Person is nil when a refresh gave no ID token.
	Person *Person
}

// Client logs people in at one provider.
type Client struct {
	cfg        config.Login
	http       *http.Client
	issuer     *Issuer
	credential token.Source

	mu    sync.Mutex
	found *discovery
	tried time.Time
	err   error // the last discovery's
}

type discovery struct {
	Issuer        string   `json:"issuer"`
	Authorization string   `json:"authorization_endpoint"`
	Token         string   `json:"token_endpoint"`
	JWKS          string   `json:"jwks_uri"`
	EndSession    string   `json:"end_session_endpoint"`
	AuthMethods   []string `json:"token_endpoint_auth_methods_supported"`
}

const (
	assertionType   = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"
	exchangeGrant   = "urn:ietf:params:oauth:grant-type:token-exchange"
	accessTokenType = "urn:ietf:params:oauth:token-type:access_token" //nolint:gosec // G101: the name of a token type
	// rediscover is how soon a failed discovery is tried again.
	rediscover = 5 * time.Second
	// defaultLifetime is an access token's when the provider gives none.
	defaultLifetime = 5 * time.Minute
)

// NewClient prepares a client and asks the provider nothing, so web starts
// while the provider is down. Tokens are checked against now.
func NewClient(l config.Login, now func() time.Time) *Client {
	c := &Client{cfg: l, http: &http.Client{Timeout: timeout, CheckRedirect: secureRedirects}}
	c.credential = token.File(cmp.Or(l.AssertionFile, l.ClientSecretFile))
	c.issuer = newIssuer(l.Issuer, l.ClientID, &keySet{client: c.http, token: token.None, refetch: refetch, retry: retry, jwksURL: func(ctx context.Context) (string, error) {
		d, err := c.discover(ctx)
		if err != nil {
			return "", err
		}
		return d.JWKS, nil
	}}, now)
	return c
}

// discover reads the provider's endpoints once, and again after a failure.
func (c *Client) discover(ctx context.Context) (*discovery, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.found != nil {
		return c.found, nil
	}
	if !c.tried.IsZero() && time.Since(c.tried) < rediscover {
		return nil, c.err
	}
	var d discovery
	err := get(context.WithoutCancel(ctx), c.http, discoveryURL(c.cfg.Issuer), "", &d)
	if err == nil {
		err = d.check(c.cfg.Issuer)
	}
	c.tried = time.Now()
	if err != nil {
		c.err = fmt.Errorf("%w: discovery: %w", ErrUnreachable, err)
		return nil, c.err
	}
	c.found = &d
	return c.found, nil
}

func (d discovery) check(issuer string) error {
	if d.Issuer != issuer {
		return fmt.Errorf("it names the issuer %q, not %q", d.Issuer, issuer)
	}
	for name, v := range map[string]string{"authorization_endpoint": d.Authorization, "token_endpoint": d.Token, "jwks_uri": d.JWKS, "end_session_endpoint": d.EndSession} {
		if v == "" && name == "end_session_endpoint" {
			continue
		}
		u, err := url.Parse(v)
		if err != nil || u.Host == "" {
			return fmt.Errorf("%s %q is not a URL", name, v)
		}
		if !config.Secure(u) {
			return fmt.Errorf("%s %q must use https", name, v)
		}
	}
	return nil
}

func (c *Client) redirectURL() string { return c.cfg.PublicURL + "/auth/callback" }

// with adds query parameters to an endpoint, which may have its own.
func with(endpoint string, q url.Values) string {
	sep := "?"
	if strings.Contains(endpoint, "?") {
		sep = "&"
	}
	return endpoint + sep + q.Encode()
}

// LoginURL is where a browser goes to log in. verifier is the PKCE secret
// Redeem presents.
func (c *Client) LoginURL(ctx context.Context, state, nonce, verifier string) (string, error) {
	d, err := c.discover(ctx)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	return with(d.Authorization, url.Values{
		"response_type": {"code"}, "client_id": {c.cfg.ClientID}, "redirect_uri": {c.redirectURL()},
		"scope": {strings.Join(c.cfg.Scopes, " ")}, "state": {state}, "nonce": {nonce},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
	}), nil
}

// LogoutURL is where a browser goes to end the provider's session, then
// back to back; empty when the provider offers none.
func (c *Client) LogoutURL(ctx context.Context, back string) string {
	d, err := c.discover(ctx)
	if err != nil || d.EndSession == "" {
		return ""
	}
	return with(d.EndSession, url.Values{"client_id": {c.cfg.ClientID}, "post_logout_redirect_uri": {back}})
}

// Redeem trades a login's code for tokens. The ID token must carry nonce.
func (c *Client) Redeem(ctx context.Context, code, verifier, nonce string) (Tokens, error) {
	t, err := c.grant(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {c.redirectURL()}, "code_verifier": {verifier}})
	if err != nil {
		return Tokens{}, err
	}
	switch {
	case t.Person == nil:
		return Tokens{}, fmt.Errorf("%w: the provider gave no ID token", ErrToken)
	case t.Person.Nonce != nonce:
		return Tokens{}, fmt.Errorf("%w: the nonce is not this login's", ErrToken)
	}
	return t, nil
}

// Refresh trades a refresh token for new tokens. The new ID token must name
// was. When only its keys cannot be fetched, the tokens come back beside
// the error, since the provider may accept the old refresh token no more.
func (c *Client) Refresh(ctx context.Context, refresh string, was Person) (Tokens, error) {
	t, err := c.grant(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}})
	if err != nil {
		return t, err
	}
	if p := t.Person; p != nil && (p.Issuer != was.Issuer || p.Subject != was.Subject || (p.Nonce != "" && p.Nonce != was.Nonce)) {
		return Tokens{}, fmt.Errorf("%w: a refresh named another person or login", ErrToken)
	}
	return t, nil
}

// Exchange trades a person's access token for one naming audience, which
// the provider grants through scope. Only the access token and its
// lifetime are kept from the answer.
func (c *Client) Exchange(ctx context.Context, access, audience, scope string) (Tokens, error) {
	t, err := c.grant(ctx, url.Values{"grant_type": {exchangeGrant}, "subject_token": {access},
		"subject_token_type": {accessTokenType}, "audience": {audience}, "scope": {scope}})
	if err != nil {
		return Tokens{}, err
	}
	return Tokens{Access: t.Access, Lifetime: t.Lifetime}, nil
}

// grant asks the token endpoint and checks the ID token it gives.
func (c *Client) grant(ctx context.Context, form url.Values) (Tokens, error) {
	d, err := c.discover(ctx)
	if err != nil {
		return Tokens{}, err
	}
	var a struct {
		Access  string  `json:"access_token"`
		Refresh string  `json:"refresh_token"`
		ID      string  `json:"id_token"`
		Expires float64 `json:"expires_in"`
	}
	if err := c.post(ctx, d, form, &a); err != nil {
		return Tokens{}, err
	}
	if a.Access == "" {
		return Tokens{}, fmt.Errorf("%w: its answer holds no access token", ErrUnreachable)
	}
	t := Tokens{Access: a.Access, Refresh: a.Refresh, Lifetime: time.Duration(a.Expires * float64(time.Second))}
	if t.Lifetime <= 0 {
		t.Lifetime = defaultLifetime
	}
	if a.ID == "" {
		return t, nil
	}
	if t.Person, err = c.person(ctx, a.ID); errors.Is(err, ErrKeys) {
		return t, fmt.Errorf("%w: %w", ErrUnreachable, err)
	} else if err != nil {
		return Tokens{}, err
	}
	return t, nil
}

// post sends form with the client's credential. No redirect is followed:
// it would carry the credential elsewhere.
func (c *Client) post(ctx context.Context, d *discovery, form url.Values, v any) error {
	credential, err := c.credential(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	basic := c.cfg.AssertionFile == "" && (len(d.AuthMethods) == 0 || slices.Contains(d.AuthMethods, "client_secret_basic"))
	if !basic {
		form.Set("client_id", c.cfg.ClientID)
		if c.cfg.AssertionFile != "" {
			form.Set("client_assertion_type", assertionType)
			form.Set("client_assertion", credential)
		} else {
			form.Set("client_secret", credential)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if basic {
		req.SetBasicAuth(url.QueryEscape(c.cfg.ClientID), url.QueryEscape(credential))
	}
	still := *c.http
	still.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := still.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	switch s := res.StatusCode; {
	case s == http.StatusOK:
		// The error would quote the answer, which holds tokens.
		if json.Unmarshal(body, v) != nil {
			return fmt.Errorf("%w: its answer is not a JSON document", ErrUnreachable)
		}
		return nil
	case s >= 400 && s < 500 && s != http.StatusRequestTimeout && s != http.StatusTooManyRequests:
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &e)
		return fmt.Errorf("%w with %d %.64q", ErrRefused, s, e.Error)
	default:
		return fmt.Errorf("%w: it answered %d", ErrUnreachable, s)
	}
}

// person checks an ID token and reads who it names.
func (c *Client) person(ctx context.Context, raw string) (*Person, error) {
	tok, err := c.issuer.Verify(ctx, raw)
	if err != nil {
		return nil, err
	}
	var claims struct {
		Azp      string `json:"azp"`
		Username string `json:"preferred_username"`
		Name     string `json:"name"`
		Email    string `json:"email"`
	}
	if err := tok.Claims(&claims); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrToken, err)
	}
	if tok.Subject == "" {
		return nil, fmt.Errorf("%w: no subject", ErrToken)
	}
	if (claims.Azp != "" || len(tok.Audience) > 1) && claims.Azp != c.cfg.ClientID {
		return nil, fmt.Errorf("%w: issued to %q", ErrToken, claims.Azp)
	}
	groups, err := Groups(tok, c.cfg.GroupsClaim)
	if err != nil {
		return nil, err
	}
	return &Person{Issuer: tok.Issuer, Subject: tok.Subject, Groups: groups, Nonce: tok.Nonce,
		Name: cmp.Or(claims.Username, claims.Name, claims.Email, tok.Subject)}, nil
}
