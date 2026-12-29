// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package config_test

import (
	"net/url"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/config"
)

func compile(t *testing.T, l ...config.Link) config.Links {
	t.Helper()
	links, err := config.CompileLinks(l)
	if err != nil {
		t.Fatal(err)
	}
	return links
}

func TestLinksOfTheExample(t *testing.T) {
	c, err := config.Load("../../docs/saravus.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	links := compile(t, c.Links...)
	for name, tc := range map[string]struct {
		hop  config.LinkedHop
		want []config.Address
	}{
		"a DAG": {config.LinkedHop{Integration: "AIRFLOW", Namespace: "team-sales", Name: "daily_revenue", EngineID: "scheduled__2026-12-13T00:00:00+00:00"},
			[]config.Address{{Label: "Airflow", URL: "https://airflow.internal/dags/daily_revenue/runs/scheduled__2026-12-13T00%3A00%3A00%2B00%3A00"}}},
		"a Spark application": {config.LinkedHop{Integration: "SPARK", Namespace: "team-sales", Name: "daily_revenue", EngineID: "app-20261016021402-0007"},
			[]config.Address{{Label: "Spark History", URL: "https://spark-history.internal/history/app-20261016021402-0007/"}}},
		"a Trino query": {config.LinkedHop{Integration: "TRINO", Namespace: "trino", Name: "etl/lake.gold.revenue", EngineID: "20261215_160357_00004_izzmi"},
			[]config.Address{{Label: "Trino", URL: "https://trino.internal/ui/#/queries/20261215_160357_00004_izzmi"}}},
		"a task in a group": {config.LinkedHop{Integration: "AIRFLOW", Namespace: "team-sales", Name: "daily_revenue.load.orders", EngineID: "by hand"},
			[]config.Address{{Label: "Airflow", URL: "https://airflow.internal/dags/daily_revenue/runs/by%20hand/tasks/load.orders"}}},
		"a Flink job": {config.LinkedHop{Integration: "FLINK", Namespace: "team-ingest", Name: "ingest-orders", EngineID: "e3e2fec7cd98b33e3d5e1cf2e9445709"},
			[]config.Address{{Label: "Flink", URL: "https://flink.internal/#/job/running/e3e2fec7cd98b33e3d5e1cf2e9445709/overview"}}},
		"a Flink job without its ID": {config.LinkedHop{Integration: "FLINK", Namespace: "team-ingest", Name: "ingest-orders"}, nil},
		"a named dashboard": {config.LinkedHop{Integration: "SUPERSET", Namespace: "dashboards", Name: "Revenue (net) (12)"},
			[]config.Address{{Label: "Superset", URL: "https://superset.internal/superset/dashboard/12/"}}},
		"a dashboard without a name": {config.LinkedHop{Integration: "SUPERSET", Namespace: "dashboards", Name: "7"},
			[]config.Address{{Label: "Superset", URL: "https://superset.internal/superset/dashboard/7/"}}},
		"a job of no integration":            {config.LinkedHop{Namespace: "team-sales", Name: "daily_revenue"}, nil},
		"a table named as a DAG":             {config.LinkedHop{Dataset: true, Namespace: "team-sales", Name: "daily_revenue"}, nil},
		"a job no entry has the integration": {config.LinkedHop{Integration: "DBT", Namespace: "team-sales", Name: "daily_revenue"}, nil},
	} {
		if got := links.Of(tc.hop); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

func TestLinksOfADataset(t *testing.T) {
	links := compile(t,
		config.Link{Label: "Any", URL: "https://a.internal/{{dataset.namespace}}/{{ dataset.name }}?team={{team}}"},
		config.Link{Label: "Lake", Match: `iceberg://(?P<lake>[^/]+)/(.*)\.(.*)`, URL: "https://b.internal/${lake}/${2}_/$3#$$"},
		config.Link{Label: "Topic", Match: `kafka://.*`, URL: "https://c.internal/"})
	table := config.LinkedHop{Dataset: true, Namespace: "iceberg://lakehouse", Name: "lake.gold.revenue", Team: "team-sales"}
	want := []config.Address{
		{Label: "Any", URL: "https://a.internal/iceberg%3A%2F%2Flakehouse/lake.gold.revenue?team=team-sales"},
		{Label: "Lake", URL: "https://b.internal/lakehouse/lake.gold_/revenue#$"},
	}
	if got := links.Of(table); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
}

// Every placeholder and group is filled with every hostile value, in a path,
// a query and a fragment. The address keeps its shape and gives the value
// back.
func TestHostileNamesInLinks(t *testing.T) {
	values := []string{"a/b", "../../admin", "/", "//evil.example", "a?b=c&d", "a#b", "%2e%2e", "%", "100%25", `"><script>`, "'", `\\evil.example\`,
		"@evil.example", ":443", "javascript:alert(1)", "a\nb", "\r\nLocation: x", "\t", "\x01\x7f", "é", "日本", "\u202e", "\xff", " ", "$1", "{{team}}", "...", "a..b", ".a", "+"}
	hops := map[string]func(v string) config.LinkedHop{
		"{{job.name}}":      func(v string) config.LinkedHop { return config.LinkedHop{Name: v, Namespace: "ns"} },
		"{{job.namespace}}": func(v string) config.LinkedHop { return config.LinkedHop{Name: "n", Namespace: v} },
		"{{team}}":          func(v string) config.LinkedHop { return config.LinkedHop{Name: "n", Namespace: "ns", Team: v} },
		"{{run.id}}":        func(v string) config.LinkedHop { return config.LinkedHop{Name: "n", Namespace: "ns", RunID: v} },
		"{{run.engineID}}":  func(v string) config.LinkedHop { return config.LinkedHop{Name: "n", Namespace: "ns", EngineID: v} },
		"$1":                func(v string) config.LinkedHop { return config.LinkedHop{Name: v, Namespace: "ns"} },
	}
	for ref, hop := range hops {
		link := config.Link{Label: "L", Integration: "X", URL: "https://tool.internal:8443/a/" + ref + "/b?q=" + ref + "&r=1#f/" + ref + "/g"}
		if ref == "$1" {
			link.Match = `ns/((?s:.*))`
		}
		links := compile(t, link)
		of := func(v string) []config.Address {
			h := hop(v)
			h.Integration = "X"
			return links.Of(h)
		}
		for _, v := range values {
			got := of(v)
			if len(got) != 1 {
				t.Errorf("%s of %q gives %+v", ref, v, got)
				continue
			}
			u, err := url.Parse(got[0].URL)
			if err != nil {
				t.Errorf("%s of %q: %v", ref, v, err)
				continue
			}
			q := u.Query()
			if u.Scheme != "https" || u.Host != "tool.internal:8443" || u.User != nil || strings.Count(u.EscapedPath(), "/") != 3 ||
				u.Path != "/a/"+v+"/b" || len(q) != 2 || q.Get("q") != v || q.Get("r") != "1" || u.Fragment != "f/"+v+"/g" {
				t.Errorf("%s of %q gives %s", ref, v, got[0].URL)
			}
			if i := strings.IndexFunc(got[0].URL, func(r rune) bool { return r <= ' ' || r >= 0x7f || strings.ContainsRune("\"'<>\\`", r) }); i >= 0 {
				t.Errorf("%s of %q leaves %q in %s", ref, v, got[0].URL[i], got[0].URL)
			}
		}
		for _, v := range []string{"", ".", "..", strings.Repeat("a", 2048), strings.Repeat("é", 400)} {
			if got := of(v); got != nil {
				t.Errorf("%s of %.20q gives %+v, want no link", ref, v, got)
			}
		}
	}
}

func TestTheLongestLink(t *testing.T) {
	links := compile(t, config.Link{Label: "L", URL: "https://h/{{dataset.name}}"})
	fits := strings.Repeat("a", 2048-len("https://h/"))
	if got := links.Of(config.LinkedHop{Dataset: true, Name: fits}); len(got) != 1 || len(got[0].URL) != 2048 {
		t.Errorf("2,048 bytes give %d links", len(got))
	}
	if got := links.Of(config.LinkedHop{Dataset: true, Name: fits + "a"}); got != nil {
		t.Error("2,049 bytes give a link")
	}
}

// A value far over the limit costs no more than the longest address.
func TestAHugeValueIsNotWrittenOut(t *testing.T) {
	links := compile(t, config.Link{Label: "L", Integration: "FLINK", URL: "https://h/{{run.engineID}}"})
	h := config.LinkedHop{Integration: "FLINK", EngineID: strings.Repeat("/", 8<<20)}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got := links.Of(h)
	runtime.ReadMemStats(&after)
	if took := after.TotalAlloc - before.TotalAlloc; got != nil || took > 64<<10 {
		t.Errorf("%d links, and %d bytes allocated", len(got), took)
	}
}

func TestLinksRefuse(t *testing.T) {
	const https, written = "must use https", "write out the host and port"
	for _, tc := range []struct{ url, match, want string }{
		{"http://tool.internal/", "", https},
		{"http://127.0.0.1.evil.example/", "", https},
		{"javascript:alert(1)", "", https},
		{"javascript://tool.internal/%0Aalert(1)", "", https},
		{"data:text/html,x", "", https},
		{"file:///etc/passwd", "", https},
		{"ftp://tool.internal/", "", https},
		{"vbscript:x", "", https},
		{"//tool.internal/", "", https},
		{"/dags/x", "", https},
		{"tool.internal/x", "", https},
		{"$1://tool.internal/", "(.*)/.*", https},
		{"{{dataset.name}}", "", https},
		{"https:{{dataset.name}}", "", https},
		{"https://{{dataset.name}}/", "", written},
		{"https://$1/x", "[a-z]+://([^/]+)/.*", written},
		{"https://tool.internal$1/x", "(.*)/.*", written},
		{"https://$1.tool.internal/x", "(.*)/.*", written},
		{"https://tool.internal:{{team}}/x", "", written},
		{"https://tool.internal:44{{team}}", "", written},
		{"https://tool.internal$$/x", "", written},
		{"https://tool.internal@evil.example/", "", written},
		{"https://user:password@tool.internal/", "", written},
		{"https://user@tool.internal/", "", written},
		{"https://%65vil.example/", "", written},
		{"https:///x", "", written},
		{"https://:443/x", "", written},
		{"https://tool.internal:/x", "", written},
		{"https://tool.internal:65536/x", "", "no port 65536"},
		{`https://tool.internal\@evil.example/`, "", "percent-encoded"},
		{"https://tool.internal/a b", "", "percent-encoded"},
		{" https://tool.internal/", "", "percent-encoded"},
		{"java\nscript:x", "", "percent-encoded"},
		{"https://tool.internal/é", "", "percent-encoded"},
		{"https://tool.internal/%{{team}}", "", "percent-encoded"},
		{"https://tool.internal/%2{{team}}", "", "percent-encoded"},
		{"https://tool.internal/{{team}", "", "percent-encoded"},
		{"https://tool.internal/$", "", "write $$"},
		{"https://tool.internal/$1", "", `match has no group "1"`},
		{"https://tool.internal/$2", "(.*)", `match has no group "2"`},
		{"https://tool.internal/$1_x", "(.*)", `match has no group "1_x"`},
		{"https://tool.internal/", "(", "missing closing"},
		{"https://tool.internal/", "team-a)|(?:x", "unexpected )"},
		{"https://999.1.1.1/x", "", "no browser opens"},
		{"https://1.2.3.4.5/x", "", "no browser opens"},
		{"https://tool.1/x", "", "no browser opens"},
		{"https://tool.0x/x", "", "no browser opens"},
		{"https://1.2.3.999./x", "", "no browser opens"},
		{"https://[1::2::3]/x", "", "is not a URL"},
		{"http://[::ffff:127.0.0.1]/x", "", "no browser opens"},
		{"https://tool.internal/{{job.name}}", "", `no placeholder "job.name"`},
		{"https://tool.internal/{{run.logURL}}", "", `no placeholder "run.logURL"`},
		{"", "", "a label and a url are required"},
	} {
		_, err := config.CompileLinks([]config.Link{{Label: "L", Match: tc.match, URL: tc.url}})
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "links[0]: ") {
			t.Errorf("%q: err %v, want %q", tc.url, err, tc.want)
		}
	}
	for _, in := range []string{
		"links: [{label: L, url: 'http://tool.internal/'}]",
		"links: [{url: 'https://tool.internal/'}]",
		"links: [{label: L, integration: FLINK, url: 'https://tool.internal/{{dataset.name}}'}]",
		"links: [{label: L, host: x, url: 'https://tool.internal/'}]",
	} {
		if _, err := config.Parse([]byte(in)); err == nil {
			t.Errorf("%s is accepted", in)
		}
	}
	for _, u := range []string{"http://localhost:8080/{{team}}", "http://127.0.0.1/x", "http://127.1.2.3/x", "https://10.0.0.5/x", "https://[::ffff:127.0.0.1]/x", "https://tool1.internal2/x", "https://1.tool/x", "http://[::1]:8080/x", "https://[2001:db8::1]/x", "https://tool.internal",
		"https://tool.internal?q={{team}}", "https://tool.internal#{{team}}", "HTTPS://tool.internal/a%20b/{{team}}@x"} {
		if _, err := config.CompileLinks([]config.Link{{Label: "L", URL: u}}); err != nil {
			t.Errorf("%q: %v", u, err)
		}
	}
}
