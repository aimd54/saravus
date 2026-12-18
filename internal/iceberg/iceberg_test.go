// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package iceberg_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/fixtures/answers"
	"github.com/aimd54/saravus/internal/iceberg"
)

// catalog serves the recorded configuration at /v1/config and table at
// every other path, and keeps each request's URI and token.
type catalog struct {
	mu      sync.Mutex
	asked   []string
	tokens  []string
	config  http.HandlerFunc
	table   http.HandlerFunc
	configs int
}

func (c *catalog) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.asked = append(c.asked, r.RequestURI)
	c.tokens = append(c.tokens, r.Header.Get("Authorization"))
	isConfig := r.URL.Path == "/v1/config"
	if isConfig {
		c.configs++
	}
	c.mu.Unlock()
	if isConfig {
		c.config(w, r)
		return
	}
	c.table(w, r)
}

func serve(t *testing.T, table string, opts iceberg.Options) (*iceberg.Client, *catalog) {
	t.Helper()
	cat := &catalog{config: answers.Handler("catalog/config"), table: answers.Handler(table)}
	srv := httptest.NewServer(cat)
	t.Cleanup(srv.Close)
	c, err := iceberg.New(srv.URL, "lake-wh", opts)
	if err != nil {
		t.Fatal(err)
	}
	return c, cat
}

func body(status int, s string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, s)
	}
}

func TestTheCurrentSnapshotIsRead(t *testing.T) {
	c, _ := serve(t, "catalog/table-refs", iceberg.Options{})
	got, err := c.Table(context.Background(), []string{"ingest"}, "orders")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Found || got.Current == nil {
		t.Fatalf("Table() = %+v; want a found table with a current snapshot", got)
	}
	s := *got.Current
	if !s.At.Equal(time.UnixMilli(1797523111296)) || s.Operation != "append" || s.Engine != "flink" ||
		s.FlinkJobID != "04fd7a1e876d8e562781f8819aba2641" {
		t.Fatalf("Current = %+v", s)
	}
	if s.AddedRecords == nil || *s.AddedRecords != 1 || s.TotalRecords == nil || *s.TotalRecords != 120 {
		t.Fatalf("Current records = %v, %v; want 1 and 120", s.AddedRecords, s.TotalRecords)
	}
}

// Read whole, the answer lists all 25 snapshots, the current one last.
func TestTheCurrentSnapshotIsFoundAmongAll(t *testing.T) {
	c, _ := serve(t, "catalog/table-all", iceberg.Options{})
	got, err := c.Table(context.Background(), []string{"ingest"}, "orders")
	if err != nil {
		t.Fatal(err)
	}
	if got.Current == nil || !got.Current.At.Equal(time.UnixMilli(1797523111296)) {
		t.Fatalf("Current = %+v; want the write at 1797523111296", got.Current)
	}
}

func TestEveryWriteInTheLogIsKeptInOrder(t *testing.T) {
	c, _ := serve(t, "catalog/table-refs", iceberg.Options{})
	got, err := c.Table(context.Background(), []string{"ingest"}, "orders")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Log) != 25 || !got.Log[0].Equal(time.UnixMilli(1797522991691)) ||
		!got.Log[24].Equal(time.UnixMilli(1797523111296)) {
		t.Fatalf("Log has %d times, from %v to %v", len(got.Log), first(got.Log), last(got.Log))
	}
}

func first(ts []time.Time) time.Time {
	if len(ts) == 0 {
		return time.Time{}
	}
	return ts[0]
}

func last(ts []time.Time) time.Time {
	if len(ts) == 0 {
		return time.Time{}
	}
	return ts[len(ts)-1]
}

