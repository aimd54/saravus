// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package answers serves what a Prometheus API and an Iceberg REST catalog
// were recorded answering, for the adapters' tests.
package answers

import (
	"embed"
	"encoding/json"
	"net/http"
	"strconv"
)

//go:embed http catalog
var FS embed.FS

type meta struct {
	Status      int    `json:"status"`
	ContentType string `json:"contentType"`
}

// Handler answers every request as name was answered, name being a path
// such as "http/lag" without its extension.
func Handler(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		b, err := FS.ReadFile(name + ".meta.json")
		var m meta
		if err == nil {
			err = json.Unmarshal(b, &m)
		}
		var body []byte
		if err == nil {
			body, err = FS.ReadFile(name + ".json")
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusTeapot)
			return
		}
		if m.ContentType != "" {
			w.Header().Set("Content-Type", m.ContentType)
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(m.Status)
		_, _ = w.Write(body)
	}
}
