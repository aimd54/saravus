// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package relay

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
)

// job is what one query is recorded as: a run of a named job, for a team.
type job struct {
	namespace, name string
	// kind and integration go in the job type facet.
	kind, integration string
	// team is owner.Unowned when nobody is proven to own the job.
	team string
}

// verdict says what becomes of a query. Its values name the counts on
// GET /status.
type verdict string

const (
	record     verdict = "queued"
	unrecorded verdict = "unrecorded" // a read, or a statement that moves no data
	unproven   verdict = "unproven"   // refused before Trino let its user in
	cancelled  verdict = "canceled"
	unnamed    verdict = "unnamed"    // a write with neither a task nor an output
	byAirflow  verdict = "airflow"    // left to Airflow's own integration
	unstorable verdict = "unstorable" // the output, the job or all a dashboard reads has a name intake would refuse
	throttled  verdict = "throttled"  // a view of a dashboard sent a moment ago
	mistagged  verdict = "mistagged"  // a dashboard's tag that is malformed, or not Superset's
	crowded    verdict = "crowded"    // one dashboard too many
)

// classer decides what each query is recorded as.
type classer struct {
	cfg    config.Relay
	owners owner.Rules
	// dashboards is nil when no read is recorded.
	dashboards *dashboards
}

// writes are the query types that change a table's rows. CREATE TABLE AS
// and REFRESH MATERIALIZED VIEW are INSERTs to Trino. DATA_DEFINITION
// (CREATE, DROP, ALTER, TRUNCATE) and ALTER_TABLE_EXECUTE (OPTIMIZE and
// the like) are left out: they bring no data from another table, and their
// success would pass for the load a failed insert still owes.
var writes = map[string]bool{"INSERT": true, "UPDATE": true, "DELETE": true, "MERGE": true}

// class gives the job a query is a run of.
func (c *classer) class(q query) (job, verdict) {
	if !q.letIn() {
		return job{}, unproven
	}
	if q.kind == "SELECT" && c.dashboards != nil {
		return c.dashboards.class(q)
	}
	if !writes[q.kind] {
		return job{}, unrecorded
	}
	// Trino leaves the table as it was, so the run before still tells its
	// state.
	if q.code == canceled {
		return job{}, cancelled
	}
	if c.cfg.SkipAirflow && q.task != (task{}) {
		return job{}, byAirflow
	}
	if q.task == (task{}) && q.output == nil {
		return job{}, unnamed
	}
	name := c.writeName(q)
	if name == "" || q.output != nil && !c.storable(*q.output) {
		return job{}, unstorable
	}
	return job{namespace: c.cfg.JobNamespace, name: name, kind: "QUERY", integration: "TRINO", team: c.team(q)}, record
}

// letIn reports whether Trino accepted the query's user, who is otherwise
// only claimed: a refused impersonation carries the name, the groups and
// the client info of the claim. Trino gives the query type once it has
// read the statement, which it does after checking the user.
func (q query) letIn() bool {
	if q.user == "" || q.failed && q.kind == "" {
		return false
	}
	// A failure that names another principal and no table proves nothing,
	// even with a query type.
	return !q.failed || q.principal == q.user || len(q.inputs)+q.leftOut > 0 || q.output != nil
}

// team is the configured team of the query's user, or the one team their
// groups name.
func (c *classer) team(q query) string {
	if t, ok := c.cfg.Users[q.user]; ok {
		return t
	}
	return c.owners.GroupsTeam(q.groups)
}

// storable reports whether a table's name can be recorded.
func (c *classer) storable(t table) bool {
	return lineage.Ref{Namespace: c.cfg.DatasetNamespace, Name: t.String()}.Check() == nil
}

// leaveOut takes from a query's inputs those whose names cannot be
// recorded, and counts them.
func (c *classer) leaveOut(q query) query {
	n := len(q.inputs)
	q.inputs = slices.DeleteFunc(q.inputs, func(t table) bool { return !c.storable(t) })
	q.leftOut = n - len(q.inputs)
	return q
}

// writeName names a write's job: user/dag/task, or without a task
// user/catalog.schema.table. Separators inside a part are escaped, so two
// different jobs never share a name. A task whose name is too long to be
// recorded counts as none. The name is empty when no name can be recorded.
func (c *classer) writeName(q query) string {
	user := escape(q.user, "/")
	var names []string
	if q.task != (task{}) {
		names = append(names, user+"/"+escape(q.task.dag, "/")+"/"+escape(q.task.id, "/"))
	}
	if o := q.output; o != nil {
		names = append(names, user+"/"+escape(o.Catalog, "/.")+"."+escape(o.Schema, "/.")+"."+escape(o.Table, "/."))
	}
	for _, name := range names {
		if (lineage.Ref{Namespace: c.cfg.JobNamespace, Name: name}).Check() == nil {
			return name
		}
	}
	return ""
}

// escape writes %, control characters and separators as % and two
// hexadecimal digits.
func escape(s, separators string) string {
	var b strings.Builder
	for i := range len(s) {
		if c := s[i]; c < 0x20 || c == 0x7f || c == '%' || strings.IndexByte(separators, c) >= 0 {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

var codeName = regexp.MustCompile(`^[A-Z0-9_]{1,100}$`)

// failure is a failed query's error in words: Trino's name for it and its
// type, never its message.
func (q query) failure() string {
	switch {
	case !codeName.MatchString(q.code):
		return "Trino gave no error code"
	case !codeName.MatchString(q.codeType):
		return q.code
	}
	return q.code + " (" + q.codeType + ")"
}