// The prefix and the separator come from the catalog; the separator is
// already escaped, so it goes into the path as given.
func TestThePrefixAndTheSeparatorAreUsedAsGiven(t *testing.T) {
	c, cat := serve(t, "catalog/table-refs", iceberg.Options{})
	if _, err := c.Table(context.Background(), []string{"ingest", "raw zone"}, "orders/v2"); err != nil {
		t.Fatal(err)
	}
	want := "/v1/config?warehouse=lake-wh " +
		"/v1/lake/namespaces/ingest%1Fraw%20zone/tables/orders%2Fv2?snapshots=refs"
	if got := strings.Join(cat.asked, " "); got != want {
		t.Fatalf("asked %s\nwant  %s", got, want)
	}
}

// A setting in overrides wins over the same one in defaults; without
// either, the prefix is empty and the separator is the spec's.
func TestOverridesWinOverDefaults(t *testing.T) {
	for cfg, want := range map[string]string{
		`{"defaults":{"prefix":"old","namespace-separator":"."},"overrides":{"prefix":"lake","namespace-separator":"%2E"}}`: "/v1/lake/namespaces/a%2Eb/tables/t?snapshots=refs",
		`{"defaults":{"prefix":"lake"},"overrides":{}}`:                                                                     "/v1/lake/namespaces/a%1Fb/tables/t?snapshots=refs",
		`{}`: "/v1/namespaces/a%1Fb/tables/t?snapshots=refs",
	} {
		c, cat := serve(t, "catalog/table-refs", iceberg.Options{})
		cat.config = body(http.StatusOK, cfg)
		if _, err := c.Table(context.Background(), []string{"a", "b"}, "t"); err != nil {
			t.Fatal(err)
		}
		if got := cat.asked[len(cat.asked)-1]; got != want {
			t.Errorf("with %s asked %s; want %s", cfg, got, want)
		}
	}
}

func TestTheConfigurationIsAskedOnce(t *testing.T) {
	c, cat := serve(t, "catalog/table-refs", iceberg.Options{})
	for range 3 {
		if _, err := c.Table(context.Background(), []string{"ingest"}, "orders"); err != nil {
			t.Fatal(err)
		}
	}
	if cat.configs != 1 {
		t.Fatalf("the configuration was asked %d times; want 1", cat.configs)
	}
}

func TestAConfigurationThatFailedIsAskedAgain(t *testing.T) {
	c, cat := serve(t, "catalog/table-refs", iceberg.Options{})
	cat.config = body(http.StatusServiceUnavailable, `{"error":{"message":"starting","type":"ServiceUnavailableException","code":503}}`)
	if _, err := c.Table(context.Background(), []string{"ingest"}, "orders"); err == nil {
		t.Fatal("Table() with the configuration unavailable returned no error")
	}
	cat.config = answers.Handler("catalog/config")
	if _, err := c.Table(context.Background(), []string{"ingest"}, "orders"); err != nil {
		t.Fatalf("Table() once the configuration answers: %v", err)
	}
	if cat.configs != 2 {
		t.Fatalf("the configuration was asked %d times; want 2", cat.configs)
	}
}

func TestAMissingTableIsErrNoTable(t *testing.T) {
	c, _ := serve(t, "catalog/table-missing", iceberg.Options{})
	got, err := c.Table(context.Background(), []string{"ingest"}, "nothing")
	if !errors.Is(err, iceberg.ErrNoTable) || got.Found {
		t.Fatalf("Table() = %+v, %v; want ErrNoTable", got, err)
	}
}

// Another 404, such as a missing namespace, is an error with the catalog's
// words, not a missing table.
func TestAnotherErrorGivesTheStatusAndTheCatalogsMessage(t *testing.T) {
	c, cat := serve(t, "catalog/table-refs", iceberg.Options{})
	cat.table = body(http.StatusNotFound, `{"error":{"message":"Namespace does not exist: nowhere","type":"NoSuchNamespaceException","code":404}}`)
	_, err := c.Table(context.Background(), []string{"nowhere"}, "orders")
	if err == nil || errors.Is(err, iceberg.ErrNoTable) ||
		!strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "Namespace does not exist: nowhere") {
		t.Fatalf("Table() error = %v; want the 404 and the catalog's message", err)
	}
}

