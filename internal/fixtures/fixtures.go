// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package fixtures holds OpenLineage events written by hand from the
// specification, for what no engine was recorded sending: a dashboard,
// and events the schema refuses. The dashboard's event and its facets
// name Producer, so it is never mistaken for a recorded one.
package fixtures

import (
	"embed"
	"io/fs"
)

// Producer is the producer the synthetic event and its facets name.
const Producer = "https://github.com/aimd54/saravus/tree/main/internal/fixtures/synthetic"

// Dashboard is the file of the dashboard's event.
const Dashboard = "dashboard.json"

//go:embed synthetic
var embedded embed.FS

// FS holds the events, rooted at the synthetic directory.
var FS, _ = fs.Sub(embedded, "synthetic")
