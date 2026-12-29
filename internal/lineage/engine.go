// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package lineage

import (
	"encoding/json"
	"strings"
)

// EngineRun is a run as its engine names it: a Spark application, an Airflow
// DAG run or a Trino query.
type EngineRun struct{ Integration, ID string }

// engineRun reads the engine's ID for a run from the facet that its
// integration puts it in. The SDK has no type for those facets, but for the
// standard externalQuery. One without a usable ID is dropped.
func engineRun(e Event, raw rawFacets, dropped *[]string) EngineRun {
	jt := e.Job.Facets.JobTypeJobFacet
	if jt == nil {
		return EngineRun{}
	}
	type dagRun struct {
		DAGRun struct {
			ID string `json:"run_id"`
		} `json:"dagRun"`
	}
	r := EngineRun{Integration: strings.ToUpper(jt.Integration)}
	read := func(facet string, into any, id *string) bool {
		msg, ok := raw[facet]
		if !ok {
			return false
		}
		if json.Unmarshal(msg, into) != nil || !usable(*id) {
			*dropped = append(*dropped, "run."+facet)
			return false
		}
		r.ID = *id
		return true
	}
	switch r.Integration {
	case "SPARK":
		var f struct {
			ID string `json:"applicationId"`
		}
		read("spark_applicationDetails", &f, &f.ID)
	case "AIRFLOW":
		// A task's facet, then a DAG's.
		var task, dag dagRun
		_ = read("airflow", &task, &task.DAGRun.ID) || read("airflowDagRun", &dag, &dag.DAGRun.ID)
	case "TRINO":
		// Trino's own listener, then saravus relay.
		var own struct {
			ID string `json:"query_id"`
		}
		var query struct {
			ID string `json:"externalQueryId"`
		}
		_ = read("trino_metadata", &own, &own.ID) || read("externalQuery", &query, &query.ID)
	}
	if r.ID == "" {
		return EngineRun{}
	}
	return r
}
