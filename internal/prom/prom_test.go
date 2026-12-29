// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package prom_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/fixtures/answers"
	"github.com/aimd54/saravus/internal/prom"
	"github.com/aimd54/saravus/internal/token"
)

func client(t *testing.T, h http.Handler, opts prom.Options) *prom.Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := prom.New(srv.URL, opts)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestASeriesIsReadWithItsLabelsAndValue(t *testing.T) {
	c := client(t, answers.Handler("http/checkpoint-age"), prom.Options{})
	got, err := c.Query(context.Background(), "age")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Labels["stream_job"] != "ingest_orders" || got[0].Value != 10.865000009536743 {
		t.Fatalf("Query() = %+v; want one series for ingest_orders at 10.865", got)
	}
}

func TestEverySeriesOfAnAnswerIsKept(t *testing.T) {
	c := client(t, answers.Handler("http/alerts"), prom.Options{})
	got, err := c.Query(context.Background(), "ALERTS")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range got {
		names = append(names, s.Labels["alertname"]+"/"+s.Labels["alertstate"])
	}
	if strings.Join(names, " ") != "StreamCheckpointed/firing StreamStillCheckpointed/pending" {
		t.Fatalf("Query() names %v", names)
	}
}

// An answer with no series is neither an error nor a zero.
func TestNoSeriesIsAnEmptyAnswerNotAnErrorOrAZero(t *testing.T) {
	c := client(t, answers.Handler("http/nothing"), prom.Options{})
	got, err := c.Query(context.Background(), "nothing")
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("Query() = %#v, %v; want an empty, non-nil answer", got, err)
	}
}

func TestTheQueryAndTheTokenAreSent(t *testing.T) {
	var query, auth string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		query, auth = r.Form.Get("query"), r.Header.Get("Authorization")
		answers.Handler("http/nothing")(w, r)
	})
	src := func(context.Context) (string, error) { return "t0k3n", nil }
	c := client(t, h, prom.Options{Token: src})
	if _, err := c.Query(context.Background(), `up{job="a b"}`); err != nil {
		t.Fatal(err)
	}
	if query != `up{job="a b"}` || auth != "Bearer t0k3n" {
		t.Fatalf("sent query %q with %q", query, auth)
	}
	c = client(t, h, prom.Options{Token: token.None})
	if _, err := c.Query(context.Background(), "up"); err != nil || auth != "" {
		t.Fatalf("without a token: %v, Authorization %q", err, auth)
	}
}

func TestABadQueryReportsTheAPIsError(t *testing.T) {
	c := client(t, answers.Handler("http/refused"), prom.Options{})
	_, err := c.Query(context.Background(), "sum by (")
	if err == nil || !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), "unexpected token") {
		t.Fatalf("Query() error %v; want the status and the API's message", err)
	}
}

// A refused token comes with an empty body.
func TestARefusalNeedsNoBody(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
		_, err := client(t, h, prom.Options{}).Query(context.Background(), "up")
		if !errors.Is(err, prom.ErrRefused) {
			t.Errorf("status %d: error %v; want ErrRefused", status, err)
		}
	}
}

func TestAServerErrorWithoutJSONIsReported(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "upstream down", http.StatusBadGateway) })
	_, err := client(t, h, prom.Options{}).Query(context.Background(), "up")
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("Query() error %v; want the status", err)
	}
}

func TestATokenThatCannotBeReadStopsTheQuery(t *testing.T) {
	asked := false
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true })
	src := func(context.Context) (string, error) { return "", errors.New("no token file") }
	_, err := client(t, h, prom.Options{Token: src}).Query(context.Background(), "up")
	if err == nil || !strings.Contains(err.Error(), "no token file") || asked {
		t.Fatalf("Query() error %v, asked %v; want the token's error before asking", err, asked)
	}
}

func TestASlowAnswerTimesOut(t *testing.T) {
	// A POST's cancellation reaches the handler only once its body is read.
	h := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})
	start := time.Now()
	_, err := client(t, h, prom.Options{Timeout: 50 * time.Millisecond}).Query(context.Background(), "up")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatalf("Query() error %v after %v; want a deadline", err, time.Since(start))
	}
}

func TestAnAnswerOverTheLimitIsRefused(t *testing.T) {
	c := client(t, answers.Handler("http/names"), prom.Options{MaxBytes: 1024})
	if _, err := c.Query(context.Background(), "names"); !errors.Is(err, prom.ErrTooLarge) {
		t.Fatalf("Query() error %v; want ErrTooLarge", err)
	}
}

func TestOnlyAVectorIsRead(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"scalar","result":[1797523112,"1"]}}`))
	})
	if _, err := client(t, h, prom.Options{}).Query(context.Background(), "1"); err == nil || !strings.Contains(err.Error(), "scalar") {
		t.Fatalf("Query() error %v; want the result type named", err)
	}
}

func TestOnlyHTTPSOrThisMachine(t *testing.T) {
	for url, ok := range map[string]bool{
		"https://metrics.internal": true, "http://127.0.0.1:8428": true, "http://localhost:8428": true,
		"http://metrics.internal": false, "metrics.internal": false,
	} {
		if _, err := prom.New(url, prom.Options{}); (err == nil) != ok {
			t.Errorf("New(%q) error %v; want accepted %v", url, err, ok)
		}
	}
}

func TestATokenGivenWithTheQuestionIsSent(t *testing.T) {
	var sent atomic.Value
	var n atomic.Int32
	lag := answers.Handler("http/lag")
	c := client(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		sent.Store(r.Header.Get("Authorization"))
		lag(w, r)
	}), prom.Options{Token: func(context.Context) (string, error) { return "the-clients", nil }})
	viewers := func(context.Context) (string, error) { return "the-viewers", nil }
	if _, err := c.QueryAs(context.Background(), viewers, "lag"); err != nil || sent.Load() != "Bearer the-viewers" {
		t.Fatalf("as the viewer: %v, sent %v", err, sent.Load())
	}
	if _, err := c.Query(context.Background(), "lag"); err != nil || sent.Load() != "Bearer the-clients" {
		t.Fatalf("as the client: %v, sent %v", err, sent.Load())
	}
	none := func(context.Context) (string, error) { return "", errors.New("no token for metrics") }
	if _, err := c.QueryAs(context.Background(), none, "lag"); err == nil || err.Error() != "no token for metrics" || n.Load() != 2 {
		t.Fatalf("without a token: %v after %d requests", err, n.Load())
	}
}
