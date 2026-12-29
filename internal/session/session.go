// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package session keeps who is logged in to web. The browser holds a
// random session ID in a cookie; tokens and groups stay in memory, and a
// session in use renews them at the provider before they expire.
package session

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/oidc"
	"github.com/aimd54/saravus/internal/view"
)

var (
	// ErrNone reports a request without a session, or whose session ended.
	ErrNone = errors.New("log in first")
	// ErrUnconfirmed reports a session whose groups are too old to go by
	// while the provider cannot be reached.
	ErrUnconfirmed = errors.New("the identity provider cannot be reached")
)

const (
	// early is how long before its access token expires a session renews.
	early = 30 * time.Second
	// grace is how long the last known groups hold once it has expired.
	grace = 15 * time.Minute
	// retry is how soon a provider that gave no answer is asked again.
	retry = 10 * time.Second
)

// Person is who a session is for.
type Person struct {
	Name  string   `json:"name"`
	Teams []string `json:"teams"`
	Admin bool     `json:"admin"`
}

type session struct {
	id string
	// serial tells this session from the others where its ID must not go.
	serial uint64
	// born is when the person logged in.
	born time.Time
	// subject is the person's at the provider; it never changes.
	subject string
	// key is the person's issuer and subject; it never changes.
	key string

	// mu is held for a whole refresh, so requests arriving together share
	// one.
	mu      sync.Mutex
	ended   bool
	who     oidc.Person
	person  Person
	refresh string
	access  string
	// exchanged holds a token per audience and scope, for the access token
	// of the moment: every refresh starts it again.
	exchanged map[string]*exchange
	// renew is when to refresh, and expires when the access token does.
	renew, expires time.Time
	tried          time.Time
}

// exchange is a session's token for one audience through one scope. mu is held for a whole
// exchange, so questions arriving together share one.
type exchange struct {
	mu    sync.Mutex
	token string
	// renew is when to exchange again.
	renew time.Time
	// err is the last exchange's failure, given again until retry.
	err   error
	retry time.Time
}

// credential is a session as the services live state comes from see it.
type credential struct {
	m *Manager
	s *session
}

func (c credential) Key() string { return c.s.key }

func (c credential) Token(ctx context.Context, audience, scope string) (string, error) {
	return c.m.token(ctx, c.s, audience, scope)
}

// Manager holds every session of this process.
type Manager struct {
	login  config.Login
	client *oidc.Client
	teams  func(groups []string) []string
	log    *slog.Logger
	now    func() time.Time
	seal   cipher.AEAD
	secure bool // publicURL is https
	serial atomic.Uint64

	mu       sync.Mutex
	sessions map[string]*session
}

// New prepares a manager with no session. teams gives a person's teams from
// their groups.
func New(l config.Login, teams func(groups []string) []string, log *slog.Logger, now func() time.Time) (*Manager, error) {
	key := make([]byte, 32)
	_, _ = rand.Read(key) // never fails
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	seal, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &Manager{login: l, client: oidc.NewClient(l, now), teams: teams, log: log, now: now, seal: seal,
		secure: strings.HasPrefix(l.PublicURL, "https://"), sessions: map[string]*session{}}, nil
}

func secret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails
	return base64.RawURLEncoding.EncodeToString(b)
}

type boundKey struct{}

// Bind puts the session r's cookie names, if any, in its context.
func (m *Manager) Bind(r *http.Request) *http.Request {
	if s := m.find(r); s != nil {
		return r.WithContext(context.WithValue(r.Context(), boundKey{}, s))
	}
	return r
}

func (m *Manager) find(r *http.Request) *session {
	c, err := r.Cookie(m.cookie())
	if err != nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[c.Value]
}

// Viewer is what the session in ctx may see at this moment, and how to
// read live state as its person. It refreshes the session when that is
// due, and fails with ErrNone or ErrUnconfirmed.
func (m *Manager) Viewer(ctx context.Context) (view.Viewer, error) {
	s, p, err := m.confirmed(ctx)
	if err != nil {
		return view.Viewer{}, err
	}
	return view.Viewer{Teams: p.Teams, Admin: p.Admin, As: credential{m, s}}, nil
}

// Person is who the session in ctx is for, under Viewer's conditions.
func (m *Manager) Person(ctx context.Context) (Person, error) {
	_, p, err := m.confirmed(ctx)
	return p, err
}

// Visitor is who made a request. Session tells one login from another and
// is worth nothing to a browser, unlike the session's ID.
type Visitor struct {
	Session       uint64
	Subject, Name string
}

