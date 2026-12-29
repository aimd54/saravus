// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Command issuer signs the short-lived ServiceAccount tokens that the
// engines send to intake. Its key exists only in the run's directory.
//
//	issuer keys -dir D
//	issuer sign -dir D -namespace NS -for 40s
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const (
	keyID    = "engines"
	issuer   = "https://kubernetes.internal" // as saravus.yaml names it
	audience = "saravus"
)

func main() {
	if len(os.Args) < 2 {
		fail(fmt.Errorf("usage: issuer keys|sign [flags]"))
	}
	fl := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	dir := fl.String("dir", "", "where key.json and jwks.json are")
	namespace := fl.String("namespace", "", "the ServiceAccount's namespace (sign)")
	ttl := fl.Duration("for", time.Minute, "how long the token is valid (sign)")
	_ = fl.Parse(os.Args[2:])

	var err error
	switch os.Args[1] {
	case "keys":
		err = keys(*dir)
	case "sign":
		var token string
		token, err = sign(*dir, *namespace, time.Now(), *ttl)
		fmt.Println(token)
	default:
		err = fmt.Errorf("unknown command %s", os.Args[1])
	}
	if err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "issuer:", err)
	os.Exit(1)
}

// keys writes a new private key and the key set that verifies it.
func keys(dir string) error {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	private := jose.JSONWebKey{Key: k, KeyID: keyID, Algorithm: string(jose.ES256), Use: "sig"}
	for name, v := range map[string]any{
		"key.json":  private,
		"jwks.json": jose.JSONWebKeySet{Keys: []jose.JSONWebKey{private.Public()}},
	} {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil { //nolint:gosec // G703: the path is the caller's own argument
			return err
		}
	}
	return nil
}

// sign gives a token with the claims of a projected ServiceAccount token.
func sign(dir, namespace string, now time.Time, ttl time.Duration) (string, error) {
	if namespace == "" {
		return "", fmt.Errorf("-namespace is required")
	}
	b, err := os.ReadFile(filepath.Join(dir, "key.json")) //nolint:gosec // G304: the path is the caller's own argument
	if err != nil {
		return "", err
	}
	var key jose.JSONWebKey
	if err := json.Unmarshal(b, &key); err != nil {
		return "", err
	}
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: key}, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(map[string]any{
		"iss": issuer, "aud": []string{audience}, "sub": "system:serviceaccount:" + namespace + ":engine",
		"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(ttl).Unix(),
		"kubernetes.io": map[string]any{"namespace": namespace, "serviceaccount": map[string]string{"name": "engine"}},
	})
	if err != nil {
		return "", err
	}
	jws, err := s.Sign(payload)
	if err != nil {
		return "", err
	}
	return jws.CompactSerialize()
}
