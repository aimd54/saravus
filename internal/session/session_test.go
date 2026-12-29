// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package session_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/oidc/oidctest"
	"github.com/aimd54/saravus/internal/session"
	"github.com/aimd54/saravus/internal/view"
)

// lines is a log several requests write to.
type lines struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lines) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *lines) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// site is a web with a login, its provider and a browser.
type site struct {
	*oidctest.Provider
	url     string
	clock   *clock
	browser *http.Client
	log     *lines
	cookies []string
}

// teams names a team for each group /team-x.
func teams(groups []string) []string {
	var out []string
	for _, g := range groups {
		if t, ok := strings.CutPrefix(g, "/team-"); ok {
			out = append(out, "team-"+t)
		}
	}
	return out
}

// handler serves the login's routes, /who with who is asking, and a home.
func handler(t *testing.T, l config.Login, log io.Writer, now func() time.Time) http.Handler {
	t.Helper()
	m, err := session.New(l, teams, slog.New(slog.NewJSONHandler(log, nil)), now)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	m.Register(mux)
	mux.HandleFunc("GET /who", func(w http.ResponseWriter, r *http.Request) {
		p, err := m.Person(m.Bind(r).Context())
		switch {
		case err == nil:
			_ = json.NewEncoder(w).Encode(p)
		case errors.Is(err, session.ErrNone):
			w.WriteHeader(http.StatusUnauthorized)
		case errors.Is(err, session.ErrUnconfirmed):
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			t.Errorf("err %v", err)
		}
	})
	mux.HandleFunc("GET /visitor", func(w http.ResponseWriter, r *http.Request) {
		v, ok := m.Visitor(m.Bind(r).Context())
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
		}
		_, _ = fmt.Fprintf(w, "%d %s %s", v.Session, v.Subject, v.Name)
	})
	var held atomic.Pointer[view.Viewer]
	// /token gives the person's key and their token for an audience, or
	// why there is none.
	mux.HandleFunc("GET /token", func(w http.ResponseWriter, r *http.Request) {
		v, err := m.Viewer(m.Bind(r).Context())
		if err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		held.Store(&v)
		tok, err := v.As.Token(r.Context(), r.FormValue("audience"), r.FormValue("scope"))
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			tok = err.Error()
		}
		_, _ = fmt.Fprint(w, v.As.Key()+"\n"+tok)
	})
	// /held asks with the credential the last /token was given, as an
	// open stream keeps its viewer between refreshes.
	mux.HandleFunc("GET /held", func(w http.ResponseWriter, r *http.Request) {
		_, err := held.Load().As.Token(r.Context(), "metrics", "metrics")
		_, _ = fmt.Fprint(w, err)
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, "home "+r.URL.RequestURI()) })
	return mux
}

// swap is a handler that can be replaced, as a restart does.
type swap struct {
	mu sync.Mutex
	h  http.Handler
}

func (s *swap) set(h http.Handler) { s.mu.Lock(); s.h = h; s.mu.Unlock() }
func (s *swap) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	h := s.h
	s.mu.Unlock()
	h.ServeHTTP(w, r)
}

func newBrowser(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar}
}

// open starts a site. When the test ends, nothing secret may be in its log.
func open(t *testing.T, change func(*config.Login)) (*site, func()) {
	t.Helper()
	s := &site{Provider: oidctest.New(t), clock: &clock{t: time.Now()}, browser: newBrowser(t), log: &lines{}}
	s.Now = s.clock.now
	var h swap
	srv := httptest.NewServer(&h)
	t.Cleanup(srv.Close)
	s.url = srv.URL
	l := s.Login(t, srv.URL)
	if change != nil {
		change(&l)
	}
	restart := func() { h.set(handler(t, l, s.log, s.clock.now)) }
	restart()
	t.Cleanup(func() {
		u, _ := url.Parse(s.url)
		for _, c := range s.browser.Jar.Cookies(u) {
			if c.Name != "saravus-out" {
				s.cookies = append(s.cookies, c.Value)
			}
		}
		for _, secret := range append(append(s.Issued(), s.cookies...), oidctest.Credential) {
			if secret != "" && strings.Contains(s.log.String(), secret) {
				t.Errorf("the log holds the secret %.20s...", secret)
			}
		}
	})
	return s, restart
}

