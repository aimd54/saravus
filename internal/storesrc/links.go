// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package storesrc

import (
	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/journey"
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
			to = config.LinkedHop{Integration: h.Job.Integration, Namespace: h.Job.Namespace, Name: h.Job.Name, Team: h.Job.Team,
				RunID: h.Facts.Facts.Newest.ID, EngineID: h.Facts.Facts.Newest.EngineID}
		} else {
			to = config.LinkedHop{Dataset: true, Namespace: h.Dataset.Namespace, Name: h.Dataset.Name, Team: h.Dataset.Team}
		}
		for _, a := range s.links.Of(to) {
			d.hops[i].Detail.Links = append(d.hops[i].Detail.Links, journey.Link(a))
		}
	}
}
