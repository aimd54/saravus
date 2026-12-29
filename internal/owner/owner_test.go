// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package owner_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/sender"
)

func rules(t *testing.T) owner.Rules {
	t.Helper()
	c, err := config.Load("../../docs/saravus.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	r, err := owner.Compile(c.Ownership)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func workload(ns string) sender.Sender {
	return sender.Sender{Issuer: "https://k8s.internal", Subject: "system:serviceaccount:" + ns + ":s", Kind: sender.Workload, Namespace: ns}
}

func person(groups ...string) sender.Sender {
	return sender.Sender{Issuer: "https://sso.internal", Subject: "alice", Kind: sender.Person, Groups: groups}
}

func TestAWorkloadsJobsAreItsTeams(t *testing.T) {
	r := rules(t)
	for ns, want := range map[string]string{"team-sales": "team-sales", "airflow-sales": "team-sales", "team-ingest": "team-ingest"} {
		// The job's own namespace says nothing: a workload cannot claim
		// another team's job by naming it.
		got, err := r.JobTeam(workload(ns), lineage.Ref{Namespace: "team-ingest", Name: "x"})
		if err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", ns, got, err, want)
		}
	}
	if _, err := r.JobTeam(workload("kube-system"), lineage.Ref{Namespace: "team-sales", Name: "x"}); !errors.Is(err, owner.ErrNoTeam) {
		t.Fatalf("an unmatched namespace: %v", err)
	}
}

func TestAPersonsJobIsTheSessionsTeamIfTheyBelong(t *testing.T) {
	r := rules(t)
	job := lineage.Ref{Namespace: "team-sales", Name: "notebook"}
	got, err := r.JobTeam(person("/team-sales", "/staff"), job)
	if err != nil || got != "team-sales" {
		t.Fatalf("a member: %q, %v", got, err)
	}
	if _, err := r.JobTeam(person("/team-ingest"), job); !errors.Is(err, owner.ErrNotMember) {
		t.Fatalf("not a member: %v", err)
	}
	if _, err := r.JobTeam(person("/team-sales"), lineage.Ref{Namespace: "scratch", Name: "x"}); !errors.Is(err, owner.ErrNoTeam) {
		t.Fatalf("a job namespace with no team: %v", err)
	}
}

func TestADatasetsTeamComesFromItsNamespace(t *testing.T) {
	r := rules(t)
	for ref, want := range map[lineage.Ref]string{
		{Namespace: "kafka://kafka.internal:9092", Name: "ingest.orders"}:     "team-ingest",
		{Namespace: "iceberg://polaris.internal/sales", Name: "gold.revenue"}: "team-sales",
		{Namespace: "s3://bucket.internal", Name: "raw/x"}:                    owner.Unowned,
	} {
		if got := r.DatasetTeam(ref); got != want {
			t.Errorf("%s: %q, want %q", ref, got, want)
		}
	}
}

func TestTheSendersTeam(t *testing.T) {
	r := rules(t)
	if got, err := r.SenderTeam(workload("team-sales")); err != nil || got != "team-sales" {
		t.Fatalf("workload: %q, %v", got, err)
	}
	// A person's team depends on the job, so an event naming none is
	// refused.
	if _, err := r.SenderTeam(person("/team-sales")); !errors.Is(err, owner.ErrNoTeam) {
		t.Fatalf("person: %v", err)
	}
}

