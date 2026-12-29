// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package postgres

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aimd54/saravus/internal/store"
)

//go:embed migrations/*.sql
var migrations embed.FS

// lockKey is the advisory lock every saravus process takes to migrate:
// "saravus" in ASCII, then a zero byte.
const lockKey int64 = 0x7361726176757300

// lockPoll is how often a process waiting to migrate asks for the lock.
const lockPoll = 250 * time.Millisecond

// tableWait is how long a migration waits for a table. What asks for the table
// after it, such as an event, waits behind it.
const tableWait = time.Second

// unstated is the last migration that may leave out what it needs, which is
// then itself.
const unstated = 10

type migration struct {
	version int
	name    string
	sql     string
	// needs is the lowest migration a binary must know to run on a database
	// that has this one.
	needs int
	// index is what a file that runs outside a transaction builds; empty for
	// the others.
	index string
}

var (
	fileName  = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.sql$`)
	directive = regexp.MustCompile(`(?m)^--\s*migrate:(.*)$`)
	comment   = regexp.MustCompile(`(?m)--.*$`)
	oneIndex  = regexp.MustCompile(`(?i)^CREATE (?:UNIQUE )?INDEX CONCURRENTLY ([a-z_][a-z0-9_]*) ON [^;]+;?$`)
)

// load reads dir's migrations: NNNN_name.sql, numbered from 0001 with no
// gap and no repeat. A line "-- migrate: needs N" gives a file's needs, and
// "-- migrate: no transaction" marks one that builds an index concurrently.
func load(files fs.FS, dir string) ([]migration, error) {
	entries, err := fs.ReadDir(files, dir)
	if err != nil {
		return nil, err
	}
	var out []migration
	for i, e := range entries {
		f := fileName.FindStringSubmatch(e.Name())
		if f == nil {
			return nil, fmt.Errorf("migration file %q: want NNNN_name.sql", e.Name())
		}
		v, _ := strconv.Atoi(f[1])
		if v != i+1 {
			return nil, fmt.Errorf("migration file %q: want number %04d", e.Name(), i+1)
		}
		b, err := fs.ReadFile(files, path.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		m := migration{version: v, name: f[2], sql: string(b)}
		if err := m.direct(); err != nil {
			return nil, fmt.Errorf("migration file %q: %w", e.Name(), err)
		}
		out = append(out, m)
	}
	return out, nil
}

// direct reads the lines of m's file that are for the migrator.
func (m *migration) direct() error {
	for _, d := range directive.FindAllStringSubmatch(m.sql, -1) {
		said := strings.TrimSpace(d[1])
		if n, ok := strings.CutPrefix(said, "needs "); ok {
			v, err := strconv.Atoi(n)
			if err != nil || v < 1 || v > m.version || m.needs != 0 {
				return fmt.Errorf("%q: want one migration from 1 to %d", said, m.version)
			}
			m.needs = v
			continue
		}
		if said != "no transaction" {
			return fmt.Errorf("%q is not known to the migrator", said)
		}
		sql := strings.Join(strings.Fields(comment.ReplaceAllString(m.sql, "")), " ")
		index := oneIndex.FindStringSubmatch(sql)
		if index == nil {
			return errors.New("outside a transaction, want one CREATE INDEX CONCURRENTLY with a name and nothing else")
		}
		m.index = index[1]
	}
	if m.needs == 0 {
		if m.version > unstated {
			return errors.New(`want a line "-- migrate: needs N", the lowest migration a binary must know to run on this one`)
		}
		m.needs = m.version
	}
	return nil
}

// Migrate brings the database to this binary's schema. Every process
// runs it at start: one at a time holds the advisory lock, and the others
// then find nothing left to do.
func (s *Store) Migrate(ctx context.Context) error {
	return classify(migrate(ctx, s.pool, migrations, "migrations"))
}

func migrate(ctx context.Context, pool *pgxpool.Pool, files fs.FS, dir string) error {
	ms, err := load(files, dir)
	if err != nil {
		return err
	}
	c, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	if err := lock(ctx, c); err != nil {
		c.Release()
		return err
	}
	defer func() {
		bg := context.WithoutCancel(ctx)
		if _, err := c.Exec(bg, "SELECT pg_advisory_unlock($1)", lockKey); err != nil {
			// A closed session holds no lock.
			_ = c.Conn().Close(bg)
		}
		c.Release()
	}()
	done, err := readApplied(ctx, c)
	if err != nil {
		return err
	}
	if err := usable(ms, done); err != nil {
		return err
	}
	for _, m := range ms {
		if _, ok := done[m.version]; ok {
			continue
		}
		if err := apply(ctx, c, m); err != nil {
			return fmt.Errorf("migration %04d_%s: %w", m.version, m.name, err)
		}
	}
	return nil
}

// lock takes the advisory lock, asking again until it is free. A session
// waiting inside Postgres would hold a snapshot, and an index being built
// concurrently waits for those: each would wait for the other.
func lock(ctx context.Context, c *pgxpool.Conn) error {
	for {
		var held bool
		if err := c.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", lockKey).Scan(&held); err != nil || held {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(lockPoll):
		}
	}
}

// past is a migration the database has.
type past struct {
	name  string
	needs int
}

// readApplied reads what the database has, by version. A row without needs
// was written before they were recorded, and needs its own version.
func readApplied(ctx context.Context, c *pgxpool.Conn) (map[int]past, error) {
	if _, err := c.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
  version    integer     PRIMARY KEY,
  name       text        NOT NULL,
  applied_at timestamptz NOT NULL DEFAULT now()
)`); err != nil {
		return nil, err
	}
	// ADD COLUMN IF NOT EXISTS would wait for every reader of the table, a
	// backup included, even with the column there.
	var there bool
	if err := c.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_attribute
