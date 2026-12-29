// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package listener_test checks what Trino was recorded sending through its
// HTTP event listener (hack/characterize/listener).
package listener_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
)

const harness = "../../../hack/characterize"

func readPins(t *testing.T, name string) map[string]string {
	t.Helper()
	f, err := os.Open(filepath.Join(harness, name))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	pins, err := recorded.ReadPins(f)
	if err != nil {
		t.Fatal(err)
	}
	return pins
}

func TestTheRecordingsMatchTheirManifestAndThePins(t *testing.T) {
	script, err := os.ReadFile(filepath.Join(harness, "listener", "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	used := regexp.MustCompile(`(?m)^USED_PINS="([A-Z_ ]+)"$`).FindSubmatch(script)
	if used == nil {
		t.Fatal("run.sh does not say which pins it uses")
	}
	pins, shared := readPins(t, "listener/pins.env"), readPins(t, "pins.env")
	for name := range strings.FieldsSeq(string(used[1])) {
		if shared[name] == "" {
			t.Errorf("run.sh uses %s, which pins.env does not set", name)
		}
		pins[name] = shared[name]
	}
	for _, err := range recorded.Verify(os.DirFS("."), pins) {
		t.Error(err)
	}
}

type table struct {
	Catalog string `json:"catalogName"`
	Schema  string `json:"schema"`
	Table   string `json:"table"`
}

func (n table) String() string { return n.Catalog + "|" + n.Schema + "|" + n.Table }

// event holds the fields the cases are told apart by. IO is nil in an
// event that says a query was created.
type event struct {
	Metadata struct {
		QueryID string `json:"queryId"`
		Query   string `json:"query"`
		State   string `json:"queryState"`
	} `json:"metadata"`
	Context struct {
		User       string   `json:"user"`
		Principal  string   `json:"principal"`
		Groups     []string `json:"groups"`
		ClientTags []string `json:"clientTags"`
		ClientInfo string   `json:"clientInfo"`
	} `json:"context"`
	IO *struct {
		Inputs []table `json:"inputs"`
		Output *table  `json:"output"`
	} `json:"ioMetadata"`
	Failure *struct {
		Code struct {
			Name string `json:"name"`
		} `json:"errorCode"`
	} `json:"failureInfo"`
	CreateTime time.Time  `json:"createTime"`
	EndTime    *time.Time `json:"endTime"`
}

// ended reads the case's completed events in arrival order, leaving out
// the queries on Trino's own metadata, and checks that each came after the
// event of the same query's creation.
func ended(t *testing.T, name string) []event {
	t.Helper()
	files, err := filepath.Glob("http/" + name + "/*-trino.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("%s: no recording (%v)", name, err)
	}
	created := map[string]bool{}
	var out []event
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // G304: the path comes from the glob above
		if err != nil {
			t.Fatal(err)
		}
		var e event
		if err := json.Unmarshal(b, &e); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if e.IO == nil {
			created[e.Metadata.QueryID] = true
			continue
		}
		if !created[e.Metadata.QueryID] {
			t.Errorf("%s: %s ended before it was created", f, e.Metadata.QueryID)
		}
		if e.EndTime == nil || e.EndTime.Before(e.CreateTime) {
			t.Errorf("%s: from %v to %v", f, e.CreateTime, e.EndTime)
		}
		if (e.Metadata.State == "FAILED") != (e.Failure != nil) {
			t.Errorf("%s: state %s, failure %v", f, e.Metadata.State, e.Failure)
		}
		if !strings.Contains(e.Metadata.Query, "information_schema") {
			out = append(out, e)
		}
	}
	return out
}

// line is one ended query: its error or FINISHED, the user, and the tables
// read and written.
func line(e event) string {
	outcome, output := e.Metadata.State, "-"
	if e.Failure != nil {
		outcome = e.Failure.Code.Name
	}
	if e.IO.Output != nil {
		output = e.IO.Output.String()
	}
	return fmt.Sprintf("%s %s %v -> %s", outcome, e.Context.User, e.IO.Inputs, output)
}

func TestWritesAndFailures(t *testing.T) {
	const written = "FINISHED alice [lake|sales|orders] -> lake|sales|daily"
	for name, want := range map[string][]string{
		"create-table":               {"FINISHED alice [] -> lake|sales|empty"},
		"create-table-quoted-name":   {`FINISHED alice [] -> lake|sales|daily.2026 "x"`},
		"create-view":                {"FINISHED alice [] -> lake|sales|big_orders"},
		"ctas":                       {"FINISHED alice [lake|sales|orders] -> lake|sales|by_day"},
		"insert-one-team":            {written},
		"insert-two-teams":           {strings.Replace(written, "alice", "bruno", 1)},
		"insert-no-team":             {strings.Replace(written, "alice", "chloe", 1)},
		"insert-through-view":        {written},
		"insert-twice":               {written, written},
		"insert-fails-then-succeeds": {strings.Replace(written, "FINISHED", "DIVISION_BY_ZERO", 1), written},
		"merge":                      {"FINISHED alice [lake|sales|by_day lake|sales|daily] -> lake|sales|daily"},
		"delete-all":                 {"FINISHED alice [] -> lake|sales|by_day"},
		"impersonation-allowed":      {written},
		"refused-impersonation":      {"PERMISSION_DENIED bruno [] -> -"},
		"missing-source":             {"TABLE_NOT_FOUND alice [] -> -"},
		"missing-target":             {"TABLE_NOT_FOUND alice [] -> -"},
		"missing-column":             {"COLUMN_NOT_FOUND alice [] -> -"},
		"syntax-error":               {"SYNTAX_ERROR alice [] -> -"},
		"select-untagged":            {"FINISHED alice [lake|sales|daily] -> -"},
		"airflow": {
			"DIVISION_BY_ZERO airflow [lake|sales|orders] -> lake|sales|daily",
			"FINISHED airflow [lake|sales|orders] -> lake|sales|daily",
		},
	} {
		var got []string
		for _, e := range ended(t, name) {
			got = append(got, line(e))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", name, got, want)
		}
	}
	if twice := ended(t, "insert-twice"); twice[0].Metadata.QueryID == twice[1].Metadata.QueryID {
		t.Error("two runs of one insert share a query ID")
	}
}

func TestWhoAskedAndTheirGroups(t *testing.T) {
	for name, want := range map[string]struct {
		principal string
		groups    []string
	}{
		"insert-one-team":  {"alice", []string{"team-sales"}},
		"insert-two-teams": {"bruno", []string{"team-ops", "team-sales"}},
		"insert-no-team":   {"chloe", []string{}},
		// The groups are those of the user named, and on a refusal nobody
		// has proven to be that user.
		"impersonation-allowed": {"superset", []string{"team-sales"}},
		"refused-impersonation": {"alice", []string{"team-ops", "team-sales"}},
	} {
		got := ended(t, name)[0].Context
		slices.Sort(got.Groups)
		if got.Principal != want.principal || !reflect.DeepEqual(got.Groups, want.groups) {
			t.Errorf("%s: principal %s, groups %v", name, got.Principal, got.Groups)
		}
	}
}

func TestTheClientInfoOfAnAirflowTask(t *testing.T) {
	for i, e := range ended(t, "airflow") {
		var info map[string]string
		if err := json.Unmarshal([]byte(e.Context.ClientInfo), &info); err != nil {
			t.Fatal(err)
		}
		if info["dag_id"] != "load_daily" || info["task_id"] != "insert_daily" || info["dag_run_id"] == "" ||
			info["try_number"] != fmt.Sprint(i+1) {
			t.Errorf("try %d: %v", i+1, info)
		}
	}
}

func TestAirflowReportsTheSameWriteItself(t *testing.T) {
	files, err := filepath.Glob("http/airflow/*-airflow.json")
	if err != nil {
		t.Fatal(err)
	}
	ends := map[string]string{}
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // G304: the path comes from the glob above
		if err != nil {
			t.Fatal(err)
		}
		var e recorded.RunEvent
		if err := json.Unmarshal(b, &e); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if e.Job.Name == "load_daily.insert_daily" && len(e.Outputs) == 1 {
			ends[e.EventType] = e.Outputs[0].Namespace + " " + e.Outputs[0].Name
		}
	}
	const daily = "trino://trino:8443 lake.sales.daily"
	if want := map[string]string{"START": daily, "FAIL": daily, "COMPLETE": daily}; !reflect.DeepEqual(ends, want) {
		t.Errorf("Airflow's own events write %v, want %v", ends, want)
	}
}

