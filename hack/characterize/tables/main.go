// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Command tables writes the description of a recording, as Markdown.
//
//	tables -dir internal/fixtures/recorded -out docs/characterization.md
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
)

func main() {
	dir := flag.String("dir", "internal/fixtures/recorded", "the recording's directory")
	out := flag.String("out", "docs/characterization.md", "the file to write")
	flag.Parse()
	b, err := recorded.Render(os.DirFS(*dir))
	if err != nil {
		fmt.Fprintln(os.Stderr, "tables:", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, b, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "tables:", err)
		os.Exit(1)
	}
}
