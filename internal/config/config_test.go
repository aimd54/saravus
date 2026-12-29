// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package config_test

import (
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/config"
)

func TestTheExampleLoads(t *testing.T) {
	c, err := config.Load("../../docs/saravus.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Senders) != 2 || c.Senders[0].Kind != "workload" || c.Senders[1].GroupsClaim != "groups" {
		t.Fatalf("senders %+v", c.Senders)
	}
	want := []config.ActsFor{{Namespace: "trino", Name: "saravus-relay", JobNamespaces: []string{"trino", "dashboards"}, Rate: config.Rate{PerSecond: 200, Burst: 1000}}}
	if !reflect.DeepEqual(c.Senders[0].ActsFor, want) {
		t.Fatalf("actsFor %+v", c.Senders[0].ActsFor)
	}
	if len(c.Ownership.Datasets) != 4 || c.Ownership.Datasets[1].Team != "team-$1" {
		t.Fatalf("datasets %+v", c.Ownership.Datasets)
	}
	if len(c.Datasets.Aliases) != 3 || c.Datasets.Aliases[1].Name != "lake.$1.$2" {
		t.Fatalf("aliases %+v", c.Datasets.Aliases)
	}
	if k := c.Datasets.Kinds; len(k) != 2 || k[1] != (config.DatasetKind{Match: `amqp://rabbitmq\.internal:5672/.*`, Kind: "topic", Label: "RABBITMQ QUEUE"}) {
		t.Fatalf("kinds %+v", c.Datasets.Kinds)
	}
	if c.Intake.MaxEventBytes != 1<<20 || c.Intake.Rate.PerSecond != 20 || c.Intake.Rate.Burst != 100 {
		t.Fatalf("intake %+v", c.Intake)
	}
	if c.Health != (config.Health{TimeZone: "Europe/Paris", Deviations: 3, MinTolerance: 10 * time.Minute, FadeAfter: 7 * 24 * time.Hour}) {
		t.Fatalf("health %+v", c.Health)
	}
	if r := c.Retention; *r.RawEventsDays != 14 || *r.RunsDays != 90 || *r.HopsDays != 400 {
		t.Fatalf("retention %d, %d, %d", *r.RawEventsDays, *r.RunsDays, *r.HopsDays)
	}
	if r := c.Relay; r == nil || r.JobNamespace != "trino" || r.DatasetNamespace != "trino://trino.internal:8080" || r.Users["etl"] != "team-ingest" {
		t.Fatalf("relay %+v", r)
	} else if d := r.Dashboards; d == nil || d.JobNamespace != "dashboards" || !slices.Equal(d.Principals, []string{"superset"}) || len(d.List) != 1 || d.MaxOthers != 1000 {
		t.Fatalf("dashboards %+v", d)
	}
	if m := c.Metrics; m.URL == "" || m.Streams.CheckpointAge == "" || m.Streams.Alerts == "" || len(m.Streams.Numbers) != 2 || m.Topics.Lag == "" {
		t.Fatalf("metrics %+v", c.Metrics)
	}
	if cat := c.Catalog; cat.URL == "" || cat.Warehouse == "" || cat.Timeout != 5*time.Second || len(cat.Tables) != 1 {
		t.Fatalf("catalog %+v", c.Catalog)
	}
	if c.Metrics.Exchange != (config.Exchange{Audience: "metrics", Scope: "metrics"}) || c.Catalog.Exchange != (config.Exchange{Audience: "catalog", Scope: "catalog"}) {
		t.Fatalf("exchanges %+v %+v", c.Metrics.Exchange, c.Catalog.Exchange)
	}
	if l := c.Login; l == nil || l.PublicURL != "https://saravus.internal" || l.AssertionFile == "" || len(l.Admins) != 1 || l.MaxAge != 12*time.Hour {
		t.Fatalf("login %+v", l)
	}
}

const loginYAML = "ownership: {people: [{match: team-a, team: a}]}\n" +
	"login:\n  issuer: https://sso.internal/realms/platform\n  clientID: saravus\n  publicURL: https://saravus.internal/\n"

