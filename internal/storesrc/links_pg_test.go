// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

//go:build postgres

package storesrc_test

import "testing"

func TestLinksToARunInPostgres(t *testing.T) {
	st, _ := openPostgres(t)
	linksToARun(t, st)
}
