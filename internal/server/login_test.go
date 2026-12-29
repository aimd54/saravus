// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/oidc/oidctest"
	"github.com/aimd54/saravus/internal/session"
	"github.com/aimd54/saravus/internal/version"
	"github.com/aimd54/saravus/internal/view"
)

// guarded is a server with a login, whose clock the test moves.
type guarded struct {
	*oidctest.Provider
	url     string
	later   atomic.Int64
	browser *http.Client
	log     *logged
}

// logged is a log several requests write to.
type logged struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logged) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logged) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// views decodes the log's lines about a view.
func (l *logged) views(t *testing.T) []map[string]any {
	t.Helper()
	var all []map[string]any
	for line := range strings.Lines(l.String()) {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		if m["msg"] == "view" {
			all = append(all, m)
		}
	}
	return all
}

func newBrowser(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar}
}

func (g *guarded) advance(d time.Duration) { g.later.Add(int64(d)) }

// serveLogin starts a server with a login. When the test ends, nothing
// secret may be in its log.
func serveLogin(t *testing.T, f *fake, alive time.Duration) *guarded {
	t.Helper()
	g := &guarded{Provider: oidctest.New(t), browser: newBrowser(t), log: &logged{}}
	now := func() time.Time { return time.Now().Add(time.Duration(g.later.Load())) }
	g.Now = now
	srv := httptest.NewUnstartedServer(nil)
	g.url = "http://" + srv.Listener.Addr().String()
	teams := func(groups []string) []string {
		var out []string
		for _, n := range groups {
			out = append(out, strings.TrimPrefix(n, "/"))
		}
		return out
	}
	log := slog.New(slog.NewJSONHandler(g.log, nil))
	login, err := session.New(g.Login(t, g.url), teams, log, now)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{"index.html": {Data: []byte("<title>saravus</title>")}, "assets/app.js": {Data: []byte("//")}}
	srv.Config.Handler = New(f, files, log, Options{Login: login, Alive: alive, Now: now})
	srv.Start()
	t.Cleanup(func() {
		srv.Close()
		secrets := append(g.Issued(), oidctest.Credential)
		u, _ := url.Parse(g.url)
		for _, c := range g.browser.Jar.Cookies(u) {
			if c.Name != "saravus-out" {
				secrets = append(secrets, c.Value)
			}
		}
		for _, secret := range secrets {
			if secret != "" && strings.Contains(g.log.String(), secret) {
				t.Errorf("the log holds the secret %.20s...", secret)
			}
		}
	})
	return g
}

func (g *guarded) get(t *testing.T, path string) (*http.Response, string) {
	t.Helper()
	res, err := g.browser.Get(g.url + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(b)
}

func TestNothingRecordedIsServedWithoutASession(t *testing.T) {
	f := liveFake(oneHop())
	g := serveLogin(t, f, 0)
	g.browser.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for _, path := range []string{"/api/v1/journeys", "/api/v1/journeys/x", "/api/v1/journeys/x?depth=99", "/api/v1/journeys/x/live", "/api/v1/hops/x/history", "/api/v1/me", "/api/v2"} {
		if res, body := g.get(t, path); res.StatusCode != http.StatusUnauthorized || strings.TrimSpace(body) != `{"error":"log in first"}` {
			t.Errorf("%s: %d %s", path, res.StatusCode, body)
		}
	}
	for path, to := range map[string]string{
		"/": "/auth/login?return=%2F", "/index.html": "/auth/login?return=%2Findex.html",
		"/journey/x?depth=5&open=a,b": "/auth/login?return=%2Fjourney%2Fx%3Fdepth%3D5%26open%3Da%2Cb",
	} {
		if res, body := g.get(t, path); res.StatusCode != http.StatusFound || res.Header.Get("Location") != to || body != "" || res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d to %q, %q", path, res.StatusCode, res.Header.Get("Location"), body)
		}
	}
	if res, _ := g.get(t, "/source"); res.StatusCode != http.StatusFound || res.Header.Get("Location") != version.Source() {
		t.Errorf("/source: %d to %q, want the source code", res.StatusCode, res.Header.Get("Location"))
	}
	for _, path := range []string{"/healthz", "/readyz", "/assets/app.js", "/auth/logged-out"} {
		res, _ := g.get(t, path)
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s: %d", path, res.StatusCode)
		}
		wantSecure(t, path, res)
	}
	if n := f.called(); n != 0 || f.viewer().Teams != nil {
		t.Errorf("the source was asked %d times", n)
	}
}

func TestASessionIsAskedForAsItsTeams(t *testing.T) {
	f := liveFake(oneHop())
	g := serveLogin(t, f, 0)
	if res, body := g.get(t, "/journey/x?depth=5"); res.StatusCode != http.StatusOK || !strings.Contains(body, "<title>") || res.Request.URL.RequestURI() != "/journey/x?depth=5" {
		t.Fatalf("%d at %s: %s", res.StatusCode, res.Request.URL, body)
	} else if c := res.Header.Get("Cache-Control"); c != "no-store" {
		t.Errorf("the page's Cache-Control is %q: a browser could show it to the next person", c)
	}
	for _, path := range []string{"/api/v1/journeys", "/api/v1/journeys/dash", "/api/v1/hops/job/history"} {
		res, _ := g.get(t, path)
		if v := f.viewer(); res.StatusCode != http.StatusOK || v.Admin || !slices.Equal(v.Teams, []string{"team-sales"}) {
			t.Errorf("%s: %d as %+v", path, res.StatusCode, v)
		}
		f.ask(view.Everything())
	}
	if _, body := g.get(t, "/api/v1/me"); strings.TrimSpace(body) != `{"name":"alice","teams":["team-sales"],"admin":false}` {
		t.Errorf("me: %s", body)
	}
}

