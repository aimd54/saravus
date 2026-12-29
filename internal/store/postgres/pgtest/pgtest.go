// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build postgres

// Package pgtest gives tests a fresh Postgres database each, on the
// server SARAVUS_TEST_POSTGRES names.
package pgtest

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
)

var dbs atomic.Int64

// Admin connects to the server's postgres database.
func Admin(t testing.TB) *pgx.Conn {
	t.Helper()
	url := os.Getenv("SARAVUS_TEST_POSTGRES")
	if url == "" {
		t.Fatal("SARAVUS_TEST_POSTGRES is not set; run make test-postgres")
	}
	c, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// NewDB creates an empty database for one test and returns its URL. It
// uses ICU's en-US collation, under which lower case sorts before upper
// case, unlike byte order, so a query that forgets COLLATE "C" is caught.
func NewDB(t testing.TB) string {
	t.Helper()
	a := Admin(t)
	name := fmt.Sprintf("saravus_test_%d_%d", os.Getpid(), dbs.Add(1))
	if _, err := a.Exec(context.Background(),
		"CREATE DATABASE "+name+" TEMPLATE template0 LOCALE_PROVIDER icu ICU_LOCALE 'en-US' LOCALE 'C'"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = a.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	})
	cfg, err := pgx.ParseConfig(os.Getenv("SARAVUS_TEST_POSTGRES"))
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable", cfg.User, cfg.Password, cfg.Host, cfg.Port, name)
}
