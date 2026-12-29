// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package session

import (
	"cmp"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aimd54/saravus/internal/oidc"
)

const (
	// pending is how long a person has to log in at the provider.
	pending = 10 * time.Minute
	// longest is the longest path a login returns to, so that the cookie
	// holding it fits.
	longest = 2048
	// room is how many bytes of login cookies a browser may hold. Proxies
	// commonly refuse a header line over 8 KiB.
	room = 6 << 10
)

// Register adds the routes under /auth/ to mux.
func (m *Manager) Register(mux *http.ServeMux) {
	for pattern, h := range map[string]http.HandlerFunc{
		"GET /auth/login": m.begin, "GET /auth/callback": m.callback, "POST /auth/logout": m.logout,
		"GET " + loggedOut: func(w http.ResponseWriter, _ *http.Request) {
			page(w, http.StatusOK, "You are logged out", "Your session here has ended.", "Log in again", "/")
		},
	} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			h(w, r)
		})
	}
}

const (
	loggedOut = "/auth/logged-out"
	// asked is the parameter of a login the person chose on a page here.
	asked = "asked"
)

// LoginPath is where a browser goes to log in and come back to the page it
// asked for.
func LoginPath(back string) string { return "/auth/login?" + url.Values{"return": {back}}.Encode() }

// cookie names the session's cookie. The __Host- prefix makes browsers
// refuse one set by another host or without Secure.
func (m *Manager) cookie() string {
	if m.secure {
		return "__Host-saravus"
	}
	return "saravus"
}

func (m *Manager) set(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: m.secure, SameSite: http.SameSiteLaxMode}) //nolint:gosec // G124: not Secure only when publicURL is http, on loopback
}

// loginCookie names the cookie of the login under state, so that several
// tabs can log in at once.
func (m *Manager) loginCookie(state string) string {
	return m.cookie() + "-login-" + state[:min(8, len(state))]
}

// outCookie names the cookie a logout leaves. While a browser has it, no
// login starts or ends until the person asks for one: the other pages they
// have open would otherwise log them in again at once.
func (m *Manager) outCookie() string { return m.cookie() + "-out" }

// LoggedOut reports whether r's browser logged out and has not asked to log
// in since.
func (m *Manager) LoggedOut(r *http.Request) bool {
	_, err := r.Cookie(m.outCookie())
	return err == nil
}

// trim clears the oldest login cookies r carries until size more bytes fit.
func (m *Manager) trim(w http.ResponseWriter, r *http.Request, size int) {
	length := func(c *http.Cookie) int { return len(c.Name) + len(c.Value) + len("=; ") }
	var held []*http.Cookie
	for _, c := range r.Cookies() {
		if strings.HasPrefix(c.Name, m.loginCookie("")) {
			held = append(held, c)
			size += length(c)
		}
	}
	// Browsers send the oldest first.
	for _, c := range held {
		if size <= room {
			return
		}
		m.set(w, c.Name, "", -1)
		size -= length(c)
	}
}

// begin sends the browser to the provider. What the callback needs travels
// in a sealed cookie; nothing is kept here for someone not logged in.
func (m *Manager) begin(w http.ResponseWriter, r *http.Request) {
	back, out := safeReturn(r.URL.Query().Get("return")), m.LoggedOut(r)
	if out && !r.URL.Query().Has(asked) {
		page(w, http.StatusOK, "You are logged out", "Your session here has ended.", "Log in again", back)
		return
	}
	state, nonce, verifier := secret(), secret(), secret()
	to, err := m.client.LoginURL(r.Context(), state, nonce, verifier)
	if err != nil {
		m.log.Warn("a login could not start", "err", err)
		page(w, http.StatusServiceUnavailable, "You cannot log in now", "The identity provider cannot be reached.", "Try again", back)
		return
	}
	plain := strings.Join([]string{state, nonce, verifier, strconv.FormatInt(m.now().Add(pending).Unix(), 10), back}, "\n")
	sealed := m.seal.Seal(nil, nil, []byte(plain), nil) //nolint:gosec // G407: this AEAD makes its own random nonce
	name, value := m.loginCookie(state), base64.RawURLEncoding.EncodeToString(sealed)
	m.trim(w, r, len(name)+len(value))
	m.set(w, name, value, int(pending.Seconds()))
	if out {
		m.set(w, m.outCookie(), "", -1)
	}
	w.Header().Set("Location", to)
	w.WriteHeader(http.StatusFound)
}

type login struct{ state, nonce, verifier, back string }

