// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package memory_test

import (
	"testing"

	"github.com/aimd54/saravus/internal/store"
	"github.com/aimd54/saravus/internal/store/memory"
	"github.com/aimd54/saravus/internal/store/storetest"
)

func TestContract(t *testing.T) {
	storetest.Run(t, func(*testing.T) store.Store { return memory.New() })
}
