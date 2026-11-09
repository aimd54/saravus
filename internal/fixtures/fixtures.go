// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

// Package fixtures holds synthetic OpenLineage events, written from the
// specification for tests. Every event and facet names Producer, so a
// recorded event is never mistaken for one of these.
package fixtures

import (
	"bufio"
	"bytes"
	"embed"
	"io/fs"
)

// Producer is the producer every synthetic event and facet names.
const Producer = "https://github.com/aimd54/saravus/tree/main/internal/fixtures/synthetic"

//go:embed synthetic
var embedded embed.FS

// FS holds the events, rooted at the synthetic directory.
var FS, _ = fs.Sub(embedded, "synthetic")

// Lines returns the events of one NDJSON file, in file order.
func Lines(name string) ([][]byte, error) {
	b, err := fs.ReadFile(FS, name)
	if err != nil {
		return nil, err
	}
	var out [][]byte
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		if line := bytes.TrimSpace(sc.Bytes()); len(line) > 0 {
			out = append(out, bytes.Clone(line))
		}
	}
	return out, sc.Err()
}