// Only a 404 says the table is missing: a server error naming the same
// exception is the catalog failing.
func TestAServerErrorNamingAMissingTableIsNotErrNoTable(t *testing.T) {
	c, cat := serve(t, "catalog/table-refs", iceberg.Options{})
	cat.table = body(http.StatusInternalServerError, `{"error":{"message":"metadata unreadable","type":"NoSuchTableException","code":500}}`)
	_, err := c.Table(context.Background(), []string{"ingest"}, "orders")
	if err == nil || errors.Is(err, iceberg.ErrNoTable) || !strings.Contains(err.Error(), "500") {
		t.Fatalf("Table() error = %v; want the 500, not ErrNoTable", err)
	}
}

func TestAnErrorWithoutABodyGivesTheStatus(t *testing.T) {
	c, cat := serve(t, "catalog/table-refs", iceberg.Options{})
	cat.table = body(http.StatusBadGateway, "")
	_, err := c.Table(context.Background(), []string{"ingest"}, "orders")
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("Table() error = %v; want the 502", err)
	}
}

func TestARefusedTokenIsErrRefused(t *testing.T) {
	c, _ := serve(t, "catalog/table-refused", iceberg.Options{})
	_, err := c.Table(context.Background(), []string{"ingest"}, "orders")
	if !errors.Is(err, iceberg.ErrRefused) {
		t.Fatalf("Table() error = %v; want ErrRefused", err)
	}
}

func TestARefusedConfigurationIsErrRefused(t *testing.T) {
	c, cat := serve(t, "catalog/table-refs", iceberg.Options{})
	cat.config = answers.Handler("catalog/table-anonymous")
	_, err := c.Table(context.Background(), []string{"ingest"}, "orders")
	if !errors.Is(err, iceberg.ErrRefused) {
		t.Fatalf("Table() error = %v; want ErrRefused", err)
	}
}

func TestAForbiddenRequestIsErrRefused(t *testing.T) {
	c, cat := serve(t, "catalog/table-refs", iceberg.Options{})
	cat.table = body(http.StatusForbidden, "")
	_, err := c.Table(context.Background(), []string{"ingest"}, "orders")
	if !errors.Is(err, iceberg.ErrRefused) {
		t.Fatalf("Table() error = %v; want ErrRefused", err)
	}
}

func TestTheTokenIsSentWithEveryRequest(t *testing.T) {
	src := func(context.Context) (string, error) { return "t0k3n", nil }
	c, cat := serve(t, "catalog/table-refs", iceberg.Options{Token: src})
	if _, err := c.Table(context.Background(), []string{"ingest"}, "orders"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cat.tokens, ","); got != "Bearer t0k3n,Bearer t0k3n" {
		t.Fatalf("sent %q", got)
	}
}

func TestNoTokenSendsNoHeader(t *testing.T) {
	c, cat := serve(t, "catalog/table-refs", iceberg.Options{})
	if _, err := c.Table(context.Background(), []string{"ingest"}, "orders"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cat.tokens, ","); got != "," {
		t.Fatalf("sent %q; want no Authorization header", got)
	}
}

func TestATokenThatCannotBeReadIsAnError(t *testing.T) {
	src := func(context.Context) (string, error) { return "", errors.New("no token file") }
	c, cat := serve(t, "catalog/table-refs", iceberg.Options{Token: src})
	_, err := c.Table(context.Background(), []string{"ingest"}, "orders")
	if err == nil || !strings.Contains(err.Error(), "no token file") || len(cat.asked) != 0 {
		t.Fatalf("Table() error = %v after %d requests; want the token's error and none", err, len(cat.asked))
	}
}