func TestTheDashboardsTag(t *testing.T) {
	tagged := []string{"superset.dashboard=1"}
	for name, want := range map[string][]string{
		"superset-dashboard":        tagged,
		"superset-dashboard-worker": tagged,
		"superset-mutator-guarded":  {},
		"superset-chart-alone":      {},
		"superset-sqllab":           {},
		"select-untagged":           {},
	} {
		reads := 0
		for _, e := range ended(t, name) {
			if len(e.IO.Inputs) == 1 && e.IO.Inputs[0].Table == "daily" {
				reads++
			}
			if !reflect.DeepEqual(e.Context.ClientTags, want) {
				t.Errorf("%s: %s has the tags %v, want %v", name, e.Metadata.Query, e.Context.ClientTags, want)
			}
		}
		if reads == 0 {
			t.Errorf("%s: nothing read the table", name)
		}
	}
}

func TestWhatTheBrowserWasAnswered(t *testing.T) {
	for name, failed := range map[string]bool{
		"superset-dashboard": false, "superset-dashboard-worker": false,
		"superset-mutator-guarded": false, "superset-mutator-raises": true,
	} {
		b, err := os.ReadFile("log/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var answers []struct {
			Status int
			Rows   int
		}
		if err := json.Unmarshal(b, &answers); err != nil {
			t.Fatal(err)
		}
		withRows, errors := 0, 0
		for _, a := range answers {
			if a.Rows > 0 {
				withRows++
			}
			if a.Status >= 400 {
				errors++
			}
		}
		if (failed && errors != 2) || (!failed && (withRows != 2 || errors != 0)) {
			t.Errorf("%s: %s", name, b)
		}
	}
}
