// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntakeRefusesToStartWithout(t *testing.T) {
	dir := t.TempDir()
	noSenders := filepath.Join(dir, "none.yaml")
	if err := os.WriteFile(noSenders, []byte("intake: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		env  string
		want string
	}{
		{[]string{"intake"}, "postgres://db.internal/x", `"config" not set`},
		{[]string{"intake", "--config", noSenders}, "postgres://db.internal/x", "lists no senders"},
		{[]string{"intake", "--config", "../../docs/saravus.example.yaml"}, "", "SARAVUS_DATABASE_URL"},
	} {
		t.Setenv("SARAVUS_DATABASE_URL", tc.env)
		var out, errb bytes.Buffer
		if code := Execute(context.Background(), tc.args, &out, &errb); code != 1 || !strings.Contains(errb.String(), tc.want) {
			t.Errorf("%v: exit %d, stderr %q, want it to mention %q", tc.args, code, errb.String(), tc.want)
		}
	}
}
