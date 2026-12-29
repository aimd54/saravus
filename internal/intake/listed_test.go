// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package intake_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/intake"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/sender"
	"github.com/aimd54/saravus/internal/sender/sendertest"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/storetest"
)

// listedRig is a rig whose issuer lists two workloads: trino/relay, which
// keeps the job namespaces trino and team-kept, and trino/second, which
// keeps second. Neither namespace names a team. elsewhere is another
// workload issuer, which lists none.
type listedRig struct {
	*rig
	elsewhere *sendertest.Issuer
}

func newListedRig(t *testing.T) listedRig {
	t.Helper()
	return newRatedRig(t, config.Rate{PerSecond: 1e6, Burst: 1e6})
}

// newRatedRig gives trino/relay a rate.
func newRatedRig(t *testing.T, relay config.Rate, change ...func(*intake.Options)) listedRig {
	t.Helper()
	iss, elsewhere, people := sendertest.NewIssuer(t), sendertest.NewIssuer(t), sendertest.NewIssuer(t)
	senders := []config.Sender{
		{Issuer: iss.URL, Audience: "saravus", Kind: "workload", ActsFor: []config.ActsFor{
			{Namespace: "trino", Name: "relay", JobNamespaces: []string{"trino", "team-kept"}, Rate: relay},
			{Namespace: "trino", Name: "second", JobNamespaces: []string{"second"}, Rate: relay}}},
		{Issuer: elsewhere.URL, Audience: "saravus", Kind: "workload"},
		{Issuer: people.URL, Audience: "saravus", Kind: "person", GroupsClaim: "groups"},
	}
	v, err := sender.New(senders)
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t, append([]func(*intake.Options){func(o *intake.Options) { o.Verifier, o.Listed = v, owner.List(senders) }}, change...)...)
	r.iss, r.people = iss, people
	return listedRig{r, elsewhere}
}

// account is a token of a ServiceAccount.
func account(t *testing.T, iss *sendertest.Issuer, namespace, name string) string {
	t.Helper()
	c := iss.Claims(namespace, "saravus")
	c["sub"] = "system:serviceaccount:" + namespace + ":" + name
	return iss.Sign(t, c)
}

func (r listedRig) relay(t *testing.T) string { return account(t, r.iss, "trino", "relay") }

