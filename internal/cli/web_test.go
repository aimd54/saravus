// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/fixtures/answers"
	"github.com/aimd54/saravus/internal/health"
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
	if a := r.Lag(context.Background(), "ingest-orders", ""); a.Err != nil || len(a.Series) != 1 || auth.Load() != "Bearer s3cret" {
		t.Fatalf("lag %+v with %q", a, auth.Load())
	}
}
