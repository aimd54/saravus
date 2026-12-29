// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build postgres

package postgres

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/lineage"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/storetest"
)

// The statement docs/architecture.md gives hands a renamed sender its
// unowned jobs, and no other job.
func TestTheDocumentedStatementHandsUnownedJobsOver(t *testing.T) {
	const before, after = "https://k8s.internal system:serviceaccount:trino:relay", "https://k8s.internal system:serviceaccount:trino:saravus-relay"
	doc, err := os.ReadFile("../../../docs/architecture.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`\n    (UPDATE jobs SET sender[^;]*;)`).FindSubmatch(doc)
	if m == nil {
		t.Fatal("docs/architecture.md gives no statement")
	}
	if !strings.Contains(string(m[1]), "'"+before+"'") || !strings.Contains(string(m[1]), "'"+after+"'") {
		t.Fatalf("the statement does not name %q and %q: %s", before, after, m[1])
	}
	ctx := context.Background()
	s := open(t, newDB(t))
	defer s.Close()
	n := 0
	record := func(job, sender, team string) error {
		n++
		at := storetest.At(1, 0, n, 0)
		_, err := s.Record(ctx, store.Record{Key: at.String(), ReceivedAt: at, Time: at, Sender: sender, Listed: true, Team: team,
			Raw: []byte("{}"), Job: &store.JobClaim{Ref: lineage.Ref{Namespace: "trino", Name: job}}})
		return err
	}
	for _, j := range [][3]string{{"free", before, owner.Unowned}, {"owned", before, "team-sales"}, {"another's", "https://k8s.internal other", owner.Unowned}} {
		if err := record(j[0], j[1], j[2]); err != nil {
			t.Fatal(err)
		}
	}
	if err := record("free", after, "team-sales"); !errors.Is(err, store.ErrClaimed) {
		t.Fatalf("before the statement: %v, want ErrClaimed", err)
	}
	tag, err := s.pool.Exec(ctx, string(m[1]))
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("%d rows, %v; want the one unowned job", tag.RowsAffected(), err)
	}
	if err := record("free", after, "team-sales"); err != nil {
		t.Errorf("the renamed sender's job: %v", err)
	}
	for _, job := range []string{"owned", "another's"} {
		if err := record(job, after, owner.Unowned); !errors.Is(err, store.ErrClaimed) {
			t.Errorf("%s: %v, want ErrClaimed", job, err)
		}
	}
}
