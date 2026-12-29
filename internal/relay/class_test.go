// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package relay_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/alias"
	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/relay"
)

// sent is what the relay sends for the bodies, with the counts it ends on.
func sent(t *testing.T, change func(*config.Relay), bodies ...[]byte) ([]string, map[string]int) {
	t.Helper()
	r := newRig(t, change)
	r.post(t, bodies...)
	r.stop()
	return r.intake.lines(), r.status(t).Counts
}

func TestWhatEachRecordingBecomes(t *testing.T) {
	const daily = "alice/lake.sales.daily"
	load := func(job, team, outcome string) []string {
		return []string{"START " + job + " for " + team + ": lake.sales.orders -> lake.sales.daily",
			strings.Replace(outcome, "%", job+" for "+team+": lake.sales.orders -> lake.sales.daily", 1)}
	}
	good := load(daily, "team-sales", "COMPLETE % 2 rows")
	divided := "FAIL % DIVISION_BY_ZERO (USER_ERROR)"
	for name, want := range map[string]struct {
		lines []string
		count string
	}{
		"insert-one-team":     {good, "queued"},
		"insert-through-view": {good, "queued"},
		"insert-two-teams":    {load("bruno/lake.sales.daily", "-", "COMPLETE % 2 rows"), "queued"},
		"insert-no-team":      {load("chloe/lake.sales.daily", "-", "COMPLETE % 2 rows"), "queued"},
		"insert-twice":        {append(append([]string{}, good...), good...), "queued"},
		"insert-fails-then-succeeds": {
			append(load(daily, "team-sales", divided), good...), "queued"},
		"ctas": {[]string{
			"START alice/lake.sales.by_day for team-sales: lake.sales.orders -> lake.sales.by_day",
			"COMPLETE alice/lake.sales.by_day for team-sales: lake.sales.orders -> lake.sales.by_day 2 rows"}, "queued"},
		// The target is an input to Trino, and not one the statement reads.
		"merge": {[]string{
			"START " + daily + " for team-sales: lake.sales.by_day -> lake.sales.daily",
			"COMPLETE " + daily + " for team-sales: lake.sales.by_day -> lake.sales.daily 16 rows"}, "queued"},
		"delete-all": {[]string{
			"START alice/lake.sales.by_day for team-sales:  -> lake.sales.by_day",
			"COMPLETE alice/lake.sales.by_day for team-sales:  -> lake.sales.by_day"}, "queued"},
		"airflow": {append(load("airflow/load_daily/insert_daily", "team-sales", divided),
			load("airflow/load_daily/insert_daily", "team-sales", "COMPLETE % 2 rows")...), "queued"},
		"impersonation-allowed": {good, "queued"},

		"create-table":             {nil, "unrecorded"},
		"create-table-quoted-name": {nil, "unrecorded"},
		"create-view":              {nil, "unrecorded"},
		"select-untagged":          {nil, "unrecorded"},
		"superset-sqllab":          {nil, "unrecorded"},
		"superset-chart-alone":     {nil, "unrecorded"},
		"missing-source":           {nil, "unnamed"},
		"missing-target":           {nil, "unnamed"},
		"missing-column":           {nil, "unnamed"},
		"syntax-error":             {nil, "unproven"},
		"refused-impersonation":    {nil, "unproven"},
	} {
		t.Run(name, func(t *testing.T) {
			got, counts := sent(t, nil, bodies(t, name)...)
			same(t, name, got, want.lines)
			if counts[want.count] == 0 || (want.lines == nil) != (counts["queued"] == 0) {
				t.Errorf("counts %v, want some %s", counts, want.count)
			}
		})
	}
}

func airflowInfo(dag, task string) string {
	b, _ := json.Marshal(map[string]string{"dag_id": dag, "task_id": task, "dag_run_id": "r", "try_number": "1"})
	return string(b)
}

