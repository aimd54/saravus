// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
