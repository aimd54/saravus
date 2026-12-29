// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package identity holds what Keycloak was recorded answering, for the
// tests' identity provider.
package identity

import (
	"embed"
	"encoding/json"
)

//go:embed http
var files embed.FS

// Answer is one recorded answer. Tokens are not kept, only their claims.
type Answer struct {
	Status      int            `json:"status"`
	Error       string         `json:"error"`
	Description string         `json:"errorDescription"`
	ExpiresIn   int            `json:"expiresIn"`
	Returned    []string       `json:"returned"`
	Claims      map[string]any `json:"claims"`
	IDClaims    map[string]any `json:"idClaims"`
}

// Read reads the answer recorded as name, such as "refresh".
func Read(name string) (Answer, error) {
	var a Answer
	b, err := files.ReadFile("http/" + name + ".json")
	if err != nil {
		return a, err
	}
	return a, json.Unmarshal(b, &a)
}
