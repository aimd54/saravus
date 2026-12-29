// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package web holds the built interface, embedded into the binary. Vite
// builds it into dist/app; before make web has run, it is empty.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS returns the built interface, rooted at its index.html.
func FS() (fs.FS, error) { return fs.Sub(dist, "dist/app") }
