// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build postgres

package storesrc_test

import "testing"

func TestLinksToARunInPostgres(t *testing.T) {
	st, _ := openPostgres(t)
	linksToARun(t, st)
}