// alice claims to be bruno, with the client info of bruno's own task.
func TestARefusedImpersonationReachesNoJob(t *testing.T) {
	claim := func(change func(e map[string]any)) []byte {
		return ended(t, "refused-impersonation", func(e map[string]any) {
			at(e, "context")["clientInfo"] = airflowInfo("load_daily", "insert_daily")
			change(e)
		})
	}
	for name, body := range map[string][]byte{
		"with a task": claim(func(map[string]any) {}),
		"with a task and a query type": claim(func(e map[string]any) {
			at(e, "context")["queryType"] = "INSERT"
		}),
		"with a tag": claim(func(e map[string]any) {
			at(e, "context")["clientTags"] = []string{"superset.dashboard=1"}
		}),
	} {
		got, counts := sent(t, nil, body)
		if got != nil || counts["unproven"] != 1 {
			t.Errorf("%s: sent %q, counts %v", name, got, counts)
		}
	}
	// The same failure of a user Trino let in is a run of their task.
	got, _ := sent(t, nil, ended(t, "missing-source", func(e map[string]any) {
		at(e, "context")["clientInfo"] = airflowInfo("load_daily", "insert_daily")
	}))
	same(t, "a missing table in a task", got, []string{
		"START alice/load_daily/insert_daily for team-sales:  -> ",
		"FAIL alice/load_daily/insert_daily for team-sales:  ->  TABLE_NOT_FOUND (USER_ERROR)"})
}

// A user reaches their own jobs only, whatever client info they copy.
func TestCopiedClientInfoStaysUnderItsUser(t *testing.T) {
	got, _ := sent(t, nil, ended(t, "insert-no-team", func(e map[string]any) {
		at(e, "context")["clientInfo"] = airflowInfo("load_daily", "insert_daily")
	}))
	if len(got) != 2 || !strings.HasPrefix(got[1], "COMPLETE chloe/load_daily/insert_daily for -:") {
		t.Errorf("sent %q", got)
	}
}

func TestClientInfoThatNamesNoTask(t *testing.T) {
	long := strings.Repeat("d", 251)
	for _, info := range []any{nil, "", "{", "[]", `"x"`, `{"dag_id": 1, "task_id": 2}`, airflowInfo("", ""), airflowInfo("load_daily", ""),
		airflowInfo("", "insert_daily"), airflowInfo(long, "x"), airflowInfo("x", long)} {
		got, _ := sent(t, nil, ended(t, "insert-one-team", func(e map[string]any) { at(e, "context")["clientInfo"] = info }))
		if len(got) != 2 || !strings.HasPrefix(got[0], "START alice/lake.sales.daily for") {
			t.Errorf("%.40v: sent %q", info, got)
		}
	}
}

// Every way to move a separator from one part of a name to another gives
// another name.
func TestNoTwoJobsShareAName(t *testing.T) {
	type write struct{ user, dag, task, catalog, schema, table string }
	parts := []string{"a", "a/b", "a.b", "a%2Fb", "a%2fb", "a%", "/", ".", "a/b.c.d", "a.b.c", "a\nb", "a%0Ab"}
	var writes []write
	add := func(w write) { writes = append(writes, w) }
	for _, a := range parts {
		for _, b := range parts {
			add(write{user: a, dag: b, task: "t", table: "x"})
			if b != "a" {
				add(write{user: "a", dag: a, task: b, table: "x"})
			}
			add(write{user: a, catalog: "c", schema: "s", table: b})
			add(write{user: "u", catalog: "c", schema: a, table: b})
			add(write{user: "u", catalog: a, schema: b, table: "t"})
		}
	}
	var in [][]byte
	for n, w := range writes {
		in = append(in, ended(t, "create-table", func(e map[string]any) {
			at(e, "metadata")["queryId"] = fmt.Sprint(n)
			c := at(e, "context")
			c["queryType"], c["user"], c["principal"], c["clientInfo"] = "INSERT", w.user, w.user, airflowInfo(w.dag, w.task)
			o := at(at(e, "ioMetadata"), "output")
			o["catalogName"], o["schema"], o["table"] = w.catalog, w.schema, w.table
		}))
	}
	r := newRig(t, nil)
	r.post(t, in...)
	r.stop()
	got := r.intake.all()
	if len(got) != 2*len(writes) {
		t.Fatalf("%d events for %d writes", len(got), len(writes))
	}
	named := map[string]write{}
	for n, w := range writes {
		name := got[2*n].Job.Name
		if other, ok := named[name]; ok {
			t.Errorf("%q names both %q and %q", name, other, w)
		}
		if strings.Contains(name, "\n") {
			t.Errorf("%q holds a control character", name)
		}
		named[name] = w
	}
}

