// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package sender

import "time"

// SetRefetch changes how soon an unknown key ID may fetch the keys again.
func (v *Verifier) SetRefetch(d time.Duration) {
	for _, i := range v.issuers {
		i.keys.refetch = d
	}
}