// send posts body with a Saravus-Team header for each of teams.
func (r listedRig) send(t *testing.T, token string, body []byte, teams ...string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, r.url+"/api/v1/lineage", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	for _, team := range teams {
		req.Header.Add("Saravus-Team", team)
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
	return res.StatusCode, string(b)
}

func encode(t *testing.T, doc map[string]any) []byte {
	t.Helper()
	doc["producer"] = "https://producer.internal"
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const spec = "https://openlineage.io/spec/2-0-2/OpenLineage.json#/$defs/"

func eventTime(n int) string { return storetest.At(5, 9, n, 0).Format(time.RFC3339) }

// runEvent is the end of run n of a job.
func runEvent(t *testing.T, namespace, name string, n int) []byte {
	return encode(t, map[string]any{"schemaURL": spec + "RunEvent", "eventTime": eventTime(n), "eventType": "COMPLETE",
		"run": map[string]any{"runId": storetest.RunID(n)}, "job": map[string]any{"namespace": namespace, "name": name},
		"outputs": []any{map[string]any{"namespace": "iceberg://lakehouse", "name": "lake.gold.revenue"}}})
}

// jobEvent describes a job without a run.
func jobEvent(t *testing.T, namespace, name string, n int) []byte {
	return encode(t, map[string]any{"schemaURL": spec + "JobEvent", "eventTime": eventTime(n),
		"job": map[string]any{"namespace": namespace, "name": name}})
}

// datasetEvent describes a dataset without a job.
func datasetEvent(t *testing.T, namespace, name string, n int) []byte {
	return encode(t, map[string]any{"schemaURL": spec + "DatasetEvent", "eventTime": eventTime(n),
		"dataset": map[string]any{"namespace": namespace, "name": name}})
}

// rows is everything the store holds that an event could change.
func rows(t *testing.T, s store.Store) any {
	t.Helper()
	evs, err := s.Events(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	return []any{graph(t, s), evs}
}

// wantRefused sends an event, checks its status and that it leaves no row.
func (r listedRig) wantRefused(t *testing.T, what string, status int, token string, body []byte, teams ...string) {
	t.Helper()
	before := rows(t, r.st)
	if code, answer := r.send(t, token, body, teams...); code != status || !strings.Contains(answer, `"error"`) {
		t.Errorf("%s: %d %s, want %d", what, code, answer, status)
	}
	if !reflect.DeepEqual(rows(t, r.st), before) {
		t.Errorf("%s: a refused event left a row", what)
	}
}

func (r listedRig) wantStored(t *testing.T, what, token string, body []byte, teams ...string) {
	t.Helper()
	if code, answer := r.send(t, token, body, teams...); code != http.StatusOK || !strings.Contains(answer, "stored") {
		t.Fatalf("%s: %d %s, want it stored", what, code, answer)
	}
}

func (r listedRig) wantTeam(t *testing.T, what, team string) {
	t.Helper()
	if g := graph(t, r.st); len(g.Jobs) != 1 || g.Jobs[0].Team != team {
		t.Fatalf("%s: jobs %+v, want one of %s", what, g.Jobs, team)
	}
}

func TestAListedSenderStatesTheJobsTeam(t *testing.T) {
	r := newListedRig(t)
	r.wantStored(t, "a team", r.relay(t), runEvent(t, "trino", "q", 1), "team-sales")
	r.wantTeam(t, "a team", "team-sales")
	evs, err := r.st.Events(context.Background(), 1)
	if err != nil || evs[0].Team != "team-sales" || evs[0].Sender != r.iss.URL+" system:serviceaccount:trino:relay" {
		t.Fatalf("event %+v, %v", evs, err)
	}
}

func TestAnUnownedJobGainsOneTeam(t *testing.T) {
	r := newListedRig(t)
	relay := r.relay(t)
	r.wantStored(t, "no team", relay, runEvent(t, "trino", "q", 1))
	r.wantTeam(t, "no team", owner.Unowned)
	r.wantStored(t, "a team", relay, runEvent(t, "trino", "q", 2), "team-sales")
	r.wantTeam(t, "a team", "team-sales")
	r.wantRefused(t, "a second team", http.StatusForbidden, relay, runEvent(t, "trino", "q", 3), "team-ingest")
	r.wantStored(t, "none again", relay, runEvent(t, "trino", "q", 4))
	r.wantTeam(t, "none again", "team-sales")
	if code, answer := r.send(t, relay, runEvent(t, "trino", "q", 1)); code != http.StatusOK || !strings.Contains(answer, "duplicate") {
		t.Fatalf("a repeat: %d %s, want a duplicate", code, answer)
	}
	r.wantRefused(t, "a repeat naming a second team", http.StatusForbidden, relay, runEvent(t, "trino", "q", 1), "team-ingest")
}

func TestTheTeamHeaderIsStrict(t *testing.T) {
	r := newListedRig(t)
	for _, team := range []string{"team-sales", "a", "Team_9.x", strings.Repeat("a", 63)} {
		r.wantStored(t, team, r.relay(t), runEvent(t, "trino", "good-"+team, 10+len(team)), team)
	}
	for what, teams := range map[string][]string{
		"empty": {""}, "spaces": {"  "}, "repeated": {"team-sales", "team-sales"}, "two teams": {"team-sales", "team-ingest"},
		"an empty one first": {"", "team-sales"}, "a list": {"team-sales,team-ingest"}, "a space": {"team sales"}, "a slash": {"team/sales"},
		"a leading dash": {"-sales"}, "not ASCII": {"\u00e9quipe"}, "quotes": {`"team-sales"`}, "too long": {strings.Repeat("a", 64)},
		"unowned": {"unowned"}, "unowned in capitals": {"Unowned"},
	} {
		r.wantRefused(t, what, http.StatusBadRequest, r.relay(t), runEvent(t, "trino", "q", 1), teams...)
	}
}

func TestOnlyAListedSenderMaySendTheTeamHeader(t *testing.T) {
	r := newListedRig(t)
	for what, token := range map[string]string{
		"a workload": r.token(t, "team-sales"),
		"another account of the listed one's namespace": account(t, r.iss, "trino", "other"),
		"the listed account's name elsewhere":           account(t, r.iss, "team-sales", "relay"),
		"the listed account under another issuer":       account(t, r.elsewhere, "trino", "relay"),
		"a person":                               r.people.Person(t, "alice", []string{"/team-sales"}, "saravus"),
		"a person with the listed one's subject": r.people.Person(t, "system:serviceaccount:trino:relay", []string{"/team-sales"}, "saravus"),
	} {
		for _, teams := range [][]string{{"team-sales"}, {""}, {"unowned"}, {"not a team"}, {"team-sales", "team-sales"}} {
			for _, ns := range []string{"team-sales", "trino"} {
				r.wantRefused(t, fmt.Sprintf("%s, header %q, job namespace %s", what, teams, ns), http.StatusForbidden, token, runEvent(t, ns, "q", 1), teams...)
			}
		}
		r.wantRefused(t, what+", dataset event", http.StatusForbidden, token, datasetEvent(t, "s3://bucket.internal", "raw", 1), "team-sales")
	}
}

func TestAListedSenderWritesToItsJobNamespacesOnly(t *testing.T) {
	r := newListedRig(t)
	for _, ns := range []string{"team-sales", "second", "Trino", "trino/", "trino ", "trin"} {
		for _, teams := range [][]string{nil, {"team-sales"}} {
			r.wantRefused(t, "a run in "+ns, http.StatusForbidden, r.relay(t), runEvent(t, ns, "q", 1), teams...)
			r.wantRefused(t, "a job in "+ns, http.StatusForbidden, r.relay(t), jobEvent(t, ns, "q", 1), teams...)
		}
	}
	for _, ns := range []string{"trino", "s3://bucket.internal"} {
		r.wantRefused(t, "a dataset event", http.StatusForbidden, r.relay(t), datasetEvent(t, ns, "raw", 1))
		r.wantRefused(t, "a dataset event with a team", http.StatusForbidden, r.relay(t), datasetEvent(t, ns, "raw", 1), "team-sales")
	}
	r.wantStored(t, "a job in its own", r.relay(t), jobEvent(t, "team-kept", "q", 1))
	r.wantTeam(t, "a job in its own", owner.Unowned)
}

func TestNoOtherSenderWritesToAListedJobNamespace(t *testing.T) {
	r := newListedRig(t)
	r.wantStored(t, "the listed one", r.relay(t), runEvent(t, "team-kept", "q", 1), "team-kept")
	for what, token := range map[string]string{
		"a workload of the team it names":         r.token(t, "team-kept"),
		"a person of the team it names":           r.people.Person(t, "alice", []string{"/team-kept"}, "saravus"),
		"another listed sender":                   account(t, r.iss, "trino", "second"),
		"the listed account under another issuer": account(t, r.elsewhere, "trino", "relay"),
		"another account of its namespace":        account(t, r.iss, "trino", "other"),
	} {
		r.wantRefused(t, what+", the job's run", http.StatusForbidden, token, runEvent(t, "team-kept", "q", 2))
		r.wantRefused(t, what+", a repeat", http.StatusForbidden, token, runEvent(t, "team-kept", "q", 1))
		r.wantRefused(t, what+", a new job", http.StatusForbidden, token, jobEvent(t, "team-kept", "new", 2))
	}
	// Job namespaces are kept, not datasets that share their name.
	r.wantStored(t, "a dataset event", r.token(t, "team-sales"), datasetEvent(t, "trino", "raw", 3))
	r.wantStored(t, "an ordinary job", r.token(t, "team-sales"), runEvent(t, "elsewhere", "q", 4))
}

func TestAListedSenderHasItsOwnRate(t *testing.T) {
	r := newRatedRig(t, config.Rate{PerSecond: 0.001, Burst: 3}, func(o *intake.Options) { o.Rate, o.Burst = rate.Every(time.Hour), 1 })
	for n := range 3 {
		r.wantStored(t, fmt.Sprint("event ", n), r.relay(t), runEvent(t, "trino", "q", n+1))
	}
	if code, answer := r.send(t, r.relay(t), runEvent(t, "trino", "q", 4)); code != http.StatusTooManyRequests {
		t.Fatalf("past its burst: %d %s", code, answer)
	}
	sales := r.token(t, "team-sales")
	r.wantStored(t, "another sender", sales, runEvent(t, "x", "q", 5))
	if code, answer := r.send(t, sales, runEvent(t, "x", "q", 6)); code != http.StatusTooManyRequests {
		t.Fatalf("another sender past the shared burst: %d %s", code, answer)
	}
}

// Two intakes on one store: the second's configuration no longer lists the
// relay, whose namespace names a team there.
func TestASenderNoLongerListedCannotClaimItsUnownedJobs(t *testing.T) {
	var v intake.Verifier
	r := newRatedRig(t, config.Rate{PerSecond: 1e6, Burst: 1e6}, func(o *intake.Options) { v = o.Verifier })
	rules, err := owner.Compile(config.Ownership{Workloads: []config.Pattern{{Match: "trino", Team: "team-platform"}}})
	if err != nil {
		t.Fatal(err)
	}
	later := listedRig{rig: newRig(t, func(o *intake.Options) { o.Verifier, o.Store, o.Owners, o.Listed = v, r.st, rules, owner.List(nil) })}
	later.st = r.st
	relay := r.relay(t)
	r.wantStored(t, "listed", relay, runEvent(t, "trino", "alice.q", 1))
	later.wantRefused(t, "no longer listed", http.StatusForbidden, relay, runEvent(t, "trino", "alice.q", 2))
	later.wantRefused(t, "a repeat", http.StatusForbidden, relay, runEvent(t, "trino", "alice.q", 1))
	r.wantTeam(t, "afterwards", owner.Unowned)
	r.wantStored(t, "listed again", relay, runEvent(t, "trino", "alice.q", 3), "team-sales")
	r.wantTeam(t, "listed again", "team-sales")
}