func TestANameIntakeCannotHoldIsNotSent(t *testing.T) {
	output := func(name string) func(e map[string]any) {
		return func(e map[string]any) { at(at(e, "ioMetadata"), "output")["table"] = name }
	}
	bad := map[string][]byte{
		"NUL written":         ended(t, "insert-one-team", output("a\x00b")),
		"too long to write":   ended(t, "insert-one-team", output(strings.Repeat("x", 3000))),
		"a user far too long": ended(t, "insert-one-team", func(e map[string]any) { at(e, "context")["user"] = strings.Repeat("u", 1400) }),
	}
	bad["invalid UTF-8"] = bytes.ReplaceAll(ended(t, "insert-one-team", output("aMARKb")), []byte("MARK"), []byte("\xff"))
	for name, b := range bad {
		r := newRig(t, nil)
		r.post(t, b, numbered(t, 1))
		r.stop()
		if c := r.status(t).Counts; r.intake.tried() != 2 || c["unstorable"] != 1 || c["sent"] != 1 {
			t.Errorf("%s: %d events, counts %v", name, r.intake.tried(), c)
		}
		if log := r.log.String(); !strings.Contains(log, "intake cannot hold") || strings.Contains(log, "xxx") {
			t.Errorf("%s: log %.600s", name, log)
		}
	}
}

// Reading a table with such a name does not hide the write.
func TestAWriteIsRecordedWithoutTheInputsIntakeCannotHold(t *testing.T) {
	input := func(name string) any { return map[string]any{"catalogName": "lake", "schema": "sales", "table": name} }
	nul, long := input("a\x00b"), input(strings.Repeat("x", 3000))
	for _, tc := range []struct {
		name   string
		inputs []any
		left   int
		want   string
	}{
		{"among others", []any{nul, input("orders"), long, nul}, 2, ": lake.sales.orders -> lake.sales.daily"},
		{"alone", []any{nul}, 1, ":  -> lake.sales.daily"},
	} {
		r := newRig(t, nil)
		r.post(t, ended(t, "insert-one-team", func(e map[string]any) {
			at(e, "metadata")["queryId"] = "the-query"
			at(e, "ioMetadata")["inputs"] = tc.inputs
		}))
		r.stop()
		got := r.intake.lines()
		if len(got) != 2 || !strings.HasPrefix(got[0], "START alice/lake.sales.daily ") || !strings.Contains(got[0], tc.want) || !strings.Contains(got[1], tc.want) {
			t.Errorf("%s: sent %q", tc.name, got)
		}
		if c := r.status(t).Counts; c["unstorableInputs"] != tc.left || c["unstorable"] != 0 || c["sent"] != 1 {
			t.Errorf("%s: counts %v", tc.name, c)
		}
		log := r.log.String()
		if !strings.Contains(log, fmt.Sprintf(`"query":"the-query","inputs":%d}`, tc.left)) || strings.Contains(log, "xxx") || strings.Contains(log, `a\u0000b`) {
			t.Errorf("%s: log %.600s", tc.name, log)
		}
	}
}

// A failure that read such a table still proves its user.
func TestAnInputLeftOutProvesTheUser(t *testing.T) {
	got, counts := sent(t, nil, ended(t, "refused-impersonation", func(e map[string]any) {
		at(e, "context")["queryType"], at(e, "context")["clientInfo"] = "INSERT", airflowInfo("dag", "load")
		at(e, "ioMetadata")["inputs"] = []any{map[string]any{"catalogName": "lake", "schema": "sales", "table": "a\x00b"}}
	}))
	if len(got) != 2 || counts["unstorableInputs"] != 1 {
		t.Errorf("sent %q, counts %v", got, counts)
	}
}

// Client info is its sender's to choose, and hides no write.
func TestATaskTooLongToNameFallsBackToTheTable(t *testing.T) {
	info := airflowInfo(strings.Repeat("%", 250), strings.Repeat("%", 250))
	got, counts := sent(t, nil, ended(t, "insert-one-team", func(e map[string]any) { at(e, "context")["clientInfo"] = info }))
	if len(got) != 2 || !strings.HasPrefix(got[0], "START alice/lake.sales.daily ") {
		t.Errorf("sent %.300q, counts %v", got, counts)
	}
}

