// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build embedded

package web_test

import (
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/aimd54/saravus/web"
)

// Every font file embedded has its whole licence in the embedded
// licenses.md, under the copyright line of its own family. It needs the
// interface built first, which make embed-check does.
func TestEveryEmbeddedFontHasItsLicence(t *testing.T) {
	ui, err := web.FS()
	if err != nil {
		t.Fatal(err)
	}
	b, err := fs.ReadFile(ui, "licenses.md")
	if err != nil {
		t.Fatalf("the interface is not built, or has no licences: %v", err)
	}
	entries := strings.Split(string(b), "\n## ")
	fonts := 0
	err = fs.WalkDir(ui, ".", func(name string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !slices.Contains([]string{".woff2", ".woff", ".ttf", ".otf"}, path.Ext(name)) {
			return nil
		}
		fonts++
		// Fontsource names a file by family, then subset.
		family, _, ok := strings.Cut(path.Base(name), "-latin-")
		if !ok {
			t.Errorf("%s: no family can be told from the name", name)
			return nil
		}
		holder := "the " + strings.ReplaceAll(family, "-", " ") + " project authors"
		if !slices.ContainsFunc(entries, func(e string) bool {
			return strings.Contains(strings.ToLower(e), holder) && wholeOFL(e)
		}) {
			t.Errorf("%s: licenses.md has no SIL Open Font License of %q", name, holder)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if fonts == 0 {
		t.Fatal("no font is embedded")
	}
}

// wholeOFL tells whether s holds the SIL Open Font License from its title
// to its last words.
func wholeOFL(s string) bool {
	for _, part := range []string{
		"SIL OPEN FONT LICENSE Version 1.1", "PREAMBLE", "DEFINITIONS", "PERMISSION & CONDITIONS",
		"TERMINATION", "DISCLAIMER", "OTHER DEALINGS IN THE FONT SOFTWARE.",
	} {
		_, rest, ok := strings.Cut(s, part)
		if !ok {
			return false
		}
		s = rest
	}
	return true
}

// The interface names the licence it uses elkjs under, with its text.
func TestTheLicencesHoldTheGPL(t *testing.T) {
	ui, err := web.FS()
	if err != nil {
		t.Fatal(err)
	}
	got, err := fs.ReadFile(ui, "licenses.md")
	if err != nil {
		t.Fatal(err)
	}
	gpl, err := os.ReadFile("../LICENSES/GPL-3.0.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(got), "\n## elkjs, under the GPL\n")
	if !ok || !strings.Contains(after, strings.TrimSpace(string(gpl))) {
		t.Error("licenses.md lacks the GPL for elkjs")
	}
}

// The stylesheet holds Tailwind's base styles, so its licence is served too.
func TestTheLicencesHoldTailwinds(t *testing.T) {
	ui, err := web.FS()
	if err != nil {
		t.Fatal(err)
	}
	got, err := fs.ReadFile(ui, "licenses.md")
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(got), "\n## tailwindcss - ")
	if !ok || !strings.Contains(after, "Copyright (c) Tailwind Labs, Inc.") {
		t.Error("licenses.md lacks the licence of tailwindcss")
	}
}
