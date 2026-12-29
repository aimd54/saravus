// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// table is a table as Trino names it, lower case and unquoted.
type table struct{ Catalog, Schema, Table string }

func (t table) String() string { return t.Catalog + "." + t.Schema + "." + t.Table }

// metadata reports a table that holds no data of its own: Trino's system
// catalog, an information_schema, and hidden tables such as daily$files.
func (t table) metadata() bool {
	return t.Catalog == "system" || t.Schema == "information_schema" || strings.Contains(t.Table, "$")
}

// ioTable is a table in ioMetadata.
type ioTable struct {
	Catalog string `json:"catalogName"`
	Schema  string `json:"schema"`
	Table   string `json:"table"`
}

// event holds the fields read from one of Trino's events; the others are
// not kept. IO is nil in an event that says a query was created.
type event struct {
	Metadata struct {
		QueryID string `json:"queryId"`
		State   string `json:"queryState"`
		// Tables are those the statement names as sources, and the views
		// between them.
		Tables []struct {
			Catalog string `json:"catalog"`
			Schema  string `json:"schema"`
			Table   string `json:"table"`
		} `json:"tables"`
	} `json:"metadata"`
	Statistics struct {
		WrittenRows *int64 `json:"writtenRows"`
	} `json:"statistics"`
	Context struct {
		User       string   `json:"user"`
		Principal  string   `json:"principal"`
		Groups     []string `json:"groups"`
		ClientTags []string `json:"clientTags"`
		ClientInfo string   `json:"clientInfo"`
		QueryType  string   `json:"queryType"`
	} `json:"context"`
	IO *struct {
		Inputs []ioTable `json:"inputs"`
		Output *ioTable  `json:"output"`
	} `json:"ioMetadata"`
	Failure *struct {
		Code struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"errorCode"`
	} `json:"failureInfo"`
	CreateTime time.Time `json:"createTime"`
	EndTime    time.Time `json:"endTime"`
}

// task is an Airflow task.
type task struct{ dag, id string }

// query is one ended query, reduced to what lineage needs.
type query struct {
	id, user, principal string
	groups, tags        []string
	// kind is Trino's query type; empty when Trino refused the query
	// before reading its statement.
	kind string
	// task is zero when the client info names none.
	task task
	// inputs are the tables read, each once. A write's own target is
	// among them only if the statement reads it as a source.
	inputs []table
	// leftOut is how many more were read, whose names cannot be recorded.
	leftOut int
	// metadataOnly is set when every table read was Trino's own.
	metadataOnly bool
	output       *table
	failed       bool
	// code and codeType name the error of a failed query. Its message can
	// quote the query's literals and is not read.
	code, codeType string
	rows           *int64
	start, end     time.Time
}

const canceled = "USER_CANCELED"

var errEvent = errors.New("not an event of Trino's listener")

// read reduces one event. It is not ok for an event that says a query was
// created.
func read(r io.Reader) (q query, ok bool, err error) {
	var e event
	if err := json.NewDecoder(r).Decode(&e); err != nil {
		return query{}, false, fmt.Errorf("%w: %w", errEvent, err)
	}
	m, c := e.Metadata, e.Context
	switch {
	case m.QueryID == "":
		return query{}, false, fmt.Errorf("%w: it names no query", errEvent)
	case e.IO == nil:
		return query{}, false, nil
	case m.State != "FINISHED" && m.State != "FAILED":
		return query{}, false, fmt.Errorf("%w: a query ended in the state %.40q", errEvent, m.State)
	case e.CreateTime.IsZero() || e.EndTime.IsZero():
		return query{}, false, fmt.Errorf("%w: a query without its times", errEvent)
	}
	q = query{id: m.QueryID, user: c.User, principal: c.Principal, groups: c.Groups, tags: c.ClientTags, kind: c.QueryType,
		task: airflowTask(c.ClientInfo), failed: m.State == "FAILED", start: e.CreateTime.UTC(), end: e.EndTime.UTC()}
	if e.Failure != nil {
		q.code, q.codeType = e.Failure.Code.Name, e.Failure.Code.Type
	}
	if o := e.IO.Output; o != nil && o.Table != "" {
		q.output = &table{o.Catalog, o.Schema, o.Table}
	}
	if !q.failed {
		q.rows = e.Statistics.WrittenRows
	}
	// MERGE, UPDATE and DELETE scan the table they change, and Trino lists
	// it as an input. Its list of the statement's sources tells whether
	// the statement reads it too.
	onlyChanged := q.kind == "MERGE" || q.kind == "UPDATE" || q.kind == "DELETE"
	for _, t := range m.Tables {
		if q.output != nil && table(t) == *q.output {
			onlyChanged = false
		}
	}
	seen := map[table]bool{}
	for _, i := range e.IO.Inputs {
		t := table(i)
		if t.metadata() || seen[t] || onlyChanged && q.output != nil && t == *q.output {
			continue
		}
		seen[t] = true
		q.inputs = append(q.inputs, t)
	}
	q.metadataOnly = len(e.IO.Inputs) > 0 && len(q.inputs) == 0
	return q, true, nil
}

// maxAirflowID is the longest DAG or task ID Airflow keeps.
const maxAirflowID = 250

// airflowTask reads the task Airflow's Trino hook puts in the client info,
// a JSON string. The hook's own queries carry the same keys, all empty.
func airflowTask(info string) task {
	var i struct {
		DAG  string `json:"dag_id"`
		Task string `json:"task_id"`
	}
	if json.Unmarshal([]byte(info), &i) != nil || i.DAG == "" || i.Task == "" || len(i.DAG) > maxAirflowID || len(i.Task) > maxAirflowID {
		return task{}
	}
	return task{i.DAG, i.Task}
}
