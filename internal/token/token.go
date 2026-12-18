// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

// Package token gives the bearer token an adapter sends with a request.
package token

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Source gives the token for one request; an empty token sends none.
type Source func(context.Context) (string, error)

// None sends no token.
func None(context.Context) (string, error) { return "", nil }

// File reads the token from path on every request, so a token rotated on
// disk is used at once.
func File(path string) Source {
	return func(context.Context) (string, error) {
		b, err := os.ReadFile(path) //nolint:gosec // G304: the operator names the token file
		if err != nil {
			return "", fmt.Errorf("reading the token: %w", err)
		}
		tok := strings.TrimSpace(string(b))
		if tok == "" {
			return "", errors.New("the token file " + path + " is empty")
		}
		return tok, nil
	}
}
