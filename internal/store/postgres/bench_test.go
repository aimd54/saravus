// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build postgres

package postgres

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/postgres/pgtest"
	"github.com/aimd54/saravus/internal/store/storetest"
)

// BenchmarkRawEvents times saving events of 5,000 jobs, in groups of 100 from
// 4 workers, on a store that holds 5,000 raw events of 1.7 kB for each day
// it keeps, and then removing one day of them.
func BenchmarkRawEvents(b *testing.B) {
	const jobs, perDay, group, workers = 5000, 5000, 100, 4
	raw := []byte(strings.Repeat("0123456789abcdef", 106))
	for _, days := range []int{0, 14, 90} {
		b.Run(fmt.Sprintf("days=%d", days), func(b *testing.B) {
			ctx := context.Background()
			s, err := Open(ctx, pgtest.NewDB(b)+"&pool_max_conns=8")
			if err != nil {
				b.Fatal(err)
			}
			defer s.Close()
			if err := s.Migrate(ctx); err != nil {
				b.Fatal(err)
			}
			now := storetest.At(1, 12, 0, 0)
			if days == 0 {
				s.KeepNoEvents()
			}
			if err := s.AddParts(ctx, now); err != nil {
				b.Fatal(err)
			}
			for n := range days {
				day := store.Day(now).AddDate(0, 0, -n)
				if err := addParts(ctx, s.pool, []time.Time{day}); err != nil {
					b.Fatal(err)
				}
				if _, err := s.pool.Exec(ctx, `INSERT INTO raw_events SELECT $1 || ' ' || i, $2::timestamptz::date, $2, $2, 's', 'team-sales', convert_to(repeat(md5(i::text), 53), 'UTF8')
FROM generate_series(1, $3) i`, fmt.Sprint("filled ", n), day, perDay); err != nil {
					b.Fatal(err)
				}
			}
			if _, err := s.pool.Exec(ctx, "VACUUM ANALYZE"); err != nil {
				b.Fatal(err)
			}
			save := func(w, n int) {
				rs := make([]store.Record, group)
				for i := range rs {
					job := (n*group + i) * workers % jobs
					rs[i] = reading(fmt.Sprint("new ", w, " ", n, " ", i), fmt.Sprint("job ", job+w), now.Add(time.Duration(n)*time.Second), started(n*group*workers+i*workers+w), hop(fmt.Sprint("table ", job/10)))
					rs[i].Raw = raw
				}
				for _, o := range s.RecordAll(ctx, rs) {
					if o.Err != nil || !o.Stored {
						b.Error(o)
					}
				}
			}
			for n := range jobs / group {
				save(0, n)
			}
			b.ResetTimer()
			var all sync.WaitGroup
			for w := range workers {
				all.Go(func() {
					for n := range b.N {
						save(w, jobs/group+n)
					}
				})
			}
			all.Wait()
			b.StopTimer()
			b.ReportMetric(float64(b.N*workers*group)/b.Elapsed().Seconds(), "events/s")
			b.ReportMetric(0, "ns/op")
			if days == 0 {
				return
			}
			keep := storetest.Keep
			keep.Events = time.Duration(days-1) * oneDay
			start := time.Now()
			// Half a day later, all of the oldest day is past the limit.
			p, err := s.Prune(ctx, now.Add(12*time.Hour), keep)
			if err != nil || p.EventDays != 1 {
				b.Fatalf("pruned %+v, %v", p, err)
			}
			b.ReportMetric(float64(time.Since(start).Microseconds())/1000, "ms/pass")
		})
	}
}
