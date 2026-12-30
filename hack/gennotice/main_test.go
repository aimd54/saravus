// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestTheLicencesOfAModule(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"LICENSE":               "the module's\n",
		"license.go":            "package a\n",
		"copied/LICENSE.txt":    "of copied code\n",
		"copied/inner/inner.go": "package inner\n",
		"unused/LICENSE":        "of code that is not linked\n",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got, err := collectLicences(map[string]module{
		"example.org/a": {dir: dir, packages: []string{dir, filepath.Join(dir, "copied", "inner")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []attribution{
		{heading: "example.org/a", name: "LICENSE", text: "the module's"},
		{heading: "example.org/a/copied", name: "LICENSE.txt", text: "of copied code"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
