// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package metrics_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"golang.org/x/time/rate"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/fixtures/recorded"
	"github.com/aimd54/saravus/internal/intake"
	"github.com/aimd54/saravus/internal/metrics"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/sender"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
)

type anyone struct{}

func (anyone) Verify(context.Context, string) (sender.Sender, error) {
	return sender.Sender{Issuer: "https://issuer.internal", Subject: "bench", Kind: sender.Workload, Namespace: "team-sales"}, nil
}

// instant stores nothing, so that what is left is intake's own work.
type instant struct{ *fakePG }

func (instant) Record(context.Context, store.Record) (bool, error) { return true, nil }

// BenchmarkEvent times one event through intake, without the network, the
// token's check or the store.
func BenchmarkEvent(b *testing.B) {
	body, err := recorded.Body(os.DirFS("../fixtures/recorded"), "0007-spark")
	if err != nil {
		b.Fatal(err)
	}
	owners, err := owner.Compile(config.Ownership{Workloads: []config.Pattern{{Match: "^(team-.+)$", Team: "$1"}}})
	if err != nil {
		b.Fatal(err)
	}
	for _, name := range []string{"off", "on"} {
		b.Run(name, func(b *testing.B) {
			var m *metrics.Metrics
			if name == "on" {
				m = metrics.New("intake")
			}
			st := m.Recording(b.Context(), instant{&fakePG{Store: memory.New()}})
			h := intake.New(intake.Options{Verifier: anyone{}, Owners: owners, Store: st, Log: slog.New(slog.DiscardHandler),
				MaxBytes: 1 << 20, Rate: rate.Inf, Burst: 1, Count: m.Intake()})
			b.ReportAllocs()
			for b.Loop() {
				r := httptest.NewRequest(http.MethodPost, "/api/v1/lineage", bytes.NewReader(body))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Authorization", "Bearer x")
				w := httptest.NewRecorder()
				if h.ServeHTTP(w, r); w.Code != http.StatusOK {
					b.Fatalf("%d %s", w.Code, w.Body)
				}
			}
		})
	}
}