func TestWithoutALoginNobodyIsNamed(t *testing.T) {
	if res, _ := get(t, serve(t, liveFake(oneHop()), nil).URL+"/api/v1/me"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("me: %d, want 404", res.StatusCode)
	}
}

func TestAProviderAwayTooLongAnswers503(t *testing.T) {
	g := serveLogin(t, liveFake(oneHop()), 0)
	g.get(t, "/")
	g.Set(func(b *oidctest.Behaviour) { b.Status = 503 })
	g.advance(20*time.Minute + time.Second)
	if res, body := g.get(t, "/api/v1/journeys"); res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "the identity provider cannot be reached") || res.Header.Get("Retry-After") != "5" {
		t.Errorf("the API: %d %s", res.StatusCode, body)
	}
	if res, body := g.get(t, "/"); res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "The identity provider cannot be reached") {
		t.Errorf("a page: %d %s", res.StatusCode, body)
	}
}

// stream opens the live stream of x and reads its first journey.
func (g *guarded) stream(t *testing.T) <-chan string {
	t.Helper()
	res, err := g.browser.Get(g.url + "/api/v1/journeys/dash/live")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	in := lines(res.Body)
	block(t, in, "the retry interval")
	journeyEvent(t, in, "the first journey")
	return in
}

// A stream ends with its session at whatever it would have sent next.
func TestAStreamEndsWithItsSession(t *testing.T) {
	for name, tc := range map[string]struct {
		alive time.Duration
		next  func(f *fake)
		end   func(t *testing.T, g *guarded)
		want  string
	}{
		"a refresh is refused": {time.Hour, func(f *fake) { f.refresh() }, func(_ *testing.T, g *guarded) {
			g.Set(func(b *oidctest.Behaviour) { b.Ended = true })
			g.advance(5 * time.Minute)
		}, `"status":401`},
		"at a recorded event": {time.Hour, func(f *fake) { f.event() }, func(_ *testing.T, g *guarded) {
			g.Set(func(b *oidctest.Behaviour) { b.Ended = true })
			g.advance(5 * time.Minute)
		}, `"status":401`},
		"a logout, with nothing to send": {20 * time.Millisecond, func(*fake) {}, func(t *testing.T, g *guarded) {
			r, _ := http.NewRequest(http.MethodPost, g.url+"/auth/logout", nil)
			r.Header.Set("Origin", g.url)
			res, err := g.browser.Do(r)
			if err != nil || res.StatusCode != http.StatusOK {
				t.Fatalf("logging out: %v %v", res, err)
			}
			_ = res.Body.Close()
		}, `"status":401`},
		"the provider is away too long": {time.Hour, func(f *fake) { f.refresh() }, func(_ *testing.T, g *guarded) {
			g.Set(func(b *oidctest.Behaviour) { b.Status = 503 })
			g.advance(20*time.Minute + time.Second)
		}, `"status":503`},
	} {
		t.Run(name, func(t *testing.T) {
			f := liveFake(oneHop())
			f.same = func(journey.Journey) (bool, error) { return true, nil }
			g := serveLogin(t, f, tc.alive)
			g.get(t, "/")
			in := g.stream(t)
			tc.end(t, g)
			tc.next(f)
			b := block(t, in, "the end")
			for n := 0; len(b) > 0 && b[0] == "event: alive"; n++ {
				if n == 50 {
					t.Fatal("the stream goes on without its session")
				}
				b = block(t, in, "the end")
			}
			if len(b) != 2 || b[0] != "event: failed" || !strings.Contains(b[1], tc.want) {
				t.Fatalf("got %q, want a failed event with %s", b, tc.want)
			}
			ended(t, in, "the stream")
		})
	}
}

func TestAStreamFollowsItsViewersTeams(t *testing.T) {
	f := liveFake(oneHop())
	g := serveLogin(t, f, time.Hour)
	g.get(t, "/")
	in := g.stream(t)
	g.Set(func(b *oidctest.Behaviour) { b.Groups = []string{"/team-ops"} })
	g.advance(5 * time.Minute)
	f.refresh()
	journeyEvent(t, in, "the refreshed journey")
	if v := f.viewer(); !slices.Equal(v.Teams, []string{"team-ops"}) {
		t.Fatalf("asked as %+v", v)
	}
}

// A page left open tells a logout, after which it must show nothing, from a
// session that ran out.
func TestA401SaysWhenTheBrowserLoggedOut(t *testing.T) {
	g := serveLogin(t, liveFake(oneHop()), 0)
	want := func(when, body string) {
		t.Helper()
		if res, got := g.get(t, "/api/v1/journeys/dash"); res.StatusCode != http.StatusUnauthorized || strings.TrimSpace(got) != body {
			t.Errorf("%s: %d %s, want 401 %s", when, res.StatusCode, got, body)
		}
	}
	g.get(t, "/")
	g.Set(func(b *oidctest.Behaviour) { b.Ended = true })
	g.advance(5 * time.Minute)
	want("a session that ran out", `{"error":"log in first"}`)

	g.Set(func(b *oidctest.Behaviour) { b.Ended = false })
	g.get(t, "/")
	r, err := http.NewRequest(http.MethodPost, g.url+"/auth/logout", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Origin", g.url)
	res, err := g.browser.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("logging out: %d", res.StatusCode)
	}
	want("after a logout", `{"error":"log in first","loggedOut":true}`)
}
