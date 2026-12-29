// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package recorded

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Engines are the senders the harness records, by their path segment.
var Engines = []string{"airflow", "flink", "spark", "trino"}

// Teams names the team each engine sends as in the harness.
var Teams = map[string]string{"airflow": "team-sales", "flink": "team-ingest", "spark": "team-sales", "trino": "team-sales"}

// Event is one recorded request body, decoded as an OpenLineage run event.
type Event struct {
	Seq    int
	Engine string
	File   string
	Body   []byte
	Run    RunEvent
}

// RunEvent holds the parts of a run event the checks and tables read;
// Body keeps the rest.
type RunEvent struct {
	EventType string `json:"eventType"`
	EventTime string `json:"eventTime"`
	Producer  string `json:"producer"`
	Run       struct {
		RunID  string                     `json:"runId"`
		Facets map[string]json.RawMessage `json:"facets"`
	} `json:"run"`
	Job struct {
		Namespace string                     `json:"namespace"`
		Name      string                     `json:"name"`
		Facets    map[string]json.RawMessage `json:"facets"`
	} `json:"job"`
	Inputs  []Dataset `json:"inputs"`
	Outputs []Dataset `json:"outputs"`
}

// Dataset is an input or an output of a run event.
type Dataset struct {
	Namespace    string                     `json:"namespace"`
	Name         string                     `json:"name"`
	Facets       map[string]json.RawMessage `json:"facets"`
	InputFacets  map[string]json.RawMessage `json:"inputFacets"`
	OutputFacets map[string]json.RawMessage `json:"outputFacets"`
}

// Identifier is one entry of a symlinks facet.
type Identifier struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Type      string `json:"type"`
}

var bodyName = regexp.MustCompile(`^(\d{4,})-([a-z0-9-]+)\.json$`)

// Events reads the bodies under http/ in arrival order; description files
// are skipped. Any other file name, or a body that is not JSON, is an
// error.
func Events(fsys fs.FS) ([]Event, error) {
	entries, err := fs.ReadDir(fsys, "http")
	if err != nil {
		return nil, err
	}
	var out []Event
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".meta.json") {
			continue
		}
		p := path.Join("http", e.Name())
		m := bodyName.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("%s: not named as the recorder names a body", p)
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil, err
		}
		seq, err := strconv.Atoi(m[1])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		ev := Event{Seq: seq, Engine: m[2], File: p, Body: b}
		if err := json.Unmarshal(b, &ev.Run); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out = append(out, ev)
	}
	slices.SortFunc(out, func(a, b Event) int { return a.Seq - b.Seq })
	return out, nil
}

// Body returns the recorded body name, as in "0001-flink".
func Body(fsys fs.FS, name string) ([]byte, error) {
	return fs.ReadFile(fsys, path.Join("http", name+".json"))
}

// Terminal reports whether the event ends its run.
func (e RunEvent) Terminal() bool {
	switch e.EventType {
	case "COMPLETE", "FAIL", "ABORT":
		return true
	}
	return false
}

// Parent returns the parent facet's run ID, job namespace and job name,
// empty when the event has none.
func (e RunEvent) Parent() (runID, namespace, name string) {
	var p struct {
		Run struct {
			RunID string `json:"runId"`
		} `json:"run"`
		Job struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		} `json:"job"`
	}
	if raw, ok := e.Run.Facets["parent"]; ok && json.Unmarshal(raw, &p) == nil {
		return p.Run.RunID, p.Job.Namespace, p.Job.Name
	}
	return "", "", ""
}

// Symlinks returns the identifiers of the dataset's symlinks facet.
func (d Dataset) Symlinks() []Identifier {
	var s struct {
		Identifiers []Identifier `json:"identifiers"`
	}
	if raw, ok := d.Facets["symlinks"]; ok && json.Unmarshal(raw, &s) == nil {
		return s.Identifiers
	}
	return nil
}

// Complete checks that every engine sent an event ending a run, and that a
// Spark run names an Airflow run as its parent.
func Complete(events []Event) []error {
	var errs []error
	for _, engine := range Engines {
		if !slices.ContainsFunc(events, func(e Event) bool { return e.Engine == engine && e.Run.Terminal() }) {
			errs = append(errs, fmt.Errorf("%s: no recorded event ends a run", engine))
		}
	}
	airflow := map[string][2]string{}
	for _, e := range events {
		if e.Engine == "airflow" {
			airflow[e.Run.Run.RunID] = [2]string{e.Run.Job.Namespace, e.Run.Job.Name}
		}
	}
	paired := slices.ContainsFunc(events, func(e Event) bool {
		run, ns, name := e.Run.Parent()
		job, ok := airflow[run]
		return e.Engine == "spark" && ok && job == [2]string{ns, name}
	})
	if !paired {
		errs = append(errs, errors.New("no Spark run names a recorded Airflow run as its parent"))
	}
	return errs
}

// OpenRuns lists the runs that never ended, as engine/namespace/job/run,
// sorted.
func OpenRuns(events []Event) []string {
	ended := map[string]bool{}
	seen := map[string]bool{}
	for _, e := range events {
		k := e.Engine + "/" + e.Run.Job.Namespace + "/" + e.Run.Job.Name + "/" + e.Run.Run.RunID
		seen[k] = true
		ended[k] = ended[k] || e.Run.Terminal()
	}
	var open []string
	for k := range seen {
		if !ended[k] {
			open = append(open, k)
		}
	}
	slices.Sort(open)
	return open
}
