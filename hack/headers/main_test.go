// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	head := func(comment, id string) string {
		return comment + " " + copyright + "\n" + comment + " " + "SPDX-License-Identifier: " + id + "\n"
	}
	for _, tc := range []struct {
		name, body string
		has        bool
		says       string // empty when nothing is wrong
	}{
		{"internal/a/a.go", head("//", agpl), true, ""},
		{"hack/a.sh", "#!/usr/bin/env bash\n" + head("#", agpl), true, ""},
		{"senders/a.py", head("#", apache), true, ""},
		{"charts/saravus/values.yaml", head("#", apache), true, ""},
		{"alerts/a.yaml", head("#", apache), true, ""},
		{"web/Dockerfile", head("#", agpl), true, ""},
		{"web/a.json", "{}", false, ""},
		{"web/a.svg", "<svg/>", false, ""},
		{"internal/store/postgres/migrations/0012_drop_events.sql", head("--", apache), true, ""},

		{"internal/a/a.go", "package a\n", false, "no licence header, want " + agpl},
		{"senders/a.py", "import a\n", false, "no licence header, want " + apache},
		{"internal/a/a.go", head("//", apache), true, `says "Apache-2.0", want ` + agpl},
		{"senders/a.py", head("#", agpl), true, `says "AGPL-3.0-only", want ` + apache},
		{"sendersx/a.py", head("#", apache), true, "want " + agpl},
		{"internal/a/a.go", head("//", agpl+"-or-later"), true, "want " + agpl},
		{"internal/store/postgres/migrations/0013_new.sql", head("--", apache), true, "want " + agpl},
		{"internal/store/postgres/migrations/0012_drop_events.sql", head("--", agpl), true, "want " + apache},
		{"internal/a/a.go", "// SPDX-License-Identifier: " + agpl + "\n", true, "is not on the line above"},
		{"internal/a/a.go", strings.Repeat("//\n", top) + head("//", agpl), false, "no licence header"},
		{"web/a.svg", "<!--\n" + head("", apache), true, "want " + agpl},
		{"web/a.wasm", head("//", agpl), false, "does not know"},
		{"bin/tool", head("#", agpl), false, "does not know"},
	} {
		has, err := check(tc.name, []byte(tc.body))
		if has != tc.has {
			t.Errorf("%s: has a header %v, want %v", tc.name, has, tc.has)
		}
		if tc.says == "" && err != nil || tc.says != "" && (err == nil || !strings.Contains(err.Error(), tc.says)) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.says)
		}
	}
}
