// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Command gennotice builds NOTICE from the modules linked into the released
// binaries. Run it via `make notice`; `make notice-check` fails when the
// committed file no longer matches the module graph.
//
// Apache-2.0 section 4(d) obliges a distribution to reproduce the NOTICE text
// of the dependencies it bundles. Nothing about a dependency bump announces
// that a new module brought one along, so the committed file can silently
// stop being complete while every other gate stays green. That is what the
// check exists to catch.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

const (
	noticePath = "NOTICE"
	target     = "./cmd/saravus"
	rule       = "=============================================================================="
)

// header is reproduced verbatim at the top of the file, above the upstream
// blocks.
const header = `saravus
Copyright The saravus Authors

This product includes third-party software linked into the released binaries.
Every bundled dependency that carries a NOTICE file of its own has that text
reproduced below, in full and unaltered, as required by section 4(d) of the
Apache License, Version 2.0.

The web interface embedded in the binary bundles third-party code; its
licences, the fonts' included, are served by the binary at /licenses.md.
It embeds the Atkinson Hyperlegible Next and Mono fonts (Braille Institute
of America), licensed under the SIL Open Font License 1.1. elkjs, used for
the graph's layout, is offered under the Eclipse Public License 2.0 or the
GNU General Public License 3.0 or later; saravus uses it, unmodified, under
the GNU General Public License. Its source is at
https://github.com/kieler/elkjs, under the tag of the version that
/licenses.md names, and is generated from that of the Eclipse Layout Kernel,
https://github.com/eclipse-elk/elk.
The binary also embeds OpenLineage's JSON schema for specification
2-0-2, unmodified, licensed under the Apache License 2.0; its source is
at https://github.com/OpenLineage/OpenLineage.

Dependencies that ship no NOTICE file are not listed here. They remain
governed by their own license terms, which this file does not modify.

saravus itself is licensed under the GNU Affero General Public License,
version 3 only, whose text is in LICENSE. The Apache License is in
LICENSES/Apache-2.0.txt and the GNU General Public License in
LICENSES/GPL-3.0.txt.
`

// platforms lists the goos/goarch pairs a release builds. Packages are selected
// per platform, so the set of linked modules can differ between them. The union
// is what the archives collectively ship, so the union is what has to be
// attributed. Add a row here when the release matrix gains a platform.
var platforms = []struct{ goos, goarch string }{
	{"linux", "amd64"},
	{"linux", "arm64"},
	{"darwin", "arm64"},
}

// attribution is one upstream NOTICE file, keyed by the module that ships it.
type attribution struct {
	module string
	name   string // file name, for a module shipping more than one
	text   string
}

func main() {
	check := flag.Bool("check", false,
		"report whether NOTICE matches the module graph instead of rewriting it")
	flag.Parse()

	if err := run(*check); err != nil {
		fmt.Fprintln(os.Stderr, "gennotice:", err)
		os.Exit(1)
	}
}

func run(check bool) error {
	mods, err := linkedModules()
	if err != nil {
		return err
	}
	// A module graph this small means `go list` answered but told us nothing
	// useful, which would otherwise render an empty file and call it a pass.
	if len(mods) < 2 {
		return fmt.Errorf("found %d linked modules, expected the dependency tree of %s", len(mods), target)
	}

	if err := checkLicences(mods); err != nil {
		return err
	}

	attrs, err := collect(mods)
	if err != nil {
		return err
	}

	want := render(attrs)

	if !check {
		//nolint:gosec // G306: an attribution file shipped to users is world-readable by design.
		if err := os.WriteFile(noticePath, want, 0o644); err != nil {
			return err
		}
		fmt.Printf("%s regenerated: %d attributions from %d linked modules\n",
			noticePath, len(attrs), len(mods))
		for _, a := range attrs {
			fmt.Printf("  %s\n", a.module)
		}
		return nil
	}

	got, err := os.ReadFile(noticePath)
	if err != nil {
		return err
	}
	if bytes.Equal(got, want) {
		fmt.Printf("%s is current: %d attributions from %d linked modules\n",
			noticePath, len(attrs), len(mods))
		return nil
	}
	fmt.Fprintf(os.Stderr, "%s is out of date:\n%s\nRun `make notice` and commit the result.\n",
		noticePath, describeDrift(got, attrs))
	return errors.New("NOTICE does not match the module graph")
}

