// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func fixedNow() time.Time { return time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC) }

func newTestRecorder(t *testing.T) (http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	r, err := newRecorder(dir, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	return handler(r), dir
}

func send(t *testing.T, h http.Handler, method, path string, body []byte, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	for k, v := range header {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestSavesTheBodyByteForByte(t *testing.T) {
	h, dir := newTestRecorder(t)
	body := []byte("{\"b\": 1,   \"a\":[2,1]}\n")
	w := send(t, h, http.MethodPost, "/flink/api/v1/lineage", body, nil)
	if w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Fatalf("answer %d %q, want 200 and no body", w.Code, w.Body.String())
	}
	got, err := os.ReadFile(filepath.Join(dir, "0001-flink.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("saved %q, sent %q", got, body)
	}
}

func TestNamesFilesByArrivalAndEngine(t *testing.T) {
	h, dir := newTestRecorder(t)
	for _, p := range []string{"/flink/api/v1/lineage", "/trino/api/v1/lineage", "/dot.ted/x", "/UPPER/x", "/"} {
		if w := send(t, h, http.MethodPost, p, []byte("{}"), nil); w.Code != http.StatusOK {
			t.Fatalf("%s: answer %d", p, w.Code)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	want := []string{
		"0001-flink.json", "0001-flink.meta.json",
		"0002-trino.json", "0002-trino.meta.json",
		"0003-unknown.json", "0003-unknown.meta.json",
		"0004-unknown.json", "0004-unknown.meta.json",
		"0005-unknown.json", "0005-unknown.meta.json",
	}
	if !slices.Equal(names, want) {
		t.Fatalf("files %v, want %v", names, want)
	}
}

func TestDescribesEachRequestWithoutCredentials(t *testing.T) {
	h, dir := newTestRecorder(t)
	send(t, h, http.MethodPost, "/trino/api/v1/lineage?x=1", []byte("{\"k\":1}"), map[string]string{
		"Authorization":       "Bearer secret",
		"Proxy-Authorization": "Basic secret",
		"Cookie":              "s=secret",
		"X-Api-Key":           "secret",
		"Content-Type":        "application/json",
	})
	b, err := os.ReadFile(filepath.Join(dir, "0001-trino.meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("secret")) {
		t.Fatalf("a credential was saved: %s", b)
	}
	var m meta
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m.Engine != "trino" || m.Method != http.MethodPost || m.Path != "/trino/api/v1/lineage?x=1" ||
		m.Length != 7 || m.Received != "2026-12-06T10:00:00Z" ||
		!slices.Equal(m.Headers["Content-Type"], []string{"application/json"}) {
		t.Fatalf("meta %+v", m)
	}
}

func TestHealthIsAnsweredAndNotSaved(t *testing.T) {
	h, dir := newTestRecorder(t)
	if w := send(t, h, http.MethodGet, "/healthz", nil, nil); w.Code != http.StatusOK {
		t.Fatalf("answer %d", w.Code)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("health check saved %d files", len(entries))
	}
}

func TestRefusesADirectoryThatHoldsFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "0001-flink.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := newRecorder(dir, fixedNow); err == nil {
		t.Fatal("a directory holding a recording was accepted")
	}
}