WHERE attrelid = 'schema_migrations'::regclass AND attname = 'needs' AND NOT attisdropped)`).Scan(&there); err != nil {
		return nil, err
	}
	if !there {
		if _, err := c.Exec(ctx, "ALTER TABLE schema_migrations ADD COLUMN needs integer"); err != nil {
			return nil, err
		}
	}
	rows, err := c.Query(ctx, "SELECT version, name, coalesce(needs, version) FROM schema_migrations")
	if err != nil {
		return nil, err
	}
	done := map[int]past{}
	var v int
	var a past
	_, err = pgx.ForEachRow(rows, []any{&v, &a.name, &a.needs}, func() error { done[v] = a; return nil })
	return done, err
}

// usable reports why a binary that knows ms cannot run on a database that
// has done, or nil. Migrations it does not know must all allow it.
func usable(ms []migration, done map[int]past) error {
	newest := 0
	for _, v := range slices.Sorted(maps.Keys(done)) {
		a := done[v]
		newest = v
		if v > len(ms) {
			if a.needs > len(ms) {
				return fmt.Errorf("the database is at migration %d (%s), newer than this binary, which knows %d and would have to know %d", v, a.name, len(ms), a.needs)
			}
			continue
		}
		if ms[v-1].name != a.name {
			return fmt.Errorf("migration %d is %q in the database but %q in this binary", v, a.name, ms[v-1].name)
		}
	}
	for _, m := range ms {
		if _, ok := done[m.version]; !ok && newest > len(ms) {
			return fmt.Errorf("the database is at migration %d, newer than this binary, and lacks migration %d", newest, m.version)
		}
	}
	return nil
}

const recordSQL = "INSERT INTO schema_migrations (version, name, needs) VALUES ($1, $2, $3)"

// apply runs m and records it, in one transaction unless m builds an index
// concurrently.
func apply(ctx context.Context, c *pgxpool.Conn, m migration) error {
	if m.index != "" {
		if err := buildIndex(ctx, c, m); err != nil {
			return err
		}
		_, err := c.Exec(ctx, recordSQL, m.version, m.name, m.needs)
		return err
	}
	tx, err := c.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('lock_timeout', $1, true)", fmt.Sprintf("%dms", tableWait.Milliseconds())); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, m.sql); err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "55P03" {
			return fmt.Errorf("%w: %w", store.ErrLocked, err)
		}
		return err
	}
	if _, err := tx.Exec(ctx, recordSQL, m.version, m.name, m.needs); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// buildIndex builds m's index. An earlier try that was not recorded may have
// left it: whole, when only its process ended, or else invalid.
func buildIndex(ctx context.Context, c *pgxpool.Conn, m migration) error {
	var valid bool
	err := c.QueryRow(ctx, "SELECT indisvalid FROM pg_index WHERE indexrelid = to_regclass($1)", m.index).Scan(&valid)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return err
	case valid:
		return nil
	default:
		if _, err := c.Exec(ctx, "DROP INDEX CONCURRENTLY "+m.index); err != nil {
			return err
		}
	}
	_, err = c.Exec(ctx, m.sql)
	return err
}