// linkedModules returns the directories of every module reachable from the
// released binary, on any release platform, excluding this module itself.
func linkedModules() (map[string]string, error) {
	self, err := selfPath()
	if err != nil {
		return nil, err
	}

	dirs := make(map[string]string)
	for _, p := range platforms {
		cmd := exec.Command("go", "list", "-deps",
			"-f", "{{if .Module}}{{.Module.Path}}\t{{.Module.Dir}}{{end}}", target)
		cmd.Env = append(os.Environ(), "GOOS="+p.goos, "GOARCH="+p.goarch)
		cmd.Stderr = os.Stderr

		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("go list for %s/%s: %w", p.goos, p.goarch, err)
		}
		for line := range strings.SplitSeq(string(out), "\n") {
			path, dir, ok := strings.Cut(strings.TrimSpace(line), "\t")
			if !ok || path == "" || dir == "" || path == self {
				continue
			}
			dirs[path] = dir
		}
	}
	return dirs, nil
}

// selfPath reports this module's own path, so its directory (the repository
// root, which holds the NOTICE being generated) is never scanned as a
// dependency.
func selfPath() (string, error) {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Path}}").Output()
	if err != nil {
		return "", fmt.Errorf("resolving the main module: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// checkLicences fails unless every linked module ships a licence file at its
// root. Most modules ship no NOTICE, so an empty attribution set is a valid
// result; a broken or partial module cache shows up instead as module
// directories missing their files, and this is what catches it.
func checkLicences(mods map[string]string) error {
	for module, dir := range mods {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("reading %s: %w", module, err)
		}
		if !slices.ContainsFunc(entries, isLicence) {
			return fmt.Errorf("%s has no licence file in %s; "+
				"a broken module cache is more likely than a dependency without one", module, dir)
		}
	}
	return nil
}

func isLicence(e os.DirEntry) bool {
	name := strings.ToUpper(e.Name())
	return !e.IsDir() && (strings.HasPrefix(name, "LICENSE") ||
		strings.HasPrefix(name, "LICENCE") || strings.HasPrefix(name, "COPYING"))
}

// collect reads every NOTICE file at the root of a linked module. Upstream
// bytes are copied unchanged apart from trailing newlines, which render
// re-adds, so sub-attributions and accented names in contributor lists
// survive intact.
func collect(mods map[string]string) ([]attribution, error) {
	var attrs []attribution
	for module, dir := range mods {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", module, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasPrefix(strings.ToUpper(e.Name()), "NOTICE") {
				continue
			}
			//nolint:gosec // G304: the path comes from `go list` over this
			// module's own dependency graph, not from user input.
			b, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				return nil, fmt.Errorf("reading %s NOTICE: %w", module, err)
			}
			attrs = append(attrs, attribution{
				module: module,
				name:   e.Name(),
				text:   strings.TrimRight(string(b), "\n"),
			})
		}
	}
	sort.Slice(attrs, func(i, j int) bool {
		if attrs[i].module != attrs[j].module {
			return attrs[i].module < attrs[j].module
		}
		return attrs[i].name < attrs[j].name
	})
	return attrs, nil
}

func render(attrs []attribution) []byte {
	var b strings.Builder
	b.WriteString(header)
	for _, a := range attrs {
		fmt.Fprintf(&b, "\n%s\n%s\n%s\n\n%s\n", rule, a.module, rule, a.text)
	}
	return []byte(b.String())
}

// describeDrift names the modules the committed file disagrees about, so the
// failure says which dependency changed rather than only that bytes differ.
func describeDrift(got []byte, attrs []attribution) string {
	have := headings(got)
	want := make(map[string]bool, len(attrs))
	for _, a := range attrs {
		want[a.module] = true
	}

	var added, dropped []string
	for m := range want {
		if !have[m] {
			added = append(added, m)
		}
	}
	for m := range have {
		if !want[m] {
			dropped = append(dropped, m)
		}
	}
	sort.Strings(added)
	sort.Strings(dropped)

	var lines []string
	for _, m := range added {
		lines = append(lines, "  + "+m+" ships a NOTICE and is not attributed")
	}
	for _, m := range dropped {
		lines = append(lines, "  - "+m+" is attributed but no longer linked, or no longer ships a NOTICE")
	}
	if len(lines) == 0 {
		return "  the attributed modules match, so the upstream text itself changed"
	}
	return strings.Join(lines, "\n")
}

// headings recovers the attributed module paths from a rendered file: each is
// the line between two rule lines.
func headings(b []byte) map[string]bool {
	lines := strings.Split(string(b), "\n")
	out := make(map[string]bool)
	for i := 1; i < len(lines)-1; i++ {
		if lines[i-1] == rule && lines[i+1] == rule {
			out[lines[i]] = true
		}
	}
	return out
}
