// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import "strings"

// A run's EngineID is a Flink job ID as it is, or the ID another engine gave
// after that engine's integration and a slash, as in
// "SPARK/app-20261016021402-0007". A Flink job ID holds no slash, so no
// other engine's ID equals one.

// flink is the integration whose IDs are written alone.
const flink = "FLINK"

// EngineID is what a run keeps of the ID that its engine, named by its
// integration, gave it.
func EngineID(integration, id string) string {
	if id == "" || integration == flink {
		return id
	}
	return integration + "/" + id
}

// EngineRun is the ID that engineID holds, when an engine of that integration
// gave it, and empty otherwise.
func EngineRun(engineID, integration string) string {
	by, id, other := strings.Cut(engineID, "/")
	if !other {
		by, id = flink, engineID
	}
	if by != integration {
		return ""
	}
	return id
}

// IsFlinkJob reports whether engineID holds a Flink job ID.
func IsFlinkJob(engineID string) bool { return EngineRun(engineID, flink) != "" }
