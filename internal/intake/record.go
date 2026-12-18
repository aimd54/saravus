// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package intake

import (
	"strings"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/sender"
	"github.com/aimd54/saravus/internal/store"
)

// record turns an accepted event into what the store applies.
func (h *handler) record(s sender.Sender, e lineage.Event, raw []byte) (store.Record, error) {
	r := store.Record{Key: e.Key(), ReceivedAt: h.o.Now(), Time: e.Time, Sender: s.String(), Raw: raw}
	var err error
	if e.Kind == lineage.KindDataset {
		if r.Team, err = h.o.Owners.SenderTeam(s); err != nil {
			return r, err
		}
		r.Datasets = []store.Dataset{h.dataset(e.Dataset.Ref)}
		return r, nil
	}
	if r.Team, err = h.o.Owners.JobTeam(s, e.Job.Ref); err != nil {
		return r, err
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

// dataset names a dataset by its alias, which also decides its team.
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
// time is a schedule: Trino's is the query's own start and end.
func run(e lineage.Event, integration string) *store.RunUpdate {
	u := &store.RunUpdate{ID: e.RunID, Type: e.Type, EngineID: e.FlinkJobID}
	f := e.RunFacets
	if f.ParentRunFacet != nil {
		u.Parent = strings.ToLower(f.ParentRunFacet.Run.RunID)
	}
	if f.ErrorMessageRunFacet != nil && e.Type == lineage.Fail {
		u.Error = f.ErrorMessageRunFacet.Message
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
