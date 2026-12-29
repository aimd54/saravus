// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package lineage_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/lineage"
)

func TestANameThatCannotBeRecorded(t *testing.T) {
	x := func(n int) string { return strings.Repeat("x", n) }
	for _, tc := range []struct {
		ref lineage.Ref
		ok  bool
	}{
		{lineage.Ref{Namespace: "trino", Name: "lake.sales.\u00e9t\u00e9 \"x\"\n"}, true},
		{lineage.Ref{Namespace: x(300), Name: x(1000)}, true},
		{lineage.Ref{Namespace: x(300), Name: x(1001)}, false},
		{lineage.Ref{Namespace: x(1301)}, false},
		{lineage.Ref{Namespace: "a", Name: "b\x00"}, false},
		{lineage.Ref{Namespace: "\x00", Name: "b"}, false},
		{lineage.Ref{Namespace: "a", Name: "b\xc3"}, false},
		{lineage.Ref{Namespace: "a\ufffd", Name: "b"}, false},
	} {
		if err := tc.ref.Check(); (err == nil) != tc.ok || !tc.ok && !errors.Is(err, lineage.ErrName) {
			t.Errorf("%.20q: %v", tc.ref, err)
		}
	}
}
