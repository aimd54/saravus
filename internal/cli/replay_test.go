// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplayRefusesToStartWithout(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"replay", "--target", "http://127.0.0.1:1", "--token-file", "t"}, "requires at least 1 arg"},
		{[]string{"replay", "--token-file", "t", "a.json"}, `"target" not set`},
		{[]string{"replay", "--target", "http://127.0.0.1:1", "a.json"}, `"token-file" not set`},
	} {
		var out, errb bytes.Buffer
		if code := Execute(context.Background(), tc.args, &out, &errb); code != 1 || !strings.Contains(errb.String(), tc.want) {
			t.Errorf("%v: exit %d, stderr %q, want %q", tc.args, code, errb.String(), tc.want)
		}
	}
}

func TestReplayReadsStandardInput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"stored"}`))
	}))
	defer srv.Close()
	tok := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tok, []byte("t"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := newRoot()
	var out bytes.Buffer
	root.SetIn(strings.NewReader("{}\n{}\n"))
	root.SetOut(&out)
	root.SetArgs([]string{"replay", "--target", srv.URL, "--token-file", tok, "-"})
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != "sent 2, stored 2, already recorded 0" {
		t.Fatalf("output %q", got)
	}
}

func TestReplayReportsALogsOtherLines(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"stored"}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	tok, log := filepath.Join(dir, "token"), filepath.Join(dir, "flink.log")
	for name, content := range map[string]string{tok: "t", log: "started\nINFO - {\"eventTime\":\"2026-12-15T16:02:10Z\"}\nstopped\n"} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out, errb bytes.Buffer
	code := Execute(context.Background(), []string{"replay", "--target", srv.URL, "--token-file", tok, log}, &out, &errb)
	if got := strings.TrimSpace(out.String()); code != 0 || got != "sent 1, stored 1, already recorded 0, log lines without an event 2" {
		t.Fatalf("exit %d, output %q, errors %q", code, got, errb.String())
	}
}
