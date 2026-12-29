// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aimd54/saravus/internal/store"
)

// partsKey is the advisory lock of the transaction that adds parts to
// raw_events: "saravus" in ASCII, then a two byte.
const partsKey int64 = lockKey + 2

// partsAhead is for how many days after today there is a part.
const partsAhead = 7

const partPrefix = "raw_events_"

// beginner is a pool or one of its connections.
type beginner interface {
	querier
	Begin(ctx context.Context) (pgx.Tx, error)
}

func partOf(day time.Time) string { return partPrefix + day.Format("20060102") }

// KeepNoEvents has the store record no raw event, and look for none. It is
// called before the store records.
func (s *Store) KeepNoEvents() { s.noEvents = true }

// AddParts makes the parts of raw_events that are missing for today and the
// days that follow.
func (s *Store) AddParts(ctx context.Context, now time.Time) error {
	if s.noEvents {
		return nil
	}
	return classify(addPartsAhead(ctx, s.pool, now))
}

func addPartsAhead(ctx context.Context, db beginner, now time.Time) error {
	var days []time.Time
	for n := range partsAhead + 1 {
		days = append(days, store.Day(now).AddDate(0, 0, n))
	}
	return addParts(ctx, db, days)
}

// daysOf lists the days that raw_events has a part for, the oldest first.
func daysOf(ctx context.Context, q querier) ([]time.Time, error) {
	rows, err := q.Query(ctx, "SELECT c.relname::text FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid WHERE i.inhparent = 'raw_events'::regclass")
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	var days []time.Time
	for _, name := range names {
		if day, err := time.Parse("20060102", strings.TrimPrefix(name, partPrefix)); err == nil {
			days = append(days, day)
		}
	}
	slices.SortFunc(days, time.Time.Compare)
	return days, nil
}

// addParts makes each part as a table and then attaches it, which stops no
// event.
func addParts(ctx context.Context, db beginner, days []time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	missing := func(q querier) ([]time.Time, error) {
		have, err := daysOf(ctx, q)
		return slices.DeleteFunc(slices.Clone(days), func(d time.Time) bool { return slices.Contains(have, d) }), err
	}
	if days, err := missing(db); err != nil || len(days) == 0 {
		return err
	}
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", partsKey); err != nil {
			return err
		}
		// Another process may have made them meanwhile.
		days, err := missing(tx)
		if err != nil {
			return err
		}
		for _, day := range days {
			for _, sql := range []string{
				fmt.Sprintf("CREATE TABLE %s (LIKE raw_events INCLUDING ALL)", partOf(day)),
				fmt.Sprintf("ALTER TABLE raw_events ATTACH PARTITION %s FOR VALUES IN ('%s')", partOf(day), day.Format(time.DateOnly)),
			} {
				if _, err := tx.Exec(ctx, sql); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// partMissing reports that raw_events has no part for an event's day.
func partMissing(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23514" && pg.TableName == "raw_events"
}

// dropParts drops the parts of days before from, or all when none is kept, and
// counts those that held some event. Dropping one waits for the events under way, and new ones wait
// behind it, so it gives up after lockWait and leaves the rest for later.
func (w pruning) dropParts(from time.Time, all bool) func(context.Context, *int64) error {
	return func(ctx context.Context, n *int64) error {
		days, err := daysOf(ctx, w.c)
		if err != nil {
			return err
		}
		for _, day := range days {
			if !all && !day.Before(from) {
				break
			}
			var some bool
			if err := w.within(ctx, func(ctx context.Context, tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "SELECT set_config('lock_timeout', $1, true)", fmt.Sprintf("%dms", w.lockWait.Milliseconds())); err != nil {
					return err
				}
				if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+partOf(day)+")").Scan(&some); err != nil {
					return err
				}
				_, err := tx.Exec(ctx, "DROP TABLE "+partOf(day))
				return err
			}); err != nil {
				return err
			}
			if some {
				*n++
			}
		}
		return nil
	}
}

// Events reads every part, so it is not for a large store.
func (s *Store) Events(ctx context.Context, limit int) ([]store.Event, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	rows, err := s.pool.Query(ctx, `SELECT key, received_at, event_time, sender, team, raw FROM raw_events ORDER BY received_at DESC, key COLLATE "C" DESC LIMIT $1`, limit)
	if err != nil {
		return nil, classify(err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (store.Event, error) {
		var e store.Event
		err := r.Scan(&e.Key, &e.ReceivedAt, &e.Time, &e.Sender, &e.Team, &e.Raw)
		e.ReceivedAt, e.Time = utc(e.ReceivedAt), utc(e.Time)
		return e, err
	})
	if out == nil {
		out = []store.Event{}
	}
	return out, classify(err)
}

// OldestEvent is the start of the day that the oldest raw event was received
// on, and zero when there is none.
func (s *Store) OldestEvent(ctx context.Context) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	days, err := daysOf(ctx, s.pool)
	if err != nil {
		return time.Time{}, classify(err)
	}
	for _, day := range days {
		var some bool
		if err := s.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+partOf(day)+")").Scan(&some); err != nil {
			return time.Time{}, classify(err)
		}
		if some {
			return day, nil
		}
	}
	return time.Time{}, nil
}