func (s *site) get(t *testing.T, path string) (int, string) {
	t.Helper()
	res, err := s.browser.Get(s.url + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(b)
}

func (s *site) enter(t *testing.T) {
	t.Helper()
	if code, body := s.get(t, "/auth/login"); code != http.StatusOK || body != "home /" {
		t.Fatalf("logging in: %d %q", code, body)
	}
}

// who is the status of asking who is logged in, and their teams.
func (s *site) who(t *testing.T) (int, []string) {
	t.Helper()
	code, body := s.get(t, "/who")
	var p session.Person
	if code == http.StatusOK {
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			t.Fatal(err)
		}
	}
	return code, p.Teams
}

func (s *site) want(t *testing.T, when string, status int, teams ...string) {
	t.Helper()
	if code, got := s.who(t); code != status || !slices.Equal(got, teams) {
		t.Fatalf("%s: %d %q, want %d %q; log:\n%s", when, code, got, status, teams, s.log)
	}
}

func TestALoginComesBackToThePageAskedFor(t *testing.T) {
	s, _ := open(t, nil)
	s.want(t, "before", http.StatusUnauthorized)
	if code, body := s.get(t, session.LoginPath("/journey/d-1?direction=both&open=j-2")); code != http.StatusOK || body != "home /journey/d-1?direction=both&open=j-2" {
		t.Fatalf("%d %q", code, body)
	}
	s.want(t, "after", http.StatusOK, "team-sales")
}

func TestAVisitorIsToldBySessionWithoutItsID(t *testing.T) {
	s, _ := open(t, nil)
	if code, body := s.get(t, "/visitor"); code != http.StatusUnauthorized || body != "0  " {
		t.Fatalf("without a session: %d %q", code, body)
	}
	visitor := func() (number, subject string) {
		t.Helper()
		code, body := s.get(t, "/visitor")
		f := strings.Split(body, " ")
		if code != http.StatusOK || len(f) != 3 || f[0] == "0" || f[1] == "" || f[2] != "alice" {
			t.Fatalf("%d %q", code, body)
		}
		return f[0], f[1]
	}
	s.enter(t)
	number, subject := visitor()
	if n, sub := visitor(); n != number || sub != subject {
		t.Errorf("one session is %s %s, then %s %s", number, subject, n, sub)
	}
	s.browser = newBrowser(t)
	s.enter(t)
	if n, sub := visitor(); n == number || sub != subject {
		t.Errorf("a second login is %s %s, after %s %s", n, sub, number, subject)
	}
}

func TestAdminsAreNamedByTheirGroupWhole(t *testing.T) {
	for group, admin := range map[string]bool{"/platform-admins": true, "/platform-admins/old": false, "/team-platform-admins": false} {
		s, _ := open(t, nil)
		s.Set(func(b *oidctest.Behaviour) { b.Groups = []string{group} })
		s.enter(t)
		if _, body := s.get(t, "/who"); !strings.Contains(body, fmt.Sprintf(`"admin":%t`, admin)) || !strings.Contains(body, `"name":"alice"`) {
			t.Errorf("%s: %s", group, body)
		}
	}
}

// Every login sets a cookie no script reads and no other site sends.
func TestTheCookies(t *testing.T) {
	p := oidctest.New(t)
	now := time.Now
	h := handler(t, p.Login(t, "https://saravus.internal"), io.Discard, now)
	ask := func(path string, cookies ...*http.Cookie) *http.Response {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Result()
	}
	begun := ask("/auth/login")
	provider := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := provider.Get(begun.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	back, err := res.Location()
	if err != nil {
		t.Fatal(err)
	}
	done := ask(back.RequestURI(), begun.Cookies()...)
	all := append(begun.Cookies(), done.Cookies()...)
	if len(begun.Cookies()) != 1 || len(done.Cookies()) != 2 {
		t.Fatalf("cookies %v then %v", begun.Cookies(), done.Cookies())
	}
	for _, c := range all {
		if !strings.HasPrefix(c.Name, "__Host-saravus") || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" {
			t.Errorf("cookie %+v", c)
		}
	}
	if s := done.Cookies()[1]; s.Name != "__Host-saravus" || len(s.Value) != 43 {
		t.Errorf("the session's cookie is %s, %d characters", s.Name, len(s.Value))
	}
	if cleared := done.Cookies()[0]; cleared.Name != begun.Cookies()[0].Name || cleared.MaxAge >= 0 {
		t.Errorf("the login's cookie is not cleared: %+v", cleared)
	}
	for _, r := range []*http.Response{begun, done} {
		if r.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("Cache-Control %q", r.Header.Get("Cache-Control"))
		}
	}
	for _, secret := range p.Issued() {
		if strings.Contains(fmt.Sprint(done.Header), secret) {
			t.Errorf("the browser is given %.20s...", secret)
		}
	}
}