// A later Trino may give a refused query its type.
func TestAFailureThatProvesNoUserIsNotRecorded(t *testing.T) {
	for _, tc := range []struct {
		name string
		want int
		with func(e map[string]any)
	}{
		{"another principal", 0, func(e map[string]any) { at(e, "context")["principal"] = "mallory" }},
		{"no principal", 0, func(e map[string]any) { delete(at(e, "context"), "principal") }},
		{"their own principal", 2, func(e map[string]any) { at(e, "context")["principal"] = at(e, "context")["user"] }},
		{"another principal, and a table read", 2, func(e map[string]any) {
			at(e, "context")["principal"] = "gateway"
			at(e, "ioMetadata")["inputs"] = []any{map[string]any{"catalogName": "lake", "schema": "sales", "table": "orders"}}
		}},
	} {
		for _, code := range []string{"PERMISSION_DENIED", "GENERIC_USER_ERROR", "ACCESS_DENIED"} {
			got, counts := sent(t, nil, ended(t, "refused-impersonation", func(e map[string]any) {
				c := at(e, "context")
				c["queryType"], c["clientInfo"] = "INSERT", airflowInfo("dag", "load")
				at(at(e, "failureInfo"), "errorCode")["name"] = code
				tc.with(e)
			}))
			if len(got) != tc.want || tc.want == 0 && counts["unproven"] != 1 {
				t.Errorf("%s, %s: %q, counts %v", tc.name, code, got, counts)
			}
		}
	}
}

func TestTheTeamOfAUser(t *testing.T) {
	for _, tc := range []struct {
		name   string
		user   string
		groups []string
		want   string
	}{
		{"a configured user, whatever their groups", "etl", []string{"team-sales"}, "team-ingest"},
		{"one group", "alice", []string{"team-sales"}, "team-sales"},
		{"one team among other groups", "alice", []string{"staff", "team-sales", "team-sales"}, "team-sales"},
		{"two teams", "alice", []string{"team-sales", "team-ops"}, "-"},
		{"no team", "alice", []string{"staff"}, "-"},
		{"a group named after nobody's team", "alice", []string{"nobody"}, "-"},
		{"one team beside nobody's", "alice", []string{"nobody", "team-sales"}, "team-sales"},
		{"a team the header cannot carry", "alice", []string{"spaced"}, "-"},
	} {
		got, _ := sent(t, func(c *config.Relay) { c.Users = map[string]string{"etl": "team-ingest"} },
			ended(t, "insert-one-team", func(e map[string]any) {
				at(e, "context")["user"], at(e, "context")["groups"] = tc.user, tc.groups
			}))
		if len(got) != 2 || !strings.Contains(got[1], " for "+tc.want+":") {
			t.Errorf("%s: %q, want the team %s", tc.name, got, tc.want)
		}
	}
}

func TestATargetTheStatementReadsStaysAnInput(t *testing.T) {
	const target = "lake.sales.daily"
	for _, kind := range []string{"MERGE", "UPDATE", "DELETE"} {
		for reads, want := range map[bool]string{false: ": lake.sales.by_day -> " + target, true: ": lake.sales.by_day,lake.sales.daily -> " + target} {
			got, _ := sent(t, nil, ended(t, "merge", func(e map[string]any) {
				at(e, "context")["queryType"] = kind
				if reads {
					m := at(e, "metadata")
					m["tables"] = append(m["tables"].([]any), map[string]any{"catalog": "lake", "schema": "sales", "table": "daily"})
				}
			}))
			if len(got) != 2 || !strings.Contains(got[1], want) {
				t.Errorf("%s, read %v: %q", kind, reads, got)
			}
		}
	}
	// An INSERT scans its target only when the statement reads it.
	got, _ := sent(t, nil, ended(t, "merge", func(e map[string]any) { at(e, "context")["queryType"] = "INSERT" }))
	if len(got) != 2 || !strings.Contains(got[1], "lake.sales.by_day,lake.sales.daily -> ") {
		t.Errorf("an insert reading its target: %q", got)
	}
}

func TestTrinosOwnTablesAreNoInputs(t *testing.T) {
	got, _ := sent(t, nil, ended(t, "insert-one-team", func(e map[string]any) {
		io := at(e, "ioMetadata")
		one := func(c, s, n string) any { return map[string]any{"catalogName": c, "schema": s, "table": n} }
		io["inputs"] = append(io["inputs"].([]any), one("lake", "information_schema", "columns"), one("system", "runtime", "queries"),
			one("lake", "sales", "daily$files"), one("lake", "system", "kept"), io["inputs"].([]any)[0])
	}))
	if len(got) != 2 || !strings.Contains(got[1], ": lake.sales.orders,lake.system.kept -> lake.sales.daily") {
		t.Errorf("sent %q", got)
	}
}

func TestStatementsThatMoveNoData(t *testing.T) {
	for _, kind := range []string{"DATA_DEFINITION", "ALTER_TABLE_EXECUTE", "ANALYZE", "EXPLAIN", "DESCRIBE", "SELECT", "SOMETHING_NEW"} {
		got, counts := sent(t, nil, ended(t, "insert-one-team", func(e map[string]any) { at(e, "context")["queryType"] = kind }))
		if got != nil || counts["unrecorded"] != 1 {
			t.Errorf("%s: sent %q, counts %v", kind, got, counts)
		}
	}
}

