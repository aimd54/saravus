// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package live_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/fixtures/answers"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/live"
	"github.com/aimd54/saravus/internal/prom"
)

// recorded answers each query the recording asked with what it got, and
// any other with an error.
func recorded(t *testing.T, byQuery map[string]string) *prom.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		name, ok := byQuery[r.Form.Get("query")]
		if !ok {
			http.Error(w, "unexpected query "+r.Form.Get("query"), http.StatusBadRequest)
			return
		}
		answers.Handler("http/"+name)(w, r)
	}))
	t.Cleanup(srv.Close)
	c, err := prom.New(srv.URL, prom.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var streams = config.Streams{
	CheckpointAge: `age{stream_job="{{job.metricName}}"}`,
	Alerts:        `ALERTS{alertstate="firing", stream_job="{{job.metricName}}"}`,
	Numbers:       []config.Query{{Label: "restarts", Query: `restarts{stream_job="{{job.metricName}}"}`}},
}

func TestAStreamIsAskedByItsMetricName(t *testing.T) {
	c := recorded(t, map[string]string{
		`age{stream_job="ingest_orders"}`:                         "checkpoint-age",
		`ALERTS{alertstate="firing", stream_job="ingest_orders"}`: "alerts-by-metric-name",
		`restarts{stream_job="ingest_orders"}`:                    "restarts",
	})
	m := live.NewMetrics(c, config.Metrics{Streams: streams})
	a, numbers := m.Stream(context.Background(), nil, "ingest-orders", "team-ingest")
	if !a.CheckpointAge.Asked || a.CheckpointAge.Err != nil || len(a.CheckpointAge.Series) != 1 || a.CheckpointAge.Series[0].Value != 10.865000009536743 {
		t.Fatalf("checkpoint age %+v", a.CheckpointAge)
	}
	if a.Alerts.Err != nil || len(a.Alerts.Series) != 1 || a.Alerts.Series[0].Name != "StreamCheckpointed" {
		t.Fatalf("alerts %+v", a.Alerts)
	}
	if len(numbers) != 1 || numbers[0] != (journey.Number{Label: "restarts", Value: "0"}) {
		t.Fatalf("numbers %+v", numbers)
	}
}

// Queried by its lineage name, the API answers with no series, as it does
// for a healthy job without alerts.
func TestTheLineageNameFindsNoSeries(t *testing.T) {
	c := recorded(t, map[string]string{`ALERTS{alertstate="firing", stream_job="ingest-orders"}`: "alerts-by-job-name"})
	m := live.NewMetrics(c, config.Metrics{Streams: config.Streams{Alerts: `ALERTS{alertstate="firing", stream_job="{{job.name}}"}`}})
	a, _ := m.Stream(context.Background(), nil, "ingest-orders", "")
	if a.CheckpointAge.Asked || !a.Alerts.Asked || a.Alerts.Err != nil || a.Alerts.Series == nil || len(a.Alerts.Series) != 0 {
		t.Fatalf("answers %+v", a)
	}
}

func TestOnlyFiringAlertsCount(t *testing.T) {
	c := recorded(t, map[string]string{"ALERTS": "alerts"})
	m := live.NewMetrics(c, config.Metrics{Streams: config.Streams{Alerts: "ALERTS"}})
	a, _ := m.Stream(context.Background(), nil, "ingest-orders", "")
	if len(a.Alerts.Series) != 1 || a.Alerts.Series[0].Name != "StreamCheckpointed" {
		t.Fatalf("alerts %+v; want the firing one only", a.Alerts)
	}
}

func TestAFailureIsCarriedInTheAnswer(t *testing.T) {
	c := recorded(t, map[string]string{"lag": "refused"})
	m := live.NewMetrics(c, config.Metrics{Topics: config.Topics{Lag: "lag"}, Streams: config.Streams{Numbers: streams.Numbers}})
	a := m.Lag(context.Background(), nil, "ingest-orders", "")
	if !a.Asked || a.Err == nil || !strings.Contains(a.Err.Error(), "400") {
		t.Fatalf("lag %+v", a)
	}
	_, numbers := m.Stream(context.Background(), nil, "ingest-orders", "")
	if len(numbers) != 1 || !strings.HasPrefix(numbers[0].Value, "unavailable") {
		t.Fatalf("numbers %+v", numbers)
	}
}

func TestNothingIsAskedWithoutAClient(t *testing.T) {
	m := live.NewMetrics(nil, config.Metrics{Streams: streams, Topics: config.Topics{Lag: "lag"}})
	a, numbers := m.Stream(context.Background(), nil, "ingest-orders", "")
	if a.CheckpointAge.Asked || a.Alerts.Asked || numbers != nil || m.Lag(context.Background(), nil, "x", "").Asked {
		t.Fatalf("asked %+v %+v", a, numbers)
	}
}