func TestTheFirstMatchWins(t *testing.T) {
	r, err := owner.Compile(config.Ownership{Datasets: []config.Pattern{
		{Match: `^iceberg://[^/]+/sales/`, Team: "team-finance"},
		{Match: `^iceberg://[^/]+/([a-z]+)/`, Team: "team-$1"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.DatasetTeam(lineage.Ref{Namespace: "iceberg://p.internal/sales", Name: "t"}); got != "team-finance" {
		t.Fatalf("%q", got)
	}
}

// The first matching pattern decides, even when it names no team: a
// later, broader pattern does not take over.
func TestAnEmptyExpansionIsNoMatch(t *testing.T) {
	r, err := owner.Compile(config.Ownership{Workloads: []config.Pattern{
		{Match: `^ns-(.*)$`, Team: "$1"},
		{Match: `^ns-`, Team: "team-x"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.SenderTeam(workload("ns-")); !errors.Is(err, owner.ErrNoTeam) {
		t.Fatalf("%v", err)
	}
}

// A workload's namespace, a person's group and a person's job namespace
// must match a pattern whole, anchored or not; a dataset pattern matches
// anywhere in namespace/name.
func TestIdentityPatternsMatchTheWholeValue(t *testing.T) {
	r, err := owner.Compile(config.Ownership{
		Workloads:  []config.Pattern{{Match: `team-([a-z]+)`, Team: "team-$1"}},
		People:     []config.Pattern{{Match: `/?team-([a-z]+)`, Team: "team-$1"}},
		PersonJobs: []config.Pattern{{Match: `team-([a-z]+)`, Team: "team-$1"}},
		Datasets:   []config.Pattern{{Match: `kafka://[^/]+/([a-z]+)\.`, Team: "team-$1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.SenderTeam(workload("team-sales")); err != nil || got != "team-sales" {
		t.Fatalf("workload: %q, %v", got, err)
	}
	if got, err := r.SenderTeam(workload("sandbox-team-sales")); !errors.Is(err, owner.ErrNoTeam) {
		t.Errorf("a namespace holding a team's name: %q, %v", got, err)
	}
	job := lineage.Ref{Namespace: "team-sales", Name: "notebook"}
	if got, err := r.JobTeam(person("/team-sales"), job); err != nil || got != "team-sales" {
		t.Fatalf("a member: %q, %v", got, err)
	}
	if got, err := r.JobTeam(person("/ex-team-sales"), job); !errors.Is(err, owner.ErrNotMember) {
		t.Errorf("a group holding a team's name: %q, %v", got, err)
	}
	if got, err := r.JobTeam(person("/team-sales"), lineage.Ref{Namespace: "x-team-sales", Name: "n"}); !errors.Is(err, owner.ErrNoTeam) {
		t.Errorf("a job namespace holding a team's name: %q, %v", got, err)
	}
	if got := r.DatasetTeam(lineage.Ref{Namespace: "kafka://k.internal:9092", Name: "sales.orders"}); got != "team-sales" {
		t.Errorf("dataset: %q", got)
	}
}

func TestAPersonsTeamsAreThoseTheirGroupsName(t *testing.T) {
	r, err := owner.Compile(config.Ownership{People: []config.Pattern{{Match: "/?team-([a-z]+)", Team: "team-$1"}, {Match: "/leads/([a-z]+)", Team: "team-$1"}}})
	if err != nil {
		t.Fatal(err)
	}
	got := r.PersonTeams([]string{"/team-sales", "/staff", "/leads/sales", "/team-care", "/team-care/old"})
	if !slices.Equal(got, []string{"team-care", "team-sales"}) {
		t.Fatalf("teams %q", got)
	}
	if got := r.PersonTeams(nil); len(got) != 0 {
		t.Fatalf("without groups: %q", got)
	}
}

// Unowned is nobody's team: no pattern gives it to a sender.
func TestNoPatternGivesASenderTheTeamUnowned(t *testing.T) {
	whole := []config.Pattern{{Match: "(.*)", Team: "$1"}}
	r, err := owner.Compile(config.Ownership{Workloads: whole, People: whole, PersonJobs: whole})
	if err != nil {
		t.Fatal(err)
	}
	job := lineage.Ref{Namespace: owner.Unowned, Name: "x"}
	for _, s := range []sender.Sender{workload(owner.Unowned), person(owner.Unowned)} {
		if got, err := r.JobTeam(s, job); !errors.Is(err, owner.ErrNoTeam) {
			t.Errorf("a %s's job: %q, %v; want ErrNoTeam", s.Kind, got, err)
		}
	}
	if got, err := r.SenderTeam(workload(owner.Unowned)); !errors.Is(err, owner.ErrNoTeam) {
		t.Errorf("a workload: %q, %v; want ErrNoTeam", got, err)
	}
}

func TestAListedSenderIsFoundByIssuerAndSubject(t *testing.T) {
	issuer := workload("trino").Issuer
	l := owner.List([]config.Sender{{Issuer: issuer, Kind: "workload", ActsFor: []config.ActsFor{
		{Namespace: "trino", Name: "s", JobNamespaces: []string{"trino", "dashboards"}, Rate: config.Rate{PerSecond: 5, Burst: 6}}}}})
	a, ok := l.Find(workload("trino"))
	if !ok || !a.MayUse("trino") || !a.MayUse("dashboards") || a.MayUse("team-sales") || a.MayUse("") || a.Rate != (config.Rate{PerSecond: 5, Burst: 6}) {
		t.Fatalf("the listed one: %+v, %v", a, ok)
	}
	elsewhere, asPerson := workload("trino"), workload("trino")
	elsewhere.Issuer, asPerson.Kind = "https://other.internal", sender.Person
	for what, s := range map[string]sender.Sender{"another namespace": workload("team-sales"), "another issuer": elsewhere, "a person": asPerson, "nobody": {}} {
		if _, ok := l.Find(s); ok {
			t.Errorf("%s is listed", what)
		}
	}
	if !l.Keeps("dashboards") || l.Keeps("team-sales") || (owner.Listed{}).Keeps("trino") {
		t.Error("the wrong job namespaces are kept")
	}
	if _, ok := (owner.Listed{}).Find(workload("trino")); ok {
		t.Error("the zero value lists a workload")
	}
}
