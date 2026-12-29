// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package storesrc_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/aimd54/saravus/internal/health"
	"github.com/aimd54/saravus/internal/journey"
	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/server"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
	"github.com/aimd54/saravus/internal/storesrc"
	"github.com/aimd54/saravus/internal/view"
)

// An ID is its prefix and 32 hexadecimal digits of the SHA-256 of the
// namespace, a zero byte and the name.
func TestAHopIDHolds128Bits(t *testing.T) {
	for got, want := range map[string]string{
		storesrc.JobID(jobRef("team-a", "load")):  "j-70a9dfdab25a4bc4805d721f98124f40",
		storesrc.DatasetID(tableRef("t13336839")): "d-4a62af1bd0d03a07ca94177c2d6b7be3",
	} {
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

// t13336839 and t29575699 share the first 48 bits of their hash, found by
// a birthday search. A job writing both has a journey with both.
func TestNamesSharingAShortHashAreTwoHops(t *testing.T) {
	a, b := "t13336839", "t29575699"
	bd := &board{t: t, st: memory.New(), team: map[string]string{a: "team-a", b: "team-a"}}
	bd.run("team-a", "load", store.Batch, storetest.RunID(1), boardNow.Add(-time.Hour), nil, []string{a, b}, lineage.Complete, "", "")
	src := storesrc.NewLevel(bd.st, health.Defaults(), time.Hour, func() time.Time { return boardNow })
	h := httptest.NewServer(server.New(src, fstest.MapFS{}, slog.New(slog.DiscardHandler),
		server.Options{Viewer: func(context.Context) view.Viewer { return view.Everything() }}))
	defer h.Close()

	root := url.PathEscape(storesrc.JobID(jobRef("team-a", "load")))
	status, body := get(t, h, "/api/v1/journeys/"+root+"?direction=downstream&depth=1")
	if status != http.StatusOK {
		t.Fatalf("answered %d: %s", status, body)
	}
	var j journey.Journey
	if err := json.Unmarshal([]byte(body), &j); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, hop := range j.Hops {
		if hop.Role == journey.RoleDataset {
			names = append(names, hop.Name)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{a, b}) {
		t.Errorf("datasets %v, want %v", names, []string{a, b})
	}
}
