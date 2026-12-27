// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package intake

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/sender"
	"github.com/aimd54/saravus/internal/store"
)

// TeamHeader carries the team a listed sender states for its event's job.
const TeamHeader = "Saravus-Team"

var (
	errNotListed = errors.New("this sender may not state a team: " + TeamHeader + " is for the workloads the configuration lists")
	errBadTeam   = errors.New(TeamHeader + " must name one team, in at most 63 letters, digits, dots, dashes and underscores, " +
		"and not unowned; leave it out to name none")
	errOutside = errors.New("this sender may not write to the job namespace")
	errKept    = errors.New("the job namespace is kept for another sender")
)

// statedTeam reads the team header: owner.Unowned without one. Any use of
// it by a sender that is not listed is refused.
func statedTeam(hd http.Header, listed bool) (string, error) {
	teams := hd.Values(TeamHeader)
	switch {
	case len(teams) == 0:
		return owner.Unowned, nil
	case !listed:
		return "", errNotListed
	case len(teams) > 1 || !config.StatableTeam(teams[0]):
		return "", errBadTeam
	}
	return teams[0], nil
}

// team is the team an event is sent for. A listed sender states it, and
// sends for jobs in its own job namespaces alone, so not for a dataset
// without a job. Any other sender's follows from its token.
func (h *handler) team(s sender.Sender, stated string, e lineage.Event) (string, error) {
	ns := e.Job.Namespace
	if account, ok := h.o.Listed.Find(s); ok {
		switch {
		case e.Kind == lineage.KindDataset:
			return "", fmt.Errorf("%w: the event names no job", errOutside)
		case !account.MayUse(ns):
			return "", fmt.Errorf("%w: %q", errOutside, ns)
		}
		return stated, nil
	}
	if e.Kind == lineage.KindDataset {
		return h.o.Owners.SenderTeam(s)
	}
	if h.o.Listed.Keeps(ns) {
		return "", fmt.Errorf("%w: %q", errKept, ns)
	}
	return h.o.Owners.JobTeam(s, e.Job.Ref)
}

// record turns an accepted event into what the store applies.
func (h *handler) record(s sender.Sender, stated string, e lineage.Event, raw []byte) (store.Record, error) {
	r := store.Record{Key: e.Key(), ReceivedAt: h.o.Now(), Time: e.Time, Sender: s.String(), Raw: raw}
	_, r.Listed = h.o.Listed.Find(s)
	var err error
	if r.Team, err = h.team(s, stated, e); err != nil {
		return r, err
	}
	if e.Kind == lineage.KindDataset {
		r.Datasets = []store.Dataset{h.dataset(e.Dataset.Ref)}
		return r, nil
	}
	r.Job = &store.JobClaim{Ref: e.Job.Ref, Kind: kind(e.Job), Integration: integration(e.Job)}
	for _, in := range e.Inputs {
		d := h.dataset(in.Ref)
		r.Datasets = append(r.Datasets, d)
		r.Edges = append(r.Edges, store.EdgeClaim{Dataset: d.Ref, Access: store.Reads})
	}
	for _, out := range e.Outputs {
		d := h.dataset(out.Ref)
		r.Datasets = append(r.Datasets, d)
		r.Edges = append(r.Edges, store.EdgeClaim{Dataset: d.Ref, Access: store.Writes})
	}
	if e.Kind == lineage.KindRun {
		r.Run = run(e, r.Job.Integration)
	}
	return r, nil
}

// dataset names a dataset by its alias, which also decides its team. Topic
// does not depend on the configured kinds, which web applies when it reads.
func (h *handler) dataset(ref lineage.Ref) store.Dataset {
	ref = h.o.Aliases.Resolve(ref)
	return store.Dataset{Ref: ref, Team: h.o.Owners.DatasetTeam(ref), Topic: strings.HasPrefix(ref.Namespace, "kafka://")}
}

// kind reads the job type facet: a dashboard by its job type, a stream by
// its processing type, a batch job otherwise. It is empty when the event
// gives no job type.
func kind(j lineage.Job) store.JobKind {
	jt := j.Facets.JobTypeJobFacet
	switch {
	case jt == nil:
		return ""
	case jt.JobType != nil && strings.EqualFold(*jt.JobType, "DASHBOARD"):
		return store.Dashboard
	case strings.EqualFold(jt.ProcessingType, "STREAMING"):
		return store.Stream
	}
	return store.Batch
}

func integration(j lineage.Job) string {
	if jt := j.Facets.JobTypeJobFacet; jt != nil {
		return strings.ToUpper(jt.Integration)
	}
	return ""
}

// run reads what the event says about its run. Only Airflow's nominal
// time is a schedule: Trino's is the query's own start and end. A parent's
// job that could not be recorded is left out: it names no run.
func run(e lineage.Event, integration string) *store.RunUpdate {
	u := &store.RunUpdate{ID: e.RunID, Type: e.Type, EngineID: e.FlinkJobID}
	if u.EngineID == "" {
		u.EngineID = store.EngineID(e.EngineRun.Integration, e.EngineRun.ID)
	}
	f := e.RunFacets
	if f.ParentRunFacet != nil {
		u.Parent = strings.ToLower(f.ParentRunFacet.Run.RunID)
		job := lineage.Ref{Namespace: f.ParentRunFacet.Job.Namespace, Name: f.ParentRunFacet.Job.Name}
		if job.Name != "" && job.Check() == nil {
			u.ParentJob = job
		}
	}
	if e.Type == lineage.Fail {
		u.Error = e.Exception
		if f.ErrorMessageRunFacet != nil && strings.TrimSpace(f.ErrorMessageRunFacet.Message) != "" {
			u.Error = f.ErrorMessageRunFacet.Message
		}
		// Postgres holds no NUL.
		u.Error = strings.ReplaceAll(lineage.WithoutArguments(u.Error), "\x00", "\ufffd")
	}
	if f.NominalTimeRunFacet != nil && integration == "AIRFLOW" {
		t := f.NominalTimeRunFacet.NominalStartTime
		u.NominalStart = &t
	}
	var rows int64
	counted := false
	for _, o := range e.Outputs {
		if st := o.OutputFacets.OutputStatisticsOutputDatasetFacet; st != nil && st.RowCount != nil {
			rows += *st.RowCount
			counted = true
		}
	}
	if counted {
		u.Rows = &rows
	}
	return u
}
