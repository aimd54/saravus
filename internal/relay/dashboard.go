// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package relay

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
)

const (
	// tagPrefix starts the client tag Superset gives a dashboard's queries.
	tagPrefix = "superset.dashboard="
	// repeatAfter is how long a dashboard's successful reads of one table
	// are not sent again.
	repeatAfter = 5 * time.Minute
	// maxTables bounds the tables remembered for one dashboard.
	maxTables = 1000
)

// loads remembers what was sent of one dashboard.
type loads struct {
	sent map[table]time.Time
	// failed is when the latest failed query sent began; zero once a
	// query that began after it has succeeded.
	failed time.Time
}

// dashboards decides which reads are sent as views of a dashboard. Its
// size is bounded by the dashboards configured and the limit on others.
type dashboards struct {
	cfg    config.Dashboards
	listed map[int]config.Dashboard
	loads  map[int]*loads
	others int
	now    func() time.Time
}

func newDashboards(cfg config.Dashboards) *dashboards {
	d := &dashboards{cfg: cfg, listed: map[int]config.Dashboard{}, loads: map[int]*loads{}, now: time.Now}
	for _, one := range cfg.List {
		d.listed[one.ID] = one
	}
	return d
}

var tagID = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)

// tagged reads the dashboard's ID from a query's client tags. It is not
// valid when a tag is malformed or two name different dashboards.
func tagged(tags []string) (id int, found, valid bool) {
	for _, tag := range tags {
		s, ok := strings.CutPrefix(tag, tagPrefix)
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(s, 10, 32)
		if !tagID.MatchString(s) || err != nil || found && int(n) != id {
			return 0, true, false
		}
		id, found = int(n), true
	}
	return id, found, true
}

// class gives the job of a read tagged with a dashboard. The tag is a
// label chosen in a browser: it names a job in the dashboards' namespace,
// and only the configured list gives that job a team.
func (d *dashboards) class(q query) (job, verdict) {
	id, found, valid := tagged(q.tags)
	switch {
	case !found:
		return job{}, unrecorded
	case !valid || !slices.Contains(d.cfg.Principals, q.principal):
		return job{}, mistagged
	case q.code == canceled:
		return job{}, cancelled
	case len(q.inputs) == 0 && q.leftOut > 0 && !q.failed:
		return job{}, unstorable
	case len(q.inputs) == 0 && (!q.failed || q.metadataOnly):
		return job{}, unrecorded
	}
	one, listed := d.listed[id]
	name := strconv.Itoa(id)
	if one.Name != "" {
		name = fmt.Sprintf("%s (%d)", one.Name, id)
	}
	if (lineage.Ref{Namespace: d.cfg.JobNamespace, Name: name}).Check() != nil {
		return job{}, unstorable
	}
	l := d.loads[id]
	if l == nil {
		if !listed {
			// Anyone can make a query fail on no table, with any ID.
			if len(q.inputs) == 0 {
				return job{}, unrecorded
			}
			if d.others >= d.cfg.MaxOthers {
				return job{}, crowded
			}
			d.others++
		}
		l = &loads{sent: map[table]time.Time{}}
		d.loads[id] = l
	}
	if !l.due(q, d.now()) {
		return job{}, throttled
	}
	return job{namespace: d.cfg.JobNamespace, name: name, kind: "DASHBOARD", integration: "SUPERSET", team: cmp.Or(one.Team, owner.Unowned)}, record
}

// due reports whether a query is to be sent, and remembers it if so: every
// failure, every success until one that began after the last failure, and
// otherwise a success reading a table not sent in the last repeatAfter.
func (l *loads) due(q query, now time.Time) bool {
	if q.failed {
		if q.start.After(l.failed) {
			l.failed = q.start
		}
		return true
	}
	due := !l.failed.IsZero()
	if q.start.After(l.failed) {
		l.failed = time.Time{}
	}
	for _, t := range q.inputs {
		if at, ok := l.sent[t]; !ok || now.Sub(at) >= repeatAfter {
			due = true
		}
	}
	if !due {
		return false
	}
	for t, at := range l.sent {
		if now.Sub(at) >= repeatAfter {
			delete(l.sent, t)
		}
	}
	for _, t := range q.inputs {
		if len(l.sent) >= maxTables {
			clear(l.sent)
		}
		l.sent[t] = now
	}
	return true
}
