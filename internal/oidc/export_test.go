// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package oidc

import "time"

// Cause names why a request that carried a token failed.
var Cause = cause

// SetRefetch changes how soon an unknown key ID may fetch the keys again.
func (i *Issuer) SetRefetch(d time.Duration) { i.keys.refetch = d }

// ForgetFailure lets discovery be tried again at once.
func (c *Client) ForgetFailure() { c.tried = time.Time{} }
