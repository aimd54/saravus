// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package lineage

import (
	"encoding/json"
	"reflect"
	"time"
)

// The envelope as it travels: the properties of OpenLineage's BaseEvent,
// RunEvent, JobEvent and DatasetEvent, with facets kept raw so that each
// is decoded on its own. A test pins these fields to the schema.
type wireEvent struct {
	EventTime time.Time     `json:"eventTime"`
	Producer  string        `json:"producer"`
	SchemaURL string        `json:"schemaURL"`
	EventType string        `json:"eventType,omitempty"`
	Run       *wireRun      `json:"run,omitempty"`
	Job       *wireJob      `json:"job,omitempty"`
	Inputs    []wireDataset `json:"inputs,omitempty"`
	Outputs   []wireDataset `json:"outputs,omitempty"`
	Dataset   *wireDataset  `json:"dataset,omitempty"`
}

type rawFacets = map[string]json.RawMessage

type wireRun struct {
	RunID  string    `json:"runId"`
	Facets rawFacets `json:"facets,omitempty"`
}

type wireJob struct {
	Namespace string    `json:"namespace"`
	Name      string    `json:"name"`
	Facets    rawFacets `json:"facets,omitempty"`
}

type wireDataset struct {
	Namespace    string    `json:"namespace"`
	Name         string    `json:"name"`
	Facets       rawFacets `json:"facets,omitempty"`
	InputFacets  rawFacets `json:"inputFacets,omitempty"`
	OutputFacets rawFacets `json:"outputFacets,omitempty"`
}

// The envelope's types, for the test that pins them to the schema.
var (
	WireEventType   = reflect.TypeFor[wireEvent]()
	WireRunType     = reflect.TypeFor[wireRun]()
	WireJobType     = reflect.TypeFor[wireJob]()
	WireDatasetType = reflect.TypeFor[wireDataset]()
)
