// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Command identity logs a person in to Keycloak as a client that
// authenticates with a Kubernetes ServiceAccount token, puts each token
// exchange once, then refreshes the session as the person changes group
// and is logged out, and records the answers. It writes one file per
// case: what was asked, the status, and either the error or the claims of
// the tokens granted. No token is written. run.sh calls it.
package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	redirect      = "http://127.0.0.1/callback"
	accessToken   = "urn:ietf:params:oauth:token-type:access_token" //nolint:gosec // G101: the name of a token type
	exchangeGrant = "urn:ietf:params:oauth:grant-type:token-exchange"
	assertionType = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"
)

// record is one case's file.
type record struct {
	Asked  map[string]string `json:"asked"`
	Status int               `json:"status"`
	Error  string            `json:"error,omitempty"`
	Detail string            `json:"errorDescription,omitempty"`
	// Returned names the answer's fields; a token's value is never kept.
	Returned  []string       `json:"returned,omitempty"`
	ExpiresIn int            `json:"expiresIn,omitempty"`
	Claims    map[string]any `json:"claims,omitempty"`
	IDClaims  map[string]any `json:"idClaims,omitempty"`
}

// tokens is what the token endpoint granted.
type tokens struct {
	access, refresh string
}

type driver struct {
	issuer, node, out string
}

func main() {
	var d driver
	flag.StringVar(&d.issuer, "issuer", "", "the realm's issuer")
	flag.StringVar(&d.node, "node", "", "the kind node's container, whose kubectl issues ServiceAccount tokens")
	flag.StringVar(&d.out, "out", "", "the directory to write the answers to")
	flag.Parse()
	if err := d.run(); err != nil {
		log.Fatalf("identity: %v", err)
	}
}

func (d driver) run() error {
	saravus, err := d.serviceAccountToken("saravus", d.issuer)
	if err != nil {
		return err
	}
	other, err := d.serviceAccountToken("other", d.issuer)
	if err != nil {
		return err
	}
	elsewhere, err := d.serviceAccountToken("saravus", "https://elsewhere.example")
	if err != nil {
		return err
	}

	browser, err := newBrowser()
	if err != nil {
		return err
	}
	session, err := d.login("login", browser, "saravus", saravus)
	if err != nil {
		return err
	}
	otherBrowser, err := newBrowser()
	if err != nil {
		return err
	}
	otherSession, err := d.login("login-other-client", otherBrowser, "other", other)
	if err != nil {
		return err
	}
	person, personOfOther := session.access, otherSession.access

	type exchange struct {
		name, client, assertion, presents, subject, of, audience, scope string
	}
	own, others := "saravus's, for the realm", "other's, for the realm"
	cases := []exchange{
		{"metrics", "saravus", saravus, own, person, "saravus", "metrics", "metrics"},
		{"catalog", "saravus", saravus, own, person, "saravus", "catalog", "catalog"},
		{"both-scopes-one-audience", "saravus", saravus, own, person, "saravus", "metrics", "metrics catalog"},
		{"audience-without-scope", "saravus", saravus, own, person, "saravus", "metrics", ""},
		{"scope-without-audience", "saravus", saravus, own, person, "saravus", "", "metrics"},
		{"audience-not-allowed", "saravus", saravus, own, person, "saravus", "reports", ""},
		{"audience-and-scope-not-allowed", "saravus", saravus, own, person, "saravus", "reports", "reports"},
		{"audience-unknown", "saravus", saravus, own, person, "saravus", "nowhere", ""},
		{"assertion-for-another-audience", "saravus", elsewhere, "saravus's, for https://elsewhere.example", person, "saravus", "metrics", "metrics"},
		{"assertion-of-another-account", "saravus", other, others, person, "saravus", "metrics", "metrics"},
		{"no-assertion", "saravus", "", "nothing", person, "saravus", "metrics", "metrics"},
		{"client-without-exchange", "other", other, others, personOfOther, "other", "metrics", "metrics"},
		{"subject-of-another-client", "saravus", saravus, own, personOfOther, "other", "metrics", "metrics"},
	}
	for _, c := range cases {
		form := url.Values{
			"grant_type":         {exchangeGrant},
			"subject_token":      {c.subject},
			"subject_token_type": {accessToken},
		}
		asked := map[string]string{
			"client": c.client, "assertion": c.presents, "subjectToken": "alice's, issued to " + c.of,
		}
		if c.audience != "" {
			form.Set("audience", c.audience)
			asked["audience"] = c.audience
		}
		if c.scope != "" {
			form.Set("scope", c.scope)
			asked["scope"] = c.scope
		}
		if _, err := d.token(c.name, asked, c.client, c.assertion, form); err != nil {
			return err
		}
	}
	return d.sessions(browser, session, saravus)
}

// sessions records what becomes of alice's session: the same browser
// logging in again, a refresh before and after they change group, and a
// refresh and an exchange once an administrator has logged them out.
func (d driver) sessions(browser *http.Client, s tokens, assertion string) error {
	if _, err := d.login("login-again", browser, "saravus", assertion); err != nil {
		return err
	}
	refresh := func(name, after string) error {
		asked := map[string]string{"client": "saravus", "assertion": "saravus's, for the realm", "after": after}
		got, err := d.token(name, asked, "saravus", assertion, url.Values{
			"grant_type": {"refresh_token"}, "refresh_token": {s.refresh},
		})
		if got.refresh != "" {
			s = got
		}
		return err
	}
	if err := refresh("refresh", "the login"); err != nil {
		return err
	}
	a, err := d.admin()
	if err != nil {
		return err
	}
	if err := a.move("alice", "team-sales", "team-ops"); err != nil {
		return err
	}
	if err := refresh("refresh-after-group-change", "alice moved from team-sales to team-ops"); err != nil {
		return err
	}
	if err := a.logout("alice"); err != nil {
		return err
	}
	if err := refresh("refresh-after-logout", "an administrator logged alice out"); err != nil {
		return err
	}
	_, err = d.token("exchange-after-logout", map[string]string{
		"client": "saravus", "assertion": "saravus's, for the realm", "subjectToken": "alice's, issued to saravus",
		"audience": "metrics", "scope": "metrics", "after": "an administrator logged alice out",
	}, "saravus", assertion, url.Values{
		"grant_type": {exchangeGrant}, "subject_token": {s.access}, "subject_token_type": {accessToken},
		"audience": {"metrics"}, "scope": {"metrics"},
	})
	return err
}

