// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package config_test

import (
	"fmt"
	"net/url"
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
	if len(c.Ownership.Datasets) != 4 || c.Ownership.Datasets[1].Team != "team-$1" {
		t.Fatalf("datasets %+v", c.Ownership.Datasets)
	}
	if len(c.Datasets.Aliases) != 3 || c.Datasets.Aliases[1].Name != "lake.$1.$2" {
		t.Fatalf("aliases %+v", c.Datasets.Aliases)
	}
	if c.Intake.MaxEventBytes != 1<<20 || c.Intake.Rate.PerSecond != 20 || c.Intake.Rate.Burst != 100 {
		t.Fatalf("intake %+v", c.Intake)
	}
	if c.Health != (config.Health{TimeZone: "Europe/Paris", Deviations: 3, MinTolerance: 10 * time.Minute, FadeAfter: 7 * 24 * time.Hour}) {
		t.Fatalf("health %+v", c.Health)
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
		{"senders:\n  - {issuer: https://a.internal, audience: a, kind: person}\n  - {issuer: https://a.internal, audience: b, kind: person}\n", "twice"},
		{"ownership:\n  datasets:\n    - {match: '(', team: x}\n", "datasets[0]"},
		{"ownership:\n  workloads:\n    - {match: '^x$'}\n", "team"},
		{"intake:\n  maxEventBytes: 99999999\n", "maxEventBytes"},
		{"intake:\n  rate: {perSecond: -1}\n", "perSecond"},
		{"health: {timeZone: Mars/Olympus}\n", "health.timeZone"},
		{"health: {deviations: -1}\n", "health.deviations"},
		{"health: {minTolerance: -1m}\n", "health.minTolerance"},
		{"health: {fadeAfter: -1h}\n", "health.fadeAfter"},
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
