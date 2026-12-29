// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package oidc

import (
	"net/http"
	"time"
)

// Cause names why a request that carried a token failed.
var Cause = cause

// SetRefetch changes how soon an unknown key ID may fetch the keys again
// after a fetch that succeeded.
func (i *Issuer) SetRefetch(d time.Duration) { i.keys.refetch = d }

// SetRetry changes how soon the keys may be fetched again after a first
// failure.
func (i *Issuer) SetRetry(d time.Duration) { i.keys.retry = d }

// ForgetFailure lets discovery be tried again at once.
func (c *Client) ForgetFailure() { c.tried = time.Time{} }

// SetTransport has t answer the requests for discovery and keys.
func (i *Issuer) SetTransport(t http.RoundTripper) { i.keys.client.Transport = t }
