// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package storesrc

// WithKey names boxes with key, so two sources can be compared.
func (s *Source) WithKey(key []byte) *Source {
	s.key = key
	return s
}
