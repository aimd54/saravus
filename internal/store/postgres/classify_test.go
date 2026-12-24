// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aimd54/saravus/internal/store"
)

func TestWhatPostgresSaysOfAnEvent(t *testing.T) {
	for code, want := range map[string]error{
		"22021": store.ErrInvalid, "22001": store.ErrInvalid, "54000": store.ErrInvalid,
		"57P01": store.ErrUnavailable, "53300": store.ErrUnavailable,
		"53100": nil, "23505": nil, "42P01": nil,
	} {
		err := classify(fmt.Errorf("recording: %w", &pgconn.PgError{Code: code}))
		for _, kind := range []error{store.ErrInvalid, store.ErrUnavailable} {
			if errors.Is(err, kind) != errors.Is(want, kind) {
				t.Errorf("%s: %v, want %v", code, err, want)
			}
		}
	}
}
