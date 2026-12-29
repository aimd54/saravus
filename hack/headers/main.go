// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Command headers checks the licence headers of the files that git tracks,
// and the licence texts beside them. Run it via `make headers-check`.
//
// Each file starts with the copyright line and the licence of its folder,
// after a shebang or a doctype. A kind of file that can carry no header is
// listed in bare; a kind that is listed nowhere fails, so that a new one is
// decided on.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	copyright = "Copyright The saravus Authors"
	agpl      = "AGPL-3.0-only"
	apache    = "Apache-2.0"
	// top is how many lines may hold the header.
	top = 5
)

// apacheDirs are what people load, copy or edit beside their own code.
var apacheDirs = []string{"senders/", "charts/", "alerts/"}

// released are the migrations of v0.2.0, under the licence of that release.
// A migration never changes once a release has it.
var released = regexp.MustCompile(`^internal/store/postgres/migrations/00(0[1-9]|1[0-2])_[a-z_]+\.sql$`)

// carriers are the kinds of file that must have a header, by extension or by
// name.
var carriers = []string{
	".conf", ".css", ".dockerignore", ".editorconfig", ".env", ".go", ".helmignore", ".html", ".java", ".js",
	".properties", ".py", ".sh", ".sql", ".toml", ".tpl", ".ts", ".tsx", ".yaml", ".yml", "Dockerfile", "Makefile",
}

// bare are the kinds that need none: they have no comments, are generated, or
// hold what a program recorded. One that has a header must have the right one.
var bare = []string{
	".gitignore", ".in", ".json", ".jsonl", ".keep", ".lock", ".log", ".md", ".mod", ".png", ".sum", ".svg", ".txt",
	"LICENSE", "NOTICE",
}

// bareFiles are files of a kind that must have a header, and cannot.
var bareFiles = []string{
	".mise/locks/npm-markdownlint-cli2/0.24.0/aube-lock.yaml", // generated
}

// texts are the licence texts, unmodified, by the SHA-256 of each.
var texts = map[string]string{
	"LICENSE":                 "0d96a4ff68ad6d4b6f1f30f713b18d5184912ba8dd389f86aa7710db079abcb0", // gnu.org/licenses/agpl-3.0.txt
	"LICENSES/GPL-3.0.txt":    "3972dc9744f6499f0f9b2dbf76696f2ae7ad8af9b23dde66d6af86c9dfb36986", // gnu.org/licenses/gpl-3.0.txt
	"LICENSES/Apache-2.0.txt": apacheText,
	"senders/LICENSE":         apacheText,
	"charts/saravus/LICENSE":  apacheText,
	"alerts/LICENSE":          apacheText,
}

const apacheText = "cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30" // apache.org/licenses/LICENSE-2.0.txt

func main() {
	n, err := run()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\nheaders: \"Source headers\" in CONTRIBUTING.md has the rule\n", err)
		os.Exit(1)
	}
	fmt.Printf("headers: %d files have the header of their folder\n", n)
}

func run() (int, error) {
	out, err := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return 0, fmt.Errorf("listing the files: %w", err)
	}
	var errs []error
	n := 0
	for name := range strings.SplitSeq(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		st, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) || err == nil && !st.Mode().IsRegular() {
			continue // deleted and not committed yet, or a link to a file checked itself
		}
		b, err := os.ReadFile(name) //nolint:gosec // G304: a file of this repository
		if err != nil {
			return 0, err
		}
		has, err := check(name, b)
		if err != nil {
			errs = append(errs, err)
		}
		if has {
			n++
		}
	}
	for name, want := range texts {
		b, err := os.ReadFile(name) //nolint:gosec // G304: as above
		if err != nil {
			errs = append(errs, err)
		} else if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != want {
			errs = append(errs, fmt.Errorf("%s: not the unmodified licence text", name))
		}
	}
	if n < 100 {
		errs = append(errs, fmt.Errorf("%d files with a header: too few for this repository", n))
	}
	return n, errors.Join(errs...)
}

// licence is the one that the file called name is under.
func licence(name string) string {
	if released.MatchString(name) || slices.ContainsFunc(apacheDirs, func(d string) bool { return strings.HasPrefix(name, d) }) {
		return apache
	}
	return agpl
}

var spdx = regexp.MustCompile(`SPDX-License-Identifier:[ \t]*(\S*)`)

// check reports whether the file called name has a header, and what is wrong
// with it.
func check(name string, b []byte) (has bool, err error) {
	base := path.Base(name)
	kind := func(kinds []string) bool {
		return slices.Contains(kinds, base) || slices.Contains(kinds, path.Ext(base))
	}
	optional := kind(bare) || slices.Contains(bareFiles, name)
	if !optional && !kind(carriers) {
		return false, fmt.Errorf("%s: a kind of file that hack/headers does not know: list it there, with a header or without", name)
	}
	lines := bytes.SplitN(b, []byte("\n"), top+1)
	lines = lines[:min(len(lines), top)]
	at := slices.IndexFunc(lines, spdx.Match)
	if at < 0 {
		if optional {
			return false, nil
		}
		return false, fmt.Errorf("%s: no licence header, want %s", name, licence(name))
	}
	if got, want := string(spdx.FindSubmatch(lines[at])[1]), licence(name); got != want {
		return true, fmt.Errorf("%s: the header says %q, want %s", name, got, want)
	}
	if at == 0 || !bytes.Contains(lines[at-1], []byte(copyright)) {
		return true, fmt.Errorf("%s: %q is not on the line above the licence", name, copyright)
	}
	return true, nil
}
