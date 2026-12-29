// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package recorded

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"slices"
)

// Leaks searches every file under Dirs, and manifest.json, for each
// needle, and returns one "path: needle" per hit, in path order, with the
// number of files searched. Searching for nothing, for a needle shorter
// than three bytes, or in an empty tree is an error, since it would find
// nothing whatever the files hold.
func Leaks(fsys fs.FS, needles []string) ([]string, int, error) {
	if len(needles) == 0 {
		return nil, 0, errors.New("no needle to search for")
	}
	for _, n := range needles {
		if len(n) < 3 {
			return nil, 0, fmt.Errorf("needle %q is too short to search for", n)
		}
	}
	files, err := Hashes(fsys)
	if err != nil {
		return nil, 0, err
	}
	paths := make([]string, 0, len(files)+1)
	for p := range files {
		paths = append(paths, p)
	}
	if _, err := fs.Stat(fsys, "manifest.json"); err == nil {
		paths = append(paths, "manifest.json")
	}
	if len(paths) == 0 {
		return nil, 0, errors.New("no file to search")
	}
	slices.Sort(paths)
	var leaks []string
	for _, p := range paths {
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil, 0, err
		}
		for _, n := range needles {
			if bytes.Contains(b, []byte(n)) {
				leaks = append(leaks, p+": "+n)
			}
		}
	}
	return leaks, len(paths), nil
}