// Visitor is who the session in ctx is for, confirmed or not; false
// without a session.
func (m *Manager) Visitor(ctx context.Context) (Visitor, bool) {
	s, ok := ctx.Value(boundKey{}).(*session)
	if !ok {
		return Visitor{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return Visitor{Session: s.serial, Subject: s.subject, Name: s.person.Name}, true
}

// confirmed is the session in ctx and its person, once confirmed.
func (m *Manager) confirmed(ctx context.Context) (*session, Person, error) {
	s, ok := ctx.Value(boundKey{}).(*session)
	if !ok {
		return nil, Person{}, ErrNone
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := m.confirm(ctx, s); err != nil {
		return nil, Person{}, err
	}
	return s, s.person, nil
}

// token gives s's token for audience through scope: the one kept until
// shortly before it expires, or a new exchange of the person's access
// token. A failure is given again until retry, so the questions of one
// journey do not each wait for the provider.
func (m *Manager) token(ctx context.Context, s *session, audience, scope string) (string, error) {
	s.mu.Lock()
	if err := m.confirm(ctx, s); err != nil {
		s.mu.Unlock()
		return "", err
	}
	key := audience + "\x00" + scope
	e := s.exchanged[key]
	if e == nil {
		e = &exchange{}
		s.exchanged[key] = e
	}
	access := s.access
	s.mu.Unlock()

	e.mu.Lock()
	defer e.mu.Unlock()
	now := m.now()
	switch {
	case e.token != "" && now.Before(e.renew):
		return e.token, nil
	case e.err != nil && now.Before(e.retry):
		return "", e.err
	}
	// A question that goes away must not end the exchange for the others.
	t, err := m.client.Exchange(context.WithoutCancel(ctx), access, audience, scope)
	now = m.now()
	if err != nil {
		e.token, e.err, e.retry = "", fmt.Errorf("no token for %s: %w", audience, err), now.Add(retry)
		m.log.Warn("a token could not be exchanged", "subject", s.subject, "audience", audience, "err", err)
		return "", e.err
	}
	e.token, e.err, e.renew = t.Access, nil, now.Add(t.Lifetime-min(early, t.Lifetime/2))
	return e.token, nil
}

// confirm refreshes s when that is due; s.mu is held.
func (m *Manager) confirm(ctx context.Context, s *session) error {
	now := m.now()
	switch {
	case s.ended:
		return ErrNone
	case !now.Before(s.born.Add(m.login.MaxAge)):
		return m.end(s, "it reached its greatest age")
	case now.Before(s.renew):
		return nil
	case s.refresh == "" && now.Before(s.expires):
		return nil
	case s.refresh == "":
		return m.end(s, "its access token expired and the provider gave no refresh token")
	}
	if s.tried.IsZero() || !now.Before(s.tried.Add(retry)) {
		// A request that goes away must not lose the new refresh token.
		t, err := m.client.Refresh(context.WithoutCancel(ctx), s.refresh, s.who)
		if t.Refresh != "" {
			s.refresh = t.Refresh
		}
		now = m.now()
		switch {
		case err == nil:
			m.take(s, t, now)
			return nil
		case !errors.Is(err, oidc.ErrUnreachable):
			return m.end(s, err.Error())
		}
		s.tried = now
		m.log.Warn("a session could not be refreshed", "subject", s.who.Subject, "err", err)
	}
	if now.Before(s.expires.Add(grace)) {
		return nil
	}
	return ErrUnconfirmed
}

// take keeps what a login or a refresh gave; s.mu is held.
func (m *Manager) take(s *session, t oidc.Tokens, now time.Time) {
	s.tried = time.Time{}
	s.access, s.exchanged = t.Access, map[string]*exchange{}
	s.expires = now.Add(t.Lifetime)
	s.renew = s.expires.Add(-min(early, t.Lifetime/2))
	if t.Person == nil {
		return
	}
	nonce := s.who.Nonce
	s.who = *t.Person
	if s.who.Nonce == "" {
		s.who.Nonce = nonce
	}
	s.person = Person{Name: s.who.Name, Teams: append([]string{}, m.teams(s.who.Groups)...),
		Admin: slices.ContainsFunc(s.who.Groups, func(g string) bool { return slices.Contains(m.login.Admins, g) })}
}

// end ends s for every request and stream that holds it; s.mu is held.
func (m *Manager) end(s *session, why string) error {
	s.ended, s.refresh, s.access, s.exchanged = true, "", "", nil
	m.mu.Lock()
	delete(m.sessions, s.id)
	m.mu.Unlock()
	m.log.Info("a session ended", "subject", s.who.Subject, "why", why)
	return ErrNone
}

// of lists the sessions of one person.
func (m *Manager) of(subject string) []*session {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []*session
	for _, s := range m.sessions {
		if s.subject == subject {
			all = append(all, s)
		}
	}
	return all
}

// start makes a session from a login's tokens and returns its ID.
func (m *Manager) start(t oidc.Tokens) string {
	now := m.now()
	s := &session{id: secret(), serial: m.serial.Add(1), born: now, subject: t.Person.Subject, key: t.Person.Issuer + "\x00" + t.Person.Subject, refresh: t.Refresh}
	m.take(s, t, now)
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, old := range m.sessions {
		if !now.Before(old.born.Add(m.login.MaxAge)) {
			delete(m.sessions, id)
		}
	}
	m.sessions[s.id] = s
	return s.id
}
