// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/fixtures/answers"
	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/live"
	"github.com/aimd54/saravus/internal/oidc/oidctest"
)

func TestHealthRules(t *testing.T) {
	if r, err := healthRules(""); err != nil || r != health.Defaults() {
		t.Fatalf("without a file: %+v, %v", r, err)
	}
	path := filepath.Join(t.TempDir(), "saravus.yaml")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("health: {timeZone: Europe/Paris, deviations: 2, minTolerance: 5m, fadeAfter: 48h}\n")
	r, err := healthRules(path)
	if err != nil || r.Zone.String() != "Europe/Paris" || r.Deviations != 2 || r.MinTolerance != 5*time.Minute || r.FadeAfter != 48*time.Hour {
		t.Fatalf("from the file: %+v, %v", r, err)
	}
	write("health: {minTolerance: -1m}\n")
	var out, errb bytes.Buffer
	if code := Execute(context.Background(), []string{"web", "--config", path}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "health.minTolerance") {
		t.Fatalf("web with a refused file: exit %d, stderr %q", code, errb.String())
	}
}

func TestHopLinks(t *testing.T) {
	if l, err := hopLinks(""); err != nil || l.Of(config.LinkedHop{Dataset: true, Name: "t"}) != nil {
		t.Fatalf("without a file: %+v, %v", l, err)
	}
	path := filepath.Join(t.TempDir(), "saravus.yaml")
	write := func(url string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("links: [{label: Catalog, url: '"+url+"'}]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("https://catalog.internal/{{dataset.name}}")
	l, err := hopLinks(path)
	if got := l.Of(config.LinkedHop{Dataset: true, Name: "a/b"}); err != nil || len(got) != 1 || got[0].URL != "https://catalog.internal/a%2Fb" {
		t.Fatalf("from the file: %+v, %v", got, err)
	}
	write("javascript:alert(1)")
	var out, errb bytes.Buffer
	if code := Execute(context.Background(), []string{"web", "--config", path}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "links[0]: url") {
		t.Fatalf("web with a refused link: exit %d, stderr %q", code, errb.String())
	}
}

func TestSourceURL(t *testing.T) {
	if u, err := sourceURL(""); err != nil || u != "" {
		t.Fatalf("without a file: %q, %v", u, err)
	}
	path := filepath.Join(t.TempDir(), "saravus.yaml")
	if err := os.WriteFile(path, []byte("sourceURL: https://git.internal/saravus\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if u, err := sourceURL(path); err != nil || u != "https://git.internal/saravus" {
		t.Fatalf("from the file: %q, %v", u, err)
	}
}

func TestLiveReader(t *testing.T) {
	if r, within, err := liveReader("", time.Second); r != nil || within != 0 || err != nil {
		t.Fatalf("without a file: %v %v %v", r, within, err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "saravus.yaml")
	write := func(name, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("saravus.yaml", "health: {deviations: 2}\n")
	if r, _, err := liveReader(path, time.Second); r != nil || err != nil {
		t.Fatalf("without metrics or a catalog: %v %v", r, err)
	}
	var auth atomic.Value
	lag := answers.Handler("http/lag")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		lag(w, r)
	}))
	t.Cleanup(srv.Close)
	write("metrics-token", "s3cret\n")
	write("saravus.yaml", "metrics:\n  url: "+srv.URL+"\n  tokenFile: "+filepath.Join(dir, "metrics-token")+
		"\n  timeout: 2s\n  topics: {lag: 'lag'}\ncatalog:\n  url: https://catalog.internal\n  timeout: 7s\n")
	r, within, err := liveReader(path, time.Second)
	if err != nil || r == nil || within != 7*time.Second {
		t.Fatalf("with both: %v, within %v, %v", r, within, err)
	}
	if a := r.Lag(context.Background(), nil, "ingest-orders", ""); a.Err != nil || len(a.Series) != 1 || auth.Load() != "Bearer s3cret" {
		t.Fatalf("lag %+v with %q", a, auth.Load())
	}
}

func TestWebLogin(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	if m, err := webLogin("", log); m != nil || err != nil {
		t.Fatalf("without a file: %v %v", m, err)
	}
	path := filepath.Join(t.TempDir(), "saravus.yaml")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const read = "metrics: {url: 'https://metrics.internal'}\ncatalog: {url: 'https://catalog.internal'}\n"
	write(read)
	if m, err := webLogin(path, log); m != nil || err != nil {
		t.Fatalf("without a login: %v %v", m, err)
	}
	if r, _, err := liveReader(path, time.Second); r == nil || err != nil {
		t.Fatalf("live state without a login: %v %v", r, err)
	}
	const login = "ownership: {people: [{match: /team-(.+), team: team-$1}]}\n" +
		"login: {issuer: 'https://sso.internal', clientID: saravus, publicURL: 'https://saravus.internal', assertionFile: /nowhere"
	write(read + login + "}\n")
	if m, err := webLogin(path, log); m == nil || err != nil {
		t.Fatalf("with a login: %v %v", m, err)
	}
	// Beside a login it reads as each viewer.
	if r, _, err := liveReader(path, time.Second); r == nil || err != nil {
		t.Fatalf("live state beside a login: %v %v", r, err)
	}
	write(read + login + ", clientSecretFile: /nowhere}\n")
	var out, errb bytes.Buffer
	if code := Execute(context.Background(), []string{"web", "--config", path}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "give one of assertionFile and clientSecretFile") {
		t.Fatalf("web with two credentials: exit %d, stderr %q", code, errb.String())
	}
}

// Beside a login, live state is asked with the viewer's token, exchanged
// for the section's audience; without an audience it is not asked.
func TestBesideALoginLiveStateIsReadAsTheViewer(t *testing.T) {
	p := oidctest.New(t)
	var asked atomic.Int32
	var sent atomic.Value
	lag := answers.Handler("http/lag")
	metrics := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		sent.Store(r.Header.Get("Authorization"))
		lag(w, r)
	}))
	t.Cleanup(metrics.Close)
	web := httptest.NewUnstartedServer(nil)
	t.Cleanup(web.Close)
	public := "http://" + web.Listener.Addr().String()
	path := filepath.Join(t.TempDir(), "saravus.yaml")
	write := func(audience string) {
		t.Helper()
		cfg := "ownership: {people: [{match: /team-(.+), team: team-$1}]}\n" +
			"login: {issuer: '" + p.URL + "', clientID: saravus, publicURL: '" + public + "', assertionFile: '" + p.Login(t, public).AssertionFile + "'}\n" +
			"metrics: {url: '" + metrics.URL + "'" + audience + ", topics: {lag: 'lag'}}\n"
		if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(", audience: metrics, scope: metrics")
	m, err := webLogin(path, slog.New(slog.DiscardHandler))
	if err != nil || m == nil {
		t.Fatalf("login: %v %v", m, err)
	}
	readers := map[string]*live.Reader{}
	for name, audience := range map[string]string{"with": ", audience: metrics, scope: metrics", "without": ""} {
		write(audience)
		r, _, err := liveReader(path, time.Second)
		if err != nil || r == nil {
			t.Fatalf("%s an audience: %v %v", name, r, err)
		}
		readers[name] = r
	}
	mux := http.NewServeMux()
	m.Register(mux)
	mux.HandleFunc("GET /lag", func(w http.ResponseWriter, r *http.Request) {
		v, err := m.Viewer(r.Context())
		if err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		a := readers[r.FormValue("audience")].Lag(r.Context(), v.As, "ingest-orders", "team-sales")
		_, _ = fmt.Fprint(w, len(a.Series), " ", a.Err)
	})
	mux.HandleFunc("GET /", func(http.ResponseWriter, *http.Request) {})
	web.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { mux.ServeHTTP(w, m.Bind(r)) })
	web.Start()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	browser := &http.Client{Jar: jar}
	get := func(path string) string {
		t.Helper()
		res, err := browser.Get(public + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	get("/auth/login")
	if got := get("/lag?audience=with"); got != "1 <nil>" || !strings.HasPrefix(fmt.Sprint(sent.Load()), "Bearer secret-exchanged-metrics-") || p.Exchanges() != 1 {
		t.Fatalf("with an audience: %q, sent %v, %d exchanges", got, sent.Load(), p.Exchanges())
	}
	if got := get("/lag?audience=without"); got != "0 "+live.ErrNoAudience.Error() || asked.Load() != 1 {
		t.Fatalf("without an audience: %q after %d requests", got, asked.Load())
	}
}

// asking is someone logged in, whose token for an audience names the
// audience and the scope it was asked through.
type asking struct{}

func (asking) Key() string { return "https://sso.internal\x00alice" }
func (asking) Token(_ context.Context, audience, scope string) (string, error) {
	return "token-for-" + audience + "-through-" + scope, nil
}

// Beside a login, the catalog is asked with the viewer's token exchanged
// for the catalog section's audience.
func TestBesideALoginTheCatalogIsReadAsTheViewer(t *testing.T) {
	var sent atomic.Value
	cfg, table := answers.Handler("catalog/config"), answers.Handler("catalog/table-refs")
	catalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/config" {
			cfg(w, r)
			return
		}
		sent.Store(r.Header.Get("Authorization"))
		table(w, r)
	}))
	t.Cleanup(catalog.Close)
	path := filepath.Join(t.TempDir(), "saravus.yaml")
	cfgYAML := "ownership: {people: [{match: /team-(.+), team: team-$1}]}\n" +
		"login: {issuer: 'http://127.0.0.1:1', clientID: saravus, publicURL: 'http://127.0.0.1:2', clientSecretFile: /nowhere}\n" +
		"catalog: {url: '" + catalog.URL + "', warehouse: lake-wh, audience: catalog, scope: catalog-read, tables: [{match: '.*/(\\w+)\\.(\\w+)', namespace: '$1', table: '$2'}]}\n"
	if err := os.WriteFile(path, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	r, _, err := liveReader(path, time.Second)
	if err != nil || r == nil {
		t.Fatalf("live state beside a login: %v %v", r, err)
	}
	ref := lineage.Ref{Namespace: "iceberg://polaris.internal/ingest", Name: "ingest.orders"}
	if s := r.Table(context.Background(), asking{}, ref); s.Err != nil || !s.Found || sent.Load() != "Bearer token-for-catalog-through-catalog-read" {
		t.Fatalf("table %+v, sent %v", s, sent.Load())
	}
}