// serviceAccountToken asks the API server for a token of account, valid
// for an hour, as a projected volume holds.
func (d driver) serviceAccountToken(account, audience string) (string, error) {
	// #nosec G204 -- the arguments come from this harness.
	out, err := exec.Command("docker", "exec", d.node, "kubectl", "--kubeconfig=/etc/kubernetes/admin.conf",
		"create", "token", account, "--audience="+audience, "--duration=1h").Output()
	if err != nil {
		return "", fmt.Errorf("a token of %s: %w", account, err)
	}
	return strings.TrimSpace(string(out)), nil
}

var formAction = regexp.MustCompile(`<form[^>]*id="kc-form-login"[^>]*action="([^"]+)"`)

func newBrowser() (*http.Client, error) {
	jar, err := cookiejar.New(nil)
	return &http.Client{
		Jar: jar, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, err
}

// login takes alice through the authorization code flow in browser and
// returns their tokens. The record says whether a login page was shown.
func (d driver) login(name string, browser *http.Client, client, assertion string) (tokens, error) {
	res, err := browser.Get(d.issuer + "/protocol/openid-connect/auth?" + url.Values{
		"client_id": {client}, "redirect_uri": {redirect}, "response_type": {"code"}, "scope": {"openid"}, "state": {"s"}, "nonce": {"n-" + name},
	}.Encode())
	if err != nil {
		return tokens{}, err
	}
	page, err := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if err != nil {
		return tokens{}, err
	}
	shown := "none"
	if res.StatusCode == http.StatusOK {
		shown = "login form"
		action := formAction.FindSubmatch(page)
		if action == nil {
			return tokens{}, fmt.Errorf("%s: no login form", name)
		}
		res, err = browser.PostForm(html.UnescapeString(string(action[1])), url.Values{"username": {"alice"}, "password": {"s3cr3t"}})
		if err != nil {
			return tokens{}, err
		}
		_ = res.Body.Close()
	}
	back, err := res.Location()
	if err != nil {
		return tokens{}, fmt.Errorf("%s: no redirect to the client, status %d", name, res.StatusCode)
	}
	code := back.Query().Get("code")
	if code == "" {
		return tokens{}, fmt.Errorf("%s: no code in the redirect", name)
	}
	asked := map[string]string{"client": client, "assertion": client + "'s, for the realm", "scope": "openid", "page": shown}
	got, err := d.token(name, asked, client, assertion, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect},
	})
	if err == nil && got.access == "" {
		err = fmt.Errorf("%s: no token for the code", name)
	}
	return got, err
}

// token posts form to the token endpoint, records the answer as name and
// returns the tokens granted, empty when refused.
func (d driver) token(name string, asked map[string]string, client, assertion string, form url.Values) (tokens, error) {
	asked["grant"] = form.Get("grant_type")
	form.Set("client_id", client)
	if assertion != "" {
		form.Set("client_assertion_type", assertionType)
		form.Set("client_assertion", assertion)
	}
	res, err := (&http.Client{Timeout: 30 * time.Second}).PostForm(d.issuer+"/protocol/openid-connect/token", form)
	if err != nil {
		return tokens{}, err
	}
	defer func() { _ = res.Body.Close() }()
	var answer map[string]any
	if err := json.NewDecoder(res.Body).Decode(&answer); err != nil {
		return tokens{}, fmt.Errorf("%s: status %d: %w", name, res.StatusCode, err)
	}
	r := record{Asked: asked, Status: res.StatusCode}
	r.Error, _ = answer["error"].(string)
	r.Detail, _ = answer["error_description"].(string)
	token, _ := answer["access_token"].(string)
	if token != "" {
		if r.Claims, err = claims(token); err != nil {
			return tokens{}, fmt.Errorf("%s: %w", name, err)
		}
		if id, _ := answer["id_token"].(string); id != "" {
			if r.IDClaims, err = claims(id); err != nil {
				return tokens{}, fmt.Errorf("%s: the ID token: %w", name, err)
			}
		}
		if seconds, ok := answer["expires_in"].(float64); ok {
			r.ExpiresIn = int(seconds)
		}
		for _, field := range []string{"access_token", "id_token", "refresh_token"} {
			if _, ok := answer[field]; ok {
				r.Returned = append(r.Returned, field)
			}
		}
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return tokens{}, err
	}
	log.Printf("%-32s %d %s %s", name, r.Status, r.Error, r.Detail)
	refresh, _ := answer["refresh_token"].(string)
	return tokens{token, refresh}, os.WriteFile(filepath.Join(d.out, name+".json"), append(b, '\n'), 0o600)
}

// claims decodes a token's payload without checking its signature.
func claims(token string) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("not a JWT")
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var c map[string]any
	return c, json.Unmarshal(b, &c)
}