func TestLoginFillsItsDefaults(t *testing.T) {
	c, err := config.Parse([]byte(loginYAML + "  clientSecretFile: /secret\n"))
	if err != nil {
		t.Fatal(err)
	}
	l := c.Login
	if l.PublicURL != "https://saravus.internal" || !slices.Equal(l.Scopes, []string{"openid"}) || l.GroupsClaim != "groups" || l.MaxAge != 12*time.Hour {
		t.Fatalf("login %+v", l)
	}
	if c, err := config.Parse(nil); err != nil || c.Login != nil {
		t.Fatalf("without the section: %+v, %v", c.Login, err)
	}
}

func TestLoginRefuses(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"no credential":               {loginYAML, "give one of assertionFile and clientSecretFile"},
		"two credentials":             {loginYAML + "  assertionFile: /a\n  clientSecretFile: /b\n", "give one of assertionFile and clientSecretFile"},
		"an empty section":            {"login:\n", "login: the section is empty"},
		"a section of nothing":        {"login: {}\n", "login.clientID is required"},
		"issuer over http":            {"login: {issuer: 'http://sso.internal'}\n", `login.issuer "http://sso.internal" must use https`},
		"publicURL over http":         {"login: {publicURL: 'http://saravus.internal'}\n", `login.publicURL "http://saravus.internal" must use https`},
		"publicURL with path":         {"login: {publicURL: 'https://apps.internal/saravus'}\n", "give the scheme, host and port alone"},
		"publicURL with user":         {"login: {publicURL: 'https://a:b@apps.internal'}\n", "give the scheme, host and port alone"},
		"no openid scope":             {loginYAML + "  scopes: [profile]\n", "login.scopes: openid is required"},
		"an empty admin group":        {loginYAML + "  admins: ['']\n", "login.admins: a group is empty"},
		"a negative maxAge":           {loginYAML + "  maxAge: -1h\n", "login.maxAge -1h0m0s: must be positive"},
		"nobody has a team":           {"login: {clientID: saravus}\n", "login: ownership.people names no team"},
		"a metrics token":             {loginYAML + "  assertionFile: /a\nmetrics: {url: 'https://m.internal', tokenFile: /t}\n", "metrics.tokenFile: one token for everyone"},
		"a catalog token":             {loginYAML + "  assertionFile: /a\ncatalog: {url: 'https://c.internal', tokenFile: /t}\n", "catalog.tokenFile: one token for everyone"},
		"an audience without a scope": {loginYAML + "  assertionFile: /a\nmetrics: {url: 'https://m.internal', audience: metrics}\n", "metrics: give both audience and scope, or neither"},
		"a scope without an audience": {loginYAML + "  assertionFile: /a\ncatalog: {url: 'https://c.internal', scope: catalog}\n", "catalog: give both audience and scope, or neither"},
		"an audience without a login": {"metrics: {url: 'https://m.internal', audience: metrics, scope: metrics}\n", "metrics.audience: only a login has a person's token to exchange"},
	} {
		if _, err := config.Parse([]byte(tc.in)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want %q", name, err, tc.want)
		}
	}
	loopback := strings.NewReplacer("https://sso.internal", "http://127.0.0.1:8180", "https://saravus.internal/", "http://localhost:8080").Replace(loginYAML)
	if _, err := config.Parse([]byte(loopback + "  clientSecretFile: /s\n")); err != nil {
		t.Errorf("on loopback: %v", err)
	}
}

// days are the day counts of a file, raw events, runs and hops.
func days(t *testing.T, file string) [3]int {
	t.Helper()
	c, err := config.Parse([]byte(file))
	if err != nil {
		t.Fatalf("%q: %v", file, err)
	}
	return [3]int{*c.Retention.RawEventsDays, *c.Retention.RunsDays, *c.Retention.HopsDays}
}

