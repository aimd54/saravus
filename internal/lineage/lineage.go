// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package lineage reads OpenLineage events. Each body is checked against
// the specification's JSON schema, embedded from spec 2-0-2, then decoded
// into an Event. Facets are decoded one at a time into the OpenLineage Go
// SDK's types, so one facet of an unexpected shape is dropped and named
// instead of refusing the whole event.
package lineage

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OpenLineage/openlineage/client/go/pkg/facets"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// SchemaURL is the embedded schema's $id.
const SchemaURL = "https://openlineage.io/spec/2-0-2/OpenLineage.json"

//go:embed schema/OpenLineage-2-0-2.json
var schemaJSON []byte

var schema = compile()

func compile() *jsonschema.Schema {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaJSON))
	if err != nil {
		panic(err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	if err := c.AddResource(SchemaURL, doc); err != nil {
		panic(err)
	}
	s, err := c.Compile(SchemaURL)
	if err != nil {
		panic(err)
	}
	return s
}

// ErrInvalid reports a body that is not an OpenLineage event.
var ErrInvalid = errors.New("not an OpenLineage event")

// Kind says which of the three events a body is.
type Kind string

const (
	KindRun     Kind = "run"
	KindJob     Kind = "job"
	KindDataset Kind = "dataset"
)

// Type is a run event's transition.
type Type string

const (
	Start    Type = "START"
	Running  Type = "RUNNING"
	Complete Type = "COMPLETE"
	Abort    Type = "ABORT"
	Fail     Type = "FAIL"
	Other    Type = "OTHER"
)

// Ref names a job or a dataset.
type Ref struct {
	Namespace string
	Name      string
}

// String joins the namespace and the name with a slash, the form
// ownership patterns match.
func (r Ref) String() string { return r.Namespace + "/" + r.Name }

// MaxRef is the longest namespace and name together, in bytes. An edge's
// index entry holds a job's and a dataset's, and Postgres refuses one over
// a third of a page.
const MaxRef = 1300

// ErrName reports a job or dataset whose name cannot be recorded.
var ErrName = errors.New("a job's or dataset's name cannot be recorded")

// Check refuses a name no store can hold: one with a NUL, one that is not
// UTF-8, or one over MaxRef. Decoding JSON puts U+FFFD where a body was not
// UTF-8, so a name that holds it is refused too: several names may have
// become that one.
func (r Ref) Check() error {
	for _, s := range []string{r.Namespace, r.Name} {
		switch {
		case strings.ContainsRune(s, 0):
			return fmt.Errorf("%w: it holds a NUL character", ErrName)
		case strings.ContainsRune(s, utf8.RuneError):
			return fmt.Errorf("%w: it is not valid UTF-8", ErrName)
		}
	}
	if len(r.Namespace)+len(r.Name) > MaxRef {
		return fmt.Errorf("%w: its namespace and name hold over %d bytes", ErrName, MaxRef)
	}
	return nil
}

// Job is a job with its decoded facets.
type Job struct {
	Ref
	Facets facets.JobFacets
}

// Dataset is a dataset with its decoded facets.
type Dataset struct {
	Ref
	Facets       facets.DatasetFacets
	InputFacets  facets.InputDatasetFacets
	OutputFacets facets.OutputDatasetFacets
}

// Event is one OpenLineage event, checked and decoded.
type Event struct {
	Kind Kind
	// Type is a run event's transition; empty when the sender gave none.
	Type     Type
	Time     time.Time
	Producer string
	// RunID and RunFacets belong to run events.
	RunID     string
	RunFacets facets.RunFacets
	// FlinkJobID is the flink_job run facet's jobId, in lower case; empty
	// without one that can be recorded.
	FlinkJobID string
	// Exception is what Spark says of a failure; empty when it says nothing.
	Exception string
	// EngineRun is how another engine names the run; zero when the event
	// does not say.
	EngineRun EngineRun
	// Job, Inputs and Outputs belong to run and job events.
	Job     Job
	Inputs  []Dataset
	Outputs []Dataset
	// Dataset belongs to dataset events.
	Dataset Dataset
	// Dropped names each facet that did not decode, as "run.errorMessage"
	// or "outputs[0].outputStatistics", sorted.
	Dropped []string
}

// Parse checks body against the schema and decodes it.
func Parse(body []byte) (Event, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return Event{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if err := schema.Validate(doc); err != nil {
		return Event{}, fmt.Errorf("%w: %s", ErrInvalid, brief(err))
	}
	var w wireEvent
	if err := json.Unmarshal(body, &w); err != nil {
		return Event{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	e := Event{Time: w.EventTime, Producer: w.Producer, Type: Type(w.EventType)}
	var dropped []string
	switch {
	case w.Run != nil:
		e.Kind = KindRun
		e.RunID = strings.ToLower(w.Run.RunID)
		e.RunFacets = decode[facets.RunFacets](w.Run.Facets, "run", &dropped)
		e.FlinkJobID = flinkJobID(w.Run.Facets, &dropped)
		e.Exception = exception(w.Run.Facets, &dropped)
	case w.Dataset != nil:
		e.Kind = KindDataset
		e.Dataset = dataset(*w.Dataset, "dataset", &dropped)
	default:
		e.Kind = KindJob
	}
	if w.Job != nil {
		e.Job = Job{Ref: Ref{w.Job.Namespace, w.Job.Name}, Facets: decode[facets.JobFacets](w.Job.Facets, "job", &dropped)}
	}
	if w.Run != nil {
		e.EngineRun = engineRun(e, w.Run.Facets, &dropped)
	}
	for i, d := range w.Inputs {
		e.Inputs = append(e.Inputs, dataset(d, fmt.Sprintf("inputs[%d]", i), &dropped))
	}
	for i, d := range w.Outputs {
		e.Outputs = append(e.Outputs, dataset(d, fmt.Sprintf("outputs[%d]", i), &dropped))
	}
	slices.Sort(dropped)
	e.Dropped = slices.Compact(dropped)
	return e, nil
}

func dataset(d wireDataset, where string, dropped *[]string) Dataset {
	return Dataset{
		Ref:          Ref{d.Namespace, d.Name},
		Facets:       decode[facets.DatasetFacets](d.Facets, where, dropped),
		InputFacets:  decode[facets.InputDatasetFacets](d.InputFacets, where, dropped),
		OutputFacets: decode[facets.OutputDatasetFacets](d.OutputFacets, where, dropped),
	}
}

// decode keeps each facet that decodes on its own and names the others.
// A facet saravus has no type for is ignored, not dropped.
func decode[T any](raw rawFacets, where string, dropped *[]string) T {
	var out T
	good := rawFacets{}
	for name, msg := range raw {
		var one T
		b, err := json.Marshal(rawFacets{name: msg})
		if err == nil {
			err = json.Unmarshal(b, &one)
		}
		if err != nil {
			*dropped = append(*dropped, where+"."+name)
			continue
		}
		good[name] = msg
	}
	if b, err := json.Marshal(good); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// flinkJobID reads the flink_job run facet, which the SDK has no type
// for. A facet without a usable jobId is dropped.
func flinkJobID(raw rawFacets, dropped *[]string) string {
	msg, ok := raw["flink_job"]
	if !ok {
		return ""
	}
	var f struct {
		JobID string `json:"jobId"`
	}
	if err := json.Unmarshal(msg, &f); err != nil || !usable(strings.ToLower(f.JobID)) {
		*dropped = append(*dropped, "run.flink_job")
		return ""
	}
	return strings.ToLower(f.JobID)
}

// MaxEngineID is the longest ID an engine may give a run, in bytes. Airflow
// keeps at most 250 characters.
const MaxEngineID = 1000

// usable reports whether an engine's ID for a run can be recorded.
func usable(id string) bool {
	return id != "" && len(id) <= MaxEngineID && !strings.ContainsRune(id, 0) && !strings.ContainsRune(id, utf8.RuneError)
}

// brief keeps the first line of a schema error, which says where the body
// failed; the rest lists every alternative of the schema's oneOf.
func brief(err error) string {
	s, _, _ := strings.Cut(err.Error(), "\n")
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// Key identifies an event for deduplication: the job, the run, the
// transition and the time for a run event; the job or dataset and the time
// otherwise.
// Times are compared as instants.
func (e Event) Key() string {
	t := e.Time.UTC().Format(time.RFC3339Nano)
	var parts []string
	switch e.Kind {
	case KindRun:
		parts = []string{"run", e.Job.Namespace, e.Job.Name, e.RunID, string(e.Type), t}
	case KindJob:
		parts = []string{"job", e.Job.Namespace, e.Job.Name, t}
	default:
		parts = []string{"dataset", e.Dataset.Namespace, e.Dataset.Name, t}
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}
