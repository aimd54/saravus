// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package relay

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"
)

const (
	producer  = "https://github.com/aimd54/saravus"
	schemaURL = "https://openlineage.io/spec/2-0-2/OpenLineage.json#/$defs/RunEvent"
	facetURL  = "https://openlineage.io/spec/facets/"
)

type object = map[string]any

func facet(schema string, fields object) object {
	fields["_producer"], fields["_schemaURL"] = producer, facetURL+schema
	return fields
}

// encode writes the START and the end of a query as OpenLineage events for
// one run. They carry the query's ID, and neither the statement nor its plan.
func encode(q query, j job, datasets, runID string) (start, end []byte, err error) {
	dataset := func(t table) object { return object{"namespace": datasets, "name": t.String()} }
	inputs, outputs := []object{}, []object{}
	for _, t := range q.inputs {
		inputs = append(inputs, dataset(t))
	}
	if q.output != nil {
		outputs = append(outputs, dataset(*q.output))
	}
	encoded := func(kind string, at time.Time, runFacets object) ([]byte, error) {
		runFacets["externalQuery"] = facet("1-0-2/ExternalQueryRunFacet.json#/$defs/ExternalQueryRunFacet",
			object{"externalQueryId": q.id, "source": datasets})
		return json.Marshal(object{
			"eventType": kind, "eventTime": at.Format(time.RFC3339Nano), "producer": producer, "schemaURL": schemaURL,
			"run": object{"runId": runID, "facets": runFacets},
			"job": object{"namespace": j.namespace, "name": j.name, "facets": object{"jobType": facet("2-0-4/JobTypeJobFacet.json#/$defs/JobTypeJobFacet",
				object{"processingType": "BATCH", "integration": j.integration, "jobType": j.kind})}},
			"inputs": inputs, "outputs": outputs,
		})
	}
	if start, err = encoded("START", q.start, object{}); err != nil {
		return nil, nil, err
	}
	if q.failed {
		end, err = encoded("FAIL", q.end, object{"errorMessage": facet("1-0-1/ErrorMessageRunFacet.json#/$defs/ErrorMessageRunFacet",
			object{"message": q.failure(), "programmingLanguage": "SQL"})})
		return start, end, err
	}
	// A DELETE reports no rows, so that it does not pass for a job that
	// loads the table.
	if q.output != nil && q.rows != nil && q.kind != "DELETE" {
		outputs[0]["outputFacets"] = object{"outputStatistics": facet("1-0-2/OutputStatisticsOutputDatasetFacet.json#/$defs/OutputStatisticsOutputDatasetFacet",
			object{"rowCount": *q.rows})}
	}
	end, err = encoded("COMPLETE", q.end, object{})
	return start, end, err
}

// newRunID gives a random UUID. One derived from the query ID could be
// guessed, and sent first by somebody else.
func newRunID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