func TestRetentionFillsWhatIsLeftOut(t *testing.T) {
	for file, want := range map[string][3]int{
		"":             {14, 90, 400},
		"retention:\n": {14, 90, 400},
		"retention: {rawEventsDays: 1, runsDays: 7, hopsDays: 35}\n":            {1, 7, 35},
		"retention: {rawEventsDays: 0}\n":                                       {0, 90, 400},
		"retention: {runsDays: 365}\n":                                          {14, 365, 400},
		"retention: {hopsDays: 36500, runsDays: 36500, rawEventsDays: 90}\n":    {90, 36500, 36500},
		"retention: {hopsDays: 60, runsDays: 60}\nhealth: {fadeAfter: 1440h}\n": {14, 60, 60},
	} {
		if got := days(t, file); got != want {
			t.Errorf("%q: %v, want %v", file, got, want)
		}
	}
}

func TestDefaults(t *testing.T) {
	c, err := config.Parse([]byte("senders:\n  - {issuer: https://sso.internal, audience: saravus, kind: person}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Senders[0].GroupsClaim != "groups" || c.Intake.MaxEventBytes != 1<<20 || c.Intake.Rate.PerSecond != 20 || c.Intake.Rate.Burst != 100 {
		t.Fatalf("defaults %+v", c)
	}
	if c.Health != (config.Health{TimeZone: "UTC", Deviations: 3, MinTolerance: 10 * time.Minute, FadeAfter: 7 * 24 * time.Hour}) {
		t.Fatalf("health defaults %+v", c.Health)
	}
}

func TestRefused(t *testing.T) {
	for _, tc := range []struct{ yaml, want string }{
		{"senderz: []\n", "field senderz not found"},
		{"senders:\n  - {issuer: http://sso.internal, audience: a, kind: person}\n", "https"},
		{"senders:\n  - {issuer: https://a.internal, kind: person}\n", "audience"},
		{"senders:\n  - {issuer: https://a.internal, audience: a, kind: workload, jwksURL: http://keys.internal/k}\n", "jwksURL \"http://keys.internal/k\" must use https"},
		{"senders:\n  - {issuer: https://a.internal, audience: a, kind: workload, jwksURL: keys.internal/k}\n", "not a URL"},
		{"senders:\n  - {issuer: https://a.internal, audience: a, kind: robot}\n", `kind "robot"`},
		{"senders:\n  - {issuer: https://a.internal, audience: a, kind: workload, groupsClaim: g}\n", "groupsClaim"},
		{"senders:\n  - {issuer: https://a.internal, audience: a, kind: workload, jwksURL: https://a.internal/k, jwksFile: /k}\n", "both"},
		{"senders:\n  - {issuer: https://a.internal, audience: a, kind: workload, jwksTokenFile: /t}\n", "senders[0]: jwksTokenFile requires jwksURL"},
		{"senders:\n  - {issuer: https://a.internal, audience: a, kind: workload, jwksFile: /k, jwksTokenFile: /t}\n", "senders[0]: jwksTokenFile requires jwksURL"},
		{"senders:\n  - {issuer: https://a.internal, audience: a, kind: person}\n  - {issuer: https://a.internal, audience: b, kind: person}\n", "twice"},
		{"ownership:\n  datasets:\n    - {match: '(', team: x}\n", "datasets[0]"},
		{"ownership:\n  workloads:\n    - {match: '^x$'}\n", "team"},
		{"intake:\n  maxEventBytes: 99999999\n", "maxEventBytes"},
		{"intake:\n  rate: {perSecond: -1}\n", "perSecond"},
		{"health: {timeZone: Mars/Olympus}\n", "health.timeZone"},
		{"health: {deviations: -1}\n", "health.deviations"},
		{"health: {minTolerance: -1m}\n", "health.minTolerance"},
		{"health: {fadeAfter: -1h}\n", "health.fadeAfter"},
		{"retention: {rawEventsDays: -1}\n", "retention.rawEventsDays -1: from 0, which keeps none, to 90"},
		{"retention: {rawEventsDays: 91}\n", "retention.rawEventsDays 91: from 0, which keeps none, to 90"},
		{"retention: {runsDays: 6}\n", "retention.runsDays 6: at least 7"},
		{"retention: {runsDays: 0}\n", "retention.runsDays 0: at least 7"},
		{"retention: {hopsDays: 34, runsDays: 7}\n", "retention.hopsDays 34: at least 35, or monthly jobs leave their journeys between two runs"},
		{"retention: {hopsDays: 0}\n", "retention.hopsDays 0: at least 35"},
		{"retention: {hopsDays: 60}\n", "retention.hopsDays 60: at least runsDays, 90, since runs go with their job"},
		{"retention: {runsDays: 401}\n", "retention.hopsDays 400: at least runsDays, 401"},
		{"retention: {hopsDays: 40, runsDays: 7}\nhealth: {fadeAfter: 1440h}\n", "retention.hopsDays 40: at least health.fadeAfter, 1440h"},
		{"retention: {hopsDays: 200000}\n", "retention.hopsDays 200000: at most 36500"},
		{"retention: {runsDays: 200000, hopsDays: 200000}\n", "retention.runsDays 200000: at least 7, and at most 36500"},
		{"retention: {runsDays: 90d}\n", "cannot unmarshal"},
		{"retention: {eventsDays: 3}\n", "field eventsDays not found"},
		{"metrics: {url: http://metrics.internal}\n", "metrics.url \"http://metrics.internal\" must use https"},
		{"metrics:\n  streams: {alerts: 'ALERTS'}\n", "metrics.url is required"},
		{"metrics:\n  url: https://m.internal\n  topics: {lag: 'x{a=\"{{job.id}}\"}'}\n", `metrics.topics.lag: no placeholder "job.id"`},
		{"metrics:\n  url: https://m.internal\n  streams:\n    numbers: [{label: restarts}]\n", "metrics.streams.numbers[0]: a label and a query are required"},
		{"metrics: {url: https://m.internal, timeout: -1s}\n", "metrics.timeout"},
		{"metrics:\n  url: https://m.internal\n  streams: {lateAfter: -1m}\n", "metrics.streams.lateAfter"},
		{"catalog: {url: http://polaris.internal}\n", "catalog.url \"http://polaris.internal\" must use https"},
		{"catalog: {url: polaris.internal}\n", "not a URL"},
		{"catalog: {url: https://polaris.internal, timeout: -1s}\n", "catalog.timeout"},
		{"catalog:\n  tables: [{match: x, namespace: a, table: b}]\n", "catalog.url is required"},
		{"catalog:\n  url: https://polaris.internal\n  tables: [{match: x, namespace: a}]\n", "catalog.tables[0]: match, namespace and table are required"},
		{"catalog:\n  url: https://polaris.internal\n  tables: [{match: '(', namespace: a, table: b}]\n", "catalog.tables[0]: error parsing"},
		{"catalog:\n  url: https://polaris.internal\n  tables: [{match: 'a/(.+)', namespace: a, table: $2}]\n", `catalog.tables[0]: match has no group "2"`},
	} {
		_, err := config.Parse([]byte(tc.yaml))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: err %v, want one mentioning %q", tc.yaml, err, tc.want)
		}
	}
}

