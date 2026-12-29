// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package icebergtest builds an Iceberg REST catalog's answer for a table
// from its history, for tests that need one the recordings lack.
package icebergtest

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"
)

// Snap is one snapshot committed to the table's main branch. An empty
// Operation is left out of the summary, as format 1 allows.
type Snap struct {
	At         time.Time
	Operation  string
	Engine     string
	FlinkJobID string
	// Added is the rows it added, left out of the summary when nil.
	Added *int64
}

// Answer is the catalog's answer to a table read with snapshots=all, for
// a main branch that committed snaps in order, the last one current.
func Answer(snaps ...Snap) string {
	snapshots := make([]map[string]any, 0, len(snaps))
	log := make([]map[string]any, 0, len(snaps))
	current := int64(-1)
	for i, s := range snaps {
		id := int64(1001 + i)
		summary := map[string]string{}
		if s.Operation != "" {
			summary["operation"] = s.Operation
		}
		if s.Engine != "" {
			summary["engine-name"] = s.Engine
		}
		if s.FlinkJobID != "" {
			summary["flink.job-id"] = s.FlinkJobID
		}
		if s.Added != nil {
			summary["added-records"] = strconv.FormatInt(*s.Added, 10)
		}
		snapshots = append(snapshots, map[string]any{"snapshot-id": id, "sequence-number": i + 1,
			"timestamp-ms": s.At.UnixMilli(), "summary": summary})
		log = append(log, map[string]any{"snapshot-id": id, "timestamp-ms": s.At.UnixMilli()})
		current = id
	}
	b, err := json.Marshal(map[string]any{"metadata": map[string]any{
		"format-version": 2, "current-snapshot-id": current, "snapshots": snapshots, "snapshot-log": log,
	}})
	if err != nil {
		panic(err)
	}
	return string(b)
}

// Serve answers every request with answer.
func Serve(answer string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answer)
	}
}
