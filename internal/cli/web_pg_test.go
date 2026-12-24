// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

//go:build postgres

package cli

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aimd54/saravus/internal/oidc/oidctest"
	"github.com/aimd54/saravus/internal/store/postgres"
	"github.com/aimd54/saravus/internal/store/postgres/pgtest"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
)

func fetch(t *testing.T, url string) (int, string) {
	t.Helper()
	res, err := http.Get(url)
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

func TestWebServesRecordedJourneysAndSaysWhenTheStoreGoes(t *testing.T) {
	db := pgtest.NewDB(t)
	t.Setenv("SARAVUS_DATABASE_URL", db)
	st, err := postgres.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, r := range storetest.Sales() {
		if _, err := st.Record(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()
	// The history is of 2026-11, and is drawn whole only while its edges
	// have not faded, which the file decides.
	cfgPath := filepath.Join(t.TempDir(), "saravus.yaml")
	if err := os.WriteFile(cfgPath, []byte("health: {fadeAfter: 876000h}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	url := start(t, "web", "--addr", "127.0.0.1:0", "--config", cfgPath)
	dash := storesrc.JobID(storetest.Dash)
	if code, body := fetch(t, url+"/api/v1/journeys"); code != http.StatusOK || !strings.Contains(body, `"id":"`+dash+`"`) {
		t.Fatalf("summaries: %d %s", code, body)
	}
	if code, body := fetch(t, url+"/api/v1/journeys/"+dash+"?depth=5"); code != http.StatusOK || strings.Count(body, `"role":`) != 6 {
		t.Fatalf("journey: %d %s", code, body)
	}
	daily := storesrc.JobID(storetest.Spark)
	if code, body := fetch(t, url+"/api/v1/hops/"+daily+"/history"); code != http.StatusOK || !strings.Contains(body, `"runs":`) {
		t.Fatalf("history: %d %s", code, body)
	}
	if code, _ := fetch(t, url+"/readyz"); code != http.StatusOK {
		t.Fatalf("readyz: %d", code)
	}
	cfg, err := pgx.ParseConfig(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pgtest.Admin(t).Exec(context.Background(), "DROP DATABASE "+cfg.Database+" WITH (FORCE)"); err != nil {
		t.Fatal(err)
	}
	// Every read path answers 503 once the store is gone, none from an
	// earlier answer.
	for _, path := range []string{"/api/v1/journeys", "/api/v1/journeys/" + dash, "/api/v1/hops/" + daily + "/history"} {
		if code, body := fetch(t, url+path); code != http.StatusServiceUnavailable || !strings.Contains(body, "the store cannot be reached") {
			t.Fatalf("%s with the store gone: %d %s", path, code, body)
		}
	}
	if code, _ := fetch(t, url+"/readyz"); code != http.StatusServiceUnavailable {
		t.Fatalf("readyz with the store gone: %d", code)
	}
}

// An open journey follows what another process records, and ends saying so
// when the store goes, both well before the next refresh.
func TestAnOpenJourneyFollowsWhatIsRecorded(t *testing.T) {
	db := pgtest.NewDB(t)
	t.Setenv("SARAVUS_DATABASE_URL", db)
	st, err := openStore(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rs := storetest.Sales()
	if _, err := st.Record(context.Background(), rs[0]); err != nil {
		t.Fatal(err)
	}
	url := start(t, "web", "--addr", "127.0.0.1:0", "--refresh", "1h", "--config", writeConfig(t, "health: {fadeAfter: 876000h}\n"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url+"/api/v1/journeys/"+storesrc.DatasetID(storetest.Ingest)+"/live?direction=both", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	lines := bufio.NewScanner(res.Body)
	lines.Buffer(nil, 1<<20)
	next := func(event string) string {
		t.Helper()
		for lines.Scan() {
			if lines.Text() == "event: "+event && lines.Scan() {
				return lines.Text()
			}
		}
		t.Fatalf("no %s event: %v", event, lines.Err())
		return ""
	}
	daily := `"id":"` + storesrc.JobID(storetest.Spark) + `"`
	if j := next("journey"); strings.Contains(j, daily) {
		t.Fatalf("the job is drawn before it is recorded: %s", j)
	}
	if _, err := st.Record(context.Background(), rs[2]); err != nil {
		t.Fatal(err)
	}
	if j := next("journey"); !strings.Contains(j, daily) {
		t.Fatalf("the recorded job is not drawn: %s", j)
	}
	cfg, err := pgx.ParseConfig(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pgtest.Admin(t).Exec(ctx, "DROP DATABASE "+cfg.Database+" WITH (FORCE)"); err != nil {
		t.Fatal(err)
	}
	if f := next("failed"); !strings.Contains(f, `"status":503`) {
		t.Fatalf("the stream ended with %s", f)
	}
}

func writeConfig(t *testing.T, text string) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "saravus.yaml")
	if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestWebWithALoginServesNothingWithoutASession(t *testing.T) {
	t.Setenv("SARAVUS_DATABASE_URL", pgtest.NewDB(t))
	p := oidctest.New(t)
	l := p.Login(t, "https://saravus.internal")
	cfgPath := filepath.Join(t.TempDir(), "saravus.yaml")
	if err := os.WriteFile(cfgPath, []byte("ownership: {people: [{match: /team-(.+), team: team-$1}]}\nlogin: {issuer: '"+l.Issuer+
		"', clientID: saravus, publicURL: '"+l.PublicURL+"', assertionFile: '"+l.AssertionFile+"'}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	url := start(t, "web", "--addr", "127.0.0.1:0", "--config", cfgPath)
	if code, body := fetch(t, url+"/api/v1/journeys"); code != http.StatusUnauthorized {
		t.Fatalf("journeys: %d %s", code, body)
	}
	if code, _ := fetch(t, url+"/healthz"); code != http.StatusOK {
		t.Fatalf("healthz: %d", code)
	}
}