// Format 2 omits the current snapshot of a table never written; format 1
// writes -1.
func TestATableNeverWrittenIsFoundWithoutASnapshot(t *testing.T) {
	for name, meta := range map[string]string{
		"absent": `{"metadata":{"format-version":2,"snapshots":[],"snapshot-log":[]}}`,
		"-1":     `{"metadata":{"format-version":1,"current-snapshot-id":-1}}`,
	} {
		t.Run(name, func(t *testing.T) {
			c, cat := serve(t, "catalog/table-refs", iceberg.Options{})
			cat.table = body(http.StatusOK, meta)
			got, err := c.Table(context.Background(), []string{"ingest"}, "orders")
			if err != nil || !got.Found || got.Current != nil || len(got.Log) != 0 {
				t.Fatalf("Table() = %+v, %v; want found, no snapshot, no log", got, err)
			}
		})
	}
}

// A count the summary leaves out is unknown, never zero.
func TestACountMissingFromTheSummaryIsNil(t *testing.T) {
	c, cat := serve(t, "catalog/table-refs", iceberg.Options{})
	cat.table = body(http.StatusOK, `{"metadata":{"current-snapshot-id":7,"snapshots":[
		{"snapshot-id":7,"timestamp-ms":1000,"summary":{"operation":"replace","added-records":"x"}}],
		"snapshot-log":[{"snapshot-id":7,"timestamp-ms":1000}]}}`)
	got, err := c.Table(context.Background(), []string{"ingest"}, "orders")
	if err != nil || got.Current == nil {
		t.Fatalf("Table() = %+v, %v", got, err)
	}
	if got.Current.AddedRecords != nil || got.Current.TotalRecords != nil || got.Current.Operation != "replace" {
		t.Fatalf("Current = %+v; want no counts", *got.Current)
	}
}

// A current snapshot missing from the list is the catalog's error, not a
// table never written.
func TestACurrentSnapshotNotInTheAnswerIsAnError(t *testing.T) {
	c, cat := serve(t, "catalog/table-refs", iceberg.Options{})
	cat.table = body(http.StatusOK, `{"metadata":{"current-snapshot-id":7,"snapshots":[]}}`)
	if got, err := c.Table(context.Background(), []string{"ingest"}, "orders"); err == nil {
		t.Fatalf("Table() = %+v; want an error", got)
	}
}

func TestAnAnswerThatDoesNotDecodeIsAnError(t *testing.T) {
	c, cat := serve(t, "catalog/table-refs", iceberg.Options{})
	cat.table = body(http.StatusOK, `<html>proxy</html>`)
	if got, err := c.Table(context.Background(), []string{"ingest"}, "orders"); err == nil {
		t.Fatalf("Table() = %+v; want an error", got)
	}
}

func TestAnAnswerOverTheLimitIsErrTooLarge(t *testing.T) {
	c, _ := serve(t, "catalog/table-refs", iceberg.Options{MaxBytes: 4096})
	_, err := c.Table(context.Background(), []string{"ingest"}, "orders")
	if !errors.Is(err, iceberg.ErrTooLarge) {
		t.Fatalf("Table() error = %v; want ErrTooLarge", err)
	}
}

func TestASlowCatalogTimesOut(t *testing.T) {
	c, cat := serve(t, "catalog/table-refs", iceberg.Options{Timeout: 50 * time.Millisecond})
	cat.table = func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}
	start := time.Now()
	_, err := c.Table(context.Background(), []string{"ingest"}, "orders")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatalf("Table() error = %v after %v; want a deadline", err, time.Since(start))
	}
}

func TestACatalogOverPlainHTTPElsewhereIsRefused(t *testing.T) {
	for _, base := range []string{"http://catalog.internal:8181/api/catalog", "catalog.internal", ""} {
		if _, err := iceberg.New(base, "lake-wh", iceberg.Options{}); err == nil {
			t.Errorf("New(%q) returned no error", base)
		}
	}
	for _, base := range []string{"https://catalog.internal/api/catalog", "http://127.0.0.1:8181/api/catalog"} {
		if _, err := iceberg.New(base, "lake-wh", iceberg.Options{}); err != nil {
			t.Errorf("New(%q) = %v", base, err)
		}
	}
}
