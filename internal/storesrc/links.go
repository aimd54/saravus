// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc

import (
	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/view"
)

// link gives the hops of d that the viewer sees in full their links to other
// tools.
func (s *Source) link(d *drawing) {
	for i, h := range d.Hops {
		if h.Class != view.Full {
			continue
		}
		var to config.LinkedHop
		if h.Job != nil {
			last := h.Facts.Facts.Newest
			to = config.LinkedHop{Integration: h.Job.Integration, Namespace: h.Job.Namespace, Name: h.Job.Name, Team: h.Job.Team,
				RunID: last.ID, EngineID: store.EngineRun(last.EngineID, h.Job.Integration)}
		} else {
			to = config.LinkedHop{Dataset: true, Namespace: h.Dataset.Namespace, Name: h.Dataset.Name, Team: h.Dataset.Team}
		}
		for _, a := range s.links.Of(to) {
			d.hops[i].Detail.Links = append(d.hops[i].Detail.Links, journey.Link(a))
		}
	}
}