func (m *Manager) open(value string) (login, error) {
	sealed, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return login{}, errors.New("the login's cookie cannot be read")
	}
	plain, err := m.seal.Open(nil, nil, sealed, nil)
	if err != nil {
		return login{}, errors.New("the login's cookie was not made by this process")
	}
	f := strings.SplitN(string(plain), "\n", 5)
	if len(f) != 5 {
		return login{}, errors.New("the login's cookie is cut short")
	}
	if until, err := strconv.ParseInt(f[3], 10, 64); err != nil || m.now().Unix() >= until {
		return login{}, errors.New("the login took too long")
	}
	return login{f[0], f[1], f[2], f[4]}, nil
}

// callback ends a login. Any failure shows a page: a redirect could loop,
// as it would for a browser that keeps no cookie.
func (m *Manager) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	fail := func(status int, says string, err error) {
		m.log.Warn("a login failed", "err", err)
		page(w, status, "You are not logged in", says, "Log in again", "/")
	}
	const stale = "This login is no longer valid: it took too long, was used already, or your browser keeps no cookies from this site."
	state := q.Get("state")
	name := m.loginCookie(state)
	c, err := r.Cookie(name)
	if err != nil {
		fail(http.StatusBadRequest, stale, errors.New("the browser sent no cookie for it"))
		return
	}
	m.set(w, name, "", -1)
	if m.LoggedOut(r) {
		page(w, http.StatusOK, "You are logged out", "Your session here has ended.", "Log in again", "/")
		return
	}
	l, err := m.open(c.Value)
	if err == nil && subtle.ConstantTimeCompare([]byte(l.state), []byte(state)) != 1 {
		err = errors.New("the state is another login's")
	}
	if err == nil && q.Has("iss") && q.Get("iss") != m.login.Issuer {
		err = errors.New("another issuer answered")
	}
	if err != nil {
		fail(http.StatusBadRequest, stale, err)
		return
	}
	if q.Get("code") == "" {
		fail(http.StatusForbidden, "The identity provider did not log you in.", fmt.Errorf("the provider answered %.64q", q.Get("error")))
		return
	}
	t, err := m.client.Redeem(r.Context(), q.Get("code"), l.verifier, l.nonce)
	switch {
	case errors.Is(err, oidc.ErrUnreachable):
		fail(http.StatusServiceUnavailable, "The identity provider cannot be reached.", err)
		return
	case err != nil:
		fail(http.StatusForbidden, "The identity provider's answer was refused.", err)
		return
	}
	if old := m.find(r); old != nil {
		m.drop(old, "the same browser logged in again")
	}
	m.set(w, m.cookie(), m.start(t), 0)
	w.Header().Set("Location", l.back)
	w.WriteHeader(http.StatusFound)
}

func (m *Manager) drop(s *session, why string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ended {
		_ = m.end(s, why)
	}
}

// logout drops the person's sessions and says where to go next: to the
// provider, to end its session too, or to a page here. The provider's may
// outlast the one here, so it is ended even when none is found.
func (m *Manager) logout(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != m.login.PublicURL && r.Header.Get("Sec-Fetch-Site") != "same-origin" {
		http.Error(w, "a logout must come from this site", http.StatusForbidden)
		return
	}
	if s := m.find(r); s != nil {
		// Tabs that log in at once can each make a session, and the
		// browser names only the last.
		for _, s := range m.of(s.subject) {
			m.drop(s, "the person logged out")
		}
	}
	next := cmp.Or(m.client.LogoutURL(r.Context(), m.login.PublicURL+loggedOut), loggedOut)
	m.set(w, m.cookie(), "", -1)
	m.set(w, m.outCookie(), "1", 0)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"next": next})
}

// safeReturn is back when it is a path on this site, else /. Browsers drop
// tabs and line breaks from a URL and read \ as /, so either could turn a
// path into another host's address.
func safeReturn(back string) string {
	if len(back) > longest || !strings.HasPrefix(back, "/") || strings.HasPrefix(back, "//") || strings.HasPrefix(back, "/auth/") {
		return "/"
	}
	for _, c := range []byte(back) {
		if c <= ' ' || c >= 0x7f || c == '\\' {
			return "/"
		}
	}
	return back
}

var pageTemplate = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} - saravus</title>
<style>
:root { color-scheme: light dark; }
body { font: 16px/1.5 system-ui, sans-serif; max-width: 32rem; margin: 20vh auto 0; padding: 0 1.5rem; }
h1 { font-size: 1.25rem; }
</style>
</head>
<body>
<main>
<h1>{{.Title}}</h1>
<p>{{.Says}}</p>
<p><a href="{{.Href}}">{{.Link}}</a></p>
</main>
</body>
</html>
`))

// page shows a message and a link that logs in, to come back to back.
func page(w http.ResponseWriter, status int, title, says, link, back string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = pageTemplate.Execute(w, struct{ Title, Says, Link, Href string }{title, says, link, LoginPath(back) + "&" + asked + "=1"})
}