// failing is the recorded failure with another error.
func failing(t *testing.T, code any, message string) []byte {
	first := bodies(t, "insert-fails-then-succeeds")[1]
	var e map[string]any
	if err := json.Unmarshal(first, &e); err != nil {
		t.Fatal(err)
	}
	f := at(e, "failureInfo")
	f["failureMessage"], f["errorCode"] = message, code
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestACanceledWriteIsNoRun(t *testing.T) {
	got, counts := sent(t, nil, failing(t, map[string]any{"name": "USER_CANCELED", "type": "USER_ERROR"}, "Query was canceled"))
	if got != nil || counts["canceled"] != 1 {
		t.Errorf("sent %q, counts %v", got, counts)
	}
}

func TestAFailureCarriesItsCodeAlone(t *testing.T) {
	const secret = "4111-1111"
	for _, tc := range []struct {
		code any
		want string
	}{
		{map[string]any{"name": "INVALID_CAST_ARGUMENT", "type": "USER_ERROR"}, " INVALID_CAST_ARGUMENT (USER_ERROR)"},
		{map[string]any{"name": "ICEBERG_COMMIT_ERROR"}, " ICEBERG_COMMIT_ERROR"},
		{map[string]any{"name": "cannot cast " + secret}, " Trino gave no error code"},
		{nil, " Trino gave no error code"},
	} {
		r := newRig(t, nil)
		r.post(t, failing(t, tc.code, "Cannot cast '"+secret+"' to INT"))
		r.stop()
		got := r.intake.all()
		if len(got) != 2 || !strings.HasSuffix(got[1].line(), tc.want) {
			t.Fatalf("%v: %q", tc.code, r.intake.lines())
		}
		if strings.Contains(got[0].raw+got[1].raw+r.log.String(), secret) {
			t.Errorf("%v: a literal left the relay", tc.code)
		}
	}
}

func TestAirflowsWritesCanBeLeftToAirflow(t *testing.T) {
	skip := func(c *config.Relay) { c.SkipAirflow = true }
	got, counts := sent(t, skip, bodies(t, "airflow")...)
	if got != nil || counts["airflow"] != 2 {
		t.Errorf("sent %q, counts %v", got, counts)
	}
	if got, _ := sent(t, skip, bodies(t, "insert-one-team")...); len(got) != 2 {
		t.Errorf("a write without a task: %q", got)
	}
}

// Trino's OpenLineage listener names the same tables the same way, so the
// aliases written for it apply.
func TestDatasetsAreNamedAsTrinosOpenLineageListenerDoes(t *testing.T) {
	b, err := os.ReadFile("../fixtures/recorded/http/0070-trino.json")
	if err != nil {
		t.Fatal(err)
	}
	own, err := lineage.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t, func(c *config.Relay) { c.DatasetNamespace = "trino://trino:8080" })
	r.post(t, ended(t, "ctas", func(e map[string]any) {
		io := at(e, "ioMetadata")
		in := io["inputs"].([]any)[0].(map[string]any)
		in["schema"], in["table"] = "gold", "revenue"
		at(io, "output")["schema"], at(io, "output")["table"] = "gold", "revenue_by_day"
	}))
	r.stop()
	for _, e := range r.intake.all() {
		if len(e.Inputs) != 1 || len(e.Outputs) != 1 || e.Inputs[0].Ref != own.Inputs[0].Ref || e.Outputs[0].Ref != own.Outputs[0].Ref {
			t.Errorf("%s names %v -> %v, and Trino %v -> %v", e.Type, e.Inputs, e.Outputs, own.Inputs[0].Ref, own.Outputs[0].Ref)
		}
	}
	c, err := config.Load("../../docs/saravus.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	aliases, err := alias.Compile(c.Datasets.Aliases)
	if err != nil {
		t.Fatal(err)
	}
	if got := aliases.Resolve(lineage.Ref{Namespace: c.Relay.DatasetNamespace, Name: "lake.sales.daily"}); got != (lineage.Ref{Namespace: "iceberg://lakehouse", Name: "lake.sales.daily"}) {
		t.Errorf("the example's alias gives %v", got)
	}
}

func TestEscape(t *testing.T) {
	if got := relay.Escape("a/b.c%\x00\x7fé \"", "/"); got != "a%2Fb.c%25%00%7Fé \"" {
		t.Errorf("%q", got)
	}
}