func TestMetricsDefaults(t *testing.T) {
	c, err := config.Parse([]byte("metrics:\n  url: https://m.internal\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Metrics.Timeout != 5*time.Second || c.Metrics.Streams.LateAfter != 10*time.Minute {
		t.Fatalf("metrics defaults %+v", c.Metrics)
	}
	c, err = config.Parse(nil)
	if err != nil || c.Metrics.Streams.LateAfter != 10*time.Minute || c.Metrics.URL != "" {
		t.Fatalf("without metrics: %+v, %v", c.Metrics, err)
	}
}

func TestATemplateIsExpanded(t *testing.T) {
	for _, tc := range []struct{ template, name, team, want string }{
		{`ALERTS{stream_job="{{job.metricName}}"}`, "ingest-orders", "", `ALERTS{stream_job="ingest_orders"}`},
		{`x{job="{{ job.name }}", team="{{team}}"}`, "ingest-orders", "team-ingest", `x{job="ingest-orders", team="team-ingest"}`},
		{`x{job="{{job.name}}"}`, `a"b\c`, "", `x{job="a\"b\\c"}`},
		{`x{job="{{job.metricName}}"}`, "lake.ingest/orders é", "", `x{job="lake_ingest_orders__"}`},
	} {
		if got := config.Template(tc.template).Expand(tc.name, tc.team); got != tc.want {
			t.Errorf("Expand(%q, %q) = %s; want %s", tc.template, tc.name, got, tc.want)
		}
	}
}

func TestEveryErrorIsListed(t *testing.T) {
	_, err := config.Parse([]byte("senders:\n  - {issuer: http://a.internal, kind: robot}\n"))
	if err == nil {
		t.Fatal("accepted")
	}
	for _, want := range []string{"https", "audience", `kind "robot"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v: missing %q", err, want)
		}
	}
}

func TestLoopbackIssuersMayUseHTTP(t *testing.T) {
	if _, err := config.Parse([]byte("senders:\n  - {issuer: http://127.0.0.1:9999, audience: a, kind: workload, jwksURL: http://localhost:9999/k}\n")); err != nil {
		t.Fatal(err)
	}
}

func TestSecure(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://keys.internal/k":          true,
		"HTTPS://keys.internal/k":          true,
		"http://localhost:9999/k":          true,
		"http://127.0.0.1/k":               true,
		"http://[::1]/k":                   true,
		"http://evil.internal@localhost/k": true,
		"http://keys.internal/k":           false,
		"HTTP://keys.internal/k":           false,
		"http://127.0.0.1.nip.io/k":        false,
		"http://localhost.evil.internal/k": false,
		"http://localhost@evil.internal/k": false,
		"http://localhost./k":              false,
		"http://0.0.0.0/k":                 false,
		"ws://localhost/k":                 false,
		"//localhost/k":                    false,
		"localhost/k":                      false,
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := config.Secure(u); got != want {
			t.Errorf("%s: Secure %v, want %v", raw, got, want)
		}
	}
}

func TestDatabaseURL(t *testing.T) {
	t.Setenv(config.DatabaseEnv, "")
	if _, err := config.DatabaseURL(); err == nil || !strings.Contains(err.Error(), config.DatabaseEnv) {
		t.Fatalf("err %v", err)
	}
	t.Setenv(config.DatabaseEnv, "postgres://db.internal/saravus")
	if u, err := config.DatabaseURL(); err != nil || u != "postgres://db.internal/saravus" {
		t.Fatalf("%q, %v", u, err)
	}
}

func TestAnAliasNamesGroupsItsMatchHas(t *testing.T) {
	for _, tc := range []struct{ match, namespace, name, want string }{
		{`a/(.+)`, "n", "x.$1", ""},
		{`a/(?P<table>.+)`, "n", "x.${table}", ""},
		{`a/(.+)`, "n", "${1}_x", ""},
		{`a/(.+)`, "n", "$$2", ""},
		{`a/(.+)`, "n", "$1_x", `no group "1_x"`},
		{`a/(.+)`, "n$2", "x", `no group "2"`},
		{`a/(.+)`, "n", "${table}", `no group "table"`},
		{`a/(`, "n", "x", "missing closing )"},
		{`a/(.+)`, "", "x", "are required"},
		{`a/(.+)`, "n", "", "are required"},
		{"", "n", "x", "are required"},
	} {
		y := fmt.Sprintf("datasets:\n  aliases:\n    - {match: '%s', namespace: '%s', name: '%s'}\n", tc.match, tc.namespace, tc.name)
		_, err := config.Parse([]byte(y))
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s: %v", y, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "datasets.aliases[0]") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want %q", y, err, tc.want)
		}
	}
}

func TestCatalogDefaults(t *testing.T) {
	c, err := config.Parse([]byte("catalog: {url: http://localhost:8181/api/catalog}\n"))
	if err != nil || c.Catalog.Timeout != 5*time.Second {
		t.Fatalf("catalog defaults %+v, %v", c.Catalog, err)
	}
}

func TestATableIsLocated(t *testing.T) {
	tables, err := config.CompileTables([]config.TableMap{
		{Match: `iceberg://lakehouse/lake\.([^.]+)\.([^.]+)`, Namespace: "$1", Table: "$2"},
		{Match: `iceberg://lakehouse/(?P<ns>[^.]+\.[^.]+)/(\w+)`, Namespace: "${ns}", Table: "$2"},
		{Match: `iceberg://lakehouse/(.*)`, Namespace: "$1", Table: "t"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dataset, table string
		namespace      []string
	}{
		{"iceberg://lakehouse/lake.ingest.orders", "orders", []string{"ingest"}},
		{"iceberg://lakehouse/a.b/orders", "orders", []string{"a", "b"}},
		// The match covers the whole name, so the first rule leaves it.
		{"iceberg://lakehouse/lake.ingest.orders.v2", "t", []string{"lake", "ingest", "orders", "v2"}},
		// An empty namespace part names no table.
		{"iceberg://lakehouse/a..b", "", nil},
		{"iceberg://lakehouse/", "", nil},
		{"kafka://kafka.internal/orders", "", nil},
	} {
		ns, table, ok := tables.Locate(tc.dataset)
		if ok != (tc.table != "") || table != tc.table || !slices.Equal(ns, tc.namespace) {
			t.Errorf("Locate(%s) = %q %q %v; want %q %q", tc.dataset, ns, table, ok, tc.namespace, tc.table)
		}
	}
}

// actsFor is a workload issuer whose list holds entries, one per line.
func actsFor(entries ...string) string {
	return "senders:\n  - issuer: https://a.internal\n    audience: a\n    kind: workload\n    actsFor:\n      - " + strings.Join(entries, "\n      - ") + "\n"
}

func TestAListedSenderTakesTheSharedRateUnlessGivenItsOwn(t *testing.T) {
	c, err := config.Parse([]byte(actsFor("{namespace: a, name: relay.v1, jobNamespaces: [x]}",
		"{namespace: b, name: relay, jobNamespaces: [y, 'trino://trino.internal:8080'], rate: {perSecond: 50}}",
		"{namespace: b, name: other, jobNamespaces: [z], rate: {burst: 7}}") + "intake: {rate: {perSecond: 3, burst: 4}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	var got []config.Rate
	for _, a := range c.Senders[0].ActsFor {
		got = append(got, a.Rate)
	}
	if want := []config.Rate{{PerSecond: 3, Burst: 4}, {PerSecond: 50, Burst: 4}, {PerSecond: 3, Burst: 7}}; !slices.Equal(got, want) {
		t.Fatalf("rates %+v, want %+v", got, want)
	}
}

func TestActsForRefuses(t *testing.T) {
	person := "senders:\n  - issuer: https://a.internal\n    audience: a\n    kind: person\n    actsFor: [{namespace: a, name: r, jobNamespaces: [x]}]\n"
	otherIssuer := "  - issuer: https://b.internal\n    audience: a\n    kind: workload\n    actsFor: [{namespace: a, name: r, jobNamespaces: [x]}]\n"
	for name, tc := range map[string]struct{ in, want string }{
		"a person":                          {person, "senders[0]: actsFor applies to workloads only"},
		"an unknown key":                    {actsFor("{namespace: a, name: r, jobNamespaces: [x], team: t}"), "field team not found"},
		"no namespace":                      {actsFor("{name: r, jobNamespaces: [x]}"), `senders[0].actsFor[0]: namespace "" is not a Kubernetes namespace`},
		"a namespace holding a colon":       {actsFor("{namespace: 'a:b', name: r, jobNamespaces: [x]}"), `namespace "a:b" is not a Kubernetes namespace`},
		"a pattern for a namespace":         {actsFor("{namespace: 'team-.*', name: r, jobNamespaces: [x]}"), `namespace "team-.*" is not a Kubernetes namespace`},
		"a namespace ending in a line feed": {actsFor(`{namespace: "a\n", name: r, jobNamespaces: [x]}`), "is not a Kubernetes namespace"},
		"no name":                           {actsFor("{namespace: a, jobNamespaces: [x]}"), `senders[0].actsFor[0]: name "" is not a ServiceAccount's`},
		"a name holding a colon":            {actsFor("{namespace: a, name: 'b:r', jobNamespaces: [x]}"), `name "b:r" is not a ServiceAccount's`},
		"a namespace a pattern gives a team": {actsFor("{namespace: team-a, name: r, jobNamespaces: [x]}") + "ownership: {workloads: [{match: other, team: o}, {match: 'team-(.+)', team: 'team-$1'}]}\n",
			`senders[0].actsFor[0]: ownership.workloads[1] gives namespace "team-a" a team, and a workload that states teams may have none`},
		"no job namespaces":                 {actsFor("{namespace: a, name: r}"), "senders[0].actsFor[0]: a job namespace is required"},
		"an empty job namespace":            {actsFor("{namespace: a, name: r, jobNamespaces: ['']}"), "a job namespace is empty"},
		"a job namespace of spaces":         {actsFor("{namespace: a, name: r, jobNamespaces: [' ']}"), "a job namespace is empty"},
		"spaces around a job namespace":     {actsFor("{namespace: a, name: r, jobNamespaces: ['x ']}"), `job namespace "x " has spaces around it`},
		"a job namespace twice":             {actsFor("{namespace: a, name: r, jobNamespaces: [x, x]}"), `job namespace "x" is listed twice`},
		"a job namespace of two senders":    {actsFor("{namespace: a, name: r, jobNamespaces: [x]}", "{namespace: a, name: s, jobNamespaces: [x]}"), `senders[0].actsFor[1]: job namespace "x" is listed twice`},
		"a job namespace under two issuers": {actsFor("{namespace: a, name: r, jobNamespaces: [x]}") + otherIssuer, `senders[1].actsFor[0]: job namespace "x" is listed twice`},
		"a ServiceAccount twice":            {actsFor("{namespace: a, name: r, jobNamespaces: [x]}", "{namespace: a, name: r, jobNamespaces: [y]}"), "senders[0].actsFor[1]: ServiceAccount a/r is listed twice"},
		"a negative rate":                   {actsFor("{namespace: a, name: r, jobNamespaces: [x], rate: {perSecond: -1}}"), "senders[0].actsFor[0].rate.perSecond -1: must be positive"},
		"a rate that is not a number":       {actsFor("{namespace: a, name: r, jobNamespaces: [x], rate: {perSecond: .nan}}"), "rate.perSecond NaN: must be positive"},
		"an infinite rate":                  {actsFor("{namespace: a, name: r, jobNamespaces: [x], rate: {perSecond: .inf}}"), "rate.perSecond +Inf: must be positive"},
		"a negative burst":                  {actsFor("{namespace: a, name: r, jobNamespaces: [x], rate: {burst: -1}}"), "senders[0].actsFor[0].rate.burst -1: at least 1"},
	} {
		if _, err := config.Parse([]byte(tc.in)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want %q", name, err, tc.want)
		}
	}
	part := actsFor("{namespace: my-team-a, name: r, jobNamespaces: [x]}") + "ownership: {workloads: [{match: team-a, team: a}]}\n"
	if _, err := config.Parse([]byte(part)); err != nil {
		t.Errorf("a pattern matching a part of the namespace: %v", err)
	}
	same := actsFor("{namespace: a, name: r, jobNamespaces: [x]}") + strings.Replace(otherIssuer, "[x]", "[y]", 1)
	if _, err := config.Parse([]byte(same)); err != nil {
		t.Errorf("one ServiceAccount name under two issuers: %v", err)
	}
}

func TestTheSourceURL(t *testing.T) {
	for in, ok := range map[string]bool{
		"https://git.internal/data/saravus/-/tree/v1": true,
		"http://git.internal/saravus.tar.gz":          true,
		"javascript:alert(1)":                         false,
		"ftp://git.internal/saravus":                  false,
		"//git.internal/saravus":                      false,
		"git.internal/saravus":                        false,
		"https:///saravus":                            false,
		"https://reader:s3cret@git.internal/saravus":  false,
	} {
		c, err := config.Parse([]byte("sourceURL: " + in))
		switch {
		case ok && (err != nil || c.SourceURL != in):
			t.Errorf("%s: %q, %v", in, c.SourceURL, err)
		case !ok && (err == nil || !strings.Contains(err.Error(), "sourceURL")):
			t.Errorf("%s: err %v, want it refused", in, err)
		case !ok && strings.Contains(err.Error(), "s3cret"):
			t.Errorf("the refusal holds the password: %v", err)
		}
	}
}