func TestAReturnNeverLeavesTheSite(t *testing.T) {
	s, _ := open(t, nil)
	for _, back := range []string{"https://evil.example/", "//evil.example/", `/\evil.example/`, `\\evil.example`, "/\t/evil.example/", "/\n/evil.example",
		"evil", "", "/auth/login", "/auth/logout", "/" + strings.Repeat("a", 3000)} {
		if code, body := s.get(t, session.LoginPath(back)); code != http.StatusOK || body != "home /" {
			t.Errorf("%.30q: %d %.60q", back, code, body)
		}
	}
}

// page is the status and text of a callback in which something is wrong,
// with whether it redirects.
func (s *site) callback(t *testing.T, to string, cookies ...*http.Cookie) (int, string, string) {
	t.Helper()
	r, err := http.NewRequest(http.MethodGet, to, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	res, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	for _, c := range res.Cookies() {
		if c.Name == "saravus" {
			t.Errorf("a failed callback makes a session")
		}
	}
	return res.StatusCode, string(b), res.Header.Get("Location")
}

// halfway starts a login and stops at the redirect back from the provider.
func (s *site) halfway(t *testing.T) (string, *http.Cookie) {
	t.Helper()
	res, err := http.DefaultTransport.RoundTrip(httptest.NewRequest(http.MethodGet, s.url+"/auth/login", nil))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	cookie := res.Cookies()[0]
	s.cookies = append(s.cookies, cookie.Value)
	res, err = http.DefaultTransport.RoundTrip(httptest.NewRequest(http.MethodGet, res.Header.Get("Location"), nil))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	return res.Header.Get("Location"), cookie
}

func TestAFailedCallbackShowsAPageAndNeverRedirects(t *testing.T) {
	edit := func(to string, change func(url.Values)) string {
		u, err := url.Parse(to)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		change(q)
		u.RawQuery = q.Encode()
		return u.String()
	}
	for name, tc := range map[string]struct {
		status int
		run    func(t *testing.T, s *site, to string, c *http.Cookie) (int, string, string)
	}{
		"no cookie": {400, func(t *testing.T, s *site, to string, _ *http.Cookie) (int, string, string) { return s.callback(t, to) }},
		"another login's cookie": {400, func(t *testing.T, s *site, to string, c *http.Cookie) (int, string, string) {
			_, other := s.halfway(t)
			other.Name = c.Name
			return s.callback(t, to, other)
		}},
		"a forged cookie": {400, func(t *testing.T, s *site, to string, c *http.Cookie) (int, string, string) {
			c.Value = "QUJD" + c.Value[4:]
			return s.callback(t, to, c)
		}},
		"too late": {400, func(t *testing.T, s *site, to string, c *http.Cookie) (int, string, string) {
			s.clock.advance(10 * time.Minute)
			return s.callback(t, to, c)
		}},
		"no state": {400, func(t *testing.T, s *site, to string, c *http.Cookie) (int, string, string) {
			return s.callback(t, edit(to, func(q url.Values) { q.Del("state") }), c)
		}},
		"another issuer": {400, func(t *testing.T, s *site, to string, c *http.Cookie) (int, string, string) {
			return s.callback(t, edit(to, func(q url.Values) { q.Set("iss", "https://elsewhere.internal") }), c)
		}},
		"refused by the provider": {403, func(t *testing.T, s *site, to string, c *http.Cookie) (int, string, string) {
			return s.callback(t, edit(to, func(q url.Values) { q.Del("code"); q.Set("error", "<b>access_denied") }), c)
		}},
		"used twice": {403, func(t *testing.T, s *site, to string, c *http.Cookie) (int, string, string) {
			res, err := http.DefaultTransport.RoundTrip(func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, to, nil)
				r.AddCookie(c)
				return r
			}())
			if err != nil || res.StatusCode != http.StatusFound {
				t.Fatalf("the first time: %v %v", res, err)
			}
			_ = res.Body.Close()
			return s.callback(t, to, c)
		}},
		"a token for another nonce": {403, func(t *testing.T, s *site, to string, c *http.Cookie) (int, string, string) {
			s.Set(func(b *oidctest.Behaviour) { b.Claims = func(c map[string]any) { c["nonce"] = "n" } })
			return s.callback(t, to, c)
		}},
		"the provider is down": {503, func(t *testing.T, s *site, to string, c *http.Cookie) (int, string, string) {
			s.Set(func(b *oidctest.Behaviour) { b.Status = 502 })
			return s.callback(t, to, c)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := open(t, nil)
			to, c := s.halfway(t)
			status, body, location := tc.run(t, s, to, c)
			if status != tc.status || location != "" || !strings.Contains(body, "You are not logged in") || !strings.Contains(body, `href="/auth/login?return=%2F&amp;asked=1"`) || strings.Contains(body, "<b>") {
				t.Fatalf("%d, to %q: %s", status, location, body)
			}
		})
	}
}

