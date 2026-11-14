// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrations embed.FS

// lockKey is the advisory lock every saravus process takes to migrate:
// "saravus" in ASCII, then a zero byte.
const lockKey int64 = 0x7361726176757300

type migration struct {
	version int
	name    string
	sql     string
}

var fileName = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.sql$`)

// load reads dir's migrations: NNNN_name.sql, numbered from 0001 with no
// gap and no repeat.
func load(files fs.FS, dir string) ([]migration, error) {
	entries, err := fs.ReadDir(files, dir)
	if err != nil {
		return nil, err
	}
	var out []migration
	for i, e := range entries {
		m := fileName.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("migration file %q: want NNNN_name.sql", e.Name())
		}
		v, _ := strconv.Atoi(m[1])
		if v != i+1 {
			return nil, fmt.Errorf("migration file %q: want number %04d", e.Name(), i+1)
		}
		b, err := fs.ReadFile(files, path.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		out = append(out, migration{version: v, name: m[2], sql: string(b)})
	}
	return out, nil
}

// Migrate brings the database to this binary's schema. Every process
// runs it at start; the advisory lock makes the others wait, then find
// nothing left to do.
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
	if _, err := c.Exec(ctx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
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
	if _, err := c.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
  version    integer     PRIMARY KEY,
  name       text        NOT NULL,
  applied_at timestamptz NOT NULL DEFAULT now()
)`); err != nil {
		return err
	}
	rows, err := c.Query(ctx, "SELECT version, name FROM schema_migrations")
	if err != nil {
		return err
	}
	applied := map[int]string{}
	for rows.Next() {
		var v int
		var n string
		if err := rows.Scan(&v, &n); err != nil {
			rows.Close()
			return err
		}
		applied[v] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for v, n := range applied {
		if v > len(ms) {
			return fmt.Errorf("the database is at migration %d (%s), newer than this binary, which knows %d", v, n, len(ms))
		}
		if ms[v-1].name != n {
			return fmt.Errorf("migration %d is %q in the database but %q in this binary", v, n, ms[v-1].name)
		}
	}
	for _, m := range ms {
		if _, ok := applied[m.version]; ok {
			continue
		}
		tx, err := c.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, m.sql); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("migration %04d_%s: %w", m.version, m.name, err)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO schema_migrations (version, name) VALUES ($1, $2)", m.version, m.name); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}
