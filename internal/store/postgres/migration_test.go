// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
)

// numbered gives files whose first ones say nothing for the migrator, and
// whose others are sql, from the first that has to say what it needs.
func numbered(sql ...string) fstest.MapFS {
	files := fstest.MapFS{}
	for v := 1; v <= unstated; v++ {
		files[fmt.Sprintf("m/%04d_x.sql", v)] = &fstest.MapFile{Data: []byte("SELECT 1;")}
	}
	for i, s := range sql {
		files[fmt.Sprintf("m/%04d_x.sql", unstated+1+i)] = &fstest.MapFile{Data: []byte(s)}
	}
	return files
}

func TestWhatAMigrationFileSaysToTheMigrator(t *testing.T) {
	const build = "-- migrate: needs 7\n-- migrate: no transaction\n-- By sender; for the list.\n"
	for _, tc := range []struct {
		sql   string
		needs int
		index string
	}{
		{"-- migrate: needs 3\nSELECT 1;", 3, ""},
		{"-- Copyright\n\n--migrate:  needs 11 \nSELECT 1;", 11, ""},
		{build + "CREATE INDEX CONCURRENTLY events_by_sender\n  ON events (sender) -- all of them\n  WHERE sender <> '';\n", 7, "events_by_sender"},
		{build + "create unique index concurrently a1 on events (sender)", 7, "a1"},
	} {
		ms, err := load(numbered(tc.sql), "m")
		if err != nil {
			t.Errorf("%s: %v", tc.sql, err)
			continue
		}
		if m := ms[unstated]; m.needs != tc.needs || m.index != tc.index || m.sql != tc.sql {
			t.Errorf("%s: read as %+v", tc.sql, m)
		}
		for _, m := range ms[:unstated] {
			if m.needs != m.version || m.index != "" {
				t.Errorf("a file that says nothing is read as %+v", m)
			}
		}
	}
	for sql, want := range map[string]string{
		"SELECT 1;":                                   "needs N",
		"-- migrate: needs 0\nSELECT 1;":              "from 1 to 11",
		"-- migrate: needs 12\nSELECT 1;":             "from 1 to 11",
		"-- migrate: needs ten\nSELECT 1;":            "from 1 to 11",
		"-- migrate: needs 3\n-- migrate: needs 4\n":  "from 1 to 11",
		"-- migrate: needs 3\n-- migrate: no trans\n": "not known",
		build:                                   "one CREATE INDEX",
		build + "CREATE INDEX a ON events (x);": "one CREATE INDEX",
		build + "CREATE INDEX CONCURRENTLY ON a (x);":                                                   "one CREATE INDEX",
		build + "CREATE INDEX CONCURRENTLY IF NOT EXISTS a ON events (x);":                              "one CREATE INDEX",
		build + "CREATE INDEX CONCURRENTLY a ON events (x); CREATE INDEX CONCURRENTLY b ON events (x);": "one CREATE INDEX",
		build + "UPDATE events SET x = 1;":                                                              "one CREATE INDEX",
	} {
		if _, err := load(numbered(sql), "m"); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "0011_x.sql") {
			t.Errorf("%s: %v, want it to mention %q", sql, err, want)
		}
	}
}

func TestWhichDatabasesABinaryRunsOn(t *testing.T) {
	ms := []migration{{version: 1, name: "a"}, {version: 2, name: "b"}, {version: 3, name: "c"}}
	known := func(more map[int]past) map[int]past {
		done := map[int]past{1: {"a", 1}, 2: {"b", 2}, 3: {"c", 3}}
		for v, a := range more {
			done[v] = a
		}
		return done
	}
	for _, tc := range []struct {
		what string
		done map[int]past
		want string // empty when it runs
	}{
		{"an empty one", nil, ""},
		{"an older one", map[int]past{1: {"a", 1}}, ""},
		{"its own", known(nil), ""},
		{"a newer one that allows it", known(map[int]past{4: {"d", 3}, 5: {"e", 1}}), ""},
		{"one whose first unknown migration does not", known(map[int]past{4: {"d", 4}, 5: {"e", 3}}), "at migration 4 (d), newer than this binary, which knows 3 and would have to know 4"},
		{"one whose last does not", known(map[int]past{4: {"d", 3}, 5: {"e", 4}}), "at migration 5 (e), newer than this binary"},
		{"another's", known(map[int]past{2: {"z", 2}}), `"z" in the database`},
		{"a newer one with a gap", map[int]past{1: {"a", 1}, 2: {"b", 2}, 4: {"d", 1}}, "lacks migration 3"},
	} {
		err := usable(ms, tc.done)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want %q", tc.what, err, tc.want)
		}
	}
}