func TestALoginCannotStartWhileTheProviderIsDown(t *testing.T) {
	s, _ := open(t, nil)
	s.Set(func(b *oidctest.Behaviour) { b.Status = 503 })
	if code, body := s.get(t, "/auth/login"); code != http.StatusServiceUnavailable || !strings.Contains(body, "The identity provider cannot be reached.") {
		t.Fatalf("%d %s", code, body)
	}
}

func TestTwoTabsCanLogInAtOnce(t *testing.T) {
	s, _ := open(t, nil)
	first, a := s.halfway(t)
	second, b := s.halfway(t)
	for _, to := range []string{first, second} {
		r := httptest.NewRequest(http.MethodGet, to, nil)
		r.AddCookie(a)
		r.AddCookie(b)
		res, err := http.DefaultTransport.RoundTrip(r)
		if err != nil || res.StatusCode != http.StatusFound || res.Header.Get("Location") != "/" {
			t.Fatalf("%v %v", res, err)
		}
		_ = res.Body.Close()
	}
}

func TestTeamsFollowTheGroupsAtEachRefresh(t *testing.T) {
	s, _ := open(t, nil)
	s.enter(t)
	s.Set(func(b *oidctest.Behaviour) { b.Groups = []string{"/team-ops"} })
	s.clock.advance(5*time.Minute - 31*time.Second)
	s.want(t, "before the refresh", http.StatusOK, "team-sales")
	s.clock.advance(2 * time.Second)
	s.want(t, "after it", http.StatusOK, "team-ops")
	s.Set(func(b *oidctest.Behaviour) { b.Groups = nil })
	s.clock.advance(5 * time.Minute)
	s.want(t, "in no group", http.StatusOK)
	if n := s.Refreshes(); n != 2 {
		t.Fatalf("%d refreshes, want 2", n)
	}
}

func TestARefusedRefreshEndsTheSession(t *testing.T) {
	for name, change := range map[string]func(*oidctest.Behaviour){
		"the provider ended it": func(b *oidctest.Behaviour) { b.Ended = true },
		"another person": func(b *oidctest.Behaviour) {
			b.Claims = func(c map[string]any) { c["sub"] = "bob" }
		},
		"an unsigned ID token": func(b *oidctest.Behaviour) { b.Sign = oidctest.Unsigned },
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := open(t, nil)
			s.enter(t)
			s.Set(change)
			s.clock.advance(5 * time.Minute)
			s.want(t, "after the refusal", http.StatusUnauthorized)
			s.Set(func(b *oidctest.Behaviour) { *b = oidctest.Behaviour{Groups: []string{"/team-sales"}} })
			s.want(t, "once it would be accepted", http.StatusUnauthorized)
		})
	}
}

func TestTheLastGroupsHoldFifteenMinutesWithoutTheProvider(t *testing.T) {
	s, _ := open(t, nil)
	s.enter(t)
	s.Set(func(b *oidctest.Behaviour) { b.Status = 503; b.Groups = []string{"/team-ops"} })
	s.clock.advance(5 * time.Minute)
	s.want(t, "as the access token expires", http.StatusOK, "team-sales")
	s.clock.advance(15*time.Minute - time.Second)
	s.want(t, "a second before the end", http.StatusOK, "team-sales")
	s.clock.advance(time.Second)
	s.want(t, "after it", http.StatusServiceUnavailable)
	s.Set(func(b *oidctest.Behaviour) { b.Status = 0 })
	s.clock.advance(10 * time.Second)
	s.want(t, "once the provider is back", http.StatusOK, "team-ops")
}

