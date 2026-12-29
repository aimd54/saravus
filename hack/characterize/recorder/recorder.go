// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// maxBody bounds one request; OpenLineage events are far smaller.
const maxBody = 64 << 20

// engineName keeps an engine's name fit to be part of a file name.
var engineName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// dropped names headers that can carry credentials; they are never saved.
var dropped = map[string]bool{
	"Authorization":       true,
	"Proxy-Authorization": true,
	"Cookie":              true,
	"X-Api-Key":           true,
}

// meta describes one saved request.
type meta struct {
	Engine   string              `json:"engine"`
	Method   string              `json:"method"`
	Path     string              `json:"path"`
	Received string              `json:"received"`
	Length   int                 `json:"length"`
	Headers  map[string][]string `json:"headers"`
}

// recorder saves each request in dir, numbered in arrival order.
type recorder struct {
	dir string
	now func() time.Time
	mu  sync.Mutex
	n   int
}

// newRecorder refuses a directory that already holds files, so that two
// recordings never mix.
func newRecorder(dir string, now func() time.Time) (*recorder, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	if len(entries) > 0 {
		return nil, fmt.Errorf("%s already holds %d files", dir, len(entries))
	}
	return &recorder{dir: dir, now: now}, nil
}

// handler answers health checks and records everything else.
func handler(r *recorder) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.Handle("/", r)
	return mux
}

func (r *recorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxBody))
	if err != nil {
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	engine, _, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, "/"), "/")
	if !engineName.MatchString(engine) {
		engine = "unknown"
	}
	headers := map[string][]string{}
	for k, v := range req.Header {
		if !dropped[http.CanonicalHeaderKey(k)] {
			headers[k] = v
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	base := filepath.Join(r.dir, fmt.Sprintf("%04d-%s", r.n, engine))
	m, err := json.MarshalIndent(meta{
		Engine:   engine,
		Method:   req.Method,
		Path:     req.URL.RequestURI(),
		Received: r.now().UTC().Format(time.RFC3339Nano),
		Length:   len(body),
		Headers:  headers,
	}, "", "  ")
	if err == nil {
		err = os.WriteFile(base+".json", body, 0o600) //nolint:gosec // G703: engine matches engineName or is "unknown"
	}
	if err == nil {
		err = os.WriteFile(base+".meta.json", append(m, '\n'), 0o600) //nolint:gosec // G703: engine matches engineName or is "unknown"
	}
	if err != nil {
		log.Printf("recorder: %v", err)
		http.Error(w, "not saved", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}
