// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package token gives the bearer token an adapter sends with a request.
package token

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
)

// Source gives the token for one request; an empty token sends none.
type Source func(context.Context) (string, error)

// None sends no token.
func None(context.Context) (string, error) { return "", nil }

// maxBytes is the size of the largest token read.
const maxBytes = 64 << 10

// File reads the token from path on every request, so a token rotated on
// disk is used at once. path is a regular file, or a link to one.
func File(path string) Source {
	return func(context.Context) (string, error) {
		b, err := read(path)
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

func read(path string) ([]byte, error) {
	// Opening a pipe would otherwise wait for a writer.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:gosec // G304: the operator names the token file
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New(path + " is not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxBytes {
		return nil, fmt.Errorf("%s is over %d bytes", path, maxBytes)
	}
	return b, nil
}