// Each request would otherwise wait for the provider's timeout.
func TestAProviderThatIsDownIsAskedEveryTenSeconds(t *testing.T) {
	s, _ := open(t, nil)
	s.enter(t)
	s.Set(func(b *oidctest.Behaviour) { b.Status = 503 })
	s.clock.advance(5 * time.Minute)
	for range 3 {
		s.want(t, "down", http.StatusOK, "team-sales")
	}
	if n := strings.Count(s.log.String(), "could not be refreshed"); n != 1 {
		t.Fatalf("asked %d times, want once", n)
	}
	s.clock.advance(10 * time.Second)
	s.want(t, "down", http.StatusOK, "team-sales")
	if n := strings.Count(s.log.String(), "could not be refreshed"); n != 2 {
		t.Fatalf("asked %d times, want twice", n)
	}
}

func TestARefreshWithoutAnIDTokenKeepsTheGroups(t *testing.T) {
	s, _ := open(t, nil)
	s.enter(t)
	s.Set(func(b *oidctest.Behaviour) { b.NoIDToken = true; b.Groups = []string{"/team-ops"} })
	for range 4 {
		s.clock.advance(5 * time.Minute)
		s.want(t, "refreshed", http.StatusOK, "team-sales")
	}
	if n := s.Refreshes(); n != 4 {
		t.Fatalf("%d refreshes, want 4", n)
	}
}

func TestWithoutARefreshTokenTheSessionEndsWithTheAccessToken(t *testing.T) {
	s, _ := open(t, nil)
	s.Set(func(b *oidctest.Behaviour) { b.NoRefreshToken = true })
	s.enter(t)
	s.clock.advance(5*time.Minute - time.Second)
	s.want(t, "a second before", http.StatusOK, "team-sales")
	s.clock.advance(time.Second)
	s.want(t, "after", http.StatusUnauthorized)
}

func TestASessionEndsAtItsGreatestAge(t *testing.T) {
	s, _ := open(t, func(l *config.Login) { l.MaxAge = time.Hour })
	s.enter(t)
	for range 14 {
		s.clock.advance(4*time.Minute + 15*time.Second)
		s.want(t, "in use", http.StatusOK, "team-sales")
	}
	s.clock.advance(30 * time.Second)
	s.want(t, "after an hour", http.StatusUnauthorized)
}

func TestRequestsArrivingTogetherShareOneRefresh(t *testing.T) {
	s, _ := open(t, nil)
	s.enter(t)
	asked, release := make(chan struct{}, 9), make(chan struct{})
	s.Set(func(b *oidctest.Behaviour) { b.Wait = func() { asked <- struct{}{}; <-release } })
	s.clock.advance(5 * time.Minute)
	codes := make(chan int, 8)
	for range 8 {
		go func() { c, _ := s.who(t); codes <- c }()
	}
	<-asked
	time.Sleep(50 * time.Millisecond)
	close(release)
	for range 8 {
		if c := <-codes; c != http.StatusOK {
			t.Errorf("status %d", c)
		}
	}
	if n := s.Refreshes(); n != 1 {
		t.Fatalf("%d refreshes, want 1", n)
	}
}

func TestARestartForgetsSessionsAndALoginNeedsNoPage(t *testing.T) {
	s, restart := open(t, nil)
	s.enter(t)
	_, pending := s.halfway(t)
	restart()
	s.want(t, "after the restart", http.StatusUnauthorized)
	if code, _, _ := s.callback(t, s.url+"/auth/callback?code=c&state="+strings.TrimPrefix(pending.Name, "saravus-login-"), pending); code != http.StatusBadRequest {
		t.Errorf("a login begun before the restart: %d", code)
	}
	s.enter(t)
	s.want(t, "logged in again", http.StatusOK, "team-sales")
}

// logout posts a logout as a page at origin does.
func (s *site) logout(t *testing.T, header, value string) (int, string) {
	t.Helper()
	r, err := http.NewRequest(http.MethodPost, s.url+"/auth/logout", nil)
	if err != nil {
		t.Fatal(err)
	}
	if header != "" {
		r.Header.Set(header, value)
	}
	res, err := s.browser.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var a struct{ Next string }
	_ = json.NewDecoder(res.Body).Decode(&a)
	return res.StatusCode, a.Next
}

