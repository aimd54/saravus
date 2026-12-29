// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package memory

import (
	"context"
	"fmt"
	"testing"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/store"
)

func TestACursorTheListCannotFollowIsWhole(t *testing.T) {
	ctx := context.Background()
	s := New()
	_, first, _, _ := s.Changed(ctx, "")
	for range maxNotes {
		s.changes.note(store.HopRef{Kind: store.JobHop, Ref: lineage.Ref{Name: "a"}}, "")
	}
	hops, last, whole, err := s.Changed(ctx, first)
	if err != nil || whole || len(hops) != 1 {
		t.Fatalf("with every note kept: %v, whole %v, %v", hops, whole, err)
	}
	s.changes.note(store.HopRef{Kind: store.JobHop, Ref: lineage.Ref{Name: "b"}}, "")
	if hops, _, whole, _ := s.Changed(ctx, last); whole || len(hops) != 1 || hops[0].Name != "b" {
		t.Errorf("after dropping what it has read: %v, whole %v", hops, whole)
	}
	other := store.Cursor(fmt.Sprintf("%s %d", New().changes.id, maxNotes+1))
	for name, c := range map[string]store.Cursor{
		"older than the list": first, "another store's": other, "not a cursor": "x",
		"ahead of the list": store.Cursor(fmt.Sprintf("%s %d", s.changes.id, maxNotes+2)),
	} {
		hops, next, whole, err := s.Changed(ctx, c)
		if err != nil || !whole || hops != nil || next == "" || next == c {
			t.Errorf("%s: %v, %q, whole %v, %v; want whole", name, hops, next, whole, err)
		}
	}
}
