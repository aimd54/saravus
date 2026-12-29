// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package intake_test

import (
	"context"
	"io"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/alias"
	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/intake"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

// blocks are the fenced blocks of a Markdown file in one language, in order.
func blocks(t *testing.T, name, language string) []string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range regexp.MustCompile("(?ms)^```"+language+"\n(.*?)^```$").FindAllStringSubmatch(string(b), -1) {
		out = append(out, m[1])
	}
	return out
}

// curl does what the guide's curl command says, with intake's own address and
// a real token in place of the guide's.
func (r *rig) curl(t *testing.T, command, token, body string) (int, string) {
	t.Helper()
	const host, file = "https://saravus-intake.internal", "$(cat /var/run/secrets/saravus/token)"
	for _, part := range []string{host, file, "--data-binary @event.json"} {
		if strings.Count(command, part) != 1 {
			t.Fatalf("the command does not hold %q once:\n%s", part, command)
		}
	}
	route := regexp.MustCompile(regexp.QuoteMeta(host) + `(\S*)`).FindStringSubmatch(command)[1]
	// curl posts what --data-binary gives it.
	req, err := http.NewRequest(http.MethodPost, r.url+route, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range regexp.MustCompile(`-H (?:"([^"]*)"|'([^']*)')`).FindAllStringSubmatch(command, -1) {
		name, value, _ := strings.Cut(h[1]+h[2], ": ")
		req.Header.Set(name, strings.ReplaceAll(value, file, token))
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, strings.TrimSpace(string(b))
}

// The events of docs/sending-events.md, sent as its command sends them, leave
// the job, the datasets and the runs that the page describes.
func TestTheGuidesEvents(t *testing.T) {
	const guide = "../../docs/sending-events.md"
	c, err := config.Load("../../docs/saravus.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t, func(o *intake.Options) {
		if o.Aliases, err = alias.Compile(c.Datasets.Aliases); err != nil {
			t.Fatal(err)
		}
	})
	events, commands := blocks(t, guide, "json"), blocks(t, guide, "sh")
	if len(events) != 3 || len(commands) == 0 {
		t.Fatalf("%d events and %d commands in the guide, want 3 and at least 1", len(events), len(commands))
	}
	send := func(event, status string) {
		t.Helper()
		code, answer := r.curl(t, commands[0], r.token(t, "team-sales"), event)
		if code != http.StatusOK || answer != `{"status":"`+status+`"}` {
			t.Fatalf("%d %s, want 200 %s, for\n%s", code, answer, status, event)
		}
	}

	job := lineage.Ref{Namespace: "team-sales", Name: "load_customers"}
	type row struct {
		ID, Parent, Error string
		ParentJob         lineage.Ref
		Outcome           store.Outcome
		Rows              int64
	}
	recorded := func() (jobs []store.JobClaim, teams map[string]string, runs []row) {
		t.Helper()
		g := graph(t, r.st)
		teams = map[string]string{}
		for _, j := range g.Jobs {
			jobs = append(jobs, store.JobClaim{Ref: j.Ref, Kind: j.Kind, Integration: j.Integration})
			teams[j.String()] = j.Team
		}
		for _, d := range g.Datasets {
			teams[d.String()] = d.Team
		}
		want := []string{"load_customers reads postgres://crm.internal:5432/crm.public.customers", "load_customers writes iceberg://lakehouse/lake.gold.customers"}
		if got := edgeNames(g); !reflect.DeepEqual(got, want) {
			t.Errorf("edges %q, want %q", got, want)
		}
		rs, err := r.st.Runs(context.Background(), job, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range rs {
			w := row{ID: run.ID, Parent: run.Parent, Error: run.Error, ParentJob: run.ParentJob, Outcome: run.Outcome}
			if run.Rows != nil {
				w.Rows = *run.Rows
			}
			runs = append(runs, w)
		}
		return jobs, teams, runs
	}
	wantTeams := map[string]string{
		"team-sales/load_customers":                         "team-sales",
		"postgres://crm.internal:5432/crm.public.customers": "unowned",
		"iceberg://lakehouse/lake.gold.customers":           "team-sales",
	}
	first := row{ID: "01a2a5cb-93c0-7c1e-9d53-2f6a1b0c8e11", Outcome: store.Completed}

	send(events[0], "stored")
	jobs, teams, runs := recorded()
	if want := []store.JobClaim{{Ref: job, Kind: store.Batch}}; !reflect.DeepEqual(jobs, want) {
		t.Errorf("jobs %+v, want %+v", jobs, want)
	}
	if !reflect.DeepEqual(teams, wantTeams) {
		t.Errorf("teams %v, want %v", teams, wantTeams)
	}
	if want := []row{first}; !reflect.DeepEqual(runs, want) {
		t.Errorf("runs %+v, want %+v", runs, want)
	}
	send(events[0], "duplicate")

	send(events[1], "stored")
	send(events[2], "stored")
	jobs, teams, runs = recorded()
	if want := []store.JobClaim{{Ref: job, Kind: store.Batch, Integration: "LOADER"}}; !reflect.DeepEqual(jobs, want) {
		t.Errorf("jobs %+v, want %+v", jobs, want)
	}
	if !reflect.DeepEqual(teams, wantTeams) {
		t.Errorf("teams %v, want %v", teams, wantTeams)
	}
	if want := []row{
		{ID: "01a2b014-7b30-7b6d-9c17-7d2e0f8a4b44", Outcome: store.Failed, Error: "crm.internal: connection refused"},
		{ID: "01a2aaf1-e020-7f02-8a64-5b1c9e7d3a22", Outcome: store.Completed, Rows: 48210,
			Parent: "01a2aaed-2d00-7a4b-b2d8-3e9f60a1c733", ParentJob: lineage.Ref{Namespace: "team-sales", Name: "nightly"}},
		first,
	}; !reflect.DeepEqual(runs, want) {
		t.Errorf("runs %+v, want %+v", runs, want)
	}
}