func TestALogoutEndsTheSessionAndTheProvidersToo(t *testing.T) {
	s, _ := open(t, nil)
	s.enter(t)
	for _, from := range [][2]string{{"", ""}, {"Origin", "https://evil.example"}, {"Origin", "null"}, {"Sec-Fetch-Site", "same-site"}, {"Sec-Fetch-Site", "cross-site"}} {
		if code, _ := s.logout(t, from[0], from[1]); code != http.StatusForbidden {
			t.Errorf("from %q: %d, want 403", from, code)
		}
	}
	s.want(t, "after the refused ones", http.StatusOK, "team-sales")
	u, _ := url.Parse(s.url)
	kept := s.browser.Jar.Cookies(u)
	code, next := s.logout(t, "Origin", s.url)
	if code != http.StatusOK || !strings.HasPrefix(next, s.URL+"/logout?") || !strings.Contains(next, url.QueryEscape(s.url+"/auth/logged-out")) {
		t.Fatalf("%d, next %q", code, next)
	}
	if left := s.browser.Jar.Cookies(u); len(left) != 1 || left[0].Name != "saravus-out" {
		t.Errorf("cookies left: %v", left)
	}
	s.want(t, "after it", http.StatusUnauthorized)
	s.browser.Jar.SetCookies(u, kept)
	s.want(t, "with the cookie put back", http.StatusUnauthorized)
}

func TestALogoutWithoutAnEndpointShowsAPage(t *testing.T) {
	s, _ := open(t, nil)
	s.Set(func(b *oidctest.Behaviour) { b.NoEndSession = true })
	s.enter(t)
	code, next := s.logout(t, "Sec-Fetch-Site", "same-origin")
	if code != http.StatusOK || next != "/auth/logged-out" {
		t.Fatalf("%d, next %q", code, next)
	}
	if code, body := s.get(t, next); code != http.StatusOK || !strings.Contains(body, "You are logged out") {
		t.Fatalf("%d %s", code, body)
	}
}

func TestLoggingInAgainEndsTheEarlierSession(t *testing.T) {
	s, _ := open(t, nil)
	s.enter(t)
	u, _ := url.Parse(s.url)
	earlier := s.browser.Jar.Cookies(u)
	s.enter(t)
	s.want(t, "the new one", http.StatusOK, "team-sales")
	s.browser.Jar.SetCookies(u, earlier)
	s.want(t, "the earlier one", http.StatusUnauthorized)
}

// Another tab whose stream ends with the session goes to log in, and the
// provider may still know the person.
func TestAfterALogoutNoOpenPageLogsInByItself(t *testing.T) {
	s, _ := open(t, nil)
	s.enter(t)
	late, pending := s.halfway(t)
	if code, _ := s.logout(t, "Origin", s.url); code != http.StatusOK {
		t.Fatal(code)
	}
	code, body := s.get(t, session.LoginPath("/journey/d-1?depth=5"))
	if code != http.StatusOK || !strings.Contains(body, "You are logged out") {
		t.Fatalf("a page that logs in: %d %s", code, body)
	}
	s.want(t, "after it", http.StatusUnauthorized)
	u, _ := url.Parse(s.url)
	s.browser.Jar.SetCookies(u, []*http.Cookie{pending})
	if _, body := s.get(t, strings.TrimPrefix(late, s.url)); !strings.Contains(body, "You are logged out") {
		t.Errorf("a login under way during the logout: %s", body)
	}
	s.want(t, "after the late callback", http.StatusUnauthorized)

	link := regexp.MustCompile(`href="([^"]+)"`).FindStringSubmatch(body)
	if link == nil {
		t.Fatalf("no link in %s", body)
	}
	if code, body := s.get(t, html.UnescapeString(link[1])); code != http.StatusOK || body != "home /journey/d-1?depth=5" {
		t.Fatalf("the page's link: %d %q", code, body)
	}
	s.want(t, "logged in by the link", http.StatusOK, "team-sales")
	s.enter(t)
}

func TestALogoutAfterARestartEndsTheProvidersSession(t *testing.T) {
	s, restart := open(t, nil)
	s.enter(t)
	restart()
	if code, next := s.logout(t, "Origin", s.url); code != http.StatusOK || !strings.HasPrefix(next, s.URL+"/logout?") {
		t.Fatalf("%d, next %q", code, next)
	}
}

