// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package recorded holds what unmodified engines sent through OpenLineage
// in the characterization harness (hack/characterize), and reads,
// verifies, scrubs and describes it.
package recorded

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strings"
)

// Dirs are the directories that hold recordings.
var Dirs = []string{"http", "log", "catalog"}

// Manifest ties a recording to the pins it was made with.
type Manifest struct {
	Recorded string            `json:"recorded"`
	Platform string            `json:"platform"`
	Pins     map[string]string `json:"pins"`
	Files    map[string]string `json:"files"`
	OpenRuns []string          `json:"openRuns"`
}

var pinKey = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// ReadPins parses KEY=VALUE lines. Blank lines and lines starting with #
// are skipped; a malformed line or a repeated key is an error.
func ReadPins(r io.Reader) (map[string]string, error) {
	pins := map[string]string{}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || !pinKey.MatchString(k) {
			return nil, fmt.Errorf("line %d: not KEY=VALUE: %q", n, line)
		}
		if _, seen := pins[k]; seen {
			return nil, fmt.Errorf("line %d: %s set twice", n, k)
		}
		pins[k] = v
	}
	return pins, sc.Err()
}

// Hashes returns the SHA-256 of every file under Dirs, by path. A missing
// directory holds no file.
func Hashes(fsys fs.FS) (map[string]string, error) {
	out := map[string]string{}
	for _, dir := range Dirs {
		err := fs.WalkDir(fsys, dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := fs.ReadFile(fsys, p)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(b)
			out[p] = hex.EncodeToString(sum[:])
			return nil
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return out, nil
}

// ReadManifest reads manifest.json.
func ReadManifest(fsys fs.FS) (Manifest, error) {
	var m Manifest
	b, err := fs.ReadFile(fsys, "manifest.json")
	if err != nil {
		return m, err
	}
	err = json.Unmarshal(b, &m)
	return m, err
}

// Verify compares the files in fsys with their manifest, and the
// manifest's pins with pins. It returns one error per difference.
func Verify(fsys fs.FS, pins map[string]string) []error {
	m, err := ReadManifest(fsys)
	if err != nil {
		return []error{err}
	}
	if len(m.Files) == 0 {
		return []error{errors.New("the manifest lists no file")}
	}
	files, err := Hashes(fsys)
	if err != nil {
		return []error{err}
	}
	errs := differ("pin", "pins.env", pins, "the manifest", m.Pins)
	return append(errs, differ("file", "the tree", files, "the manifest", m.Files)...)
}

// differ reports every key whose value differs between a and b, or which
// only one of them holds, in key order.
func differ(what, aName string, a map[string]string, bName string, b map[string]string) []error {
	keys := make([]string, 0, len(a)+len(b))
	for k := range a {
		keys = append(keys, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var errs []error
	for _, k := range keys {
		av, inA := a[k]
		bv, inB := b[k]
		switch {
		case !inB:
			errs = append(errs, fmt.Errorf("%s %s: in %s, not in %s", what, k, aName, bName))
		case !inA:
			errs = append(errs, fmt.Errorf("%s %s: in %s, not in %s", what, k, bName, aName))
		case av != bv:
			errs = append(errs, fmt.Errorf("%s %s: %s has %s, %s has %s", what, k, aName, av, bName, bv))
		}
	}
	return errs
}
