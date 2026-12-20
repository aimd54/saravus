// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package oidc

import "time"

// SetRefetch changes how soon an unknown key ID may fetch the keys again.
func (i *Issuer) SetRefetch(d time.Duration) { i.keys.refetch = d }