func TestALogoutEndsEverySessionOfThePerson(t *testing.T) {
	s, _ := open(t, nil)
	s.enter(t)
	first := s.browser
	s.browser = newBrowser(t)
	s.Set(func(b *oidctest.Behaviour) { b.Claims = func(c map[string]any) { c["sub"] = "bob" } })
	s.enter(t)
	bob := s.browser
	s.Set(func(b *oidctest.Behaviour) { b.Claims = nil })
	s.browser = newBrowser(t)
	s.enter(t)
	if code, _ := s.logout(t, "Origin", s.url); code != http.StatusOK {
		t.Fatal(code)
	}
	s.browser = first
	s.want(t, "the other session", http.StatusUnauthorized)
	s.browser = bob
	s.want(t, "another person's", http.StatusOK, "team-sales")
}

// A proxy commonly refuses a header line over 8 KiB.
func TestLoginsNeverFinishedDoNotFillTheCookieHeader(t *testing.T) {
	s, _ := open(t, nil)
	s.browser.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	u, _ := url.Parse(s.url)
	for i := range 12 {
		s.get(t, session.LoginPath("/"+strings.Repeat("a", 2000)))
		size := 0
		for _, c := range s.browser.Jar.Cookies(u) {
			size += len(c.Name) + len(c.Value) + len("=; ")
		}
		if size == 0 || size > 7<<10 {
			t.Fatalf("after %d logins the browser sends %d bytes of cookies", i+1, size)
		}
	}
	s.browser.CheckRedirect = nil
	s.enter(t)
}

// token asks for the session's token for audience through scope: the
// status, the person's key, and the token or why there is none.
func (s *site) token(t *testing.T, audience, scope string) (int, string, string) {
	t.Helper()
	code, body := s.get(t, "/token?"+url.Values{"audience": {audience}, "scope": {scope}}.Encode())
	key, rest, _ := strings.Cut(body, "\n")
	return code, key, rest
}

func TestATokenIsExchangedPerAudienceAndRenewedBeforeItExpires(t *testing.T) {
	s, _ := open(t, nil)
	s.Set(func(b *oidctest.Behaviour) { b.NoRefreshToken = true })
	s.enter(t)
	code, _, metrics := s.token(t, "metrics", "metrics")
	if code != http.StatusOK || !strings.HasPrefix(metrics, "secret-exchanged-metrics-") {
		t.Fatalf("metrics: %d %q", code, metrics)
	}
	if _, _, catalog := s.token(t, "catalog", "catalog"); !strings.HasPrefix(catalog, "secret-exchanged-catalog-") {
		t.Fatalf("catalog: %q", catalog)
	}
	s.clock.advance(5*time.Minute - 31*time.Second)
	if _, _, again := s.token(t, "metrics", "metrics"); again != metrics || s.Exchanges() != 2 {
		t.Fatalf("31 s before it expires: %q after %d exchanges", again, s.Exchanges())
	}
	s.clock.advance(2 * time.Second)
	if _, _, again := s.token(t, "metrics", "metrics"); again == metrics || !strings.HasPrefix(again, "secret-exchanged-metrics-") || s.Exchanges() != 3 {
		t.Fatalf("29 s before it expires: %q after %d exchanges", again, s.Exchanges())
	}
}

// A token exchanged two minutes in would last until 6m30s; the refresh at
// 4m30s starts it again, from the new access token.
func TestARefreshStartsTheTokensAgain(t *testing.T) {
	s, _ := open(t, nil)
	s.enter(t)
	s.clock.advance(2 * time.Minute)
	_, _, before := s.token(t, "metrics", "metrics")
	s.clock.advance(2*time.Minute + 31*time.Second)
	_, _, after := s.token(t, "metrics", "metrics")
	if after == before || !strings.HasPrefix(after, "secret-exchanged-metrics-") || s.Refreshes() != 1 || s.Exchanges() != 2 {
		t.Fatalf("%q then %q, after %d refreshes and %d exchanges", before, after, s.Refreshes(), s.Exchanges())
	}
	var latest string
	for _, tok := range s.Issued() {
		if strings.HasPrefix(tok, "secret-access-") {
			latest = tok
		}
	}
	if s.Asked().Get("subject_token") != latest {
		t.Fatal("the exchange presented an access token older than the refresh's")
	}
}

func TestARefusedExchangeIsAskedAgainAfterTenSeconds(t *testing.T) {
	s, _ := open(t, nil)
	s.enter(t)
	for range 3 {
		if code, _, why := s.token(t, "reports", "reports"); code != http.StatusBadGateway || why != `no token for reports: the provider refused with 400 "invalid_scope"` {
			t.Fatalf("%d %q", code, why)
		}
	}
	if n := s.Exchanges(); n != 1 {
		t.Fatalf("%d exchanges within 10 s, want 1", n)
	}
	s.clock.advance(10 * time.Second)
	s.token(t, "reports", "reports")
	if n := s.Exchanges(); n != 2 {
		t.Fatalf("%d exchanges after 10 s, want 2", n)
	}
	s.want(t, "after the refusals", http.StatusOK, "team-sales")
}

func TestQuestionsArrivingTogetherShareOneExchange(t *testing.T) {
	s, _ := open(t, nil)
	s.enter(t)
	asked, release := make(chan struct{}, 9), make(chan struct{})
	s.Set(func(b *oidctest.Behaviour) { b.WaitExchange = func() { asked <- struct{}{}; <-release } })
	tokens := make(chan string, 8)
	for range 8 {
		go func() { _, _, tok := s.token(t, "metrics", "metrics"); tokens <- tok }()
	}
	<-asked
	time.Sleep(50 * time.Millisecond)
	close(release)
	first := <-tokens
	for range 7 {
		if tok := <-tokens; tok != first || !strings.HasPrefix(tok, "secret-exchanged-metrics-") {
			t.Errorf("%q, want %q", tok, first)
		}
	}
	if n := s.Exchanges(); n != 1 {
		t.Fatalf("%d exchanges, want 1", n)
	}
}

func TestEachPersonHasTheirOwnKey(t *testing.T) {
	s, _ := open(t, nil)
	s.enter(t)
	_, alice, _ := s.token(t, "metrics", "metrics")
	again := *s
	again.browser = newBrowser(t)
	again.enter(t)
	if _, key, _ := again.token(t, "metrics", "metrics"); key != alice {
		t.Errorf("alice in another browser: %q, want %q", key, alice)
	}
	s.Set(func(b *oidctest.Behaviour) {
		b.Claims = func(c map[string]any) { c["sub"], c["preferred_username"] = "bob", "bob" }
	})
	bob := *s
	bob.browser = newBrowser(t)
	bob.enter(t)
	if _, key, _ := bob.token(t, "metrics", "metrics"); key != s.URL+"\x00bob" || key == alice {
		t.Errorf("bob: %q, alice: %q", key, alice)
	}
}

func TestAHeldCredentialEndsWithItsSession(t *testing.T) {
	s, _ := open(t, nil)
	s.enter(t)
	s.token(t, "metrics", "metrics")
	if code, _ := s.logout(t, "Origin", s.url); code != http.StatusOK {
		t.Fatalf("logout: %d", code)
	}
	if _, body := s.get(t, "/held"); body != session.ErrNone.Error() {
		t.Fatalf("after the logout: %q", body)
	}
}

// A credential held past the session's greatest age gives no token, even
// one exchanged moments before and still far from expiring.
func TestAHeldCredentialEndsAtTheSessionsGreatestAge(t *testing.T) {
	s, _ := open(t, func(l *config.Login) { l.MaxAge = 2 * time.Minute })
	s.enter(t)
	s.token(t, "metrics", "metrics")
	s.clock.advance(2 * time.Minute)
	if _, body := s.get(t, "/held"); body != session.ErrNone.Error() || s.Exchanges() != 1 {
		t.Fatalf("past the greatest age: %q after %d exchanges", body, s.Exchanges())
	}
}

// One audience asked for through two scopes is two tokens: each carries
// what its own scope grants.
func TestATokenIsKeptPerAudienceAndScope(t *testing.T) {
	s, _ := open(t, nil)
	s.enter(t)
	_, _, one := s.token(t, "metrics", "metrics")
	_, _, two := s.token(t, "metrics", "metrics catalog")
	if !strings.HasPrefix(two, "secret-exchanged-metrics-") || two == one || s.Exchanges() != 2 {
		t.Fatalf("%q then %q after %d exchanges", one, two, s.Exchanges())
	}
	if _, _, again := s.token(t, "metrics", "metrics"); again != one || s.Exchanges() != 2 {
		t.Fatalf("the first scope again: %q after %d exchanges", again, s.Exchanges())
	}
}
